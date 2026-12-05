//go:build integration

package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	dbent "github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
	"github.com/TokenFlux/TokenRouter/internal/usage"
	usagepostgres "github.com/TokenFlux/TokenRouter/internal/usage/postgres"

	sharedbilling "github.com/get-tok/get-tok/backend/shared-billing"
	"github.com/get-tok/get-tok/backend/shared-billing/flexprice"
	sharedpostgres "github.com/get-tok/get-tok/backend/shared-billing/postgres"
)

// runtime_shared_billing_integration_test.go exercises the host's real migrated
// PostgreSQL seam, retained completion commands, and an isolated provider HTTP
// receiver. Native balances, quota counters, deduplication, immutable mappings,
// usage outbox rows, analysis repairs, and repaired rollups are inspected after
// actual transaction commits. No configured external provider is contacted.
//
// The shared fixture supports either the ordinary disposable container or an
// explicit loopback test PostgreSQL server, while retaining the same production
// migrations. Failure injection rejects an outbox insert after native financial
// writes, then reconstructs the settlement store to exercise restart recovery.
// Other scenarios cover duplicate callers, historical archive identities, stale
// receipt acknowledgements, and exhausted leases after canceled recovery.

// newSharedBillingFixture supplies the native migrated fixture to host scenarios.
// Ent and SQL share its pool; registered cleanup closes dependent clients before
// the fixture removes only its own isolated test database.
func newSharedBillingFixture(t *testing.T) *databaseFixture {
	t.Helper()
	db := postgrescontainer.New(t)
	db.SetMaxOpenConns(12)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	return &databaseFixture{db: db, client: client}
}

// sharedBillingCommand creates real native payer, key, and provider records.
// It returns one normalized balance-funded request with no external identifiers;
// each test explicitly decides whether to enroll the resulting server key.
func sharedBillingCommand(t *testing.T, f *databaseFixture) billing.UsageBillingCommand {
	t.Helper()
	ctx := t.Context()
	id := uuid.NewString()
	u, err := f.client.User.Create().SetEmail(id + "@fixture.test").SetPasswordHash("fixture-only").SetBalance(10).Save(ctx)
	require.NoError(t, err)
	k, err := f.client.APIKey.Create().SetUserID(u.ID).SetName("shadow fixture").SetKey("sk-fixture-" + id).SetQuota(100).SetBillingMode("balance").Save(ctx)
	require.NoError(t, err)
	p, err := f.client.Provider.Create().SetName(id).SetPlatform("openai").SetType("apikey").Save(ctx)
	require.NoError(t, err)
	cmd := billing.UsageBillingCommand{RequestID: id, APIKeyID: k.ID, UserID: u.ID, ActorUserID: u.ID, ProviderID: p.ID, APIKeyBillingMode: "balance", Model: "fixture-model", InputTokens: 9007199254740993, BillableAmountUSD: 1, BaseAmountUSD: 3, BalanceRateMultiplier: 1.0 / 3, SubscriptionRateMultiplier: 1, APIKeyQuotaCost: 1, APIKeyRateLimitCost: 1}
	cmd.Normalize()
	return cmd
}

// enrollSharedBilling records explicit server-owned projection references.
// The fixture's immutable connection identifies only its local HTTP receiver;
// no customer creation or provider mutation is performed by enrollment.
func enrollSharedBilling(t *testing.T, db *sql.DB, cmd billing.UsageBillingCommand) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), `INSERT INTO gettok_shared_billing_bindings
		(api_key_id,payer_user_id,merchant_ref,application_ref,billing_account_ref,external_customer_id,connection_ref,tenant_ref,environment_id,mapping_version,enabled)
		VALUES($1,$2,'merchant-fixture','application-fixture','account-fixture','customer-fixture','connection-fixture','tenant-fixture','environment-fixture',1,TRUE)`, cmd.APIKeyID, cmd.UserID)
	require.NoError(t, err)
}

