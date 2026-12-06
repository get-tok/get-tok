-- Native payment custody reuses payment_orders and user_subscriptions. The SDK
-- retains provider operations, webhook custody and delivery state in its own schema.
ALTER TABLE user_subscriptions
    ADD COLUMN IF NOT EXISTS native_paid_cycle_id TEXT,
    ADD COLUMN IF NOT EXISTS funding_policy TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS paid_terms JSONB;

CREATE UNIQUE INDEX IF NOT EXISTS user_subscriptions_native_paid_cycle_key
    ON user_subscriptions(native_paid_cycle_id) WHERE native_paid_cycle_id IS NOT NULL;

CREATE TABLE gettok_native_purchases (
    id TEXT PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id),
    order_id BIGINT NOT NULL UNIQUE REFERENCES payment_orders(id),
    plan_id BIGINT NOT NULL REFERENCES subscription_plans(id),
    request_key TEXT NOT NULL UNIQUE,
    financial_scope TEXT NOT NULL,
    scope JSONB NOT NULL,
    offer JSONB NOT NULL,
    terms JSONB NOT NULL,
    expected_minor_units TEXT NOT NULL CHECK (expected_minor_units ~ '^[1-9][0-9]{0,17}$'),
    allowance_usd NUMERIC(20,8) NOT NULL CHECK (allowance_usd > 0),
    daily_limit_usd NUMERIC(20,8),
    weekly_limit_usd NUMERIC(20,8),
    sdk_intent_id TEXT UNIQUE,
    sdk_operation_id TEXT,
    sdk_binding_id TEXT,
    provider_subscription_ref TEXT,
    state TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','unknown','active','cancel_scheduled','past_due','canceled','held','rejected')),
    checkout_url TEXT,
    cancellation_effective_at TIMESTAMPTZ,
    subscription_revision BIGINT NOT NULL DEFAULT 0,
    subscription_version TEXT NOT NULL DEFAULT '',
    subscription_status TEXT NOT NULL DEFAULT '',
    management_request_key TEXT,
    management_kind TEXT,
    management_state TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(financial_scope, provider_subscription_ref)
);
CREATE UNIQUE INDEX gettok_native_purchases_one_recurring_payer
    ON gettok_native_purchases(user_id) WHERE state NOT IN ('canceled','rejected');

CREATE TABLE gettok_native_management_requests (
    purchase_id TEXT NOT NULL REFERENCES gettok_native_purchases(id),
    request_key TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('cancel','payment_update')),
    state TEXT NOT NULL DEFAULT 'unknown',
    result JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (purchase_id, request_key)
);

CREATE TABLE gettok_native_payment_receipts (
    producer_namespace TEXT NOT NULL,
    message_id TEXT NOT NULL,
    body_digest TEXT NOT NULL,
    body BYTEA NOT NULL,
    purchase_key TEXT NOT NULL DEFAULT '',
    financial_scope TEXT NOT NULL,
    aggregate_type TEXT NOT NULL,
    aggregate_id TEXT NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    disposition TEXT NOT NULL CHECK (disposition IN ('received','applied','observed','held')),
    reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (producer_namespace, message_id),
    UNIQUE(producer_namespace, financial_scope, aggregate_type, aggregate_id, revision)
);

CREATE TABLE gettok_native_paid_cycles (
    id TEXT PRIMARY KEY,
    purchase_id TEXT NOT NULL REFERENCES gettok_native_purchases(id),
    order_id BIGINT NOT NULL UNIQUE REFERENCES payment_orders(id),
    financial_scope TEXT NOT NULL,
    provider_subscription_ref TEXT NOT NULL,
    transaction_ref TEXT NOT NULL,
    starts_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL CHECK (ends_at > starts_at),
    grant_id BIGINT UNIQUE REFERENCES user_subscriptions(id),
    minor_units TEXT NOT NULL CHECK (minor_units ~ '^[1-9][0-9]{0,17}$'),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(financial_scope, transaction_ref),
    UNIQUE(financial_scope, provider_subscription_ref, starts_at)
);

