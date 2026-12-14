//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
)

// native_subscription_scenario_integration_test.go qualifies financial effects on the real
// migrated PostgreSQL schema. Synthetic purchased grants isolate billing from
// the separately tested payment collector. Payer-wide competing admissions,
// exact paid periods, funded and empty wallets, late completion and replay all
// use the production transaction owner rather than mocked counter arithmetic.
// The scenarios span native_admission.go, native_dispatch.go, native_settlement.go
// and native_recovery.go. Original authority, paid intervals and measured commands
// are checked together because their invariant crosses those persistence phases.
// Blocking-lock deadlines and changes between purchased request profiles must
// preserve the same payer-wide bound through every admission and completion.

var nativeFixtureSequence atomic.Int64 // unique synthetic fixture identity

// nativeFundsFixture retains a payer, paid cycle and managed recipient for billing.
type nativeFundsFixture struct {
	db                      *sql.DB          // isolated migrated test database
	store                   *SettlementStore // real transaction settlement owner
	user, key, grant, group int64            // seeded native ownership identities
	cycle, purchase, epoch  string           // synthetic paid and authority identities
}

// nativeFundsProfile adds a purchased group and its frozen rate to a fixture.
type nativeFundsProfile struct {
	group int64   // Additional permitted routing group.
	rate  float64 // Purchased multiplier for that group.
}

// seedNativeFunds creates synthetic paid custody for the actual billing adapter.
// No external charge is issued. Each fixture has its own payer and recurring
// stream so concurrent cases exercise real row serialization without sharing money.
// Optional profiles join the terms before the immutable paid grant is inserted.
func seedNativeFunds(t *testing.T, db *sql.DB, start, end time.Time, balance, allowance float64, profiles ...nativeFundsProfile) nativeFundsFixture {
	t.Helper()
	return seedNativeFundsWindows(t, db, start, end, balance, allowance, nil, nil, profiles...)
}

// seedNativeFundsWindows adds optional daily and weekly ceilings to the paid
// grant. Paid limits are immutable after insert, so a case must choose them
// here; each window with a ceiling starts at the current UTC day.
func seedNativeFundsWindows(t *testing.T, db *sql.DB, start, end time.Time, balance, allowance float64, daily, weekly *float64, profiles ...nativeFundsProfile) nativeFundsFixture {
	t.Helper()
	ctx := context.Background()
	id := fmt.Sprintf("native-billing-%d", nativeFixtureSequence.Add(1))
	f := nativeFundsFixture{db: db, store: NewSettlementStore(db, timezone.NewCalendar(time.UTC), nil), cycle: id + "-cycle", purchase: id, epoch: "synthetic-authority-epoch-0000000001"}
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users(email,password_hash,balance) VALUES($1,'synthetic-password',$2) RETURNING id`, id+"@example.invalid", balance).Scan(&f.user))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES($1) RETURNING id`, id).Scan(&f.group))
	var plan, order int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO subscription_plans(name,price) VALUES($1,10) RETURNING id`, id).Scan(&plan))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,plan_id,status) VALUES($1,10,10,$2,$3,'paddle_native','subscription',$4,'COMPLETED') RETURNING id`, f.user, end, id, plan).Scan(&order))
	terms := billing.NativePaidTerms{PlanName: id, OfferID: id, OfferVersion: "1", PolicyVersion: "1", GroupIDs: []int64{f.group}, GroupRates: map[int64]float64{f.group: 1}, Models: []string{"synthetic-text"}, MaxInputBytes: 4096, MaxOutputTokens: 128, MaxAccepted: 2, MaxRequestCostUSD: 2}
	for _, profile := range profiles {
		terms.GroupIDs = append(terms.GroupIDs, profile.group)
		terms.GroupRates[profile.group] = profile.rate
	}
	raw, err := json.Marshal(terms)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_purchases(id,user_id,order_id,plan_id,request_key,financial_scope,scope,offer,terms,expected_minor_units,allowance_usd,state) VALUES($1,$2,$3,$4,$1,'synthetic-scope','{}','{}',$5, '1000',$6,'active')`, id, f.user, order, plan, string(raw), allowance)
	require.NoError(t, err)
	day := time.Now().UTC().Truncate(24 * time.Hour)
	var dailyStart, weeklyStart *time.Time
	if daily != nil {
		dailyStart = &day
	}
	if weekly != nil {
		weeklyStart = &day
	}
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,monthly_window_start,monthly_limit_usd,native_paid_cycle_id,funding_policy,paid_terms,source_order_id,daily_limit_usd,daily_window_start,weekly_limit_usd,weekly_window_start) VALUES($1,$2,$3,$4,'active',$3,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING id`, f.user, plan, start, end, allowance, f.cycle, billing.NativeSubscriptionOnlyV1, string(raw), order, daily, dailyStart, weekly, weeklyStart).Scan(&f.grant))
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_paid_cycles(id,purchase_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,grant_id,order_id,minor_units) VALUES($1,$2,'synthetic-scope',$2,$2,$3,$4,$5,$6,'1000')`, f.cycle, id, start, end, f.grant, order)
	require.NoError(t, err)
	secret := "sk-gtkn-" + id
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO api_keys(user_id,key,name,group_id,billing_mode,preferred_subscription_id,managed_by) VALUES($1,$2,$3,$4,'subscription',$5,$6) RETURNING id`, f.user, secret, id, f.group, f.grant, "gtkn:abcdefghijklmnopqrstuvwxyza").Scan(&f.key))
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_grants(id,user_id,installation_id,client_id,resource,authority_epoch,security_version,expires_at) VALUES($1,$2,$1,'agent-teams-desktop','http://127.0.0.1:19000',$3,1,NOW()+interval '30 days')`, id, f.user, f.epoch)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_recipients(grant_id,binding_id,operation_id,payload_hash,user_id,key_id,key_secret,subscription_id,group_id,model_id,runtime_id,endpoint,state) VALUES($1,'recipient','operation','digest',$2,$3,$4,$5,$6,'synthetic-text','opencode','http://127.0.0.1:19000/v1','active')`, id, f.user, f.key, secret, f.grant, f.group)
	require.NoError(t, err)
	return f
}

