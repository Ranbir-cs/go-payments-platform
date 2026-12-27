package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when a payment intent does not exist.
var ErrNotFound = errors.New("payment intent not found")

// Service runs payment operations against PostgreSQL. Every state change and its
// webhook event are written in one transaction (the transactional outbox
// pattern), so we never "half" update state and lose the event.
type Service struct {
	pool *pgxpool.Pool
}

// NewService builds a Service over the given pool.
func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// Create inserts a new payment intent in the "created" state.
func (s *Service) Create(ctx context.Context, amount int64, currency string) (*PaymentIntent, error) {
	if amount <= 0 {
		return nil, fmt.Errorf("amount must be a positive integer number of cents")
	}
	if len(currency) != 3 {
		return nil, fmt.Errorf("currency must be a 3-letter ISO code")
	}
	pi := &PaymentIntent{
		ID:       "pi_" + uuid.NewString(),
		Amount:   amount,
		Currency: currency,
		Status:   StatusCreated,
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx,
		`INSERT INTO payment_intents (id, amount, currency, status) VALUES ($1,$2,$3,$4)`,
		pi.ID, pi.Amount, pi.Currency, pi.Status)
	if err != nil {
		return nil, err
	}
	if err := enqueueEvent(ctx, tx, pi, "payment_intent.created"); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return pi, nil
}

// Get returns a payment intent by id.
func (s *Service) Get(ctx context.Context, id string) (*PaymentIntent, error) {
	pi := &PaymentIntent{}
	err := s.pool.QueryRow(ctx,
		`SELECT id, amount, currency, status FROM payment_intents WHERE id=$1`, id).
		Scan(&pi.ID, &pi.Amount, &pi.Currency, &pi.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return pi, nil
}

// Confirm moves created -> authorized.
func (s *Service) Confirm(ctx context.Context, id string) (*PaymentIntent, error) {
	return s.transition(ctx, id, StatusAuthorized, "payment_intent.authorized", nil)
}

// Capture moves authorized -> captured and writes a positive ledger entry.
func (s *Service) Capture(ctx context.Context, id string) (*PaymentIntent, error) {
	return s.transition(ctx, id, StatusCaptured, "payment_intent.captured",
		func(ctx context.Context, tx pgx.Tx, pi *PaymentIntent) error {
			return writeLedger(ctx, tx, pi.ID, "capture", pi.Amount)
		})
}

// Refund moves captured -> refunded and writes a negative ledger entry.
func (s *Service) Refund(ctx context.Context, id string) (*PaymentIntent, error) {
	return s.transition(ctx, id, StatusRefunded, "payment_intent.refunded",
		func(ctx context.Context, tx pgx.Tx, pi *PaymentIntent) error {
			return writeLedger(ctx, tx, pi.ID, "refund", -pi.Amount)
		})
}

// transition loads the intent FOR UPDATE, validates the move, updates status,
// runs any side effect, and enqueues the webhook event — all in one tx.
func (s *Service) transition(
	ctx context.Context,
	id string,
	to Status,
	eventType string,
	sideEffect func(context.Context, pgx.Tx, *PaymentIntent) error,
) (*PaymentIntent, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	pi := &PaymentIntent{}
	err = tx.QueryRow(ctx,
		`SELECT id, amount, currency, status FROM payment_intents WHERE id=$1 FOR UPDATE`, id).
		Scan(&pi.ID, &pi.Amount, &pi.Currency, &pi.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	if !CanTransition(pi.Status, to) {
		return nil, fmt.Errorf("%w: cannot go from %s to %s", ErrInvalidTransition, pi.Status, to)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE payment_intents SET status=$1, updated_at=now() WHERE id=$2`, to, id); err != nil {
		return nil, err
	}
	pi.Status = to

	if sideEffect != nil {
		if err := sideEffect(ctx, tx, pi); err != nil {
			return nil, err
		}
	}
	if err := enqueueEvent(ctx, tx, pi, eventType); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return pi, nil
}

func writeLedger(ctx context.Context, tx pgx.Tx, piID, kind string, amount int64) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO ledger_entries (payment_intent_id, kind, amount) VALUES ($1,$2,$3)`,
		piID, kind, amount)
	return err
}

// enqueueEvent writes a webhook event into the outbox in the same transaction as
// the state change it describes.
func enqueueEvent(ctx context.Context, tx pgx.Tx, pi *PaymentIntent, eventType string) error {
	payload, err := json.Marshal(map[string]any{
		"id":         "evt_" + uuid.NewString(),
		"type":       eventType,
		"created_at": time.Now().UTC().Format(time.RFC3339),
		"data":       pi,
	})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO outbox_events (event_id, payment_intent_id, type, payload)
		 VALUES ($1,$2,$3,$4)`,
		"evt_"+uuid.NewString(), pi.ID, eventType, payload)
	return err
}
