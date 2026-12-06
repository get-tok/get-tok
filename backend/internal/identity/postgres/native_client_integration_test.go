//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
)

// native_client_integration_test.go exercises native application authority on
// the production PostgreSQL migrations. Synthetic accounts, paid-reference rows
// and credentials belong only to each disposable test database. No fixture
// changes the production authentication or native admission implementation.
//
// These scenarios observe code consumption, refresh replacement, immutable
// recipient claims, revocation replay and restore fencing through real SQL
// transactions. The tests deliberately reconstruct stores between steps so
// process memory cannot supply recovery state. Separate gateway and joined
// Desktop tests exercise the actual native key owner and bounded billing path.

// nativeFixture retains only isolated storage and independently seeded owner identities.
type nativeFixture struct {
	db             *sql.DB            // dedicated migrated synthetic database
	store          *NativeClientStore // production authority persistence owner
	userID         int64              // original synthetic payer identity
	otherID        int64              // separately owned synthetic account
	groupID        int64              // synthetic native routing group
	subscriptionID int64              // early authorization fixture subscription
	security       int64              // current account credential continuity stamp
}

// TestNativeAuthorityExpiresWhileWaiting reproduces real row-lock delays across
// exclusive ticket, code and grant deadlines. Failed late mutations must leave
// replacement tokens unavailable and pending recipients without published keys.
func TestNativeAuthorityExpiresWhileWaiting(t *testing.T) {
	for _, phase := range []string{"code", "refresh", "recipient-grant", "recipient-binding", "review"} {
		t.Run(phase, func(t *testing.T) {
			f := newNativeFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			request, proof := nativeApprovedCode(t, f, identity.NativeRandomCredential(""))
			var original *identity.NativeConnection
			if phase != "code" && phase != "review" {
				var err error
				original, err = f.store.Exchange(ctx, request, proof, identity.NativeDigest("original-access"), identity.NativeDigest("original-refresh"), time.Now().Add(time.Minute))
				require.NoError(t, err)
			}
			var item *identity.NativeRecipient
			var keyID int64
			if strings.HasPrefix(phase, "recipient-") {
				input := identity.NativeRecipientRequest{OperationID: "deadline-operation", SubscriptionID: strconv.FormatInt(f.subscriptionID, 10), GroupID: strconv.FormatInt(f.groupID, 10), ModelID: "synthetic", RuntimeID: "opencode"}
				var err error
				item, err = f.store.PrepareRecipient(ctx, *original, "deadline-binding", input, "deadline-payload", "sk-gtkn-deadline-synthetic")
				require.NoError(t, err)
				require.NoError(t, f.db.QueryRowContext(ctx, `INSERT INTO api_keys(user_id,key,name) VALUES($1,$2,'deadline fixture') RETURNING id`, f.userID, item.Credential).Scan(&keyID))
			}
			var expires time.Time
			var lockedID string
			lockQuery := `SELECT pg_backend_pid() FROM gettok_native_grants WHERE id=$1 FOR UPDATE`
			var action func() error
			switch phase {
			case "code":
				require.NoError(t, f.db.QueryRowContext(ctx, `UPDATE gettok_native_authorizations SET code_expires_at=clock_timestamp()+INTERVAL '2 seconds' WHERE code_hash=$1 RETURNING id,code_expires_at`, identity.NativeDigest(request.Code)).Scan(&lockedID, &expires))
				lockQuery = `SELECT pg_backend_pid() FROM gettok_native_authorizations WHERE id=$1 FOR UPDATE`
				action = func() error {
					_, err := f.store.Exchange(ctx, request, proof, identity.NativeDigest("late-access"), identity.NativeDigest("late-refresh"), time.Now().Add(time.Minute))
					return err
				}
			case "review":
				lockedID = identity.NativeRandomCredential("")
				a := identity.NativeAuthorization{NativeAuthorizeRequest: identity.NativeAuthorizeRequest{ClientID: identity.NativeClientID, Resource: "https://native.example.invalid", InstallationID: identity.NativeRandomCredential(""), State: strings.Repeat("s", 32), CodeChallenge: proof, RedirectURI: request.RedirectURI}, ID: lockedID, ExpiresAt: time.Now().Add(time.Minute)}
				require.NoError(t, f.store.Begin(ctx, a))
				require.NoError(t, f.db.QueryRowContext(ctx, `UPDATE gettok_native_authorizations SET expires_at=clock_timestamp()+INTERVAL '2 seconds' WHERE id=$1 RETURNING expires_at`, lockedID).Scan(&expires))
				lockQuery = `SELECT pg_backend_pid() FROM gettok_native_authorizations WHERE id=$1 FOR UPDATE`
				action = func() error { _, err := f.store.Review(ctx, lockedID, f.userID, "late-browser"); return err }
			default:
				lockedID = original.GrantID
				require.NoError(t, f.db.QueryRowContext(ctx, `UPDATE gettok_native_grants SET expires_at=clock_timestamp()+INTERVAL '2 seconds' WHERE id=$1 RETURNING expires_at`, lockedID).Scan(&expires))
				if phase == "refresh" {
					action = func() error {
						_, err := f.store.Exchange(ctx, identity.NativeTokenRequest{GrantType: "refresh_token", ClientID: request.ClientID, Resource: request.Resource, RefreshToken: "original-refresh"}, "", identity.NativeDigest("late-access"), identity.NativeDigest("late-refresh"), time.Now().Add(time.Minute))
						return err
					}
				} else {
					if phase == "recipient-binding" {
						lockQuery = `SELECT pg_backend_pid() FROM gettok_native_recipients WHERE grant_id=$1 FOR UPDATE`
					}
					action = func() error { return f.store.CompleteRecipient(ctx, *original, item, strconv.FormatInt(keyID, 10)) }
				}
			}
			blocker, err := f.db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = blocker.Rollback() }()
			var pid int
			require.NoError(t, blocker.QueryRowContext(ctx, lockQuery, lockedID).Scan(&pid))
			completed := make(chan error, 1)
			// Establish an actual database wait before crossing the deadline; the
			// buffered result also lets cancellation finish without stranding a writer.
			go func() { completed <- action() }()
			require.Eventually(t, func() bool {
				var waiting bool
				return f.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting) == nil && waiting
			}, time.Second, 10*time.Millisecond)
			_, err = blocker.ExecContext(ctx, `SELECT pg_sleep(GREATEST(0,EXTRACT(EPOCH FROM ($1::timestamptz-clock_timestamp()))+0.05))`, expires)
			require.NoError(t, err)
			require.NoError(t, blocker.Commit())
			require.ErrorIs(t, <-completed, identity.ErrNativeUnauthorized)
			_, err = f.store.Authenticate(ctx, identity.NativeDigest("late-access"))
			require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
			if item != nil {
				var state string
				require.NoError(t, f.db.QueryRowContext(ctx, `SELECT state FROM gettok_native_recipients WHERE grant_id=$1 AND binding_id=$2`, item.GrantID, item.BindingID).Scan(&state))
				require.Equal(t, "pending", state)
			}
		})
	}
}

