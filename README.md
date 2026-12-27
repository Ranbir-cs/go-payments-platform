# Payments API & Webhook Platform (Go)

A small but realistic payments backend in Go + PostgreSQL that models the hard
parts of a card-processing system: a payment-intent **state machine**,
**idempotent** writes, signed **webhooks** delivered via a transactional
**outbox** with retries and dead-lettering, and a nightly **reconciliation** job.

All amounts are integer cents — never floats.

## Architecture

```mermaid
flowchart LR
    client[Client] -->|POST /payment_intents + Idempotency-Key| api[API server]
    api -->|state change + event<br/>one transaction| db[(PostgreSQL)]
    db -. outbox_events .-> worker[Webhook worker]
    worker -->|HMAC-signed POST<br/>retry + backoff| merchant[Merchant endpoint]
    worker -->|dead-letter after N tries| db
    reconcile[Reconcile job<br/>nightly] --> db
```

The API writes each payment state change **and** its webhook event in a single
database transaction (the **transactional outbox** pattern). The worker reads
pending events and delivers them, so a crash can never commit a state change
while losing the event, nor send an event for a change that rolled back.

## Endpoints

| Method | Path                                     | Transition             |
| ------ | ---------------------------------------- | ---------------------- |
| POST   | `/payment_intents`                       | → `created`            |
| POST   | `/payment_intents/{id}/confirm`          | created → authorized   |
| POST   | `/payment_intents/{id}/capture`          | authorized → captured  |
| POST   | `/payment_intents/{id}/refund`           | captured → refunded    |
| GET    | `/payment_intents/{id}`                  | read                   |
| POST   | `/webhooks/events/{eventID}/replay`      | re-queue a delivered/dead event |
| GET    | `/healthz`                               | liveness               |

Invalid transitions (e.g. capturing before confirm) return `409` with a clear
error; the legal path is `created → authorized → captured → refunded`.

## Idempotency

Send an `Idempotency-Key` header on any POST:

- **Same key + same body** → the original response is replayed
  (`Idempotent-Replayed: true`).
- **Same key + different body** → `409 idempotency_key_reused`.
- **Concurrent duplicates** → only one wins. The key's `PRIMARY KEY` is the race
  guard (`INSERT ... ON CONFLICT DO NOTHING`); losers get the stored response or
  `409 request_in_progress`.

## Webhooks

- Each event is signed with `HMAC-SHA256` over `"<timestamp>.<body>"` and sent in
  a `Webhook-Signature: t=...,v1=...` header (Stripe-style). The timestamp lets
  receivers reject replays outside a tolerance window.
- Delivery retries with **exponential backoff** (2s, 4s, 8s, … capped at 1h) and
  **dead-letters** after `MaxAttempts`.
- `webhooks.Verify(...)` implements the exact check a receiver should run.
- Delivery is **at-least-once**, so receivers must **dedupe on the event id**.

## Reconciliation

`cmd/reconcile` compares each captured/refunded intent against the net of its
ledger entries (capture `+amount`, refund `-amount`) and exits non-zero if any
mismatch is found — suitable for a nightly cron.

## Run it

```bash
docker compose up --build
```

This starts PostgreSQL, the API (migrations auto-applied on boot), and the
webhook worker.

Try it:

```bash
# create
curl -s -XPOST localhost:8080/payment_intents \
  -H 'Idempotency-Key: demo-1' \
  -d '{"amount":1999,"currency":"usd"}'

# confirm -> capture (use the id from above)
curl -s -XPOST localhost:8080/payment_intents/<id>/confirm
curl -s -XPOST localhost:8080/payment_intents/<id>/capture
```

Run the reconciliation job once:

```bash
docker compose run --rm worker reconcile
```

## Develop & test

```bash
go build ./...
go test -race ./...     # unit tests: state machine, signing, backoff
go vet ./...
```

Unit tests cover the pure logic (state machine, signature sign/verify, backoff)
and run without a database. CI (GitHub Actions) builds, vets, and runs the tests
with the race detector.

## Layout

```
cmd/api         HTTP server
cmd/worker      webhook delivery worker
cmd/reconcile   nightly reconciliation job
internal/api          routes + handlers
internal/payments     domain model, state machine, transactional service
internal/idempotency  Idempotency-Key middleware
internal/webhooks     HMAC signing + delivery worker
internal/store        PostgreSQL pool + migration runner
migrations            SQL schema
```

## Design notes

- **Idempotency** protects against client retries and network double-sends
  charging a card twice.
- **Outbox vs dual writes:** writing to the DB and then calling the webhook
  endpoint separately can drop events on a crash between the two; the outbox
  makes the event part of the same commit.
- **At-least-once delivery** is the realistic guarantee, which is why receivers
  must dedupe and signatures must be verified (and replay-protected) on arrival.
- **Integer cents** avoid floating-point rounding errors in money math.
