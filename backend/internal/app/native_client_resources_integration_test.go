//go:build integration

package app

import (
	"fmt"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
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