// newNativeFixture creates minimal native references on the real migrated schema.
func newNativeFixture(t *testing.T) nativeFixture {
	t.Helper()
	db := postgrescontainer.New(t)
	f := nativeFixture{db: db}
	require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash) VALUES('native-one@example.invalid','fixture-hash') RETURNING id`).Scan(&f.userID))
	require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash) VALUES('native-two@example.invalid','other-hash') RETURNING id`).Scan(&f.otherID))
	require.NoError(t, db.QueryRow(`INSERT INTO groups(name) VALUES('Native synthetic') RETURNING id`).Scan(&f.groupID))
	var planID int64
	require.NoError(t, db.QueryRow(`INSERT INTO subscription_plans(name,price) VALUES('Synthetic authorization fixture',1) RETURNING id`).Scan(&planID))
	require.NoError(t, db.QueryRow(`INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at) VALUES($1,$2,NOW(),NOW()+INTERVAL '31 days') RETURNING id`, f.userID, planID).Scan(&f.subscriptionID))
	var err error
	f.store, err = NewNativeClientStore(db, "https://native.example.invalid", strings.Repeat("a", 32))
	require.NoError(t, err)
	f.security = identity.ResolvedTokenVersion(&identity.User{Email: "native-one@example.invalid", PasswordHash: "fixture-hash"})
	return f
}

