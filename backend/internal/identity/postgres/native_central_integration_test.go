//go:build integration

package postgres

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// native_central_integration_test.go exercises the native admission seam against
// the actual central ownership tables in a fresh migrated PostgreSQL database.
// The positive fixture explicitly names a qualified synthetic continuity policy;
// it does not change application configuration or qualify the deployed provider.
// Each case preserves the same local payer and immutable human session while
// changing one independently owned security fact.
//
// A valid native projection must not survive local logout, stale account status,
// a later lifecycle floor, terminal closure, a wrong owner or an unqualified
// sensitive policy. These are production owner decisions over durable rows,
// rather than a mocked authorization boolean. The tests also prove that the
// retained digest stays private when the native connection is serialized.

// TestNativeCentralAdmissionOwner preserves qualified central sessions and fences.
// Synthetic setup inserts only existing central rows and exercises the same
// SQL-only owner callback used inside financial admission. Every denied case
// changes a different authority fact while retaining a valid session otherwise,
// so a blanket central-user exclusion cannot satisfy the positive case and a
// copied success flag cannot satisfy the negative cases. Caller-owned rollback
// releases all locks after each decision without mutating authentication facts.
func TestNativeCentralAdmissionOwner(t *testing.T) {
	f := newNativeFixture(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	policy := identity.CentralConsumerPolicy{ConsumerID: "native-test", AuthorityIncarnation: "synthetic-authority", OrdinaryPolicyID: "ordinary", OrdinaryPolicyVersion: 1, ContinuityPolicyID: "qualified-synthetic", ContinuityPolicyVersion: 1}
	account := identity.CentralAccountReference{AccountID: "00000000-0000-4000-8000-000000000042", AuthorityIncarnation: policy.AuthorityIncarnation}
	status := identity.CentralStatusEvidence{Account: account, ConsumerID: policy.ConsumerID, Eligibility: identity.CentralEligibilityActive, Revision: 1, SecurityEpoch: 1, AttachmentGeneration: 1, ObservedAt: now, ValidUntil: now.Add(identity.CentralSourceLease)}
	session := identity.CentralSession{Digest: identity.NativeDigest("synthetic-central-session"), LocalUserID: f.userID, Account: account, SecurityEpoch: 1, AttachmentGeneration: 1, CreatedAt: now.Add(-time.Second), ExpiresAt: now.Add(2 * time.Minute), Admission: identity.CentralSessionAdmission{AuthoritySessionID: "synthetic-provider-session", Profile: identity.CentralProfileIndependentContinuity, PolicyID: policy.ContinuityPolicyID, PolicyVersion: 1, AuthenticatedAt: now.Add(-15 * time.Second), ValidUntil: now.Add(2 * time.Minute)}}
	statusJSON, err := json.Marshal(status)
	require.NoError(t, err)
	sessionJSON, err := json.Marshal(session)
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE users SET central_managed=true WHERE id=$1`, f.userID)
	require.NoError(t, err)
	_, err = f.db.Exec(`INSERT INTO central_identity_bindings(local_user_id,authority_incarnation,account_id,issuer,subject,status_evidence) VALUES($1,$2,$3,'https://synthetic.invalid','synthetic-subject',$4)`, f.userID, account.AuthorityIncarnation, account.AccountID, statusJSON)
	require.NoError(t, err)
	_, err = f.db.Exec(`INSERT INTO central_identity_sessions(token_hash,local_user_id,session_evidence,created_at,expires_at) VALUES($1,$2,$3,$4,$5)`, session.Digest, f.userID, sessionJSON, session.CreatedAt, session.ExpiresAt)
	require.NoError(t, err)
	check := func(userID int64) error {
		tx, err := f.db.BeginTx(t.Context(), nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		return CheckNativeCentralSessionTx(t.Context(), tx, userID, session.Digest, policy)
	}
	require.NoError(t, check(f.userID), "qualified existing central proof remains usable")
	require.Error(t, check(f.otherID), "a session cannot change payer")
	_, err = f.db.Exec(`UPDATE central_identity_sessions SET revoked_at=NOW() WHERE token_hash=$1`, session.Digest)
	require.NoError(t, err)
	require.ErrorIs(t, check(f.userID), identity.ErrCentralSessionExpired)
	_, err = f.db.Exec(`UPDATE central_identity_sessions SET revoked_at=NULL WHERE token_hash=$1`, session.Digest)
	require.NoError(t, err)
	stale := status
	stale.ObservedAt, stale.ValidUntil = now.Add(-time.Minute), now.Add(-5*time.Second)
	staleJSON, err := json.Marshal(stale)
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE central_identity_bindings SET status_evidence=$2 WHERE local_user_id=$1`, f.userID, staleJSON)
	require.NoError(t, err)
	require.ErrorIs(t, check(f.userID), identity.ErrCentralEvidenceStale)
	_, err = f.db.Exec(`UPDATE central_identity_bindings SET status_evidence=$2 WHERE local_user_id=$1`, f.userID, statusJSON)
	require.NoError(t, err)
	_, err = f.db.Exec(`INSERT INTO central_identity_lifecycle_floors(authority_incarnation,account_id,consumer_id,account_revision,security_epoch,attachment_generation) VALUES($1,$2,$3,2,2,1)`, account.AuthorityIncarnation, account.AccountID, policy.ConsumerID)
	require.NoError(t, err)
	require.ErrorIs(t, check(f.userID), identity.ErrCentralEvidenceStale, "an unprocessed event floor fences old active status")
	_, err = f.db.Exec(`DELETE FROM central_identity_lifecycle_floors WHERE account_id=$1`, account.AccountID)
	require.NoError(t, err)
	_, err = f.db.Exec(`INSERT INTO central_identity_closures(authority_incarnation,account_id,closure_revision,participant_generation,manifest_version) VALUES($1,$2,1,1,1)`, account.AuthorityIncarnation, account.AccountID)
	require.NoError(t, err)
	require.ErrorIs(t, check(f.userID), identity.ErrCentralAccountInactive)
	view, err := json.Marshal(identity.NativeConnection{AccountID: "1", CentralSessionID: session.Digest})
	require.NoError(t, err)
	require.NotContains(t, string(view), session.Digest)
}
