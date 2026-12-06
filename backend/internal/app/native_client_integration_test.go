//go:build integration

package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/apikey"
	keypostgres "github.com/TokenFlux/TokenRouter/internal/apikey/postgres"
	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	identityhttp "github.com/TokenFlux/TokenRouter/internal/identity/httpapi"
	identitypostgres "github.com/TokenFlux/TokenRouter/internal/identity/postgres"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	routingpostgres "github.com/TokenFlux/TokenRouter/internal/routing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
)

// native_client_integration_test.go verifies the application's registered native
// retirement worker across stopped and freshly constructed lifecycle managers.
// Synthetic account, paid-period and application rows establish owned custody;
// the real APIKey service creates its hidden recipient credential. An injected
// database failure then prevents tombstone deletion after the Identity service
// commits withdrawal. Admission must already reject that retained credential.
// This boundary exercises production composition without claiming a complete
// browser authorization, payment journey or operating-system process restart.
//
// A PostgreSQL sequence observes deletion attempts even when their transaction
// rolls back, proving the first startup worker actually encounters the failure.
// Shutdown joins that worker before the obstruction is removed. Fresh Identity
// and APIKey owners then resume only the existing retirement through Manager.Start.
// The historical key and recipient identities survive successful cleanup, while
// an unrelated ordinary credential remains unchanged. No test directly invokes
// RecoverRevocations to replace the startup behavior being qualified.