// admit invokes the real primary-database native request boundary.
// The request uses the fixture's immutable model and bounded wire values;
// callers inspect rejection without manufacturing an accepted attribution.
func (f nativeFundsFixture) admit() (*billing.NativeUsageAttribution, error) {
	return f.store.AdmitNativeUsage(context.Background(), billing.NativeAdmissionRequest{UserID: f.user, KeyID: f.key, KeyCredential: "sk-gtkn-" + f.purchase, GrantID: f.grant, GroupID: f.group, Model: "synthetic-text", InputBytes: 128, OutputTokens: 64, AuthorityEpoch: f.epoch, CurrentAccountVersion: func(string, string) int64 { return 1 }})
}

// command retains an accepted operation with a measured cost for settlement.
// The result is still applied through the public store, including deduplication,
// payer locks and the committed actual/customer/operator partition.
func (f nativeFundsFixture) command(native *billing.NativeUsageAttribution, cost float64) *billing.UsageBillingCommand {
	return &billing.UsageBillingCommand{RequestID: native.AdmissionID, APIKeyID: f.key, UserID: f.user, ActorUserID: f.user, APIKeyBillingMode: billing.APIKeyBillingModeSubscription, PreferredSubscriptionID: &f.grant, GroupID: &f.group, Model: "synthetic-text", BillableAmountUSD: cost, BaseAmountUSD: cost, NativeUsage: native}
}

