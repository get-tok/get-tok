package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// native_central.go joins an already observed central session to a native
// financial admission without transferring Identity policy to Billing. The
// gateway obtains fresh remote status before opening its financial transaction.
// This owner read then locks the existing central binding and session before
// the payer lock, preserving the established central publication order. No
// provider request runs while these database locks are held.
//
// All evidence remains in the existing central tables. The native grant stores
// only its original session reference, and the caller must compare that exact
// reference again under the final grant lock. This adapter reads the terminal
// fence and lifecycle floor from their existing owners before calling the same
// central policy used by browser requests. Local restore fencing remains the
// native deployment epoch; nothing here renews an expired human proof.

// CheckNativeCentralSessionTx rechecks central authority inside an owned transaction.
// The caller supplies only a grant-selected session reference and configured
// policy, never browser-selected status. Binding and session locks precede the
// caller's payer and native-grant locks, so concurrent central revocation either
// wins before this read or waits until admission commits. The current database
// time evaluates immutable proof and fresh status after lock waits. The method
// performs no network request and owns neither transaction commit nor rollback.
func CheckNativeCentralSessionTx(ctx context.Context, tx *sql.Tx, userID int64, digest string, policy identity.CentralConsumerPolicy) error {
	if tx == nil || userID <= 0 || digest == "" {
		return identity.ErrCentralProofRequired
	}
	var statusBytes, sessionBytes []byte
	if err := tx.QueryRowContext(ctx, `SELECT status_evidence FROM central_identity_bindings WHERE local_user_id=$1 FOR SHARE`, userID).Scan(&statusBytes); err != nil {
		return identity.ErrCentralUnavailable
	}
	var created, expires time.Time
	var revoked sql.NullTime
	if err := tx.QueryRowContext(ctx, `SELECT session_evidence,created_at,expires_at,revoked_at FROM central_identity_sessions WHERE token_hash=$1 AND local_user_id=$2 FOR SHARE`, digest, userID).Scan(&sessionBytes, &created, &expires, &revoked); err != nil {
		return identity.ErrCentralSessionExpired
	}
	var status identity.CentralStatusEvidence
	var session identity.CentralSession
	if json.Unmarshal(statusBytes, &status) != nil || json.Unmarshal(sessionBytes, &session) != nil || session.Digest != digest || session.LocalUserID != userID || !session.CreatedAt.Equal(created) || !session.ExpiresAt.Equal(expires) {
		return identity.ErrCentralEvidenceInvalid
	}
	if revoked.Valid {
		session.RevokedAt = &revoked.Time
	}
	var closed, floorAhead bool
	var now time.Time
	err := tx.QueryRowContext(ctx, `SELECT clock_timestamp(),
 EXISTS(SELECT 1 FROM central_identity_closures WHERE authority_incarnation=$1 AND account_id=$2),
 EXISTS(SELECT 1 FROM central_identity_lifecycle_floors WHERE authority_incarnation=$1 AND account_id=$2
 AND (consumer_id<>$3 OR account_revision>$4 OR security_epoch>$5 OR attachment_generation>$6))`,
		status.Account.AuthorityIncarnation, status.Account.AccountID, status.ConsumerID, status.Revision, status.SecurityEpoch, status.AttachmentGeneration).Scan(&now, &closed, &floorAhead)
	if err != nil {
		return identity.ErrCentralUnavailable
	}
	if closed {
		return identity.ErrCentralAccountInactive
	}
	if floorAhead {
		return identity.ErrCentralEvidenceStale
	}
	return identity.AuthorizeCentralSession(policy, session, status, now, now, identity.CentralAccessOrdinary)
}
