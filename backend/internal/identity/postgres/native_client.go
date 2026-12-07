package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// native_client.go commits the Desktop authorization lifecycle and managed-key
// claims in PostgreSQL. Attempt rows bind approval to one authenticated browser
// session. Code redemption, refresh replacement and revocation lock the current
// authority before publishing their outcome, preventing stale requests from
// replacing newer credentials. No browser callback contains a bearer token.
//
// Recipient creation saves its random secret before calling the native key
// owner. Gateway admission requires the binding to be active, so interrupted
// creation cannot leave an orphan spendable. Every authority lookup compares
// the deployment epoch supplied outside the database backup. Operators rotate
// that epoch before admitting traffic after restore; old active rows then
// remain unable to revive previously revoked credentials.

const (
	// Shared column lists keep retained grant and binding reads consistent across
	// authorization, native-key publication and restart cleanup recovery.
	nativeGrantColumns     = `id,user_id,installation_id,revision,security_version,central_session_id`
	nativeRecipientColumns = `grant_id,binding_id,COALESCE(key_id,0),revision,key_secret,subscription_id,group_id,model_id,runtime_id,endpoint,user_id,state,operation_id,payload_hash`
)

// NativeClientStore persists native authority using the existing primary database.
type NativeClientStore struct {
	db      *sql.DB                                // existing primary database connection pool
	epoch   string                                 // deployment generation outside restored database
	origin  string                                 // canonical configured service resource
	central identity.NativeCentralSessionAuthority // existing central session and status owner
}

// nativeScanner accepts single and multiple SQL row results without retaining connections.
type nativeScanner interface {
	// Scan copies selected SQL columns into the supplied destination values.
	Scan(...any) error
}

// NewNativeClientStore rejects a missing restore epoch before accepting native
// authority. The epoch comes from deployment configuration and must change
// before a restored database serves requests.
func NewNativeClientStore(db *sql.DB, origin, authorityEpoch string, central ...identity.NativeCentralSessionAuthority) (*NativeClientStore, error) {
	if db == nil || len(authorityEpoch) < 32 || len(authorityEpoch) > 128 || strings.TrimSpace(authorityEpoch) != authorityEpoch || origin == "" {
		return nil, identity.ErrNativeInvalid
	}
	if len(central) > 1 {
		return nil, identity.ErrNativeInvalid
	}
	store := &NativeClientStore{db: db, epoch: authorityEpoch, origin: origin}
	if len(central) == 1 {
		store.central = central[0]
	}
	return store, nil
}

// Begin saves immutable request parameters with the current deployment epoch.
func (s *NativeClientStore) Begin(ctx context.Context, a identity.NativeAuthorization) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO gettok_native_authorizations(id,client_id,resource,installation_id,state,code_challenge,redirect_uri,authority_epoch,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, a.ID, a.ClientID, a.Resource, a.InstallationID, a.State, a.CodeChallenge, a.RedirectURI, s.epoch, a.ExpiresAt)
	return err
}

// Review claims an unexpired browser ticket for its authenticated account and
// session. Reloads preserve that claim; another browser cannot read the
// attempt's callback or acquire approval rights by knowing its identifier.
func (s *NativeClientStore) Review(ctx context.Context, id string, userID int64, session string) (*identity.NativeAuthorization, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// A claim waiting on another browser must remain within the original ticket
	// lifetime; rollback removes any update whose post-lock deadline has passed.
	defer func() { _ = tx.Rollback() }()
	if err = s.lockAuthorization(ctx, tx, id); err != nil {
		return nil, err
	}
	authorization, err := scanNativeAuthorization(tx.QueryRowContext(ctx, `UPDATE gettok_native_authorizations SET browser_user_id=$2,browser_session_id=$3 WHERE id=$1 AND authority_epoch=$4 AND decided_at IS NULL AND (browser_user_id IS NULL OR (browser_user_id=$2 AND browser_session_id=$3)) RETURNING id,client_id,resource,installation_id,state,code_challenge,redirect_uri,expires_at,browser_user_id,browser_session_id`, id, userID, session, s.epoch))
	if err != nil {
		return nil, err
	}
	if err = requireNativeDeadlines(ctx, tx, authorization.ExpiresAt); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return authorization, nil
}

