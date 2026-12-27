-- Core schema for the payments platform.
-- Amounts are always stored as integer cents (bigint). Never floats.

CREATE TABLE IF NOT EXISTS payment_intents (
    id          TEXT PRIMARY KEY,
    amount      BIGINT      NOT NULL CHECK (amount > 0),
    currency    TEXT        NOT NULL,
    status      TEXT        NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Idempotency keys. The request_hash lets us reject the same key used with a
-- different body (409). The stored response is replayed for identical retries.
CREATE TABLE IF NOT EXISTS idempotency_keys (
    key             TEXT PRIMARY KEY,
    request_hash    TEXT        NOT NULL,
    response_status INT,
    response_body   BYTEA,
    locked          BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Ledger: one row per money movement. Capture is positive, refund is negative.
CREATE TABLE IF NOT EXISTS ledger_entries (
    id                BIGSERIAL PRIMARY KEY,
    payment_intent_id TEXT        NOT NULL REFERENCES payment_intents(id),
    kind              TEXT        NOT NULL,
    amount            BIGINT      NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Transactional outbox for webhook events. The worker polls rows that are
-- pending and due (next_attempt_at <= now()).
CREATE TABLE IF NOT EXISTS outbox_events (
    id                BIGSERIAL PRIMARY KEY,
    event_id          TEXT        NOT NULL UNIQUE,
    payment_intent_id TEXT        NOT NULL,
    type              TEXT        NOT NULL,
    payload           JSONB       NOT NULL,
    status            TEXT        NOT NULL DEFAULT 'pending',
    attempts          INT         NOT NULL DEFAULT 0,
    last_error        TEXT,
    next_attempt_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_outbox_due
    ON outbox_events (next_attempt_at)
    WHERE status = 'pending';