// nativeApprovedCode goes through the durable browser claim and explicit decision.
func nativeApprovedCode(t *testing.T, f nativeFixture, installation string) (identity.NativeTokenRequest, string) {
	t.Helper()
	a := identity.NativeAuthorization{NativeAuthorizeRequest: identity.NativeAuthorizeRequest{ClientID: identity.NativeClientID, Resource: "https://native.example.invalid", InstallationID: installation, State: strings.Repeat("s", 32), CodeChallenge: strings.Repeat("p", 43), RedirectURI: "http://127.0.0.1:49152/gettok/callback"}, ID: identity.NativeRandomCredential(""), ExpiresAt: time.Now().Add(5 * time.Minute)}
	require.NoError(t, f.store.Begin(t.Context(), a))
	_, err := f.store.Review(t.Context(), a.ID, f.userID, "fixture-browser-session")
	require.NoError(t, err)
	code := identity.NativeRandomCredential("")
	_, err = f.store.Approve(t.Context(), a.ID, f.userID, "fixture-browser-session", f.security, identity.NativeDigest(code), code, "")
	require.NoError(t, err)
	return identity.NativeTokenRequest{GrantType: "authorization_code", ClientID: a.ClientID, Resource: a.Resource, Code: code, RedirectURI: a.RedirectURI}, a.CodeChallenge
}

// TestNativeCodeRefreshAndRevocation verifies competing one-use exchanges and
// lost-response recovery without making consumed credentials reusable again.
func TestNativeCodeRefreshAndRevocation(t *testing.T) {
	f := newNativeFixture(t)
	ctx := t.Context()
	request, proof := nativeApprovedCode(t, f, strings.Repeat("i", 32))
	_, err := f.store.Exchange(ctx, request, "wrong-proof", identity.NativeDigest("unused-access"), identity.NativeDigest("unused-refresh"), time.Now().Add(time.Minute))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	wrong := request
	wrong.RedirectURI = "http://127.0.0.1:49153/gettok/callback"
	_, err = f.store.Exchange(ctx, wrong, proof, "unused", "unused", time.Now().Add(time.Minute))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	type outcome struct {
		connection *identity.NativeConnection
		access     string
		refresh    string
		err        error
	}
	results := make(chan outcome, 2)
	var workers sync.WaitGroup
	for range 2 {
		workers.Go(func() {
			access, refresh := identity.NativeRandomCredential(""), identity.NativeRandomCredential("")
			c, err := f.store.Exchange(ctx, request, proof, identity.NativeDigest(access), identity.NativeDigest(refresh), time.Now().Add(time.Minute))
			results <- outcome{c, access, refresh, err}
		})
	}
	workers.Wait()
	close(results)
	var winner outcome
	successes := 0
	for result := range results {
		if result.err == nil {
			successes++
			winner = result
		} else {
			require.ErrorIs(t, result.err, identity.ErrNativeUnauthorized)
		}
	}
	require.Equal(t, 1, successes)
	require.NotNil(t, winner.connection)
	_, err = f.store.Authenticate(ctx, identity.NativeDigest(winner.access))
	require.NoError(t, err)
	refreshRequest := identity.NativeTokenRequest{GrantType: "refresh_token", ClientID: identity.NativeClientID, Resource: request.Resource, RefreshToken: winner.refresh}
	refreshed, err := f.store.Exchange(ctx, refreshRequest, "", identity.NativeDigest("refreshed-access"), identity.NativeDigest("refreshed-refresh"), time.Now().Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, winner.connection.GrantID, refreshed.GrantID)
	_, err = f.store.AuthenticateRevocation(ctx, identity.NativeDigest(winner.access))
	require.NoError(t, err, "a lost refresh response retains withdrawal-only proof")
	_, err = f.store.Exchange(ctx, refreshRequest, "", "other-access", "other-refresh", time.Now().Add(time.Minute))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	_, err = f.store.Authenticate(ctx, identity.NativeDigest(winner.access))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	require.NoError(t, f.store.Revoke(ctx, *refreshed, "", 0))
	_, err = f.store.Authenticate(ctx, identity.NativeDigest("refreshed-access"))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	revoked, err := f.store.AuthenticateRevocation(ctx, identity.NativeDigest("refreshed-access"))
	require.NoError(t, err)
	require.NoError(t, f.store.Revoke(ctx, *revoked, "", 0), "lost ACK remains safely repeatable")
}

