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
	identitypostgres "github.com/TokenFlux/TokenRouter/internal/identity/postgres"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	routingpostgres "github.com/TokenFlux/TokenRouter/internal/routing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
	"github.com/TokenFlux/TokenRouter/internal/usage"
	usagepostgres "github.com/TokenFlux/TokenRouter/internal/usage/postgres"
)

// native_usage_recovery_integration_test.go exercises the production startup
// hook across two lifecycle manager instances sharing durable PostgreSQL facts.
// A database failure interrupts an already measured completion after its command
// is retained. The first worker observes that failure and joins shutdown before
// fresh settlement, key, usage and aggregation owners resume the same command.
// This is manager-level restart evidence, not a server-process restart claim.
// Synthetic purchased rows establish the financial precondition without claiming
// payment collection; the separate joined journey owns that public-flow proof.
//
// Recovery enters through provideNativeGatewayPolicy and lifecycle.Manager.Start,
// never through a test call to RecoverNativeUsage. The real Usage writer retains
// an existing analytical observation, and the production aggregation exclusion
// repairs its raw monetary fields and both rollup families. Original admission,
// payer, key and paid-period identities remain fixed while checkout is disabled.
// Replay must preserve one financial effect and one analytical observation.

// TestNativeUsageRecoveryStartsFromRetainedCompletion proves a fresh registered
// worker resumes measured work after the previous manager fully stops. Real raw
// analytics and aggregate receipts must converge without changing paid custody.
func TestNativeUsageRecoveryStartsFromRetainedCompletion(t *testing.T) {
	db := postgrescontainer.New(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	calendar := timezone.NewCalendar(time.UTC)
	const epoch = "synthetic-recovery-authority-00000001"
	const cycle = "native-startup-cycle"
	const applicationGrant = "native-startup-application"
	const binding = "native-startup-recipient"
	const credential = "sk-gtkn-synthetic-startup-credential-00000001"
	const model = "synthetic-text"
	const measuredCost = 1.25
	var user, group, plan, order, subscription, providerID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users(email,password_hash,balance) VALUES('native-startup@example.invalid','synthetic-password',100) RETURNING id`).Scan(&user))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES('Native startup') RETURNING id`).Scan(&group))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO subscription_plans(name,price) VALUES('Native startup',10) RETURNING id`).Scan(&plan))
	var observed time.Time
	require.NoError(t, db.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&observed))
	start, end := observed.Add(-time.Hour), observed.AddDate(0, 1, 0)
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,plan_id,status) VALUES($1,10,10,$2,'native-startup','paddle_native','subscription',$3,'COMPLETED') RETURNING id`, user, end, plan).Scan(&order))
	terms, err := json.Marshal(billing.NativePaidTerms{PlanName: "Native startup", OfferID: "native-startup", OfferVersion: "1", PolicyVersion: "1", GroupIDs: []int64{group}, GroupRates: map[int64]float64{group: 1}, Models: []string{model}, MaxInputBytes: 4096, MaxOutputTokens: 128, MaxAccepted: 2, MaxRequestCostUSD: 2})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_purchases(id,user_id,order_id,plan_id,request_key,financial_scope,scope,offer,terms,expected_minor_units,allowance_usd,state) VALUES('native-startup',$1,$2,$3,'native-startup','synthetic','{}','{}',$4,'1000',10,'active')`, user, order, plan, string(terms))
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,monthly_window_start,monthly_limit_usd,native_paid_cycle_id,funding_policy,paid_terms,source_order_id) VALUES($1,$2,$3,$4,'active',$3,10,$5,$6,$7,$8) RETURNING id`, user, plan, start, end, cycle, billing.NativeSubscriptionOnlyV1, string(terms), order).Scan(&subscription))
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_paid_cycles(id,purchase_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,grant_id,order_id,minor_units) VALUES($1,'native-startup','synthetic','native-startup','native-startup',$2,$3,$4,$5,'1000')`, cycle, start, end, subscription, order)
	require.NoError(t, err)
	security := identity.ResolvedTokenVersion(&identity.User{Email: "native-startup@example.invalid", PasswordHash: "synthetic-password"})
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_grants(id,user_id,installation_id,client_id,resource,authority_epoch,security_version,expires_at) VALUES($1,$2,'native-startup-installation','agent-teams-desktop','http://127.0.0.1:19000',$3,$4,NOW()+INTERVAL '30 days')`, applicationGrant, user, epoch, security)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO providers(name,platform,type,credentials) VALUES('Native startup','openai','apikey','{}') RETURNING id`).Scan(&providerID))

	// Each generation owns new services and a new terminal lifecycle manager.
	// Stop joins the native worker before its aggregation gate and key admission
	// close, preserving the same dependency order as application shutdown.
	newRuntime := func() (*lifecycle.Manager, *billingpostgres.SettlementStore, *apikey.APIKeyService, *usagepostgres.Store, func()) {
		users := identitypostgres.NewUserStore(client, db)
		subscriptions := billingpostgres.NewUserSubscriptionRepository(client)
		keys := apikey.NewAPIKeyService(keypostgres.NewKeyStore(client, db, nil), users, routingpostgres.NewGroupStore(client, db, routingpostgres.GroupStoreOptions{}), subscriptions, nil, nil, nil)
		keys.Start()
		funds := billingpostgres.NewSettlementStore(db, calendar, nil)
		logs := usagepostgres.NewUsageLogRepositoryWithSQL(client, db, calendar)
		aggregation := provideUsageAggregation(provideUsageAggregationRepository(db, calendar), nil, nil, db, nil, nil)
		aggregation.Start()
		manager := lifecycle.New()
		cfg := &config.Config{}
		cfg.NativeClient.Enabled = true
		cfg.NativeClient.AuthorityEpoch = epoch
		provideNativeGatewayPolicy(nil, funds, keys, nil, cfg, logs, aggregation, manager, timezone.NewCalendar(time.UTC))
		stop := func() {
			shutdown, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			require.NoError(t, manager.Stop(shutdown))
			require.NoError(t, aggregation.StopContext(shutdown))
			require.NoError(t, keys.StopContext(shutdown))
			logs.StopUsageBatchers()
		}
		t.Cleanup(stop)
		return manager, funds, keys, logs, stop
	}
	firstManager, firstFunds, firstKeys, firstLogs, stopFirst := newRuntime()
	key, err := firstKeys.EnsureNativeRecipient(ctx, apikey.NativeRecipientKeySpec{UserID: user, GrantID: applicationGrant, BindingID: binding, Credential: credential, SubscriptionID: subscription, GroupID: group})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_recipients(grant_id,binding_id,operation_id,payload_hash,user_id,key_id,key_secret,subscription_id,group_id,model_id,runtime_id,endpoint,state) VALUES($1,$2,'native-startup-operation','synthetic-digest',$3,$4,$5,$6,$7,$8,'opencode','http://127.0.0.1:19000/v1','active')`, applicationGrant, binding, user, key.ID, credential, subscription, group, model)
	require.NoError(t, err)
	admission, err := firstFunds.AdmitNativeUsage(ctx, billing.NativeAdmissionRequest{UserID: user, KeyID: key.ID, KeyCredential: credential, GrantID: subscription, GroupID: group, Model: model, InputBytes: 128, OutputTokens: 64, AuthorityEpoch: epoch, CurrentAccountVersion: func(email, password string) int64 {
		return identity.ResolvedTokenVersion(&identity.User{Email: email, PasswordHash: password})
	}})
	require.NoError(t, err)
	require.NoError(t, firstFunds.MarkNativeDispatched(ctx, admission.AdmissionID))
	command := &billing.UsageBillingCommand{RequestID: admission.AdmissionID, APIKeyID: key.ID, UserID: user, ActorUserID: user, ProviderID: providerID, APIKeyBillingMode: billing.APIKeyBillingModeSubscription, PreferredSubscriptionID: &subscription, GroupID: &group, Model: model, InputTokens: 123, OutputTokens: 7, BillableAmountUSD: measuredCost, BaseAmountUSD: measuredCost, NativeUsage: admission}
	_, err = db.ExecContext(ctx, `CREATE FUNCTION native_startup_financial_failure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic startup financial failure'; END; $$;
CREATE TRIGGER native_startup_financial_failure BEFORE UPDATE OF monthly_usage_usd ON user_subscriptions FOR EACH ROW EXECUTE FUNCTION native_startup_financial_failure()`)
	require.NoError(t, err)
	_, err = firstFunds.Apply(ctx, command)
	require.ErrorContains(t, err, "synthetic startup financial failure")
	var retained string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT completion_command::text FROM gettok_native_admissions WHERE id=$1 AND completion_fingerprint IS NOT NULL AND dispatched_at IS NOT NULL AND usage_reconciled_at IS NULL`, admission.AdmissionID).Scan(&retained))
	row := &usage.UsageLog{RequestID: "analysis-" + command.RequestID, BillingKey: command.RequestID, UserID: user, BillingUserID: user, APIKeyID: key.ID, ProviderID: providerID, Platform: "openai", Model: model, InputTokens: 123, OutputTokens: 7, TotalCost: measuredCost, ActualCost: 0, RateMultiplier: 1, CreatedAt: observed}
	_, err = firstLogs.Create(ctx, row)
	require.NoError(t, err)
	require.NoError(t, firstManager.Start(ctx))
	require.Eventually(t, func() bool {
		var attempted bool
		err := db.QueryRowContext(ctx, `SELECT recovery_attempts>0 AND state='held' AND recovery_error='completion_or_analysis_pending' FROM gettok_native_admissions WHERE id=$1`, admission.AdmissionID).Scan(&attempted)
		return err == nil && attempted
	}, 5*time.Second, 20*time.Millisecond, "the registered first worker must observe retained financial failure")
	stopFirst()
	var used, balance, actual float64
	var count int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, subscription).Scan(&used))
	require.Zero(t, used)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_billing_dedup WHERE api_key_id=$1`, key.ID).Scan(&count))
	require.Zero(t, count)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT actual_cost FROM usage_logs WHERE api_key_id=$1`, key.ID).Scan(&actual))
	require.Zero(t, actual)
	_, err = db.ExecContext(ctx, `DROP TRIGGER native_startup_financial_failure ON user_subscriptions; DROP FUNCTION native_startup_financial_failure()`)
	require.NoError(t, err)

	secondManager, secondFunds, _, _, stopSecond := newRuntime()
	require.NotSame(t, firstFunds, secondFunds)
	require.NoError(t, secondManager.Start(ctx))
	require.Eventually(t, func() bool {
		var reconciled bool
		err := db.QueryRowContext(ctx, `SELECT state='settled' AND usage_reconciled_at IS NOT NULL AND recovery_error IS NULL FROM gettok_native_admissions WHERE id=$1`, admission.AdmissionID).Scan(&reconciled)
		return err == nil && reconciled
	}, 5*time.Second, 20*time.Millisecond, "the fresh manager's immediate startup pass must settle and repair analysis")
	stopSecond()
	var saved, savedCycle, requestID string
	var savedUser, savedKey, savedGrant int64
	var covered, operator float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT completion_command::text,user_id,api_key_id,grant_id,cycle_id,settlement_request_id,actual_cost_usd,customer_covered_usd,operator_covered_usd FROM gettok_native_admissions WHERE id=$1`, admission.AdmissionID).Scan(&saved, &savedUser, &savedKey, &savedGrant, &savedCycle, &requestID, &actual, &covered, &operator))
	require.Equal(t, retained, saved)
	require.Equal(t, []int64{user, key.ID, subscription}, []int64{savedUser, savedKey, savedGrant})
	require.Equal(t, cycle, savedCycle)
	require.Equal(t, command.RequestID, requestID)
	require.Equal(t, []float64{measuredCost, measuredCost, 0}, []float64{actual, covered, operator})
	require.NoError(t, db.QueryRowContext(ctx, `SELECT balance FROM users WHERE id=$1`, user).Scan(&balance))
	require.Equal(t, 100.0, balance)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, subscription).Scan(&used))
	require.Equal(t, measuredCost, used)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_billing_dedup WHERE api_key_id=$1 AND request_id=$2`, key.ID, command.RequestID).Scan(&count))
	require.Equal(t, 1, count)
	var analyticsGrant int64
	var billingType int16
	var analyticsWallet float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT actual_cost,subscription_amount_usd,balance_amount_usd,subscription_id,billing_type FROM usage_logs WHERE api_key_id=$1 AND billing_key=$2`, key.ID, command.RequestID).Scan(&actual, &covered, &analyticsWallet, &analyticsGrant, &billingType))
	require.Equal(t, []float64{measuredCost, measuredCost, 0}, []float64{actual, covered, analyticsWallet})
	require.Equal(t, subscription, analyticsGrant)
	require.Equal(t, int16(usage.BillingTypeSubscription), billingType)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_logs WHERE api_key_id=$1`, key.ID).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT SUM(actual_cost) FROM usage_analytics_hourly WHERE api_key_id=$1`, key.ID).Scan(&actual))
	require.Equal(t, measuredCost, actual)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT SUM(actual_cost) FROM usage_dashboard_hourly`).Scan(&actual))
	require.Equal(t, measuredCost, actual)
	var savedStart, savedEnd time.Time
	var savedOrder int64
	var savedTerms string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT starts_at,expires_at,source_order_id,paid_terms::text FROM user_subscriptions WHERE id=$1`, subscription).Scan(&savedStart, &savedEnd, &savedOrder, &savedTerms))
	require.True(t, start.Equal(savedStart))
	require.True(t, end.Equal(savedEnd))
	require.Equal(t, order, savedOrder)
	require.JSONEq(t, string(terms), savedTerms)
	var before, after string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT xmin::text FROM usage_logs WHERE api_key_id=$1`, key.ID).Scan(&before))
	replay, err := secondFunds.Apply(ctx, command)
	require.NoError(t, err)
	require.False(t, replay.Applied)
	require.Equal(t, measuredCost, replay.NativeActualCostUSD)
	require.Zero(t, replay.BalanceAmountUSD)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT xmin::text FROM usage_logs WHERE api_key_id=$1`, key.ID).Scan(&after))
	require.Equal(t, before, after)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, subscription).Scan(&used))
	require.Equal(t, measuredCost, used)
}
