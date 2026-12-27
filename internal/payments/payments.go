// Package payments holds the payment-intent domain model and state machine.
package payments

import "errors"

// Status is the lifecycle state of a payment intent.
type Status string

const (
	StatusCreated    Status = "created"
	StatusAuthorized Status = "authorized"
	StatusCaptured   Status = "captured"
	StatusRefunded   Status = "refunded"
)

// PaymentIntent is a single payment through its lifecycle. Amount is in integer
// cents; currency is a 3-letter ISO code.
type PaymentIntent struct {
	ID       string `json:"id"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Status   Status `json:"status"`
}

// ErrInvalidTransition is returned when a requested state change is not allowed.
var ErrInvalidTransition = errors.New("invalid state transition")

// transitions encodes the only legal moves:
//
//	created -> authorized -> captured -> refunded
var transitions = map[Status]Status{
	StatusCreated:    StatusAuthorized,
	StatusAuthorized: StatusCaptured,
	StatusCaptured:   StatusRefunded,
}

// CanTransition reports whether a payment intent may move from -> to.
func CanTransition(from, to Status) bool {
	next, ok := transitions[from]
	return ok && next == to
}

// Next returns the single state that follows from, if any.
func Next(from Status) (Status, bool) {
	next, ok := transitions[from]
	return next, ok
}
