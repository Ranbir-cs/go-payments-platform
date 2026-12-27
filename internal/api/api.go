// Package api wires HTTP routes to the payments service.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Ranbir-cs/go-payments-platform/internal/httpx"
	"github.com/Ranbir-cs/go-payments-platform/internal/idempotency"
	"github.com/Ranbir-cs/go-payments-platform/internal/payments"
)

// Server holds the dependencies shared by the handlers.
type Server struct {
	svc  *payments.Service
	pool *pgxpool.Pool
}

// NewServer builds a Server.
func NewServer(pool *pgxpool.Pool) *Server {
	return &Server{svc: payments.NewService(pool), pool: pool}
}

// Router returns the configured HTTP handler.
func (s *Server) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// Idempotency applies to the state-changing POST routes.
	r.Group(func(r chi.Router) {
		r.Use(idempotency.Middleware(s.pool))
		r.Post("/payment_intents", s.createIntent)
		r.Post("/payment_intents/{id}/confirm", s.confirmIntent)
		r.Post("/payment_intents/{id}/capture", s.captureIntent)
		r.Post("/payment_intents/{id}/refund", s.refundIntent)
	})

	r.Get("/payment_intents/{id}", s.getIntent)
	r.Post("/webhooks/events/{eventID}/replay", s.replayEvent)

	return r
}

type createRequest struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

func (s *Server) createIntent(w http.ResponseWriter, r *http.Request) {
	var req createRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	pi, err := s.svc.Create(r.Context(), req.Amount, req.Currency)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, pi)
}

func (s *Server) getIntent(w http.ResponseWriter, r *http.Request) {
	pi, err := s.svc.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		s.writeDomainErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, pi)
}

func (s *Server) confirmIntent(w http.ResponseWriter, r *http.Request) {
	s.runTransition(w, r, s.svc.Confirm)
}

func (s *Server) captureIntent(w http.ResponseWriter, r *http.Request) {
	s.runTransition(w, r, s.svc.Capture)
}

func (s *Server) refundIntent(w http.ResponseWriter, r *http.Request) {
	s.runTransition(w, r, s.svc.Refund)
}

func (s *Server) runTransition(
	w http.ResponseWriter,
	r *http.Request,
	fn func(ctx context.Context, id string) (*payments.PaymentIntent, error),
) {
	pi, err := fn(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		s.writeDomainErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, pi)
}

func (s *Server) replayEvent(w http.ResponseWriter, r *http.Request) {
	eventID := chi.URLParam(r, "eventID")
	tag, err := s.pool.Exec(r.Context(),
		`UPDATE outbox_events
		    SET status='pending', next_attempt_at=now(), updated_at=now()
		  WHERE event_id=$1 AND status IN ('delivered','dead')`,
		eventID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "replay failed")
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, http.StatusNotFound, "not_found", "no delivered or dead event with that id")
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]string{"status": "requeued", "event_id": eventID})
}

func (s *Server) writeDomainErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, payments.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "not_found", "payment intent not found")
	case errors.Is(err, payments.ErrInvalidTransition):
		httpx.WriteError(w, http.StatusConflict, "invalid_state", err.Error())
	default:
		httpx.WriteError(w, http.StatusInternalServerError, "internal", err.Error())
	}
}