// TestNativeSubscriptionOnlyConcurrentCustody verifies the configured payer bound
// survives competing callers and that completed excess preserves both empty and
// positive wallets. Replays return retained costs without issuing another charge.
func TestNativeSubscriptionOnlyConcurrentCustody(t *testing.T) {
	db := postgrescontainer.New(t)
	for _, balance := range []float64{0, 100} {
		t.Run(fmt.Sprintf("wallet-%g", balance), func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Microsecond)
			f := seedNativeFunds(t, db, now.Add(-30*24*time.Hour), now.Add(24*time.Hour), balance, 0.5)
			var lock sync.Mutex
			var accepted []*billing.NativeUsageAttribution
			var group sync.WaitGroup
			for range 12 {
				group.Go(func() {
					value, err := f.admit()
					if err == nil {
						lock.Lock()
						accepted = append(accepted, value)
						lock.Unlock()
					}
				})
			}
			group.Wait()
			require.Len(t, accepted, 2)
			// Before settlement, the remaining allowance is positive but all slots
			// are occupied. This is not a confirmed exhausted window.
			refused, err := f.admit()
			require.Nil(t, refused)
			require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
			require.False(t, billing.IsSubscriptionQuotaExceeded(err))
			for index, admission := range accepted {
				command := f.command(admission, 1)
				result, err := f.store.Apply(context.Background(), command)
				require.NoError(t, err)
				require.True(t, result.Applied)
				require.Equal(t, 0.0, result.BalanceAmountUSD)
				require.Nil(t, result.NewBalance)
				require.Equal(t, 1.0, result.NativeActualCostUSD)
				if index == 0 {
					require.Equal(t, 0.5, result.OperatorCoveredUSD)
				} else {
					require.Equal(t, 1.0, result.OperatorCoveredUSD)
				}
				replay, err := f.store.Apply(context.Background(), command)
				require.NoError(t, err)
				require.False(t, replay.Applied)
				require.Equal(t, result.OperatorCoveredUSD, replay.OperatorCoveredUSD)
				// The first completion exhausts the allowance while another
				// admission remains retained. A caller that previously passed
				// authorization must receive the exact locked quota refusal.
				refused, err := f.admit()
				require.Nil(t, refused)
				require.ErrorIs(t, err, billing.ErrMonthlyLimitExceeded)
				// The locked refusal also names the exhausted window, its paid
				// period end and plan, which Desktop shows beside the plan link.
				var exhausted *billing.NativeAllowanceExhausted
				require.ErrorAs(t, err, &exhausted)
				var periodEnd time.Time
				require.NoError(t, db.QueryRow(`SELECT expires_at FROM user_subscriptions WHERE id=$1`, f.grant).Scan(&periodEnd))
				require.Equal(t, billing.NativeAllowanceWindowPaidPeriod, exhausted.Window)
				require.Nil(t, exhausted.ResetsAt, "a paid period does not refill before it ends")
				require.True(t, periodEnd.Equal(exhausted.PeriodEndsAt))
				require.Equal(t, f.purchase, exhausted.PlanName)
			}
			var saved, used, actual, covered, operator float64
			require.NoError(t, db.QueryRow(`SELECT balance FROM users WHERE id=$1`, f.user).Scan(&saved))
			require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, f.grant).Scan(&used))
			require.NoError(t, db.QueryRow(`SELECT SUM(actual_cost_usd),SUM(customer_covered_usd),SUM(operator_covered_usd) FROM gettok_native_admissions WHERE user_id=$1`, f.user).Scan(&actual, &covered, &operator))
			require.Equal(t, balance, saved)
			require.Equal(t, 0.5, used)
			require.Equal(t, []float64{2, 0.5, 1.5}, []float64{actual, covered, operator})
			var count int
			require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gettok_native_admissions WHERE user_id=$1`, f.user).Scan(&count))
			require.Equal(t, 2, count, "refusals must not retain additional accepted work")
		})
	}
}

// TestNativeProfilesShareAllowanceAndFrozenRates admits work through two managed
// groups on one paid grant. Current group edits cannot change purchased rates;
// concurrent completions consume the same allowance and replay retains those
// exact charges after the transaction owner is reconstructed.
func TestNativeProfilesShareAllowanceAndFrozenRates(t *testing.T) {
	db := postgrescontainer.New(t)
	ctx := t.Context()
	var standard, outside int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES('Standard profile') RETURNING id`).Scan(&standard))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES('Unpurchased profile') RETURNING id`).Scan(&outside))
	now := time.Now().UTC().Truncate(time.Microsecond)
	f := seedNativeFunds(t, db, now.Add(-time.Hour), now.Add(24*time.Hour), 100, 3, nativeFundsProfile{group: standard, rate: 2})
	// recipient supplies a managed credential for a requested group in this fixture.
	// A matching credential alone grants no purchased access; admission checks the
	// requested group against the unchanged paid terms before retaining work.
	recipient := func(group int64, label string) billing.NativeAdmissionRequest {
		var key int64
		secret := "sk-gtkn-" + f.purchase + "-" + label
		require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO api_keys(user_id,key,name,group_id,billing_mode,preferred_subscription_id,managed_by) VALUES($1,$2,$3,$4,'subscription',$5,'gtkn:abcdefghijklmnopqrstuvwxyza') RETURNING id`, f.user, secret, label, group, f.grant).Scan(&key))
		_, err := db.ExecContext(ctx, `INSERT INTO gettok_native_recipients(grant_id,binding_id,operation_id,payload_hash,user_id,key_id,key_secret,subscription_id,group_id,model_id,runtime_id,endpoint,state) VALUES($1,$2,$2,'digest',$3,$4,$5,$6,$7,'synthetic-text','opencode','http://127.0.0.1:19000/v1','active')`, f.purchase, label, f.user, key, secret, f.grant, group)
		require.NoError(t, err)
		return billing.NativeAdmissionRequest{UserID: f.user, KeyID: key, KeyCredential: secret, GrantID: f.grant, GroupID: group, Model: "synthetic-text", InputBytes: 128, OutputTokens: 64, AuthorityEpoch: f.epoch, CurrentAccountVersion: func(string, string) int64 { return 1 }}
	}
	standardRequest := recipient(standard, "standard")
	outsideRequest := recipient(outside, "outside")
	refused, err := f.store.AdmitNativeUsage(ctx, outsideRequest)
	require.Nil(t, refused)
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
	prepared, err := f.store.PrepareNativeGrant(ctx, f.user, standardRequest.KeyID, standard, f.epoch, standardRequest.KeyCredential)
	require.NoError(t, err)
	require.Equal(t, f.grant, prepared.ID)
	require.Equal(t, map[int64]float64{f.group: 1, standard: 2}, prepared.Terms.GroupRates)
	economyAdmission, err := f.admit()
	require.NoError(t, err)
	standardAdmission, err := f.store.AdmitNativeUsage(ctx, standardRequest)
	require.NoError(t, err)
	require.Equal(t, economyAdmission.GrantID, standardAdmission.GrantID)
	// A later group edit affects ordinary current quotes, while accepted native
	// work retains the purchased multipliers in its immutable paid grant.
	_, err = db.ExecContext(ctx, `UPDATE groups SET rate_multiplier=9 WHERE id IN ($1,$2)`, f.group, standard)
	require.NoError(t, err)
	economyCommand := f.command(economyAdmission, 1)
	standardCommand := f.command(standardAdmission, 1)
	standardCommand.APIKeyID = standardRequest.KeyID
	standardCommand.GroupID = &standard
	commands := []*billing.UsageBillingCommand{economyCommand, standardCommand}
	results := make([]*billing.UsageBillingApplyResult, len(commands))
	errors := make([]error, len(commands))
	var completions sync.WaitGroup
	for index, command := range commands {
		completions.Go(func() { results[index], errors[index] = f.store.Apply(ctx, command) })
	}
	completions.Wait()
	for index, result := range results {
		require.NoError(t, errors[index])
		require.True(t, result.Applied)
		require.Equal(t, float64(index+1), result.NativeActualCostUSD)
		require.Equal(t, float64(index+1), result.SubscriptionAmountUSD)
		require.Zero(t, result.BalanceAmountUSD)
		require.Zero(t, result.OperatorCoveredUSD)
	}
	restarted := NewSettlementStore(db, timezone.NewCalendar(time.UTC), nil)
	for index, command := range commands {
		replay, err := restarted.Apply(ctx, command)
		require.NoError(t, err)
		require.False(t, replay.Applied)
		require.Equal(t, results[index].NativeActualCostUSD, replay.NativeActualCostUSD)
	}
	_, err = f.admit()
	require.ErrorIs(t, err, billing.ErrMonthlyLimitExceeded)
	_, err = restarted.AdmitNativeUsage(ctx, standardRequest)
	require.ErrorIs(t, err, billing.ErrMonthlyLimitExceeded)
	var used, balance float64
	var retained int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, f.grant).Scan(&used))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT balance FROM users WHERE id=$1`, f.user).Scan(&balance))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gettok_native_admissions WHERE user_id=$1`, f.user).Scan(&retained))
	require.Equal(t, 3.0, used)
	require.Equal(t, 100.0, balance)
	require.Equal(t, 2, retained)
}

