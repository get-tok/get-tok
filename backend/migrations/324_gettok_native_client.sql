-- Native application authority stays in Identity. Token hashes and immutable
-- binding requests survive restart; native key admission also checks the
-- deployment epoch supplied separately from this restorable database.
-- Keep the existing column and Creative Studio owner category. Native tags are
-- bounded opaque digests; exact authority remains in the recipient/grant rows.
ALTER TABLE api_keys DROP CONSTRAINT IF EXISTS api_keys_managed_by_check;
ALTER TABLE api_keys ADD CONSTRAINT api_keys_managed_by_check CHECK (
    managed_by IS NULL OR managed_by = 'creative_studio'
    OR managed_by ~ '^gtkn:[A-Za-z0-9_-]{27}$'
);

CREATE TABLE IF NOT EXISTS gettok_native_authorizations (
    id TEXT PRIMARY KEY,
    client_id TEXT NOT NULL,
    resource TEXT NOT NULL,
    installation_id TEXT NOT NULL,
    state TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    redirect_uri TEXT NOT NULL,
    authority_epoch TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    browser_user_id BIGINT REFERENCES users(id),
    browser_session_id TEXT,
    security_version BIGINT,
    central_session_id TEXT NOT NULL DEFAULT '',
    decided_at TIMESTAMPTZ,
    code_hash TEXT UNIQUE,
    code_expires_at TIMESTAMPTZ,
    exchanged_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS gettok_native_grants (
    id TEXT PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id),
    installation_id TEXT NOT NULL,
    client_id TEXT NOT NULL CHECK (client_id = 'agent-teams-desktop'),
    resource TEXT NOT NULL,
    authority_epoch TEXT NOT NULL,
    security_version BIGINT NOT NULL,
    central_session_id TEXT NOT NULL DEFAULT '' CHECK (central_session_id = '' OR central_session_id ~ '^[a-f0-9]{64}$'),
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    access_hash TEXT UNIQUE,
    refresh_hash TEXT UNIQUE,
    access_expires_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS gettok_native_active_installation
    ON gettok_native_grants (user_id, installation_id, client_id)
    WHERE revoked_at IS NULL;

CREATE TABLE IF NOT EXISTS gettok_native_recipients (
    grant_id TEXT NOT NULL REFERENCES gettok_native_grants(id),
    binding_id TEXT NOT NULL,
    operation_id TEXT NOT NULL,
    payload_hash TEXT NOT NULL,
    revision BIGINT NOT NULL DEFAULT 1 CHECK (revision > 0),
    user_id BIGINT NOT NULL REFERENCES users(id),
    key_id BIGINT REFERENCES api_keys(id),
    key_secret TEXT NOT NULL UNIQUE,
    subscription_id BIGINT NOT NULL REFERENCES user_subscriptions(id),
    group_id BIGINT NOT NULL REFERENCES groups(id),
    model_id TEXT NOT NULL,
    runtime_id TEXT NOT NULL,
    endpoint TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending','active','revoking','revoked')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (grant_id, binding_id),
    UNIQUE (grant_id, operation_id)
);

CREATE INDEX IF NOT EXISTS gettok_native_recipient_cleanup
    ON gettok_native_recipients (state, updated_at)
    WHERE state = 'revoking';

-- Replaced access credentials retain withdrawal-only proof. This closes the
-- lost-refresh-response case without making consumed credentials reusable for
-- resource reads, managed key creation, or inference authorization.
CREATE TABLE IF NOT EXISTS gettok_native_revocation_proofs (
    access_hash TEXT PRIMARY KEY,
    grant_id TEXT NOT NULL REFERENCES gettok_native_grants(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS gettok_native_revocation_proof_expiry
    ON gettok_native_revocation_proofs (expires_at);
CREATE OR REPLACE FUNCTION gettok_native_retain_revocation_proof() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.access_hash IS NOT NULL AND OLD.access_hash IS DISTINCT FROM NEW.access_hash THEN
        INSERT INTO gettok_native_revocation_proofs(access_hash,grant_id,expires_at)
        VALUES(OLD.access_hash,OLD.id,LEAST(OLD.expires_at+INTERVAL '30 days',NOW()+INTERVAL '30 days'))
        ON CONFLICT(access_hash) DO NOTHING;
    END IF;
    RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS gettok_native_retain_revocation_proof ON gettok_native_grants;
CREATE TRIGGER gettok_native_retain_revocation_proof
    BEFORE UPDATE OF access_hash ON gettok_native_grants
    FOR EACH ROW EXECUTE FUNCTION gettok_native_retain_revocation_proof();