// Approve consumes one browser decision and saves a short-lived code hash.
// Denial stores no redeemable code. The same authenticated session must already
// have claimed this attempt through Review before either decision is accepted.
func (s *NativeClientStore) Approve(ctx context.Context, id string, userID int64, session string, security int64, codeHash, code, centralSession string) (*identity.NativeAuthorization, error) {
	var hash any
	if code != "" {
		hash = codeHash
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// Consent and its short code share one commit after the original ticket's
	// deadline is rechecked, so a lock wait cannot create late approval rights.
	defer func() { _ = tx.Rollback() }()
	if err = s.lockAuthorization(ctx, tx, id); err != nil {
		return nil, err
	}
	authorization, err := scanNativeAuthorization(tx.QueryRowContext(ctx, `UPDATE gettok_native_authorizations SET decided_at=clock_timestamp(),security_version=$4,code_hash=$5,central_session_id=$7,code_expires_at=LEAST(expires_at,clock_timestamp()+INTERVAL '60 seconds') WHERE id=$1 AND browser_user_id=$2 AND browser_session_id=$3 AND authority_epoch=$6 AND decided_at IS NULL RETURNING id,client_id,resource,installation_id,state,code_challenge,redirect_uri,expires_at,browser_user_id,browser_session_id`, id, userID, session, security, hash, s.epoch, centralSession))
	if err != nil {
		return nil, err
	}
	if err = requireNativeDeadlines(ctx, tx, authorization.ExpiresAt); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return authorization, nil
}

// lockAuthorization takes one undecided ticket before checking its original expiry.
// Browser review and approval both use this owner, and final mutations recheck
// the same deadline after any dependent account lock needed by PostgreSQL.
func (s *NativeClientStore) lockAuthorization(ctx context.Context, tx *sql.Tx, id string) error {
	var expires time.Time
	if err := tx.QueryRowContext(ctx, `SELECT expires_at FROM gettok_native_authorizations WHERE id=$1 AND authority_epoch=$2 AND decided_at IS NULL FOR UPDATE`, id, s.epoch).Scan(&expires); err != nil {
		return nativeReadError(err)
	}
	return requireNativeDeadlines(ctx, tx, expires)
}

// Exchange commits one-use code consumption or refresh replacement with its
// new credential hashes. An uncertain response cannot reuse a consumed refresh
// token. Fresh browser approval rotates a still-active installation while
// retaining its owned bindings; a revoked installation receives a new grant.
func (s *NativeClientStore) Exchange(ctx context.Context, r identity.NativeTokenRequest, proof, accessHash, refreshHash string, expires time.Time) (*identity.NativeConnection, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// Rollback keeps previous authority intact if validation or token writes fail;
	// callers publish the replacement material only after the durable commit succeeds.
	defer func() { _ = tx.Rollback() }()
	var connection *identity.NativeConnection
	if r.GrantType == "authorization_code" {
		connection, err = s.exchangeCode(ctx, tx, r, proof, accessHash, refreshHash, expires)
	} else {
		connection, err = scanNativeConnection(tx.QueryRowContext(ctx, `UPDATE gettok_native_grants SET access_hash=$2,refresh_hash=$3,access_expires_at=$4,revision=revision+1,updated_at=NOW() WHERE refresh_hash=$1 AND client_id=$5 AND resource=$6 AND authority_epoch=$7 AND revoked_at IS NULL AND expires_at>NOW() RETURNING `+nativeGrantColumns, identity.NativeDigest(r.RefreshToken), accessHash, refreshHash, expires, r.ClientID, r.Resource, s.epoch))
	}
	if err != nil {
		return nil, err
	}
	// Refresh may wait for a concurrent grant writer. Recheck its absolute
	// lifetime after replacement and roll back the rotated hashes on expiry.
	if err = s.lockGrant(ctx, tx, *connection); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return connection, nil
}

// exchangeCode serializes installation reuse after locking its one-use code.
// An active grant retains owned keys only when its deployment epoch and account
// security version match. Incompatible grants become revoked with cleanup
// retained, then the new approval creates distinct authority. The surrounding
// transaction also consumes the original code, so a lost token response cannot
// create a second grant when the client retries that code.
func (s *NativeClientStore) exchangeCode(ctx context.Context, tx *sql.Tx, r identity.NativeTokenRequest, proof, accessHash, refreshHash string, expires time.Time) (*identity.NativeConnection, error) {
	var attempt, installation, centralSession string
	var userID, security int64
	var codeExpires time.Time
	err := tx.QueryRowContext(ctx, `SELECT id,installation_id,browser_user_id,security_version,central_session_id,code_expires_at FROM gettok_native_authorizations WHERE code_hash=$1 AND client_id=$2 AND resource=$3 AND code_challenge=$4 AND redirect_uri=$5 AND authority_epoch=$6 AND decided_at IS NOT NULL AND exchanged_at IS NULL FOR UPDATE`, identity.NativeDigest(r.Code), r.ClientID, r.Resource, proof, r.RedirectURI, s.epoch).Scan(&attempt, &installation, &userID, &security, &centralSession, &codeExpires)
	if err != nil {
		return nil, nativeReadError(err)
	}
	// The same installation lock orders every first approval, preventing concurrent
	// browser exchanges from publishing two active grant owners for one installation.
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "gettok-native:"+strconv.FormatInt(userID, 10)+":"+installation); err != nil {
		return nil, err
	}
	// Lock existing installation authority before deciding whether it expired.
	// This preserves retirement even when a previous writer spans that deadline.
	if _, err = tx.ExecContext(ctx, `SELECT id FROM gettok_native_grants WHERE user_id=$1 AND installation_id=$2 AND revoked_at IS NULL FOR UPDATE`, userID, installation); err != nil {
		return nil, err
	}
	if err = requireNativeDeadlines(ctx, tx, codeExpires, expires); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `WITH retired AS (UPDATE gettok_native_grants SET revoked_at=clock_timestamp(),access_hash=NULL,refresh_hash=NULL,revision=revision+1 WHERE user_id=$1 AND installation_id=$2 AND revoked_at IS NULL AND (authority_epoch<>$3 OR security_version<>$4 OR resource<>$5 OR expires_at<=clock_timestamp()) RETURNING id) UPDATE gettok_native_recipients SET state='revoking',updated_at=NOW() WHERE grant_id IN (SELECT id FROM retired) AND state<>'revoked'`, userID, installation, s.epoch, security, r.Resource); err != nil {
		return nil, err
	}
	c, err := scanNativeConnection(tx.QueryRowContext(ctx, `INSERT INTO gettok_native_grants(id,user_id,installation_id,client_id,resource,authority_epoch,security_version,access_hash,refresh_hash,access_expires_at,central_session_id,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NOW()+INTERVAL '30 days') ON CONFLICT(user_id,installation_id,client_id) WHERE revoked_at IS NULL DO UPDATE SET central_session_id=EXCLUDED.central_session_id,access_hash=EXCLUDED.access_hash,refresh_hash=EXCLUDED.refresh_hash,access_expires_at=EXCLUDED.access_expires_at,expires_at=EXCLUDED.expires_at,revision=gettok_native_grants.revision+1,updated_at=NOW() RETURNING `+nativeGrantColumns, identity.NativeRandomCredential(""), userID, installation, r.ClientID, r.Resource, s.epoch, security, accessHash, refreshHash, expires, centralSession))
	if err != nil {
		return nil, err
	}
	// Code and grant locking can both wait. Test the original exclusive code
	// boundary only after both complete, before any replacement is committed.
	if err = requireNativeDeadlines(ctx, tx, codeExpires, expires); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE gettok_native_authorizations SET exchanged_at=NOW() WHERE id=$1`, attempt); err != nil {
		return nil, err
	}
	return c, nil
}

// Authenticate reads current authority without cached grants or browser credentials.
func (s *NativeClientStore) Authenticate(ctx context.Context, hash string) (*identity.NativeConnection, error) {
	return scanNativeConnection(s.db.QueryRowContext(ctx, `SELECT `+nativeGrantColumns+` FROM gettok_native_grants WHERE access_hash=$1 AND authority_epoch=$2 AND resource=$3 AND revoked_at IS NULL AND expires_at>NOW() AND access_expires_at>NOW()`, hash, s.epoch, s.origin))
}

// AuthenticateRevocation retains bounded proof for confirming a lost withdrawal
// response. Its caller may only revoke this same grant; normal authentication
// still rejects revoked rows and cannot use this lookup to restore permissions.
func (s *NativeClientStore) AuthenticateRevocation(ctx context.Context, hash string) (*identity.NativeConnection, error) {
	return scanNativeConnection(s.db.QueryRowContext(ctx, `SELECT `+nativeGrantColumns+` FROM gettok_native_grants WHERE (access_hash=$1 OR EXISTS(SELECT 1 FROM gettok_native_revocation_proofs proof WHERE proof.access_hash=$1 AND proof.grant_id=gettok_native_grants.id AND proof.expires_at>NOW())) AND authority_epoch=$2 AND resource=$3 AND expires_at>NOW()-INTERVAL '30 days'`, hash, s.epoch, s.origin))
}

// PrepareRecipient claims one credential under its locked grant before native
// creation. Identical operations recover the saved secret after interruption.
// A changed selection requires explicit retirement and a new binding identity,
// preserving the source history of the old credential. Its grant revision also
// prevents an older setup from publishing after refresh or revocation changed
// authority while the client was waiting for an earlier request.
func (s *NativeClientStore) PrepareRecipient(ctx context.Context, c identity.NativeConnection, bindingID string, r identity.NativeRecipientRequest, digest, secret string) (*identity.NativeRecipient, error) {
	subscription, err := identity.NativeDecimalID(r.SubscriptionID)
	if err != nil {
		return nil, err
	}
	group, err := identity.NativeDecimalID(r.GroupID)
	if err != nil {
		return nil, err
	}
	userID, err := identity.NativeDecimalID(c.AccountID)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// Rollback leaves no pending claim; native creation starts only after the
	// durable binding returns, giving recovery one immutable secret and operation.
	defer func() { _ = tx.Rollback() }()
	if err = s.lockGrant(ctx, tx, c); err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO gettok_native_recipients(grant_id,binding_id,operation_id,payload_hash,user_id,key_secret,subscription_id,group_id,model_id,runtime_id,endpoint,state) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'pending') ON CONFLICT DO NOTHING`, c.GrantID, bindingID, r.OperationID, digest, userID, secret, subscription, group, r.ModelID, r.RuntimeID, s.origin+"/v1")
	if err != nil {
		return nil, err
	}
	item, err := scanNativeRecipient(tx.QueryRowContext(ctx, `SELECT `+nativeRecipientColumns+` FROM gettok_native_recipients WHERE grant_id=$1 AND binding_id=$2 FOR UPDATE`, c.GrantID, bindingID))
	if err != nil {
		return nil, err
	}
	if item.OperationID != r.OperationID || item.PayloadHash != digest {
		return nil, identity.ErrNativeConflict
	}
	if r.ExpectedRevision != 0 && r.ExpectedRevision != item.Revision {
		return nil, identity.ErrNativeStale
	}
	if item.State != "pending" && item.State != "active" {
		return nil, identity.ErrNativeConflict
	}
	// A competing binding write can wait independently of the already locked
	// grant; confirm its deadline after that wait before retaining the claim.
	if err = s.lockGrant(ctx, tx, c); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return item, nil
}