// TestNativeLockedRefusalNamesBindingWindow refuses a payer at the locked
// admission with a full daily window, alone, together with a full weekly
// window, and together with a full paid period. The locked check meets the
// daily ceiling before the weekly one, but the refusal names the weekly window
// because it refills later; the paid period wins because it does not refill.
func TestNativeLockedRefusalNamesBindingWindow(t *testing.T) {
	db := postgrescontainer.New(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	daily, weekly := 1.0, 3.0
	for _, tc := range []struct {
		name       string
		weeklyUsed float64
		periodUsed float64
		window     string
		sentinel   error
		anchor     string        // column of the reported window start; empty means no refill
		refill     time.Duration // refill offset from that stored start
	}{
		{"daily", 1, 2, billing.NativeAllowanceWindowDaily, billing.ErrDailyLimitExceeded, "daily_window_start", 24 * time.Hour},
		{"daily and weekly", 3, 3, billing.NativeAllowanceWindowWeekly, billing.ErrWeeklyLimitExceeded, "weekly_window_start", billing.SubscriptionWeeklyWindow},
		{"daily and paid period", 1, 20, billing.NativeAllowanceWindowPaidPeriod, billing.ErrMonthlyLimitExceeded, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := seedNativeFundsWindows(t, db, now.Add(-24*time.Hour), now.Add(10*24*time.Hour), 0, 20, &daily, &weekly)
			_, err := db.Exec(`UPDATE user_subscriptions SET daily_usage_usd=1, weekly_usage_usd=$2, monthly_usage_usd=$3 WHERE id=$1`, f.grant, tc.weeklyUsed, tc.periodUsed)
			require.NoError(t, err)
			refused, err := f.admit()
			require.Nil(t, refused)
			require.ErrorIs(t, err, tc.sentinel)
			var exhausted *billing.NativeAllowanceExhausted
			require.ErrorAs(t, err, &exhausted)
			require.Equal(t, tc.window, exhausted.Window)
			if tc.anchor != "" {
				// The expected refill comes from the stored anchor, so a run that
				// crosses UTC midnight before seeding does not change the answer.
				var anchor time.Time
				require.NoError(t, db.QueryRow(`SELECT `+tc.anchor+` FROM user_subscriptions WHERE id=$1`, f.grant).Scan(&anchor))
				require.NotNil(t, exhausted.ResetsAt)
				require.Equal(t, anchor.UTC().Add(tc.refill), exhausted.ResetsAt.UTC())
			} else {
				require.Nil(t, exhausted.ResetsAt)
			}
			var count int
			require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gettok_native_admissions WHERE user_id=$1`, f.user).Scan(&count))
			require.Zero(t, count, "a quota refusal must not retain accepted work")
		})
	}
}

// TestNativeLateCompletionAndImmutablePeriod retains an acceptance from an expired
// thirty-one-day grant, then settles it after a later period exists. The original
// counter changes once, generic timeline edits fail, and newer quota stays intact.
func TestNativeLateCompletionAndImmutablePeriod(t *testing.T) {
	db := postgrescontainer.New(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	f := seedNativeFunds(t, db, now.Add(-32*24*time.Hour), now.Add(-24*time.Hour), 100, 4)
	acceptedAt := now.Add(-25 * time.Hour)
	native := &billing.NativeUsageAttribution{AdmissionID: "retained-before-expiry", CycleID: f.cycle, GrantID: f.grant, AcceptedAt: acceptedAt, Policy: billing.NativeSubscriptionOnlyV1}
	_, err := db.Exec(`INSERT INTO gettok_native_admissions(id,user_id,api_key_id,grant_id,cycle_id,group_id,model,policy,accepted_at,max_cost_usd) VALUES($1,$2,$3,$4,$5,$6,'synthetic-text',$7,$8,2)`, native.AdmissionID, f.user, f.key, f.grant, f.cycle, f.group, native.Policy, acceptedAt)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE user_subscriptions SET expires_at=expires_at+interval '1 day' WHERE id=$1`, f.grant)
	require.ErrorContains(t, err, "externally paid grant terms are immutable")
	var nextOrder, nextGrant int64
	require.NoError(t, db.QueryRow(`INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,status) VALUES($1,10,10,$2,$3,'paddle_native','subscription','COMPLETED') RETURNING id`, f.user, now.Add(30*24*time.Hour), f.purchase+"-renewal").Scan(&nextOrder))
	require.NoError(t, db.QueryRow(`INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,monthly_window_start,monthly_limit_usd,native_paid_cycle_id,funding_policy,paid_terms,source_order_id)
 SELECT user_id,plan_id,$2,$3,'active',$2,monthly_limit_usd,$4,funding_policy,paid_terms,$5 FROM user_subscriptions WHERE id=$1 RETURNING id`, f.grant, now.Add(-24*time.Hour), now.Add(30*24*time.Hour), f.cycle+"-next", nextOrder).Scan(&nextGrant))
	_, err = db.Exec(`INSERT INTO gettok_native_paid_cycles(id,purchase_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,grant_id,order_id,minor_units) VALUES($1,$2,'synthetic-scope',$2,$3,$4,$5,$6,$7,'1000')`, f.cycle+"-next", f.purchase, f.purchase+"-renewal", now.Add(-24*time.Hour), now.Add(30*24*time.Hour), nextGrant, nextOrder)
	require.NoError(t, err)
	prepared, err := f.store.PrepareNativeGrant(context.Background(), f.user, f.key, f.group, f.epoch, "sk-gtkn-"+f.purchase)
	require.NoError(t, err)
	require.Equal(t, nextGrant, prepared.ID)
	result, err := f.store.Apply(context.Background(), f.command(native, 1))
	require.NoError(t, err)
	require.Equal(t, 1.0, result.SubscriptionAmountUSD)
	require.Zero(t, result.BalanceAmountUSD)
	var usage float64
	require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, f.grant).Scan(&usage))
	require.Equal(t, 1.0, usage)
	require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, nextGrant).Scan(&usage))
	require.Zero(t, usage)
	_, err = f.admit()
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
}