// TestNativeAuthorityRejectsForeignScopes exercises client, resource and
// installation isolation with real stored approvals and credentials. Rejected
// requests preserve the original proof and recipient, while each independently
// authenticated peer retains only its own application authority.
func TestNativeAuthorityRejectsForeignScopes(t *testing.T) {
	f := newNativeFixture(t)
	ctx := t.Context()
	request, proof := nativeApprovedCode(t, f, strings.Repeat("i", 32))
	for _, scope := range []string{"client", "resource"} {
		t.Run("code-"+scope, func(t *testing.T) {
			foreign := request
			if scope == "client" {
				foreign.ClientID = "different-native-application"
			} else {
				foreign.Resource = "https://other-native.example.invalid"
			}
			_, err := f.store.Exchange(ctx, foreign, proof, identity.NativeDigest("foreign-access"), identity.NativeDigest("foreign-refresh"), time.Now().Add(time.Minute))
			require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
			var unused bool
			require.NoError(t, f.db.QueryRowContext(ctx, `SELECT exchanged_at IS NULL FROM gettok_native_authorizations WHERE code_hash=$1`, identity.NativeDigest(request.Code)).Scan(&unused))
			require.True(t, unused, "a foreign scope cannot consume the rightful owner's code")
		})
	}
	owner, err := f.store.Exchange(ctx, request, proof, identity.NativeDigest("owner-access"), identity.NativeDigest("owner-refresh"), time.Now().Add(time.Minute))
	require.NoError(t, err)
	refresh := identity.NativeTokenRequest{GrantType: "refresh_token", ClientID: request.ClientID, Resource: request.Resource, RefreshToken: "owner-refresh"}
	for _, scope := range []string{"client", "resource"} {
		t.Run("refresh-"+scope, func(t *testing.T) {
			foreign := refresh
			if scope == "client" {
				foreign.ClientID = "different-native-application"
			} else {
				foreign.Resource = "https://other-native.example.invalid"
			}
			_, exchangeErr := f.store.Exchange(ctx, foreign, "", identity.NativeDigest("foreign-access"), identity.NativeDigest("foreign-refresh"), time.Now().Add(time.Minute))
			require.ErrorIs(t, exchangeErr, identity.ErrNativeUnauthorized)
			current, authErr := f.store.Authenticate(ctx, identity.NativeDigest("owner-access"))
			require.NoError(t, authErr)
			require.Equal(t, owner.Revision, current.Revision)
		})
	}
	owner, err = f.store.Exchange(ctx, refresh, "", identity.NativeDigest("current-access"), identity.NativeDigest("current-refresh"), time.Now().Add(time.Minute))
	require.NoError(t, err, "rejected foreign requests leave the original refresh usable once")
	input := identity.NativeRecipientRequest{OperationID: strings.Repeat("o", 32), SubscriptionID: strconv.FormatInt(f.subscriptionID, 10), GroupID: strconv.FormatInt(f.groupID, 10), ModelID: "synthetic-model", RuntimeID: "opencode"}
	binding := strings.Repeat("b", 32)
	item, err := f.store.PrepareRecipient(ctx, *owner, binding, input, "owned-payload", identity.NativeRandomCredential(identity.NativeKeyPrefix))
	require.NoError(t, err)
	var keyID int64
	require.NoError(t, f.db.QueryRowContext(ctx, `INSERT INTO api_keys(user_id,key,name,group_id,billing_mode,preferred_subscription_id,managed_by) VALUES($1,$2,'Native scope fixture',$3,'subscription',$4,$5) RETURNING id`, f.userID, item.Credential, f.groupID, f.subscriptionID, "gtkn:"+strings.Repeat("i", 27)).Scan(&keyID))
	key := strconv.FormatInt(keyID, 10)
	require.NoError(t, f.store.CompleteRecipient(ctx, *owner, item, key))
	for _, peer := range []struct {
		name, installation string // independent native authority scope
		userID, security   int64  // authenticated payer and credential continuity
	}{
		{"same-payer-other-installation", strings.Repeat("j", 32), f.userID, f.security},
		{"other-payer-same-installation", strings.Repeat("i", 32), f.otherID, identity.ResolvedTokenVersion(&identity.User{Email: "native-two@example.invalid", PasswordHash: "other-hash"})},
	} {
		t.Run(peer.name, func(t *testing.T) {
			peerFixture := f
			peerFixture.userID, peerFixture.security = peer.userID, peer.security
			peerRequest, peerProof := nativeApprovedCode(t, peerFixture, peer.installation)
			peerAccess := identity.NativeRandomCredential("")
			_, peerErr := f.store.Exchange(ctx, peerRequest, peerProof, identity.NativeDigest(peerAccess), identity.NativeDigest(identity.NativeRandomCredential("")), time.Now().Add(time.Minute))
			require.NoError(t, peerErr)
			authenticated, peerErr := f.store.Authenticate(ctx, identity.NativeDigest(peerAccess))
			require.NoError(t, peerErr)
			require.NotEqual(t, owner.GrantID, authenticated.GrantID)
			for _, historicalKey := range []string{"", key} {
				_, peerErr = f.store.Recipient(ctx, *authenticated, binding, historicalKey)
				require.ErrorIs(t, peerErr, identity.ErrNativeUnauthorized)
			}
			require.ErrorIs(t, f.store.CompleteRecipient(ctx, *authenticated, item, key), identity.ErrNativeConflict)
			require.ErrorIs(t, f.store.Revoke(ctx, *authenticated, binding, item.Revision), identity.ErrNativeStale)
			current, peerErr := f.store.Recipient(ctx, *owner, binding, key)
			require.NoError(t, peerErr)
			require.Equal(t, "active", current.State)
			require.Equal(t, item.Credential, current.Credential)
			require.NoError(t, f.store.CheckKey(ctx, keyID, item.Credential))
		})
	}
	foreignResource, err := NewNativeClientStore(f.db, "https://other-native.example.invalid", strings.Repeat("a", 32))
	require.NoError(t, err)
	_, err = foreignResource.Authenticate(ctx, identity.NativeDigest("current-access"))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	_, err = foreignResource.AuthenticateRevocation(ctx, identity.NativeDigest("current-access"))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	_, err = foreignResource.Recipient(ctx, *owner, binding, key)
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	require.ErrorIs(t, foreignResource.CheckKey(ctx, keyID, item.Credential), identity.ErrNativeUnauthorized)
	require.NoError(t, f.store.Revoke(ctx, *owner, binding, item.Revision))
	require.ErrorIs(t, f.store.CheckKey(ctx, keyID, item.Credential), identity.ErrNativeUnauthorized)
}

