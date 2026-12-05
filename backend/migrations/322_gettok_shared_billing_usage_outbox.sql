-- +goose Up
CREATE TABLE IF NOT EXISTS shared_billing_usage_outbox (
    id BIGSERIAL PRIMARY KEY,
    event_id VARCHAR(128) NOT NULL UNIQUE,
    payload JSONB NOT NULL,
    payload_fingerprint VARCHAR(64) NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'in_progress', 'dispatch_started', 'retry', 'delivered', 'held')),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    lease_until TIMESTAMPTZ,
    delivered_at TIMESTAMPTZ,
    last_error VARCHAR(512),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_shared_billing_usage_outbox_ready
    ON shared_billing_usage_outbox (next_attempt_at, id)
    WHERE status IN ('pending', 'retry');

CREATE INDEX IF NOT EXISTS idx_shared_billing_usage_outbox_lease
    ON shared_billing_usage_outbox (lease_until, id)
    WHERE status = 'in_progress';

CREATE INDEX IF NOT EXISTS idx_shared_billing_usage_outbox_dispatch_started
    ON shared_billing_usage_outbox (lease_until, id)
    WHERE status = 'dispatch_started';

-- Intentionally irreversible: rolling back this migration must not destroy
-- durable usage facts or pending billing-delivery evidence.