// CompleteRecipient publishes an exact key after rechecking current authority.
// Pending keys remain denied by CheckKey until this transaction commits. A
// concurrent revoke wins through the shared lock, preserving cleanup evidence
// instead of reactivating a key returned after authority was withdrawn.
func (s *NativeClientStore) CompleteRecipient(ctx context.Context, c identity.NativeConnection, item *identity.NativeRecipient, keyID string) error {
	id, err := identity.NativeDecimalID(keyID)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// Failed publication stays pending, allowing the next identical operation to
	// recover its exact native credential without creating a second live key.
	defer func() { _ = tx.Rollback() }()
	if err = s.lockGrant(ctx, tx, c); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE gettok_native_recipients SET key_id=$3,state='active',updated_at=NOW() WHERE grant_id=$1 AND binding_id=$2 AND key_secret=$4 AND payload_hash=$5 AND state IN ('pending','active') AND (key_id IS NULL OR key_id=$3)`, c.GrantID, item.BindingID, id, item.Credential, item.PayloadHash)
	if err != nil {
		return err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return identity.ErrNativeConflict
	}
	// Recipient publication may itself wait for a row lock. Authority must
	// still be live at this final publication boundary, or the write rolls back.
	if err = s.lockGrant(ctx, tx, c); err != nil {
		return err
	}
	return tx.Commit()
}

// Recipient reads an exact retained source under the same account and
// installation. A fresh approval may read old revoked sources without restoring
// their inference authority; the explicit historical key selector prevents a
// reused binding label from attributing newer credential totals to old history.
func (s *NativeClientStore) Recipient(ctx context.Context, c identity.NativeConnection, bindingID, keyID string) (*identity.NativeRecipient, error) {
	if keyID == "" {
		return scanNativeRecipient(s.db.QueryRowContext(ctx, `SELECT `+nativeRecipientColumns+` FROM gettok_native_recipients WHERE grant_id=$1 AND binding_id=$2 AND user_id=$3`, c.GrantID, bindingID, c.AccountID))
	}
	return scanNativeRecipient(s.db.QueryRowContext(ctx, `SELECT `+nativeRecipientColumns+` FROM gettok_native_recipients WHERE binding_id=$1 AND user_id=$2 AND key_id=$3 AND grant_id IN (SELECT id FROM gettok_native_grants WHERE user_id=$2 AND installation_id=$4 AND client_id=$5 AND resource=$6)`, bindingID, c.AccountID, keyID, c.InstallationID, identity.NativeClientID, s.origin))
}

// Revoke commits denial for an owned binding or the entire application grant.
// Native key deletion remains durable cleanup, so a failed remote operation
// cannot be mistaken for successful retirement. A recipient revision protects
// against stale deletion, and retained source references continue to support
// authorized historical reads after the credential stops admitting new work.
func (s *NativeClientStore) Revoke(ctx context.Context, c identity.NativeConnection, bindingID string, revision int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// Grant denial and cleanup obligations commit together; failure restores their
	// previous relationship instead of losing the keys still requiring retirement.
	defer func() { _ = tx.Rollback() }()
	var owner string
	err = tx.QueryRowContext(ctx, `SELECT user_id::text FROM gettok_native_grants WHERE id=$1 AND authority_epoch=$2 FOR UPDATE`, c.GrantID, s.epoch).Scan(&owner)
	if err != nil {
		return nativeReadError(err)
	}
	if owner != c.AccountID {
		return identity.ErrNativeUnauthorized
	}
	if bindingID == "" {
		if _, err = tx.ExecContext(ctx, `UPDATE gettok_native_grants SET revoked_at=COALESCE(revoked_at,NOW()),revision=revision+1,updated_at=NOW() WHERE id=$1`, c.GrantID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE gettok_native_recipients SET state='revoking',updated_at=NOW() WHERE grant_id=$1 AND state<>'revoked'`, c.GrantID)
	} else {
		var result sql.Result
		result, err = tx.ExecContext(ctx, `UPDATE gettok_native_recipients SET state=CASE WHEN state='revoked' THEN state ELSE 'revoking' END,updated_at=NOW() WHERE grant_id=$1 AND binding_id=$2 AND revision=$3`, c.GrantID, bindingID, revision)
		if err == nil {
			if count, _ := result.RowsAffected(); count != 1 {
				return identity.ErrNativeStale
			}
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// PendingRevocations returns bounded retained retirement work after process restart.
// Old-epoch grants also request cleanup after restore, while request-time
// admission already rejects them independently of successful deletion.
func (s *NativeClientStore) PendingRevocations(ctx context.Context, limit int) ([]identity.NativeRecipient, error) {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+nativeRecipientColumns+` FROM gettok_native_recipients WHERE state='revoking' OR (state='revoked' AND EXISTS(SELECT 1 FROM api_keys k WHERE k.key=gettok_native_recipients.key_secret AND k.deleted_at IS NULL)) OR (state<>'revoked' AND grant_id IN (SELECT id FROM gettok_native_grants WHERE authority_epoch<>$1 OR revoked_at IS NOT NULL OR expires_at<=NOW())) ORDER BY updated_at LIMIT $2`, s.epoch, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	items := make([]identity.NativeRecipient, 0)
	for rows.Next() {
		item, err := scanNativeRecipient(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, *item)
	}
	return items, rows.Err()
}

// CompleteRevocation retains source identity while recording confirmed credential retirement.
func (s *NativeClientStore) CompleteRevocation(ctx context.Context, item identity.NativeRecipient) error {
	_, err := s.db.ExecContext(ctx, `UPDATE gettok_native_recipients SET state='revoked',updated_at=NOW() WHERE grant_id=$1 AND binding_id=$2 AND key_secret=$3`, item.GrantID, item.BindingID, item.Credential)
	return err
}

// RevocationPending reports only cleanup owned by the requested withdrawal.
// A different installation's unfinished deletion cannot change this result.
func (s *NativeClientStore) RevocationPending(ctx context.Context, c identity.NativeConnection, bindingID string) (bool, error) {
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM gettok_native_recipients WHERE grant_id=$1 AND user_id=$2 AND ($3='' OR binding_id=$3) AND (state<>'revoked' OR EXISTS(SELECT 1 FROM api_keys k WHERE k.key=gettok_native_recipients.key_secret AND k.deleted_at IS NULL)))`, c.GrantID, c.AccountID, bindingID).Scan(&pending)
	return pending, err
}

// CheckKey enforces current application authority before managed inference.
// Ordinary keys retain existing behavior. Managed keys without an active
// binding fail closed, including native creation before binding publication or
// restoration without authority rows. Every call uses the primary database
// and external deployment epoch, so cached native key snapshots cannot revive
// a revoked installation or authorize a still-pending recipient operation.
func (s *NativeClientStore) CheckKey(ctx context.Context, keyID int64, expectedCredential string) error {
	var key string
	if err := s.db.QueryRowContext(ctx, `SELECT key FROM api_keys WHERE id=$1 AND key=$2 AND deleted_at IS NULL`, keyID, expectedCredential).Scan(&key); err != nil {
		return nativeReadError(err)
	}
	if !strings.HasPrefix(key, identity.NativeKeyPrefix) {
		return nil
	}
	var security int64
	var session string
	var user identity.User
	err := s.db.QueryRowContext(ctx, `SELECT g.security_version,u.email,u.password_hash,u.id,u.central_managed,g.central_session_id FROM api_keys k JOIN gettok_native_recipients b ON b.key_id=k.id AND b.key_secret=k.key JOIN gettok_native_grants g ON g.id=b.grant_id JOIN users u ON u.id=g.user_id WHERE k.id=$1 AND k.key=$2 AND k.user_id=g.user_id AND k.status='active' AND k.deleted_at IS NULL AND b.state='active' AND g.authority_epoch=$3 AND g.resource=$4 AND g.revoked_at IS NULL AND g.expires_at>NOW() AND u.status='active' AND u.deleted_at IS NULL`, keyID, key, s.epoch, s.origin).Scan(&security, &user.Email, &user.PasswordHash, &user.ID, &user.CentralManaged, &session)
	if err != nil {
		return nativeReadError(err)
	}
	if !user.CentralManaged && security != identity.ResolvedTokenVersion(&user) {
		return identity.ErrNativeUnauthorized
	}
	if user.CentralManaged {
		if s.central == nil || session == "" {
			return identity.ErrCentralProofRequired
		}
		return s.central.CheckNativeSession(ctx, user.ID, session, identity.CentralAccessOrdinary)
	}
	if session != "" {
		return identity.ErrNativeUnauthorized
	}
	return nil
}

// lockGrant serializes the current revision before managed credential mutations.
// Database wall time is sampled after the row lock, so time spent waiting cannot
// extend either the application's grant lifetime or its current access token.
func (s *NativeClientStore) lockGrant(ctx context.Context, tx *sql.Tx, c identity.NativeConnection) error {
	var revision int64
	var grantExpires, accessExpires time.Time
	err := tx.QueryRowContext(ctx, `SELECT revision,expires_at,access_expires_at FROM gettok_native_grants WHERE id=$1 AND user_id=$2 AND authority_epoch=$3 AND revoked_at IS NULL FOR UPDATE`, c.GrantID, c.AccountID, s.epoch).Scan(&revision, &grantExpires, &accessExpires)
	if err != nil {
		return nativeReadError(err)
	}
	if revision != c.Revision {
		return identity.ErrNativeStale
	}
	return requireNativeDeadlines(ctx, tx, grantExpires, accessExpires)
}

// requireNativeDeadlines rejects authority at any exclusive retained deadline.
// Call only after every row lock needed by the mutation has been acquired;
// PostgreSQL transaction-start time cannot account for a preceding lock wait.
func requireNativeDeadlines(ctx context.Context, tx *sql.Tx, deadlines ...time.Time) error {
	var now time.Time
	if err := tx.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return err
	}
	for _, deadline := range deadlines {
		if !now.Before(deadline) {
			return identity.ErrNativeUnauthorized
		}
	}
	return nil
}

// scanNativeConnection restores sanitized authority and its private account security stamp.
func scanNativeConnection(row nativeScanner) (*identity.NativeConnection, error) {
	c := &identity.NativeConnection{ContractVersion: identity.NativeContractVersion, Capabilities: identity.NativeCapabilities()}
	var userID int64
	err := row.Scan(&c.GrantID, &userID, &c.InstallationID, &c.Revision, &c.SecurityVersion, &c.CentralSessionID)
	if err != nil {
		return nil, nativeReadError(err)
	}
	c.AccountID = strconv.FormatInt(userID, 10)
	return c, nil
}

// scanNativeAuthorization restores immutable callback and authenticated browser attempt bindings.
func scanNativeAuthorization(row nativeScanner) (*identity.NativeAuthorization, error) {
	a := new(identity.NativeAuthorization)
	err := row.Scan(&a.ID, &a.ClientID, &a.Resource, &a.InstallationID, &a.State, &a.CodeChallenge, &a.RedirectURI, &a.ExpiresAt, &a.BrowserUserID, &a.BrowserSessionID)
	if err != nil {
		return nil, nativeReadError(err)
	}
	return a, nil
}

// scanNativeRecipient restores the exact secret and immutable native owner references.
func scanNativeRecipient(row nativeScanner) (*identity.NativeRecipient, error) {
	r := new(identity.NativeRecipient)
	var key, subscription, group int64
	err := row.Scan(&r.GrantID, &r.BindingID, &key, &r.Revision, &r.Credential, &subscription, &group, &r.ModelID, &r.RuntimeID, &r.Endpoint, &r.UserID, &r.State, &r.OperationID, &r.PayloadHash)
	if err != nil {
		return nil, nativeReadError(err)
	}
	if key > 0 {
		r.KeyID = strconv.FormatInt(key, 10)
	}
	r.SubscriptionID = strconv.FormatInt(subscription, 10)
	r.GroupID = strconv.FormatInt(group, 10)
	return r, nil
}

// nativeReadError hides absent authority behind the same invalid-credential category.
func nativeReadError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return identity.ErrNativeUnauthorized
	}
	return err
}

// Prune removes only expired browser tickets and withdrawal-only token proofs.
// Grants, recipient history and retained revocation obligations remain durable.
// Each pass is bounded so cleanup cannot monopolize the existing database pool.
func (s *NativeClientStore) Prune(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM gettok_native_authorizations WHERE id IN (SELECT id FROM gettok_native_authorizations WHERE expires_at<NOW()-INTERVAL '1 day' LIMIT 500)`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM gettok_native_revocation_proofs WHERE access_hash IN (SELECT access_hash FROM gettok_native_revocation_proofs WHERE expires_at<NOW() LIMIT 500)`)
	return err
}