// TestNativeRecipientRecoveryAndRestore checks immutable source ownership across
// interrupted creation, lost revocation acknowledgements and a restored backup.
func TestNativeRecipientRecoveryAndRestore(t *testing.T) {
	f := newNativeFixture(t)
	ctx := t.Context()
	installation := strings.Repeat("i", 32)
	request, proof := nativeApprovedCode(t, f, installation)
	c, err := f.store.Exchange(ctx, request, proof, identity.NativeDigest("access"), identity.NativeDigest("refresh"), time.Now().Add(time.Minute))
	require.NoError(t, err)
	input := identity.NativeRecipientRequest{OperationID: strings.Repeat("o", 32), SubscriptionID: strconv.FormatInt(f.subscriptionID, 10), GroupID: strconv.FormatInt(f.groupID, 10), ModelID: "synthetic-model", RuntimeID: "opencode"}
	binding := strings.Repeat("b", 32)
	item, err := f.store.PrepareRecipient(ctx, *c, binding, input, "immutable-payload", identity.NativeRandomCredential(identity.NativeKeyPrefix))
	require.NoError(t, err)
	restarted, err := NewNativeClientStore(f.db, request.Resource, strings.Repeat("a", 32))
	require.NoError(t, err)
	recovered, err := restarted.PrepareRecipient(ctx, *c, binding, input, "immutable-payload", identity.NativeRandomCredential(identity.NativeKeyPrefix))
	require.NoError(t, err)
	require.Equal(t, item.Credential, recovered.Credential, "restart must recover the original secret")
	_, err = restarted.PrepareRecipient(ctx, *c, binding, input, "changed-payload", identity.NativeRandomCredential(identity.NativeKeyPrefix))
	require.ErrorIs(t, err, identity.ErrNativeConflict)
	other := *c
	other.AccountID = strconv.FormatInt(f.otherID, 10)
	_, err = restarted.PrepareRecipient(ctx, other, strings.Repeat("x", 32), input, "immutable-payload", identity.NativeRandomCredential(identity.NativeKeyPrefix))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	var keyID int64
	require.NoError(t, f.db.QueryRow(`INSERT INTO api_keys(user_id,key,name,group_id,billing_mode,preferred_subscription_id,managed_by) VALUES($1,$2,'Native fixture',$3,'subscription',$4,$5) RETURNING id`, f.userID, item.Credential, f.groupID, f.subscriptionID, "gtkn:"+strings.Repeat("i", 27)).Scan(&keyID))
	require.ErrorIs(t, restarted.CheckKey(ctx, keyID, item.Credential), identity.ErrNativeUnauthorized, "pending creation cannot spend")
	require.NoError(t, restarted.CompleteRecipient(ctx, *c, item, strconv.FormatInt(keyID, 10)))
	require.NoError(t, restarted.CheckKey(ctx, keyID, item.Credential))
	require.ErrorIs(t, restarted.CheckKey(ctx, keyID, identity.NativeRandomCredential(identity.NativeKeyPrefix)), identity.ErrNativeUnauthorized, "a stale cached key ID never substitutes a different primary credential")
	_, err = f.db.Exec(`UPDATE users SET password_hash='changed-fixture-hash' WHERE id=$1`, f.userID)
	require.NoError(t, err)
	require.ErrorIs(t, restarted.CheckKey(ctx, keyID, item.Credential), identity.ErrNativeUnauthorized, "current account security changes invalidate inference")
	_, err = f.db.Exec(`UPDATE users SET password_hash='fixture-hash' WHERE id=$1`, f.userID)
	require.NoError(t, err)
	require.NoError(t, restarted.Revoke(ctx, *c, binding, item.Revision))
	require.ErrorIs(t, restarted.CheckKey(ctx, keyID, item.Credential), identity.ErrNativeUnauthorized)
	require.NoError(t, restarted.Revoke(ctx, *c, binding, item.Revision), "lost binding ACK remains repeatable")
	pending, err := restarted.PendingRevocations(ctx, 100)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.NoError(t, restarted.CompleteRevocation(ctx, pending[0]))
	pending, err = restarted.PendingRevocations(ctx, 100)
	require.NoError(t, err)
	require.Len(t, pending, 1, "a key created after cleanup was marked complete must be found again")
	_, err = f.db.Exec(`UPDATE api_keys SET deleted_at=NOW() WHERE id=$1`, keyID)
	require.NoError(t, err)
	require.NoError(t, restarted.CompleteRevocation(ctx, pending[0]))
	require.NoError(t, restarted.Revoke(ctx, *c, "", 0))
	nextRequest, nextProof := nativeApprovedCode(t, f, installation)
	next, err := restarted.Exchange(ctx, nextRequest, nextProof, identity.NativeDigest("next-access"), identity.NativeDigest("next-refresh"), time.Now().Add(time.Minute))
	require.NoError(t, err)
	require.NotEqual(t, c.GrantID, next.GrantID)
	var originalRevoked bool
	require.NoError(t, f.db.QueryRow(`SELECT revoked_at IS NOT NULL FROM gettok_native_grants WHERE id=$1`, c.GrantID).Scan(&originalRevoked))
	require.True(t, originalRevoked, "same-account/installation replacement confirms prior grant withdrawal")
	historical, err := restarted.Recipient(ctx, *next, binding, strconv.FormatInt(keyID, 10))
	require.NoError(t, err)
	require.Equal(t, c.GrantID, historical.GrantID)
	_, err = restarted.Recipient(ctx, other, binding, strconv.FormatInt(keyID, 10))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	// Rewind stored denial facts as an old backup would, then advance the
	// deployment epoch outside that backup before allowing traffic again.
	_, err = f.db.Exec(`UPDATE gettok_native_grants SET revoked_at=NOW() WHERE id=$1`, next.GrantID)
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE gettok_native_grants SET revoked_at=NULL WHERE id=$1`, c.GrantID)
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE gettok_native_recipients SET state='active' WHERE grant_id=$1`, c.GrantID)
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE api_keys SET deleted_at=NULL WHERE id=$1`, keyID)
	require.NoError(t, err)
	restored, err := NewNativeClientStore(f.db, request.Resource, strings.Repeat("z", 32))
	require.NoError(t, err)
	require.ErrorIs(t, restored.CheckKey(ctx, keyID, item.Credential), identity.ErrNativeUnauthorized)
	_, err = restored.Authenticate(ctx, identity.NativeDigest("access"))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	pending, err = restored.PendingRevocations(ctx, 100)
	require.NoError(t, err)
	require.NotEmpty(t, pending)
}

// TestNativeBrowserClaim isolates the review owner and original browser session.
func TestNativeBrowserClaim(t *testing.T) {
	f := newNativeFixture(t)
	a := identity.NativeAuthorization{NativeAuthorizeRequest: identity.NativeAuthorizeRequest{ClientID: identity.NativeClientID, Resource: "https://native.example.invalid", InstallationID: strings.Repeat("i", 32), State: strings.Repeat("s", 32), CodeChallenge: strings.Repeat("p", 43), RedirectURI: "http://127.0.0.1:49152/gettok/callback"}, ID: identity.NativeRandomCredential(""), ExpiresAt: time.Now().Add(time.Minute)}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	require.NoError(t, f.store.Begin(ctx, a))
	_, err := f.store.Review(ctx, a.ID, f.userID, "session-one")
	require.NoError(t, err)
	_, err = f.store.Review(ctx, a.ID, f.otherID, "session-two")
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	_, err = f.store.Approve(ctx, a.ID, f.userID, "session-two", f.security, "code-hash", "code", "")
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	_, err = f.store.Approve(ctx, a.ID, f.userID, "session-one", f.security, "", "", "")
	require.NoError(t, err)
	_, err = f.store.Approve(ctx, a.ID, f.userID, "session-one", f.security, "later-code", "later-code", "")
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized, "a canceled browser decision cannot later become approved")
	var codes int
	require.NoError(t, f.db.QueryRow(`SELECT count(*) FROM gettok_native_authorizations WHERE id=$1 AND code_hash IS NOT NULL`, a.ID).Scan(&codes))
	require.Zero(t, codes)
}
