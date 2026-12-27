package webhooks

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Config controls the delivery worker.
type Config struct {
	MerchantURL string        // where events are POSTed
	Secret      string        // HMAC signing secret
	MaxAttempts int           // dead-letter after this many failures
	PollEvery   time.Duration // how often to scan the outbox
	HTTPTimeout time.Duration // per-delivery timeout
}

// Worker drains the outbox and delivers events with retries + backoff.
type Worker struct {
	pool   *pgxpool.Pool
	cfg    Config
	client *http.Client
}

// NewWorker builds a delivery worker.
func NewWorker(pool *pgxpool.Pool, cfg Config) *Worker {
	if cfg.MaxAttempts == 0 {
		cfg.MaxAttempts = 6
	}
	if cfg.PollEvery == 0 {
		cfg.PollEvery = 2 * time.Second
	}
	if cfg.HTTPTimeout == 0 {
		cfg.HTTPTimeout = 10 * time.Second
	}
	return &Worker{
		pool:   pool,
		cfg:    cfg,
		client: &http.Client{Timeout: cfg.HTTPTimeout},
	}
}

// Run polls until the context is cancelled.
func (wk *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(wk.cfg.PollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := wk.drain(ctx); err != nil {
				log.Printf("webhook drain error: %v", err)
			}
		}
	}
}

type pending struct {
	id       int64
	eventID  string
	payload  []byte
	attempts int
}

// drain processes every event that is due right now.
func (wk *Worker) drain(ctx context.Context) error {
	for {
		ev, ok, err := wk.claimOne(ctx)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		wk.deliver(ctx, ev)
	}
}

// claimOne locks a single due event so concurrent workers never grab the same
// row (SELECT ... FOR UPDATE SKIP LOCKED), and marks it in-flight.
func (wk *Worker) claimOne(ctx context.Context) (pending, bool, error) {
	tx, err := wk.pool.Begin(ctx)
	if err != nil {
		return pending{}, false, err
	}
	defer tx.Rollback(ctx)

	var ev pending
	err = tx.QueryRow(ctx,
		`SELECT id, event_id, payload, attempts
		   FROM outbox_events
		  WHERE status='pending' AND next_attempt_at <= now()
		  ORDER BY next_attempt_at
		  FOR UPDATE SKIP LOCKED
		  LIMIT 1`).
		Scan(&ev.id, &ev.eventID, &ev.payload, &ev.attempts)
	if err != nil {
		// No rows (or a real error) — treat both as "nothing to do".
		return pending{}, false, nil
	}
	// Mark as processing so a crash mid-delivery doesn't wedge the row forever;
	// a later poll will see it is due again via next_attempt_at.
	if _, err := tx.Exec(ctx,
		`UPDATE outbox_events SET status='processing', updated_at=now() WHERE id=$1`, ev.id); err != nil {
		return pending{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return pending{}, false, err
	}
	return ev, true, nil
}

func (wk *Worker) deliver(ctx context.Context, ev pending) {
	err := wk.post(ctx, ev.payload)
	if err == nil {
		_, _ = wk.pool.Exec(ctx,
			`UPDATE outbox_events SET status='delivered', updated_at=now() WHERE id=$1`, ev.id)
		return
	}

	attempts := ev.attempts + 1
	if attempts >= wk.cfg.MaxAttempts {
		_, _ = wk.pool.Exec(ctx,
			`UPDATE outbox_events
			    SET status='dead', attempts=$1, last_error=$2, updated_at=now()
			  WHERE id=$3`,
			attempts, err.Error(), ev.id)
		log.Printf("event %s dead-lettered after %d attempts: %v", ev.eventID, attempts, err)
		return
	}
	backoff := Backoff(attempts)
	_, _ = wk.pool.Exec(ctx,
		`UPDATE outbox_events
		    SET status='pending', attempts=$1, last_error=$2,
		        next_attempt_at=now() + $3::interval, updated_at=now()
		  WHERE id=$4`,
		attempts, err.Error(), fmt.Sprintf("%d seconds", int(backoff.Seconds())), ev.id)
}

func (wk *Worker) post(ctx context.Context, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, wk.cfg.MerchantURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Webhook-Signature", Sign(wk.cfg.Secret, time.Now(), body))
	resp, err := wk.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("merchant returned status %d", resp.StatusCode)
	}
	return nil
}

// Backoff returns the delay before attempt number n (1-based): exponential,
// capped at one hour. attempt 1 -> 2s, 2 -> 4s, 3 -> 8s, ...
func Backoff(attempt int) time.Duration {
	const capSeconds = 3600 // one hour
	secs := math.Pow(2, float64(attempt))
	if secs >= capSeconds {
		return time.Hour
	}
	return time.Duration(secs) * time.Second
}
