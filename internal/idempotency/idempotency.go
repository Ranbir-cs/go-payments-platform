// Package idempotency implements Idempotency-Key handling for unsafe requests.
//
// Flow for a request that carries an Idempotency-Key:
//  1. Hash method+path+body.
//  2. Try to claim the key (INSERT). The PRIMARY KEY on `key` makes this the
//     concurrency guard — only one of N racing duplicates wins the insert.
//  3. If the key already exists:
//       - different request hash  -> 409 (key reused with a different body)
//       - same hash, response set -> replay the stored response
//       - same hash, still locked -> 409 (a duplicate is in flight)
//  4. The winner runs the handler, buffers the response, and stores it.
package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Ranbir-cs/go-payments-platform/internal/httpx"
)

// Middleware returns net/http middleware enforcing idempotency. Requests without
// an Idempotency-Key header pass straight through.
func Middleware(pool *pgxpool.Pool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get("Idempotency-Key")
			if key == "" {
				next.ServeHTTP(w, r)
				return
			}

			body, err := io.ReadAll(r.Body)
			if err != nil {
				httpx.WriteError(w, http.StatusBadRequest, "bad_request", "could not read body")
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			hash := hashRequest(r.Method, r.URL.Path, body)

			ctx := r.Context()
			claimed, err := claim(ctx, pool, key, hash)
			if err != nil {
				httpx.WriteError(w, http.StatusInternalServerError, "internal", "idempotency store error")
				return
			}
			if !claimed {
				serveExisting(ctx, pool, w, key, hash)
				return
			}

			// We own the key: run the handler and capture its response.
			rec := &recorder{ResponseWriter: w, status: http.StatusOK, buf: &bytes.Buffer{}}
			next.ServeHTTP(rec, r)

			_, _ = pool.Exec(ctx,
				`UPDATE idempotency_keys
				    SET response_status=$1, response_body=$2, locked=FALSE
				  WHERE key=$3`,
				rec.status, rec.buf.Bytes(), key)
		})
	}
}

// claim attempts to INSERT the key. It returns true if this caller won the row.
func claim(ctx context.Context, pool *pgxpool.Pool, key, hash string) (bool, error) {
	tag, err := pool.Exec(ctx,
		`INSERT INTO idempotency_keys (key, request_hash, locked)
		 VALUES ($1,$2,TRUE)
		 ON CONFLICT (key) DO NOTHING`,
		key, hash)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func serveExisting(ctx context.Context, pool *pgxpool.Pool, w http.ResponseWriter, key, hash string) {
	var (
		storedHash string
		status     *int
		locked     bool
		respBody   []byte
	)
	err := pool.QueryRow(ctx,
		`SELECT request_hash, response_status, locked, response_body
		   FROM idempotency_keys WHERE key=$1`, key).
		Scan(&storedHash, &status, &locked, &respBody)
	if errors.Is(err, pgx.ErrNoRows) || err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "idempotency lookup failed")
		return
	}
	if storedHash != hash {
		httpx.WriteError(w, http.StatusConflict, "idempotency_key_reused",
			"Idempotency-Key was already used with a different request body")
		return
	}
	if locked || status == nil {
		httpx.WriteError(w, http.StatusConflict, "request_in_progress",
			"a request with this Idempotency-Key is still being processed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Idempotent-Replayed", "true")
	w.WriteHeader(*status)
	_, _ = w.Write(respBody)
}

func hashRequest(method, path string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(method))
	h.Write([]byte{0})
	h.Write([]byte(path))
	h.Write([]byte{0})
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

// recorder buffers the handler's response so it can be stored for replay.
type recorder struct {
	http.ResponseWriter
	status      int
	buf         *bytes.Buffer
	wroteHeader bool
}

func (r *recorder) WriteHeader(code int) {
	if r.wroteHeader {
		return
	}
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}
	r.buf.Write(b)
	return r.ResponseWriter.Write(b)
}