-- Conflicts retain every distinct incoming body and detached purchase identity.
-- Original receipts and paid grants remain attributable after several conflicting deliveries.
CREATE TABLE gettok_native_payment_conflicts (
    producer_namespace TEXT NOT NULL,
    message_id TEXT NOT NULL,
    body_digest TEXT NOT NULL,
    purchase_key TEXT NOT NULL,
    body BYTEA NOT NULL,
    reason TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (producer_namespace, message_id, body_digest, purchase_key)
);

-- Accepted slots remain occupied through delayed settlement, process restart,
-- and uncertain upstream completion. They bound exposure across every payer key.
CREATE TABLE gettok_native_admissions (
    id TEXT PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id),
    api_key_id BIGINT NOT NULL REFERENCES api_keys(id),
    grant_id BIGINT NOT NULL REFERENCES user_subscriptions(id),
    cycle_id TEXT NOT NULL REFERENCES gettok_native_paid_cycles(id),
    group_id BIGINT NOT NULL,
    model TEXT NOT NULL,
    policy TEXT NOT NULL CHECK (policy = 'native_subscription_only_v1'),
    accepted_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    dispatched_at TIMESTAMPTZ,
    daily_window_start TIMESTAMPTZ,
    weekly_window_start TIMESTAMPTZ,
    max_cost_usd NUMERIC(20,8) NOT NULL CHECK (max_cost_usd > 0),
    state TEXT NOT NULL DEFAULT 'accepted' CHECK (state IN ('accepted','settled','held','aborted')),
    actual_cost_usd NUMERIC(20,8),
    customer_covered_usd NUMERIC(20,8),
    operator_covered_usd NUMERIC(20,8),
    settlement_request_id TEXT,
    reconciliation_ref TEXT,
    completion_command JSONB,
    completion_fingerprint TEXT,
    recovery_attempts INT NOT NULL DEFAULT 0,
    recovery_error TEXT,
    usage_reconciled_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (actual_cost_usd IS NULL OR actual_cost_usd >= 0),
    CHECK (customer_covered_usd IS NULL OR customer_covered_usd >= 0),
    CHECK (operator_covered_usd IS NULL OR operator_covered_usd >= 0)
);
CREATE INDEX gettok_native_admissions_pending_payer
    ON gettok_native_admissions(user_id, state) WHERE state IN ('accepted','held');

-- Native administrative timelines cannot rewrite purchased commercial terms.
-- Suspension, account revocation and usage accounting retain their existing owners.
CREATE FUNCTION gettok_guard_native_paid_grant() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.native_paid_cycle_id IS NOT NULL AND
       (NEW.native_paid_cycle_id IS DISTINCT FROM OLD.native_paid_cycle_id OR
        NEW.user_id IS DISTINCT FROM OLD.user_id OR NEW.plan_id IS DISTINCT FROM OLD.plan_id OR
        NEW.source_order_id IS DISTINCT FROM OLD.source_order_id OR
        NEW.starts_at IS DISTINCT FROM OLD.starts_at OR NEW.expires_at IS DISTINCT FROM OLD.expires_at OR
        NEW.funding_policy IS DISTINCT FROM OLD.funding_policy OR NEW.paid_terms IS DISTINCT FROM OLD.paid_terms OR
        NEW.monthly_limit_usd IS DISTINCT FROM OLD.monthly_limit_usd OR
        NEW.daily_limit_usd IS DISTINCT FROM OLD.daily_limit_usd OR
        NEW.weekly_limit_usd IS DISTINCT FROM OLD.weekly_limit_usd OR
        NEW.monthly_window_start IS DISTINCT FROM OLD.monthly_window_start) THEN
        RAISE EXCEPTION 'externally paid grant terms are immutable';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER gettok_guard_native_paid_grant
    BEFORE UPDATE ON user_subscriptions
    FOR EACH ROW EXECUTE FUNCTION gettok_guard_native_paid_grant();