// sharedBillingStore uses the production constructor with explicit recording.
// External dispatch remains disabled, so tests control every delivery attempt
// through their isolated sink and inspect each durable transition synchronously.
func sharedBillingStore(t *testing.T, f *databaseFixture) *billingpostgres.SettlementStore {
	t.Helper()
	cfg := &config.Config{}
	cfg.Billing.SharedUsageShadow.Enabled = true
	store, err := provideSettlementStore(f.db, timezone.NewCalendar(time.UTC), cfg)
	require.NoError(t, err)
	return store
}

// TestSharedBillingSettlementRollbackReplayAndAnalysisRepair proves that a
// failed outbox rolls funding back while its accepted command survives restart.
// Later binding edits cannot redirect it, and receipt recovery repairs amounts
// and both rollup families before acknowledging completion.
func TestSharedBillingSettlementRollbackReplayAndAnalysisRepair(t *testing.T) {
	f := newSharedBillingFixture(t)
	ctx := t.Context()
	cmd := sharedBillingCommand(t, f)
	enrollSharedBilling(t, f.db, cmd)
	store := sharedBillingStore(t, f)
	_, err := f.db.ExecContext(ctx, `ALTER TABLE shared_billing_usage_outbox ADD CONSTRAINT reject_shadow_fixture CHECK (status <> 'pending') NOT VALID`)
	require.NoError(t, err)
	_, err = store.Apply(ctx, &cmd)
	require.Error(t, err)
	var balance float64
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT balance FROM users WHERE id=$1", cmd.UserID).Scan(&balance))
	require.Equal(t, 10.0, balance)
	var claims int
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_billing_dedup WHERE request_id=$1 AND api_key_id=$2", cmd.RequestID, cmd.APIKeyID).Scan(&claims))
	require.Zero(t, claims)
	_, err = f.db.ExecContext(ctx, `ALTER TABLE shared_billing_usage_outbox DROP CONSTRAINT reject_shadow_fixture`)
	require.NoError(t, err)
	_, err = f.db.ExecContext(ctx, `UPDATE gettok_shared_billing_bindings SET external_customer_id='changed-customer',environment_id='changed-environment',enabled=FALSE,mapping_version=2 WHERE api_key_id=$1`, cmd.APIKeyID)
	require.NoError(t, err)
	store = sharedBillingStore(t, f)
	count, err := store.ReplaySharedUsage(ctx, 10, nil)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	duplicate, err := store.Apply(ctx, &cmd)
	require.NoError(t, err)
	require.False(t, duplicate.Applied)
	require.Equal(t, 1.0, duplicate.BalanceAmountUSD)
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT balance FROM users WHERE id=$1", cmd.UserID).Scan(&balance))
	require.Equal(t, 9.0, balance)
	var quota float64
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT quota_used FROM api_keys WHERE id=$1", cmd.APIKeyID).Scan(&quota))
	require.Equal(t, 1.0, quota)

	// Real outbox decode and provider encoding must preserve the integer larger
	// than 2^53 and every originally accepted provider routing reference.
	received := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/events" || r.Header.Get("X-Environment-ID") != "environment-fixture" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var body map[string]any
		decoder := json.NewDecoder(r.Body)
		decoder.UseNumber()
		if decoder.Decode(&body) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received <- body
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"message":"accepted"}`))
	}))
	t.Cleanup(server.Close)
	client, err := flexprice.NewClient(flexprice.Config{BaseURL: server.URL + "/v1", APIKey: "fixture", EnvironmentID: "environment-fixture", HTTPClient: server.Client()})
	require.NoError(t, err)
	outbox, err := sharedpostgres.NewStore(f.db)
	require.NoError(t, err)
	dispatch := sharedbilling.Dispatcher{Store: outbox, Sink: sharedBillingSink{connectionRef: "connection-fixture", tenantRef: "tenant-fixture", environmentID: "environment-fixture", client: client}, Config: sharedbilling.DispatcherConfig{MaxDeliveryAge: 24 * time.Hour}}
	count, err = dispatch.RunOnce(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, count)
	select {
	case body := <-received:
		require.Equal(t, "customer-fixture", body["external_customer_id"])
		properties, ok := body["properties"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, json.Number("9007199254740993"), properties["input_tokens"])
		require.Equal(t, json.Number("1"), properties["mapping_version"])
	case <-time.After(time.Second):
		t.Fatal("isolated provider received no event")
	}

	calendar := timezone.NewCalendar(time.UTC)
	logs := usagepostgres.NewUsageLogRepositoryWithSQL(f.client, f.db, calendar)
	aggregation := provideUsageAggregation(provideUsageAggregationRepository(f.db, calendar), nil, nil, f.db, nil, nil)
	aggregation.Start()
	t.Cleanup(aggregation.Stop)
	reconcile := func(ctx context.Context, c billing.UsageBillingCommand, r *billing.UsageBillingApplyResult) (bool, error) {
		return aggregation.ReconcileCommittedUsage(ctx, func(repairCtx context.Context) (bool, error) { return logs.ReconcileSharedBilling(repairCtx, c, r) })
	}
	_, err = store.ReplaySharedUsage(ctx, 10, reconcile)
	require.ErrorContains(t, err, "analysis projection is pending")
	_, err = f.db.ExecContext(ctx, "UPDATE gettok_shared_billing_completions SET next_attempt_at=NOW() WHERE api_key_id=$1", cmd.APIKeyID)
	require.NoError(t, err)
	writer := usagepostgres.NewUsageLogRepositoryWithSQL(f.client, nativeCompletionSQL{f.db}, calendar)
	row := usage.UsageLog{RequestID: "analysis-" + cmd.RequestID, BillingKey: cmd.RequestID, UserID: cmd.ActorUserID, BillingUserID: cmd.UserID, APIKeyID: cmd.APIKeyID, ProviderID: cmd.ProviderID, Platform: "openai", Model: cmd.Model, InputTokens: 10, TotalCost: 1, ActualCost: 0, RateMultiplier: 1, CreatedAt: time.Now().UTC()}
	_, err = writer.Create(ctx, &row)
	require.NoError(t, err)
	_, err = store.ReplaySharedUsage(ctx, 10, reconcile)
	require.NoError(t, err)
	var state string
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT status FROM gettok_shared_billing_completions WHERE api_key_id=$1", cmd.APIKeyID).Scan(&state))
	require.Equal(t, "done", state)
	for _, query := range []string{"SELECT actual_cost FROM usage_logs WHERE api_key_id=$1", "SELECT SUM(actual_cost) FROM usage_analytics_hourly WHERE api_key_id=$1"} {
		var cost float64
		require.NoError(t, f.db.QueryRowContext(ctx, query, cmd.APIKeyID).Scan(&cost))
		require.Equal(t, 1.0, cost)
	}
	var dashboardCost float64
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT SUM(actual_cost) FROM usage_dashboard_hourly").Scan(&dashboardCost))
	require.Equal(t, 1.0, dashboardCost)
	var before, after string
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT xmin::text FROM usage_logs WHERE api_key_id=$1", cmd.APIKeyID).Scan(&before))
	complete, err := reconcile(ctx, cmd, duplicate)
	require.NoError(t, err)
	require.True(t, complete)
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT xmin::text FROM usage_logs WHERE api_key_id=$1", cmd.APIKeyID).Scan(&after))
	require.Equal(t, before, after, "a matching rounded rate must not rewrite analysis or rebuild rollups")
}

// TestSharedBillingConcurrentReplayAndArchive keeps one native financial effect
// across concurrent callers and excludes already archived historical usage from
// shadow backfill. Unenrolled requests continue through the native-only path.
func TestSharedBillingConcurrentReplayAndArchive(t *testing.T) {
	f := newSharedBillingFixture(t)
	ctx := t.Context()
	store := sharedBillingStore(t, f)
	cmd := sharedBillingCommand(t, f)
	enrollSharedBilling(t, f.db, cmd)
	var workers sync.WaitGroup
	results := make(chan *billing.UsageBillingApplyResult, 6)
	failures := make(chan error, 6)
	for range 6 {
		workers.Go(func() { copy := cmd; result, err := store.Apply(ctx, &copy); results <- result; failures <- err })
	}
	workers.Wait()
	close(results)
	close(failures)
	for err := range failures {
		require.NoError(t, err)
	}
	applied := 0
	for result := range results {
		if result.Applied {
			applied++
		}
		require.Equal(t, 1.0, result.BalanceAmountUSD)
	}
	require.Equal(t, 1, applied)
	var events int
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM shared_billing_usage_outbox").Scan(&events))
	require.Equal(t, 1, events)
	archived := sharedBillingCommand(t, f)
	enrollSharedBilling(t, f.db, archived)
	_, err := f.db.ExecContext(ctx, "INSERT INTO usage_billing_dedup_archive(request_id,api_key_id,request_fingerprint,created_at) VALUES($1,$2,$3,NOW())", archived.RequestID, archived.APIKeyID, archived.RequestFingerprint)
	require.NoError(t, err)
	result, err := store.Apply(ctx, &archived)
	require.NoError(t, err)
	require.False(t, result.Applied)
	var pending int
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM gettok_shared_billing_completions WHERE api_key_id=$1", archived.APIKeyID).Scan(&pending))
	require.Zero(t, pending)
	unenrolled := sharedBillingCommand(t, f)
	result, err = store.Apply(ctx, &unenrolled)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM gettok_shared_billing_completions WHERE api_key_id=$1", unenrolled.APIKeyID).Scan(&pending))
	require.Zero(t, pending)
}

// TestSharedBillingRecoveryLeaseExhaustionAndFencing models worker death without
// its failure update. Database-time recovery holds exhausted work, while an
// older post-commit worker cannot acknowledge a newer receipt attempt.
func TestSharedBillingRecoveryLeaseExhaustionAndFencing(t *testing.T) {
	f := newSharedBillingFixture(t)
	ctx := t.Context()
	store := sharedBillingStore(t, f)
	cmd := sharedBillingCommand(t, f)
	enrollSharedBilling(t, f.db, cmd)
	_, err := store.Apply(ctx, &cmd)
	require.NoError(t, err)
	_, err = store.ReplaySharedUsage(ctx, 10, func(ctx context.Context, _ billing.UsageBillingCommand, _ *billing.UsageBillingApplyResult) (bool, error) {
		_, err := f.db.ExecContext(ctx, "UPDATE gettok_shared_billing_completions SET attempts=attempts+1 WHERE api_key_id=$1", cmd.APIKeyID)
		return true, err
	})
	require.ErrorIs(t, err, billingpostgres.ErrSharedUsageLeaseLost)
	_, err = f.db.ExecContext(ctx, "UPDATE gettok_shared_billing_completions SET attempts=10,lease_until=NOW()-INTERVAL '1 second',next_attempt_at=NOW() WHERE api_key_id=$1", cmd.APIKeyID)
	require.NoError(t, err)
	count, err := store.ReplaySharedUsage(ctx, 10, func(context.Context, billing.UsageBillingCommand, *billing.UsageBillingApplyResult) (bool, error) {
		t.Error("exhausted receipt was reclaimed")
		return false, errors.New("unexpected recovery")
	})
	require.NoError(t, err)
	require.Zero(t, count)
	var state string
	var retained bool
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT status,result IS NOT NULL FROM gettok_shared_billing_completions WHERE api_key_id=$1", cmd.APIKeyID).Scan(&state, &retained))
	require.Equal(t, "held", state)
	require.True(t, retained)
	// The same exhausted state with no financial receipt must not be retried
	// either, even if cancellation prevented the previous worker's fail update.
	_, err = f.db.ExecContext(ctx, "UPDATE gettok_shared_billing_completions SET status='processing',result=NULL,lease_until=NOW()-INTERVAL '1 second' WHERE api_key_id=$1", cmd.APIKeyID)
	require.NoError(t, err)
	count, err = store.ReplaySharedUsage(ctx, 10, nil)
	require.NoError(t, err)
	require.Zero(t, count)
	require.NoError(t, f.db.QueryRowContext(ctx, "SELECT status FROM gettok_shared_billing_completions WHERE api_key_id=$1", cmd.APIKeyID).Scan(&state))
	require.Equal(t, "held", state)
}

// TestSharedBillingPayerAndMappingRevisionRejectDrift prevents enrollment from
// selecting a payer other than native authenticated settlement. Mapping edits
// must also advance their durable revision, preserving audit interpretation.
func TestSharedBillingPayerAndMappingRevisionRejectDrift(t *testing.T) {
	f := newSharedBillingFixture(t)
	cmd := sharedBillingCommand(t, f)
	other := sharedBillingCommand(t, f)
	enrollSharedBilling(t, f.db, cmd)
	_, err := f.db.ExecContext(t.Context(), "UPDATE gettok_shared_billing_bindings SET payer_user_id=$2 WHERE api_key_id=$1", cmd.APIKeyID, other.UserID)
	require.ErrorContains(t, err, "newer mapping version")
	_, err = f.db.ExecContext(t.Context(), "UPDATE gettok_shared_billing_bindings SET payer_user_id=$2,mapping_version=2 WHERE api_key_id=$1", cmd.APIKeyID, other.UserID)
	require.NoError(t, err)
	_, err = sharedBillingStore(t, f).Apply(t.Context(), &cmd)
	require.ErrorIs(t, err, billingpostgres.ErrSharedUsageBinding)
	var balance float64
	require.NoError(t, f.db.QueryRowContext(t.Context(), "SELECT balance FROM users WHERE id=$1", cmd.UserID).Scan(&balance))
	require.Equal(t, 10.0, balance)
	// No serialized command may contain a raw native key or provider credential.
	var payload string
	err = f.db.QueryRowContext(t.Context(), "SELECT payload::text FROM gettok_shared_billing_completions WHERE api_key_id=$1", cmd.APIKeyID).Scan(&payload)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.False(t, strings.Contains(payload, "sk-fixture-"))
}

// TestSharedBillingAggregationExclusionAcrossInstances uses real PostgreSQL
// advisory ownership before either replica may snapshot raw usage. Releasing
// one completed repair admits the other instance's subsequent repair callback.
func TestSharedBillingAggregationExclusionAcrossInstances(t *testing.T) {
	f := newSharedBillingFixture(t)
	calendar := timezone.NewCalendar(time.UTC)
	repo := provideUsageAggregationRepository(f.db, calendar)
	first := provideUsageAggregation(repo, nil, nil, f.db, nil, nil)
	second := provideUsageAggregation(repo, nil, nil, f.db, nil, nil)
	first.Start()
	second.Start()
	t.Cleanup(first.Stop)
	t.Cleanup(second.Stop)
	entered := make(chan struct{})
	release := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		_, err := first.ReconcileCommittedUsage(t.Context(), func(ctx context.Context) (bool, error) {
			close(entered)
			select {
			case <-release:
				return true, nil
			case <-ctx.Done():
				return false, ctx.Err()
			}
		})
		finished <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first repair did not acquire database exclusion")
	}
	complete, err := second.ReconcileCommittedUsage(t.Context(), func(context.Context) (bool, error) {
		t.Error("concurrent replica reached raw snapshot")
		return true, nil
	})
	require.Error(t, err)
	require.False(t, complete)
	close(release)
	require.NoError(t, <-finished)
	complete, err = second.ReconcileCommittedUsage(t.Context(), func(ctx context.Context) (bool, error) {
		var live bool
		err := f.db.QueryRowContext(ctx, "SELECT TRUE").Scan(&live)
		return live, err
	})
	require.NoError(t, err)
	require.True(t, complete)
}