// renewEarly applies an early renewal the way the native evidence transaction
// does: the successor paid cycle is stored first, the current grant then ends
// at the renewal start under the transaction-local guard marker, with the same
// status rule as production (an end already reached expires the grant), and
// the successor grant covers the new provider period. It returns the new grant.
func (f nativeFundsFixture) renewEarly(t *testing.T, start, end time.Time) int64 {
	t.Helper()
	ctx := context.Background()
	tx, err := f.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	cycle := f.cycle + "-early"
	var order, grant int64
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,status) VALUES($1,10,10,$2,$3,'paddle_native','subscription','COMPLETED') RETURNING id`, f.user, end, cycle).Scan(&order))
	_, err = tx.ExecContext(ctx, `INSERT INTO gettok_native_paid_cycles(id,purchase_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,order_id,minor_units) VALUES($1,$2,'synthetic-scope',$2,$1,$3,$4,$5,'1000')`, cycle, f.purchase, start, end, order)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `SELECT set_config('gettok.native_grant_end_cycle',$1,true)`, f.cycle)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `UPDATE user_subscriptions SET expires_at=$2,
 status=CASE WHEN status IN ($3::text,$4::text) AND $2<=clock_timestamp() THEN $5::text ELSE status END WHERE id=$1`,
		f.grant, start, billing.SubscriptionStatusActive, billing.SubscriptionStatusPending, billing.SubscriptionStatusExpired)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `SELECT set_config('gettok.native_grant_end_cycle','',true)`)
	require.NoError(t, err)
	require.NoError(t, tx.QueryRowContext(ctx, `INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,monthly_window_start,monthly_limit_usd,native_paid_cycle_id,funding_policy,paid_terms,source_order_id)
 SELECT user_id,plan_id,$2,$3,'active',$2,monthly_limit_usd,$4,funding_policy,paid_terms,$5 FROM user_subscriptions WHERE id=$1 RETURNING id`, f.grant, start, end, cycle, order).Scan(&grant))
	_, err = tx.ExecContext(ctx, `UPDATE gettok_native_paid_cycles SET grant_id=$2 WHERE id=$1`, cycle, grant)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	return grant
}

// TestNativeEarlyRenewalSettlesDelayedWork accepts work on the current grant
// after the provider already started an early renewal, but before its evidence
// arrived. Applying that renewal ends the grant at the renewal start, which is
// before the acceptance time. The work must still settle once against its own
// immutable paid cycle; otherwise it stays held, keeps the payer's outstanding
// slots full and locks the payer out of the newly paid grant.
func TestNativeEarlyRenewalSettlesDelayedWork(t *testing.T) {
	db := postgrescontainer.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	f := seedNativeFunds(t, db, now.Add(-20*24*time.Hour), now.Add(10*24*time.Hour), 0, 4)
	renewalStart := now.Add(-time.Hour)
	var delayed []*billing.NativeUsageAttribution
	for range 2 {
		native, err := f.admit()
		require.NoError(t, err)
		require.True(t, native.AcceptedAt.After(renewalStart))
		delayed = append(delayed, native)
	}
	next := f.renewEarly(t, renewalStart, renewalStart.Add(30*24*time.Hour))
	var ends time.Time
	var status string
	require.NoError(t, db.QueryRow(`SELECT expires_at,status FROM user_subscriptions WHERE id=$1`, f.grant).Scan(&ends, &status))
	require.True(t, ends.Equal(renewalStart), "early renewal must end the current grant at the renewal start")
	// Settlement reads the paid cycle, so an expired status does not block it.
	require.Equal(t, billing.SubscriptionStatusExpired, status)
	for _, native := range delayed {
		command := f.command(native, 1)
		result, err := f.store.Apply(ctx, command)
		require.NoError(t, err)
		require.True(t, result.Applied)
		require.Equal(t, 1.0, result.SubscriptionAmountUSD)
		require.Equal(t, 1.0, result.NativeActualCostUSD)
		replay, err := f.store.Apply(ctx, command)
		require.NoError(t, err)
		require.False(t, replay.Applied)
		require.Equal(t, result.SubscriptionAmountUSD, replay.SubscriptionAmountUSD)
		require.Equal(t, result.NativeActualCostUSD, replay.NativeActualCostUSD)
	}
	var usage float64
	require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, f.grant).Scan(&usage))
	require.Equal(t, 2.0, usage)
	var outstanding int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gettok_native_admissions WHERE user_id=$1 AND state<>'settled'`, f.user).Scan(&outstanding))
	require.Zero(t, outstanding)
	// The ended grant admits nothing new; the successor admits the payer.
	_, err := f.admit()
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
	prepared, err := f.store.PrepareNativeGrant(ctx, f.user, f.key, f.group, f.epoch, "sk-gtkn-"+f.purchase)
	require.NoError(t, err)
	require.Equal(t, next, prepared.ID)
	f.grant = next
	native, err := f.admit()
	require.NoError(t, err)
	require.Equal(t, f.cycle+"-early", native.CycleID)
	result, err := f.store.Apply(ctx, f.command(native, 1))
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, next).Scan(&usage))
	require.Equal(t, 1.0, usage)
}

