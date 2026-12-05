-- Explicit server-owned mappings enroll native requests for provider observation.
-- They do not create commercial accounts or change native financial ownership.
CREATE TABLE IF NOT EXISTS gettok_shared_billing_bindings (
    api_key_id BIGINT PRIMARY KEY REFERENCES api_keys(id),
    payer_user_id BIGINT NOT NULL REFERENCES users(id),
    merchant_ref VARCHAR(128) NOT NULL CHECK (merchant_ref <> '' AND merchant_ref = BTRIM(merchant_ref)),
    application_ref VARCHAR(128) NOT NULL CHECK (application_ref <> '' AND application_ref = BTRIM(application_ref)),
    billing_account_ref VARCHAR(128) NOT NULL CHECK (billing_account_ref <> '' AND billing_account_ref = BTRIM(billing_account_ref)),
    external_customer_id VARCHAR(128) NOT NULL CHECK (external_customer_id <> '' AND external_customer_id = BTRIM(external_customer_id)),
    connection_ref VARCHAR(128) NOT NULL CHECK (connection_ref <> '' AND connection_ref = BTRIM(connection_ref)),
    tenant_ref VARCHAR(128) NOT NULL CHECK (tenant_ref <> '' AND tenant_ref = BTRIM(tenant_ref)),
    environment_id VARCHAR(128) NOT NULL CHECK (environment_id <> '' AND environment_id = BTRIM(environment_id)),
    mapping_version BIGINT NOT NULL CHECK (mapping_version > 0),
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Accepted snapshots retain the old revision. Every later mapping edit must
-- explicitly advance the operator-owned revision, including enrollment toggles.
CREATE OR REPLACE FUNCTION gettok_shared_billing_binding_revision() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.api_key_id IS DISTINCT FROM OLD.api_key_id THEN
        RAISE EXCEPTION 'shared billing binding API key is immutable';
    END IF;
    IF (NEW.payer_user_id, NEW.merchant_ref, NEW.application_ref,
        NEW.billing_account_ref, NEW.external_customer_id, NEW.connection_ref,
        NEW.tenant_ref, NEW.environment_id, NEW.enabled)
       IS DISTINCT FROM
       (OLD.payer_user_id, OLD.merchant_ref, OLD.application_ref,
        OLD.billing_account_ref, OLD.external_customer_id, OLD.connection_ref,
        OLD.tenant_ref, OLD.environment_id, OLD.enabled)
       AND NEW.mapping_version <= OLD.mapping_version THEN
        RAISE EXCEPTION 'shared billing binding changes require a newer mapping version';
    END IF;
    IF NEW.mapping_version < OLD.mapping_version THEN
        RAISE EXCEPTION 'shared billing mapping version cannot decrease';
    END IF;
    NEW.updated_at := NOW();
    RETURN NEW;
END;
$$;

CREATE TRIGGER gettok_shared_billing_binding_revision_guard
BEFORE UPDATE ON gettok_shared_billing_bindings
FOR EACH ROW EXECUTE FUNCTION gettok_shared_billing_binding_revision();

-- Accepted completion commands survive rollback until funds, provider outbox,
-- and acknowledgement commit together. This queue has no spendable balance.
CREATE TABLE IF NOT EXISTS gettok_shared_billing_completions (
    request_id TEXT NOT NULL,
    api_key_id BIGINT NOT NULL,
    request_fingerprint TEXT NOT NULL,
    payload JSONB NOT NULL,
    result JSONB,
    status VARCHAR(16) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'processing', 'settled', 'done', 'held')),
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    lease_until TIMESTAMPTZ,
    last_error VARCHAR(512),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (request_id, api_key_id)
);

CREATE INDEX IF NOT EXISTS gettok_shared_billing_completions_ready_idx
    ON gettok_shared_billing_completions (next_attempt_at, created_at)
    WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS gettok_shared_billing_completions_lease_idx
    ON gettok_shared_billing_completions (lease_until)
    WHERE status = 'processing';
CREATE INDEX IF NOT EXISTS gettok_shared_billing_completions_effects_idx
    ON gettok_shared_billing_completions (next_attempt_at, created_at)
    WHERE status = 'settled';

-- Binary rollback retains accepted commands and mapping evidence.
