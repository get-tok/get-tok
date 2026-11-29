-- Recipient-scoped event floors precede local ownership. They contain minimum
-- counters only; neither the inbox nor its occurrence time issues authentication.
CREATE TABLE central_identity_lifecycle_floors (
    authority_incarnation text NOT NULL,
    account_id text NOT NULL,
    consumer_id text NOT NULL,
    account_revision bigint NOT NULL CHECK (account_revision > 0),
    security_epoch bigint NOT NULL CHECK (security_epoch > 0),
    attachment_generation bigint NOT NULL CHECK (attachment_generation > 0),
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (authority_incarnation, account_id),
    CHECK (length(authority_incarnation) BETWEEN 1 AND 256),
    CHECK (account_id ~ '^[0-9a-f-]{36}$'),
    CHECK (consumer_id ~ '^[a-z0-9][a-z0-9._-]{0,127}$')
);

-- Exact receipt identity is durable across broker redelivery and process loss.
-- Pending or conflicting rows never advance completed delivery, and no automatic
-- retention policy deletes fences or receipts in this candidate.
CREATE TABLE central_identity_lifecycle_inbox (
    authority_incarnation text NOT NULL,
    event_id uuid NOT NULL,
    account_id text NOT NULL,
    event_evidence jsonb NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'applied', 'conflict')),
    received_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    applied_at timestamptz,
    last_failure text CHECK (last_failure IN ('unavailable', 'evidence-invalid', 'evidence-stale', 'conflict')),
    failed_at timestamptz,
    PRIMARY KEY (authority_incarnation, event_id),
    CHECK (length(authority_incarnation) BETWEEN 1 AND 256),
    CHECK (account_id ~ '^[0-9a-f-]{36}$'),
    CHECK (state <> 'applied' OR applied_at IS NOT NULL)
);

CREATE INDEX central_identity_lifecycle_pending
    ON central_identity_lifecycle_inbox (state, received_at)
    WHERE state <> 'applied';