// TestNativeDayThirtyOneTaskRelease protects the existing task refund path.
// A reservation from day thirty-one belongs to the exact paid grant interval;
// releasing it refunds that counter without relying on a fixed thirty-day window.
func TestNativeDayThirtyOneTaskRelease(t *testing.T) {
	db := postgrescontainer.New(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	start := now.Add(-30*24*time.Hour - 12*time.Hour)
	f := seedNativeFunds(t, db, start, start.Add(31*24*time.Hour), 0, 10)
	_, err := db.Exec(`UPDATE user_subscriptions SET monthly_usage_usd=3 WHERE id=$1`, f.grant)
	require.NoError(t, err)
	tx, err := db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, releaseTaskSubscriptionAllocations(context.Background(), tx, &billing.TaskFundsCommand{UserID: f.user, ReservedAt: now.Add(-time.Hour)}, []billing.BillingAllocation{{Type: billing.BillingAllocationTypeSubscription, SubscriptionID: &f.grant, AmountUSD: 1}}))
	require.NoError(t, tx.Commit())
	var used float64
	require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, f.grant).Scan(&used))
	require.Equal(t, 2.0, used)
}

// TestNativeMeasuredCompletionRecoversAfterFinancialFailure injects a database
// failure after the command is durable. Recovery applies the retained actual
// cost once, and a conflicting retry cannot replace that accepted completion.
func TestNativeMeasuredCompletionRecoversAfterFinancialFailure(t *testing.T) {
	db := postgrescontainer.New(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	f := seedNativeFunds(t, db, now.Add(-time.Hour), now.Add(30*24*time.Hour), 100, 4)
	native, err := f.admit()
	require.NoError(t, err)
	_, err = db.Exec(`CREATE FUNCTION synthetic_native_failure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic settlement failure'; END; $$;
 CREATE TRIGGER synthetic_native_failure BEFORE UPDATE OF monthly_usage_usd ON user_subscriptions FOR EACH ROW EXECUTE FUNCTION synthetic_native_failure()`)
	require.NoError(t, err)
	command := f.command(native, 1)
	_, err = f.store.Apply(context.Background(), command)
	require.ErrorContains(t, err, "synthetic settlement failure")
	var retained bool
	require.NoError(t, db.QueryRow(`SELECT completion_command IS NOT NULL FROM gettok_native_admissions WHERE id=$1`, native.AdmissionID).Scan(&retained))
	require.True(t, retained)
	_, err = db.Exec(`DROP TRIGGER synthetic_native_failure ON user_subscriptions; DROP FUNCTION synthetic_native_failure()`)
	require.NoError(t, err)
	repairs := 0
	recovered, err := f.store.RecoverNativeUsage(context.Background(), func(_ context.Context, saved billing.UsageBillingCommand, result *billing.UsageBillingApplyResult) (bool, error) {
		require.Equal(t, native.AdmissionID, saved.NativeUsage.AdmissionID)
		require.Equal(t, 1.0, result.NativeActualCostUSD)
		repairs++
		return true, nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, recovered)
	require.Equal(t, 1, repairs)
	conflict := f.command(native, 2)
	_, err = f.store.Apply(context.Background(), conflict)
	require.ErrorIs(t, err, billing.ErrUsageBillingRequestConflict)
	replay, err := f.store.Apply(context.Background(), command)
	require.NoError(t, err)
	require.False(t, replay.Applied)
	require.Equal(t, 1.0, replay.SubscriptionAmountUSD)
}

// TestNativeUnusedAdmissionReleasesOnlyBeforeDispatch separates routing refusal
// from uncertain provider work. Unsent capacity is reusable, while a durable
// dispatch mark prevents both release and a second physical attempt.
func TestNativeUnusedAdmissionReleasesOnlyBeforeDispatch(t *testing.T) {
	db := postgrescontainer.New(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	f := seedNativeFunds(t, db, now.Add(-time.Hour), now.Add(30*24*time.Hour), 0, 4)
	first, err := f.admit()
	require.NoError(t, err)
	second, err := f.admit()
	require.NoError(t, err)
	require.NoError(t, f.store.AbortNativeUnsent(context.Background(), first.AdmissionID))
	_, err = f.admit()
	require.NoError(t, err)
	require.NoError(t, f.store.MarkNativeDispatched(context.Background(), second.AdmissionID))
	require.NoError(t, f.store.AbortNativeUnsent(context.Background(), second.AdmissionID))
	require.ErrorIs(t, f.store.MarkNativeDispatched(context.Background(), second.AdmissionID), billing.ErrNativeAdmissionInvalid)
	_, err = f.admit()
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
	var state string
	require.NoError(t, db.QueryRow(`SELECT state FROM gettok_native_admissions WHERE id=$1`, second.AdmissionID).Scan(&state))
	require.Equal(t, "accepted", state)
	_, err = f.store.Apply(context.Background(), f.command(first, 1))
	require.ErrorIs(t, err, billing.ErrUsageBillingRequestConflict)
}

// TestNativeAdmissionRechecksLockedAccountVersion changes credentials after the
// outer authority check would have succeeded. The final locked fields must fail
// continuity, and no accepted operation may be retained for that stale grant.
func TestNativeAdmissionRechecksLockedAccountVersion(t *testing.T) {
	db := postgrescontainer.New(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	f := seedNativeFunds(t, db, now.Add(-time.Hour), now.Add(30*24*time.Hour), 0, 4)
	_, err := db.Exec(`UPDATE users SET password_hash='changed-password' WHERE id=$1`, f.user)
	require.NoError(t, err)
	_, err = f.store.AdmitNativeUsage(context.Background(), billing.NativeAdmissionRequest{UserID: f.user, KeyID: f.key, KeyCredential: "sk-gtkn-" + f.purchase, GrantID: f.grant, GroupID: f.group, Model: "synthetic-text", InputBytes: 128, OutputTokens: 64, AuthorityEpoch: f.epoch, CurrentAccountVersion: func(_ string, password string) int64 { require.Equal(t, "changed-password", password); return 2 }})
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
	var count int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM gettok_native_admissions WHERE user_id=$1`, f.user).Scan(&count))
	require.Zero(t, count)
}

// TestNativeAdmissionRequiresPresentedCredential rejects a stale credential
// sharing every numeric reference with a currently valid primary key row.
func TestNativeAdmissionRequiresPresentedCredential(t *testing.T) {
	db := postgrescontainer.New(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	f := seedNativeFunds(t, db, now.Add(-time.Hour), now.Add(30*24*time.Hour), 100, 10)
	current := "sk-gtkn-" + f.purchase
	stale := "sk-gtkn-stale-synthetic-cached-secret"
	_, err := f.store.PrepareNativeGrant(t.Context(), f.user, f.key, f.group, f.epoch, stale)
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
	prepared, err := f.store.PrepareNativeGrant(t.Context(), f.user, f.key, f.group, f.epoch, current)
	require.NoError(t, err)
	require.Equal(t, f.grant, prepared.ID)
	request := billing.NativeAdmissionRequest{UserID: f.user, KeyID: f.key, KeyCredential: stale, GrantID: f.grant, GroupID: f.group, Model: "synthetic-text", InputBytes: 128, OutputTokens: 64, AuthorityEpoch: f.epoch, CurrentAccountVersion: func(string, string) int64 { return 1 }}
	_, err = f.store.AdmitNativeUsage(t.Context(), request)
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
	request.KeyCredential = current
	_, err = f.store.AdmitNativeUsage(t.Context(), request)
	require.NoError(t, err)
	var count int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM gettok_native_admissions WHERE user_id=$1`, f.user).Scan(&count))
	require.Equal(t, 1, count, "stale identity never consumes accepted capacity")
}

// TestNativeAdmissionRechecksExpiryAfterAuthorityLock holds a native grant while
// admission waits across an absolute deadline. Neither the paid period nor the
// application grant can authorize work using a timestamp sampled before that wait.
func TestNativeAdmissionRechecksExpiryAfterAuthorityLock(t *testing.T) {
	db := postgrescontainer.New(t)
	for _, deadline := range []string{"paid-period", "application-grant"} {
		t.Run(deadline, func(t *testing.T) {
			var now time.Time
			require.NoError(t, db.QueryRow(`SELECT clock_timestamp()`).Scan(&now))
			expires := now.Add(2 * time.Second)
			paidEnd := now.Add(30 * 24 * time.Hour)
			if deadline == "paid-period" {
				paidEnd = expires
			}
			f := seedNativeFunds(t, db, now.Add(-time.Hour), paidEnd, 100, 10)
			if deadline == "application-grant" {
				_, err := db.Exec(`UPDATE gettok_native_grants SET expires_at=$2 WHERE id=$1`, f.purchase, expires)
				require.NoError(t, err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			blocker, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = blocker.Rollback() }()
			var pid int
			require.NoError(t, blocker.QueryRowContext(ctx, `SELECT pg_backend_pid() FROM gettok_native_grants WHERE id=$1 FOR UPDATE`, f.purchase).Scan(&pid))
			result := make(chan error, 1)
			go func() {
				_, admitErr := f.store.AdmitNativeUsage(ctx, billing.NativeAdmissionRequest{UserID: f.user, KeyID: f.key, KeyCredential: "sk-gtkn-" + f.purchase, GrantID: f.grant, GroupID: f.group, Model: "synthetic-text", InputBytes: 128, OutputTokens: 64, AuthorityEpoch: f.epoch, CurrentAccountVersion: func(string, string) int64 { return 1 }})
				result <- admitErr
			}()
			require.Eventually(t, func() bool {
				var waiting bool
				return db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting) == nil && waiting
			}, time.Second, 10*time.Millisecond, "admission must reach the real authority-row lock before the deadline")
			_, err = blocker.ExecContext(ctx, `SELECT pg_sleep(GREATEST(0,EXTRACT(EPOCH FROM ($1::timestamptz-clock_timestamp()))+0.05))`, expires)
			require.NoError(t, err)
			require.NoError(t, blocker.Commit())
			require.ErrorIs(t, <-result, billing.ErrNativeAdmissionInvalid)
			var count int
			require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM gettok_native_admissions WHERE user_id=$1`, f.user).Scan(&count))
			require.Zero(t, count, "expired authority cannot retain a new accepted operation")
		})
	}
}

// TestNativeAdmissionCountsRetainedExposureAcrossProfiles checks a lower current
// profile against expensive old custody. A spare request slot is insufficient
// until the original operation has durably settled within its original grant.
func TestNativeAdmissionCountsRetainedExposureAcrossProfiles(t *testing.T) {
	db := postgrescontainer.New(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	f := seedNativeFunds(t, db, now.Add(-31*24*time.Hour), now.Add(-time.Hour), 100, 10)
	original := &billing.NativeUsageAttribution{AdmissionID: f.cycle + "-outstanding", CycleID: f.cycle, GrantID: f.grant, AcceptedAt: now.Add(-2 * time.Hour), Policy: billing.NativeSubscriptionOnlyV1}
	_, err := db.Exec(`INSERT INTO gettok_native_admissions(id,user_id,api_key_id,grant_id,cycle_id,group_id,model,policy,accepted_at,max_cost_usd)
 VALUES($1,$2,$3,$4,$5,$6,'synthetic-text',$7,$8,2)`, original.AdmissionID, f.user, f.key, f.grant, f.cycle, f.group, original.Policy, original.AcceptedAt)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE gettok_native_purchases SET state='canceled' WHERE id=$1`, f.purchase)
	require.NoError(t, err)
	nextPurchase := f.purchase + "-lower-profile"
	nextCycle := f.cycle + "-lower-profile"
	var nextOrder, nextGrant int64
	require.NoError(t, db.QueryRow(`INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,status)
 VALUES($1,10,10,$2,$3,'paddle_native','subscription','COMPLETED') RETURNING id`, f.user, now.Add(30*24*time.Hour), nextPurchase).Scan(&nextOrder))
	_, err = db.Exec(`INSERT INTO gettok_native_purchases(id,user_id,order_id,plan_id,request_key,financial_scope,scope,offer,terms,expected_minor_units,allowance_usd,state)
 SELECT $2,user_id,$3,plan_id,$2,financial_scope,scope,offer,
 jsonb_set(jsonb_set(jsonb_set(terms,'{offerVersion}','"2"'),'{maxAccepted}','64'),'{maxRequestCostUsd}','0.01'),expected_minor_units,allowance_usd,'active'
 FROM gettok_native_purchases WHERE id=$1`, f.purchase, nextPurchase, nextOrder)
	require.NoError(t, err)
	require.NoError(t, db.QueryRow(`INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,monthly_window_start,monthly_limit_usd,native_paid_cycle_id,funding_policy,paid_terms,source_order_id)
 SELECT user_id,plan_id,$2,$3,'active',$2,allowance_usd,$4,$5,terms,order_id FROM gettok_native_purchases WHERE id=$1 RETURNING id`, nextPurchase, now.Add(-time.Hour), now.Add(30*24*time.Hour), nextCycle, billing.NativeSubscriptionOnlyV1).Scan(&nextGrant))
	_, err = db.Exec(`INSERT INTO gettok_native_paid_cycles(id,purchase_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,grant_id,order_id,minor_units)
 VALUES($1,$2,'synthetic-scope',$2,$2,$3,$4,$5,$6,'1000')`, nextCycle, nextPurchase, now.Add(-time.Hour), now.Add(30*24*time.Hour), nextGrant, nextOrder)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE api_keys SET preferred_subscription_id=$2 WHERE id=$1`, f.key, nextGrant)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE gettok_native_recipients SET subscription_id=$2 WHERE key_id=$1`, f.key, nextGrant)
	require.NoError(t, err)
	current := f
	current.grant, current.cycle = nextGrant, nextCycle
	_, err = current.admit()
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid, "the retained $2 ceiling exceeds the current $0.64 envelope despite spare slots")
	result, err := f.store.Apply(t.Context(), f.command(original, 0.25))
	require.NoError(t, err)
	require.Equal(t, 0.25, result.SubscriptionAmountUSD)
	require.Zero(t, result.BalanceAmountUSD)
	accepted, err := current.admit()
	require.NoError(t, err)
	require.Equal(t, nextCycle, accepted.CycleID)
	var balance, currentUsage, originalUsage float64
	require.NoError(t, db.QueryRow(`SELECT balance FROM users WHERE id=$1`, f.user).Scan(&balance))
	require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, nextGrant).Scan(&currentUsage))
	require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, f.grant).Scan(&originalUsage))
	require.Equal(t, 100.0, balance)
	require.Zero(t, currentUsage)
	require.Equal(t, 0.25, originalUsage)
}
