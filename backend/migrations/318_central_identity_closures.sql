-- A terminal fence exists before local ownership when closure wins the race
-- with the first delayed registration. It does not create a user, erase product
-- data or select a retention policy; ordinary authentication cannot remove it.
CREATE TABLE IF NOT EXISTS central_identity_closures (
    authority_incarnation text NOT NULL,
    account_id text NOT NULL,
    closure_revision bigint NOT NULL CHECK (closure_revision > 0),
    participant_generation bigint NOT NULL CHECK (participant_generation > 0),
    manifest_version integer NOT NULL CHECK (manifest_version = 1),
    recorded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (authority_incarnation, account_id),
    CHECK (length(authority_incarnation) BETWEEN 1 AND 1024),
    CHECK (length(account_id) BETWEEN 1 AND 1024)
);
