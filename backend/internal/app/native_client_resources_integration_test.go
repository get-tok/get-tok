//go:build integration

package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/apikey"
	keypostgres "github.com/TokenFlux/TokenRouter/internal/apikey/postgres"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	identitypostgres "github.com/TokenFlux/TokenRouter/internal/identity/postgres"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	routingpostgres "github.com/TokenFlux/TokenRouter/internal/routing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
)

// native_client_resources_integration_test.go checks authoritative subscription
// presentation against migrated PostgreSQL and the production subscription read
// adapter. Purchased allowance and short windows describe simultaneous limits,
// while the original purchase state independently decides whether inference is
// available. Database time supplies the observation used for expired windows.
//
// Synthetic fixture rows isolate these read decisions from payment collection,
// which the joined browser journey exercises separately. Each scenario retains
// the same paid-period denominator and accumulated paid usage. A stale daily
// counter can reset for presentation, while a durable hold still prevents the
// card from promising available inference. No read updates financial state.
// The paid-successor scenario also composes the real authority, key and billing
// owners. Its fixed database deadline separates future entitlement from usable
// funding, while interrupted recipient operations must preserve the verified
// server handoff and the same historical credential identity.

// TestNativeStatusSeparatesWindowsAndPaymentState exercises simultaneous limits
// through the production read adapter. Database-time resets and purchase holds
// must change readiness without replenishing the purchased paid-period usage.
func TestNativeStatusSeparatesWindowsAndPaymentState(t *testing.T) {
	for _, scenario := range []struct {
		name, state string // lifecycle scenario and purchase state
		stale       bool   // previous daily window anchor
		available   bool   // expected inference readiness
		reason      string // expected unavailable reason
		future      bool   // held current interval with queued successor
		cancel      bool   // observed cancellation boundary
	}{
		{"daily exhausted", "active", false, false, "exhausted", false, false},
		{"daily reset", "active", true, true, "", false, false},
		{"payment held", "held", true, false, "held", false, false},
		{"scheduled cancellation", "cancel_scheduled", true, true, "", false, true},
		{"canceled renewal", "canceled", true, true, "", false, true},
		{"held current with paid successor", "active", true, false, "suspended", true, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			db := postgrescontainer.New(t)
			client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			var observed time.Time
			require.NoError(t, db.QueryRow(`SELECT clock_timestamp()`).Scan(&observed))
			start := observed.Add(-time.Hour)
			end := observed.AddDate(0, 1, 0)
			anchor := time.Date(observed.Year(), observed.Month(), observed.Day(), 0, 0, 0, 0, time.UTC)
			if scenario.stale {
				anchor = anchor.AddDate(0, 0, -1)
			}
			var user, plan, order, subscription int64
			require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash) VALUES('native-status@example.invalid','synthetic') RETURNING id`).Scan(&user))
			require.NoError(t, db.QueryRow(`INSERT INTO subscription_plans(name,price) VALUES('Native status',10) RETURNING id`).Scan(&plan))
			require.NoError(t, db.QueryRow(`INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,status) VALUES($1,10,10,$2,'native-status','paddle_native','subscription','COMPLETED') RETURNING id`, user, end).Scan(&order))
			_, err := db.Exec(`INSERT INTO gettok_native_purchases(id,user_id,order_id,plan_id,request_key,financial_scope,scope,offer,terms,expected_minor_units,allowance_usd,state) VALUES('native-status',$1,$2,$3,'native-status','synthetic','{}','{}','{"planName":"Synthetic paid plan"}','1000',10,$4)`, user, order, plan, scenario.state)
			require.NoError(t, err)
			require.NoError(t, db.QueryRow(`INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,native_paid_cycle_id,funding_policy,paid_terms,monthly_window_start,monthly_limit_usd,monthly_usage_usd,daily_limit_usd,daily_usage_usd,daily_window_start) VALUES($1,$2,$3,$4,'active','native-status',$5,'{"planName":"Synthetic paid plan"}',$3,10,3,2,2,$6) RETURNING id`, user, plan, start, end, billing.NativeSubscriptionOnlyV1, anchor).Scan(&subscription))
			_, err = db.Exec(`INSERT INTO gettok_native_paid_cycles(id,purchase_id,order_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,grant_id,minor_units) VALUES('native-status','native-status',$1,'synthetic','native-status','native-status',$2,$3,$4,'1000')`, order, start, end, subscription)
			require.NoError(t, err)
			if scenario.cancel {
				// Cancellation is an independent observation, deliberately different
				// from the selected interval end so the projection cannot infer it.
				_, err = db.Exec(`UPDATE gettok_native_purchases SET cancellation_effective_at=$1 WHERE id='native-status'`, end.Add(48*time.Hour))
				require.NoError(t, err)
			}
			if scenario.future {
				_, err = db.Exec(`UPDATE user_subscriptions SET status='suspended' WHERE id=$1`, subscription)
				require.NoError(t, err)
				var nextOrder, nextGrant int64
				require.NoError(t, db.QueryRow(`INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,status) VALUES($1,10,10,$2,'native-next','paddle_native','subscription','COMPLETED') RETURNING id`, user, end.AddDate(0, 1, 0)).Scan(&nextOrder))
				require.NoError(t, db.QueryRow(`INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,native_paid_cycle_id,funding_policy,paid_terms,monthly_limit_usd) VALUES($1,$2,$3,$4,'pending','native-next',$5,'{"planName":"Later plan"}',20) RETURNING id`, user, plan, end, end.AddDate(0, 1, 0), billing.NativeSubscriptionOnlyV1).Scan(&nextGrant))
				_, err = db.Exec(`INSERT INTO gettok_native_paid_cycles(id,purchase_id,order_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,grant_id,minor_units) VALUES('native-next','native-status',$1,'synthetic','native-status','native-next',$2,$3,$4,'1000')`, nextOrder, end, end.AddDate(0, 1, 0), nextGrant)
				require.NoError(t, err)
			}
			resources := nativeClientResources{db: db, subscriptions: billingpostgres.NewUserSubscriptionRepository(client), calendar: timezone.NewCalendar(time.UTC)}
			view, err := resources.Status(t.Context(), identity.NativeConnection{AccountID: fmt.Sprint(user), GrantID: "synthetic-grant"})
			require.NoError(t, err)
			require.False(t, view.ObservedAt.Before(observed))
			require.Equal(t, scenario.available, view.Available)
			require.Equal(t, fmt.Sprint(subscription), view.Subscription.ID)
			if scenario.cancel {
				require.NotNil(t, view.Subscription.CancellationEffectiveAt)
				require.WithinDuration(t, end.Add(48*time.Hour), *view.Subscription.CancellationEffectiveAt, time.Microsecond)
			} else {
				require.Nil(t, view.Subscription.CancellationEffectiveAt)
			}
			if scenario.future {
				require.Equal(t, "pending", view.Subscription.RenewalStatus)
				models, modelErr := resources.Models(t.Context(), identity.NativeConnection{AccountID: fmt.Sprint(user), GrantID: "synthetic-grant"})
				require.NoError(t, modelErr)
				require.Empty(t, models.Models)
			}
			require.Len(t, view.Windows, 2)
			require.Equal(t, "paid_period", view.Windows[0].Kind)
			require.Equal(t, "7.00000000", *view.Windows[0].Remaining)
			if scenario.reason == "" {
				require.Nil(t, view.Reason)
			} else {
				require.Equal(t, scenario.reason, *view.Reason)
			}
			var stored float64
			require.NoError(t, db.QueryRow(`SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$1`, subscription).Scan(&stored))
			require.Equal(t, 3.0, stored, "the status read never changes paid-period usage")
			if scenario.name == "daily reset" {
				// Ordinary retention removes analytics after financial reconciliation.
				// Durable admission evidence must keep that disappearance incomplete.
				t.Run("retained settlement with deleted analytics", func(t *testing.T) {
					var key, provider, usageID int64
					require.NoError(t, db.QueryRow(`INSERT INTO api_keys(user_id,key,name) VALUES($1,'synthetic-retention','Retention fixture') RETURNING id`, user).Scan(&key))
					require.NoError(t, db.QueryRow(`INSERT INTO providers(name,platform,type,credentials) VALUES('Retention fixture','openai','apikey','{}') RETURNING id`).Scan(&provider))
					_, err := db.Exec(`INSERT INTO gettok_native_admissions(id,user_id,api_key_id,grant_id,cycle_id,group_id,model,policy,accepted_at,max_cost_usd,state,settlement_request_id,usage_reconciled_at) VALUES('retention-fixture',$1,$2,$3,'native-status',1,'synthetic',$4,$5,1,'settled','retention-request',$5)`, user, key, subscription, billing.NativeSubscriptionOnlyV1, observed)
					require.NoError(t, err)
					require.NoError(t, db.QueryRow(`INSERT INTO usage_logs(user_id,api_key_id,provider_id,model,request_id,created_at) VALUES($1,$2,$3,'synthetic','retention-request',$4) RETURNING id`, user, key, provider, observed).Scan(&usageID))
					require.NoError(t, resources.checkUsageCompleteness(t.Context(), key, user, start, end))
					_, err = db.Exec(`DELETE FROM usage_logs WHERE id=$1`, usageID)
					require.NoError(t, err)
					require.ErrorIs(t, resources.checkUsageCompleteness(t.Context(), key, user, start, end), identity.ErrNativeUsageIncomplete)
				})
			}
		})
	}
}

// TestNativePaidSuccessorHandoffPreservesRecipient crosses an immutable paid
// boundary with the same authorized key and an exhausted original period.
// Future quota stays unavailable until database time reaches its start; stale
// recipient writes cannot restore the old funding after the server handoff.
func TestNativePaidSuccessorHandoffPreservesRecipient(t *testing.T) {
	db := postgrescontainer.New(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var user, group, plan int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users(email,password_hash,balance) VALUES('native-handoff@example.invalid','synthetic',100) RETURNING id`).Scan(&user))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES('Native handoff') RETURNING id`).Scan(&group))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO subscription_plans(name,price) VALUES('Native handoff',10) RETURNING id`).Scan(&plan))
	origin, epoch := "https://native-handoff.example.invalid", strings.Repeat("e", 32)
	calendar := timezone.NewCalendar(time.UTC)
	subscriptions := billingpostgres.NewUserSubscriptionRepository(client)
	users := identitypostgres.NewUserStore(client, db)
	keys := apikey.NewAPIKeyService(keypostgres.NewKeyStore(client, db, nil), users, routingpostgres.NewGroupStore(client, db, routingpostgres.GroupStoreOptions{}), subscriptions, nil, nil, nil)
	authority, err := identitypostgres.NewNativeClientStore(db, origin, epoch)
	require.NoError(t, err)
	resources := nativeClientResources{db: db, subscriptions: subscriptions, keys: keys, calendar: calendar, origin: origin}
	service, err := identity.NewNativeClientService(origin, authority, users, nativeRecipientKeys{keys: keys}, resources, nil)
	require.NoError(t, err)
	verifier := strings.Repeat("v", 43)
	challenge := sha256.Sum256([]byte(verifier))
	attempt, _, err := service.Begin(ctx, identity.NativeAuthorizeRequest{ClientID: identity.NativeClientID, Resource: origin, InstallationID: strings.Repeat("i", 32), State: strings.Repeat("s", 32), CodeChallenge: base64.RawURLEncoding.EncodeToString(challenge[:]), RedirectURI: "http://127.0.0.1:49152/gettok/callback"})
	require.NoError(t, err)
	_, err = service.Review(ctx, attempt.ID, user, "native-handoff-browser")
	require.NoError(t, err)
	callback, err := service.Approve(ctx, attempt.ID, user, "native-handoff-browser", true)
	require.NoError(t, err)
	redirect, err := url.Parse(callback)
	require.NoError(t, err)
	tokens, err := service.Token(ctx, identity.NativeTokenRequest{GrantType: "authorization_code", ClientID: identity.NativeClientID, Resource: origin, Code: redirect.Query().Get("code"), CodeVerifier: verifier, RedirectURI: attempt.RedirectURI})
	require.NoError(t, err)
	// No paid interval exists yet. The catalog refusal must not retain a
	// recipient or issue a native key, and its machine category must distinguish
	// this path from a failure during completion of an existing claim.
	deniedBinding := strings.Repeat("d", 32)
	deniedInput := identity.NativeRecipientRequest{OperationID: strings.Repeat("p", 32), SubscriptionID: "1", GroupID: strconv.FormatInt(group, 10), ModelID: "synthetic-text", RuntimeID: "opencode"}
	_, err = service.EnsureRecipient(ctx, tokens.Connection, deniedBinding, deniedInput)
	require.ErrorIs(t, err, identity.ErrNativeRecipientUnavailable)
	_, err = authority.Recipient(ctx, tokens.Connection, deniedBinding, "")
	require.ErrorIs(t, err, identity.ErrNativeUnauthorized)
	var deniedKeys int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE user_id=$1`, user).Scan(&deniedKeys))
	require.Zero(t, deniedKeys)
	terms := billing.NativePaidTerms{PlanName: "Native handoff", OfferID: "native-handoff", OfferVersion: "1", PolicyVersion: "1", GroupIDs: []int64{group}, GroupRates: map[int64]float64{group: 1}, Models: []string{"synthetic-text"}, MaxInputBytes: 4096, MaxOutputTokens: 128, MaxAccepted: 2, MaxRequestCostUSD: 2}
	raw, err := json.Marshal(terms)
	require.NoError(t, err)
	// Retain the real paid boundary before either grant is inserted. Waiting
	// below advances only database wall time, never immutable purchased dates.
	var boundary time.Time
	require.NoError(t, db.QueryRowContext(ctx, `SELECT clock_timestamp()+INTERVAL '5 seconds'`).Scan(&boundary))
	var grants [2]int64
	for index, interval := range []struct {
		cycle, status string    // retained cycle identity and initial native state
		start, end    time.Time // exact immutable purchased interval
	}{
		{"native-handoff-original", "active", boundary.AddDate(0, -1, 0), boundary},
		{"native-handoff-successor", "pending", boundary, boundary.AddDate(0, 1, 0)},
	} {
		var order int64
		require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,status) VALUES($1,10,10,$2,$3,'paddle_native','subscription','COMPLETED') RETURNING id`, user, interval.end, interval.cycle).Scan(&order))
		if index == 0 {
			_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_purchases(id,user_id,order_id,plan_id,request_key,financial_scope,scope,offer,terms,expected_minor_units,allowance_usd,state) VALUES('native-handoff',$1,$2,$3,'native-handoff','synthetic','{}','{}',$4,'1000',10,'active')`, user, order, plan, string(raw))
			require.NoError(t, err)
		}
		require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,native_paid_cycle_id,funding_policy,paid_terms,monthly_window_start,monthly_limit_usd,source_order_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$3,10,$9) RETURNING id`, user, plan, interval.start, interval.end, interval.status, interval.cycle, billing.NativeSubscriptionOnlyV1, string(raw), order).Scan(&grants[index]))
		_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_paid_cycles(id,purchase_id,order_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,grant_id,minor_units) VALUES($1,'native-handoff',$2,'synthetic','native-handoff-subscription',$1,$3,$4,$5,'1000')`, interval.cycle, order, interval.start, interval.end, grants[index])
		require.NoError(t, err)
	}
	binding := strings.Repeat("b", 32)
	input := identity.NativeRecipientRequest{OperationID: strings.Repeat("o", 32), SubscriptionID: strconv.FormatInt(grants[0], 10), GroupID: strconv.FormatInt(group, 10), ModelID: "synthetic-text", RuntimeID: "opencode"}
	original, err := service.EnsureRecipient(ctx, tokens.Connection, binding, input)
	require.NoError(t, err)
	catalog, err := resources.Models(ctx, tokens.Connection)
	require.NoError(t, err)
	require.Len(t, catalog.Models, 1)
	require.Equal(t, "Native handoff", catalog.Models[0].GroupName)
	require.Equal(t, strconv.FormatInt(group, 10), catalog.Models[0].GroupID)
	keyID, err := strconv.ParseInt(original.KeyID, 10, 64)
	require.NoError(t, err)
	// This read/admission fixture begins with consumed original allowance. The
	// later handoff must preserve this counter rather than manufacture its reset.
	_, err = db.ExecContext(ctx, `UPDATE user_subscriptions SET monthly_usage_usd=10 WHERE id=$1`, grants[0])
	require.NoError(t, err)
	store := billingpostgres.NewSettlementStore(db, calendar, nil)
	request := billing.NativeAdmissionRequest{UserID: user, KeyID: keyID, KeyCredential: original.Credential, GrantID: grants[0], GroupID: group, Model: input.ModelID, InputBytes: 128, OutputTokens: 64, AuthorityEpoch: epoch, CurrentAccountVersion: func(email, password string) int64 {
		return identity.ResolvedTokenVersion(&identity.User{Email: email, PasswordHash: password})
	}}
	prepared, err := store.PrepareNativeGrant(ctx, user, keyID, group, epoch, original.Credential)
	require.NoError(t, err)
	require.Equal(t, grants[0], prepared.ID, "future paid quota is not an earlier funding choice")
	_, err = store.AdmitNativeUsage(ctx, request)
	require.ErrorIs(t, err, billing.ErrMonthlyLimitExceeded)
	request.GrantID = grants[1]
	_, err = store.AdmitNativeUsage(ctx, request)
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
	before, err := service.Status(ctx, tokens.Connection)
	require.NoError(t, err)
	require.True(t, before.ObservedAt.Before(boundary), "the refusal must be observed before the paid boundary")
	require.Equal(t, input.SubscriptionID, before.Subscription.ID)
	require.Equal(t, "pending", before.Subscription.RenewalStatus)
	require.False(t, before.Available)
	require.Equal(t, "0.00000000", *before.Windows[0].Remaining)
	var accepted int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gettok_native_admissions WHERE user_id=$1`, user).Scan(&accepted))
	require.Zero(t, accepted)
	// Use the primary's clock and immutable deadline together. No Desktop
	// request, refresh token or timer grants the successor its effective start.
	_, err = db.ExecContext(ctx, `SELECT pg_sleep(GREATEST(0,EXTRACT(EPOCH FROM ($1::timestamptz-clock_timestamp()))+0.02))`, boundary)
	require.NoError(t, err)
	prepared, err = store.PrepareNativeGrant(ctx, user, keyID, group, epoch, original.Credential)
	require.NoError(t, err)
	require.Equal(t, grants[1], prepared.ID)
	current, err := authority.Recipient(ctx, tokens.Connection, binding, "")
	require.NoError(t, err)
	require.Equal(t, strconv.FormatInt(grants[1], 10), current.SubscriptionID)
	require.Equal(t, original.KeyID, current.KeyID)
	require.Equal(t, original.Credential, current.Credential)
	require.Equal(t, original.Revision, current.Revision, "funding handoff preserves the existing credential's revocation revision")
	// A worker may already hold the original recipient when funding advances.
	// Stale key recovery must refuse its old selection; late publication cannot
	// overwrite the successor selected by the server in the intervening transaction.
	_, err = (nativeRecipientKeys{keys: keys}).Ensure(ctx, *original)
	require.ErrorIs(t, err, apikey.ErrInsufficientPerms)
	require.NoError(t, authority.CompleteRecipient(ctx, tokens.Connection, original, original.KeyID))
	recovered, err := service.EnsureRecipient(ctx, tokens.Connection, binding, input)
	require.NoError(t, err, "lost original-operation replies recover the current server-owned funding")
	require.Equal(t, current.SubscriptionID, recovered.SubscriptionID)
	require.Equal(t, original.KeyID, recovered.KeyID)
	staleSelection := input
	staleSelection.OperationID = strings.Repeat("x", 32)
	staleSelection.ExpectedRevision = original.Revision
	_, err = service.EnsureRecipient(ctx, tokens.Connection, binding, staleSelection)
	require.ErrorIs(t, err, identity.ErrNativeConflict, "an old selection cannot rewrite the same recipient after handoff")
	refreshed, err := service.Token(ctx, identity.NativeTokenRequest{GrantType: "refresh_token", ClientID: identity.NativeClientID, Resource: origin, RefreshToken: tokens.RefreshToken})
	require.NoError(t, err)
	_, err = service.EnsureRecipient(ctx, tokens.Connection, binding, input)
	require.ErrorIs(t, err, identity.ErrNativeStale, "a stale authority revision cannot publish a recovered recipient")
	request.GrantID = grants[0]
	_, err = store.AdmitNativeUsage(ctx, request)
	require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
	request.GrantID = grants[1]
	attribution, err := store.AdmitNativeUsage(ctx, request)
	require.NoError(t, err)
	require.Equal(t, "native-handoff-successor", attribution.CycleID)
	require.Equal(t, grants[1], attribution.GrantID)
	require.False(t, attribution.AcceptedAt.Before(boundary))
	after, err := service.Status(ctx, refreshed.Connection)
	require.NoError(t, err)
	require.Equal(t, current.SubscriptionID, after.Subscription.ID)
	require.WithinDuration(t, boundary, after.Subscription.StartsAt, time.Microsecond)
	require.True(t, after.Available)
	require.Equal(t, "10.00000000", *after.Windows[0].Remaining)
	var keySubscription, recipientSubscription int64
	var balance, oldUsage, newUsage float64
	var keysCount int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT k.preferred_subscription_id,b.subscription_id,u.balance,(SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$2),(SELECT monthly_usage_usd FROM user_subscriptions WHERE id=$3),(SELECT COUNT(*) FROM api_keys WHERE user_id=u.id) FROM api_keys k JOIN gettok_native_recipients b ON b.key_id=k.id JOIN users u ON u.id=k.user_id WHERE k.id=$1`, keyID, grants[0], grants[1]).Scan(&keySubscription, &recipientSubscription, &balance, &oldUsage, &newUsage, &keysCount))
	require.Equal(t, grants[1], keySubscription)
	require.Equal(t, grants[1], recipientSubscription)
	require.Equal(t, []float64{100, 10, 0}, []float64{balance, oldUsage, newUsage})
	require.Equal(t, 1, keysCount)
	require.NoError(t, authority.Revoke(ctx, refreshed.Connection, binding, original.Revision))
	require.ErrorIs(t, authority.CheckKey(ctx, keyID, original.Credential), identity.ErrNativeUnauthorized)
}

// TestNativeModelProfilesReflectPurchasedGroups reads the real PostgreSQL catalog
// with two public profiles on one paid grant. Purchased private groups still
// require current access, unpurchased groups stay hidden, and renamed labels are
// presentation metadata that cannot change the retained group or grant identity.
func TestNativeModelProfilesReflectPurchasedGroups(t *testing.T) {
	db := postgrescontainer.New(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	ctx := t.Context()
	var user, economy, standard, private, unpurchased, plan, order, grant int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users(email,password_hash) VALUES('native-profiles@example.invalid','synthetic') RETURNING id`).Scan(&user))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES('Economy') RETURNING id`).Scan(&economy))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES('Standard') RETURNING id`).Scan(&standard))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name,is_exclusive) VALUES('Private',true) RETURNING id`).Scan(&private))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES('Unpurchased') RETURNING id`).Scan(&unpurchased))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO subscription_plans(name,price) VALUES('Shared profiles',10) RETURNING id`).Scan(&plan))
	terms := billing.NativePaidTerms{PlanName: "Shared profiles", OfferID: "native-profiles", OfferVersion: "1", PolicyVersion: "1", GroupIDs: []int64{economy, standard, private}, GroupRates: map[int64]float64{economy: 1, standard: 2, private: 1}, Models: []string{"same-model"}, MaxInputBytes: 4096, MaxOutputTokens: 128, MaxAccepted: 2, MaxRequestCostUSD: 2}
	raw, err := json.Marshal(terms)
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,status) VALUES($1,10,10,NOW()+INTERVAL '1 day','native-profiles','paddle_native','subscription','COMPLETED') RETURNING id`, user).Scan(&order))
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_purchases(id,user_id,order_id,plan_id,request_key,financial_scope,scope,offer,terms,expected_minor_units,allowance_usd,state) VALUES('native-profiles',$1,$2,$3,'native-profiles','synthetic','{}','{}',$4,'1000',10,'active')`, user, order, plan, string(raw))
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,native_paid_cycle_id,funding_policy,paid_terms,monthly_window_start,monthly_limit_usd) VALUES($1,$2,NOW()-INTERVAL '1 hour',NOW()+INTERVAL '1 day','active','native-profiles',$3,$4,NOW()-INTERVAL '1 hour',10) RETURNING id`, user, plan, billing.NativeSubscriptionOnlyV1, string(raw)).Scan(&grant))
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_paid_cycles(id,purchase_id,order_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,grant_id,minor_units) SELECT 'native-profiles','native-profiles',$1,'synthetic','native-profiles','native-profiles',starts_at,expires_at,id,'1000' FROM user_subscriptions WHERE id=$2`, order, grant)
	require.NoError(t, err)
	subscriptions := billingpostgres.NewUserSubscriptionRepository(client)
	users := identitypostgres.NewUserStore(client, db)
	keys := apikey.NewAPIKeyService(keypostgres.NewKeyStore(client, db, nil), users, routingpostgres.NewGroupStore(client, db, routingpostgres.GroupStoreOptions{}), subscriptions, nil, nil, nil)
	resources := nativeClientResources{db: db, subscriptions: subscriptions, keys: keys, calendar: timezone.NewCalendar(time.UTC), origin: "https://native-profiles.example.invalid"}
	connection := identity.NativeConnection{AccountID: strconv.FormatInt(user, 10), GrantID: "synthetic-profile-grant"}
	catalog, err := resources.Models(ctx, connection)
	require.NoError(t, err)
	require.Len(t, catalog.Models, 2)
	labels := make(map[string]string)
	for _, model := range catalog.Models {
		require.Equal(t, "same-model", model.ID)
		require.Equal(t, strconv.FormatInt(grant, 10), model.SubscriptionID)
		labels[model.GroupID] = model.GroupName
	}
	require.Equal(t, map[string]string{strconv.FormatInt(economy, 10): "Economy", strconv.FormatInt(standard, 10): "Standard"}, labels)
	require.NotContains(t, labels, strconv.FormatInt(private, 10))
	require.NotContains(t, labels, strconv.FormatInt(unpurchased, 10))
	// Current catalog presentation can change without modifying purchased terms.
	// Refresh must read the renamed label and remove a group whose current access closed.
	_, err = db.ExecContext(ctx, `UPDATE groups SET name='Economy renamed' WHERE id=$1`, economy)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE groups SET status='inactive' WHERE id=$1`, standard)
	require.NoError(t, err)
	refreshed, err := resources.Models(ctx, connection)
	require.NoError(t, err)
	require.Len(t, refreshed.Models, 1)
	require.Equal(t, strconv.FormatInt(economy, 10), refreshed.Models[0].GroupID)
	require.Equal(t, "Economy renamed", refreshed.Models[0].GroupName)
	require.Equal(t, strconv.FormatInt(grant, 10), refreshed.Models[0].SubscriptionID)
}