// TestNativeClientRetirementResumesAfterLifecycleRestart keeps committed denial
// separate from successful key cleanup. A new production startup worker must
// finish the retained deletion after the first manager has completely stopped.
func TestNativeClientRetirementResumesAfterLifecycleRestart(t *testing.T) {
	db := postgrescontainer.New(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	calendar := timezone.NewCalendar(time.UTC)
	const epoch = "synthetic-retirement-authority-000001"
	const origin = "http://127.0.0.1:19000"
	const applicationGrant = "native-retirement-application"
	const binding = "native-retirement-recipient"
	const credential = "sk-gtkn-synthetic-retirement-credential-000001"
	const accessToken = "synthetic-retirement-access-00000001"
	var user, group, plan, order, subscription, ordinaryKey int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users(email,password_hash,balance) VALUES('native-retirement@example.invalid','synthetic-password',100) RETURNING id`).Scan(&user))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES('Native retirement') RETURNING id`).Scan(&group))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO subscription_plans(name,price) VALUES('Native retirement',10) RETURNING id`).Scan(&plan))
	var observed time.Time
	require.NoError(t, db.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&observed))
	start, end := observed.Add(-time.Hour), observed.AddDate(0, 1, 0)
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,plan_id,status) VALUES($1,10,10,$2,'native-retirement','paddle_native','subscription',$3,'COMPLETED') RETURNING id`, user, end, plan).Scan(&order))
	terms, err := json.Marshal(billing.NativePaidTerms{PlanName: "Native retirement", OfferID: "native-retirement", OfferVersion: "1", PolicyVersion: "1", GroupIDs: []int64{group}, GroupRates: map[int64]float64{group: 1}, Models: []string{"synthetic-text"}, MaxInputBytes: 4096, MaxOutputTokens: 128, MaxAccepted: 2, MaxRequestCostUSD: 2})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_purchases(id,user_id,order_id,plan_id,request_key,financial_scope,scope,offer,terms,expected_minor_units,allowance_usd,state) VALUES('native-retirement',$1,$2,$3,'native-retirement','synthetic','{}','{}',$4,'1000',10,'active')`, user, order, plan, string(terms))
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,monthly_window_start,monthly_limit_usd,native_paid_cycle_id,funding_policy,paid_terms,source_order_id) VALUES($1,$2,$3,$4,'active',$3,10,'native-retirement',$5,$6,$7) RETURNING id`, user, plan, start, end, billing.NativeSubscriptionOnlyV1, string(terms), order).Scan(&subscription))
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_paid_cycles(id,purchase_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,grant_id,order_id,minor_units) VALUES('native-retirement','native-retirement','synthetic','native-retirement','native-retirement',$1,$2,$3,$4,'1000')`, start, end, subscription, order)
	require.NoError(t, err)
	security := identity.ResolvedTokenVersion(&identity.User{Email: "native-retirement@example.invalid", PasswordHash: "synthetic-password"})
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_grants(id,user_id,installation_id,client_id,resource,authority_epoch,security_version,access_hash,access_expires_at,expires_at) VALUES($1,$2,'native-retirement-installation','agent-teams-desktop',$3,$4,$5,$6,NOW()+INTERVAL '1 hour',NOW()+INTERVAL '30 days')`, applicationGrant, user, origin, epoch, security, identity.NativeDigest(accessToken))
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO api_keys(user_id,key,name) VALUES($1,'synthetic-ordinary-retirement-control','Ordinary control') RETURNING id`, user).Scan(&ordinaryKey))

	// Reconstruct every authority and credential owner for each manager. Stop
	// waits for the registered retirement worker before closing key admission,
	// so the next generation cannot rely on a surviving service or goroutine.
	newRuntime := func() (*lifecycle.Manager, *nativeClientRuntime, *apikey.APIKeyService, func()) {
		users := identitypostgres.NewUserStore(client, db)
		subscriptions := billingpostgres.NewUserSubscriptionRepository(client)
		keys := apikey.NewAPIKeyService(keypostgres.NewKeyStore(client, db, nil), users, routingpostgres.NewGroupStore(client, db, routingpostgres.GroupStoreOptions{}), subscriptions, nil, nil, nil)
		keys.Start()
		manager := lifecycle.New()
		cfg := &config.Config{}
		cfg.NativeClient.Enabled = true
		cfg.NativeClient.Origin = origin
		cfg.NativeClient.AuthorityEpoch = epoch
		runtime, err := provideNativeClient(cfg, db, users, keys, subscriptions, nil, calendar, manager, &identityhttp.CentralHandler{})
		require.NoError(t, err)
		stop := func() {
			shutdown, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			require.NoError(t, manager.Stop(shutdown))
			require.NoError(t, keys.StopContext(shutdown))
		}
		t.Cleanup(stop)
		return manager, runtime, keys, stop
	}
	firstManager, firstRuntime, firstKeys, stopFirst := newRuntime()
	key, err := firstKeys.EnsureNativeRecipient(ctx, apikey.NativeRecipientKeySpec{UserID: user, GrantID: applicationGrant, BindingID: binding, Credential: credential, SubscriptionID: subscription, GroupID: group})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_recipients(grant_id,binding_id,operation_id,payload_hash,user_id,key_id,key_secret,subscription_id,group_id,model_id,runtime_id,endpoint,state) VALUES($1,$2,'native-retirement-operation','synthetic-digest',$3,$4,$5,$6,$7,'synthetic-text','opencode',$8,'active')`, applicationGrant, binding, user, key.ID, credential, subscription, group, origin+"/v1")
	require.NoError(t, err)
	connection, err := firstRuntime.Store.Authenticate(ctx, identity.NativeDigest(accessToken))
	require.NoError(t, err)
	require.NoError(t, firstRuntime.Store.CheckKey(ctx, key.ID, credential))
	_, err = db.ExecContext(ctx, `CREATE SEQUENCE native_retirement_attempts;
CREATE FUNCTION native_retirement_failure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
IF NEW.deleted_at IS NOT NULL THEN
PERFORM nextval('native_retirement_attempts');
RAISE EXCEPTION 'synthetic retirement deletion failure';
END IF;
RETURN NEW;
END; $$;
CREATE TRIGGER native_retirement_failure BEFORE UPDATE OF deleted_at ON api_keys FOR EACH ROW EXECUTE FUNCTION native_retirement_failure()`)
	require.NoError(t, err)
	pending, err := firstRuntime.Service.Revoke(ctx, *connection, "", 0)
	require.NoError(t, err)
	require.True(t, pending)
	var attempts int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT last_value FROM native_retirement_attempts WHERE is_called`).Scan(&attempts))
	require.Positive(t, attempts, "the normal withdrawal must first attempt actual key deletion")
	require.ErrorIs(t, firstRuntime.Store.CheckKey(ctx, key.ID, credential), identity.ErrNativeUnauthorized)
	_, err = firstRuntime.Store.Authenticate(ctx, identity.NativeDigest(accessToken))
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	var stillRetained bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT recipient.state='revoking' AND key.deleted_at IS NULL AND grant_row.revoked_at IS NOT NULL FROM gettok_native_recipients recipient JOIN api_keys key ON key.id=recipient.key_id JOIN gettok_native_grants grant_row ON grant_row.id=recipient.grant_id WHERE recipient.grant_id=$1 AND recipient.binding_id=$2`, applicationGrant, binding).Scan(&stillRetained))
	require.True(t, stillRetained)
	require.NoError(t, firstManager.Start(ctx))
	require.Eventually(t, func() bool {
		var observedAttempts int64
		err := db.QueryRowContext(ctx, `SELECT last_value FROM native_retirement_attempts WHERE is_called`).Scan(&observedAttempts)
		return err == nil && observedAttempts > attempts
	}, 5*time.Second, 20*time.Millisecond, "the registered first worker must attempt its pending retirement")
	stopFirst()
	pending, err = firstRuntime.Store.RevocationPending(ctx, *connection, "")
	require.NoError(t, err)
	require.True(t, pending)
	_, err = db.ExecContext(ctx, `DROP TRIGGER native_retirement_failure ON api_keys; DROP FUNCTION native_retirement_failure()`)
	require.NoError(t, err)

	secondManager, secondRuntime, secondKeys, stopSecond := newRuntime()
	require.NotSame(t, firstRuntime.Store, secondRuntime.Store)
	require.NotSame(t, firstRuntime.Service, secondRuntime.Service)
	require.NotSame(t, firstKeys, secondKeys)
	require.ErrorIs(t, secondRuntime.Store.CheckKey(ctx, key.ID, credential), identity.ErrNativeUnauthorized)
	require.NoError(t, secondManager.Start(ctx))
	require.Eventually(t, func() bool {
		var retired bool
		err := db.QueryRowContext(ctx, `SELECT recipient.state='revoked' AND key.deleted_at IS NOT NULL FROM gettok_native_recipients recipient JOIN api_keys key ON key.id=recipient.key_id WHERE recipient.grant_id=$1 AND recipient.binding_id=$2`, applicationGrant, binding).Scan(&retired)
		return err == nil && retired
	}, 5*time.Second, 20*time.Millisecond, "fresh composition must finish deletion in its immediate startup pass")
	pending, err = secondRuntime.Store.RevocationPending(ctx, *connection, "")
	require.NoError(t, err)
	require.False(t, pending)
	require.ErrorIs(t, secondRuntime.Store.CheckKey(ctx, key.ID, credential), identity.ErrNativeUnauthorized)
	var retainedKey, retainedSubscription int64
	var retainedCredential, tombstone, before, after string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT recipient.key_id,recipient.subscription_id,recipient.key_secret,key.key,key.xmin::text FROM gettok_native_recipients recipient JOIN api_keys key ON key.id=recipient.key_id WHERE recipient.grant_id=$1 AND recipient.binding_id=$2`, applicationGrant, binding).Scan(&retainedKey, &retainedSubscription, &retainedCredential, &tombstone, &before))
	require.Equal(t, key.ID, retainedKey)
	require.Equal(t, subscription, retainedSubscription)
	require.Equal(t, credential, retainedCredential)
	require.NotEqual(t, credential, tombstone)
	var count int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE user_id=$1`, user).Scan(&count))
	require.Equal(t, 2, count, "cleanup must retain history without creating any replacement credential")
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE id=$1 AND key='synthetic-ordinary-retirement-control' AND deleted_at IS NULL AND managed_by IS NULL`, ordinaryKey).Scan(&count))
	require.Equal(t, 1, count)
	pending, err = secondRuntime.Service.Revoke(ctx, *connection, "", 0)
	require.NoError(t, err)
	require.False(t, pending)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT xmin::text FROM api_keys WHERE id=$1`, key.ID).Scan(&after))
	require.Equal(t, before, after, "replayed withdrawal must not recreate or rewrite a retired key")
	stopSecond()
}
