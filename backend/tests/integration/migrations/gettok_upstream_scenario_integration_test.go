//go:build integration

package migrations_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	postgresinfra "github.com/TokenFlux/TokenRouter/internal/infra/postgres"
	"github.com/TokenFlux/TokenRouter/migrations"
)

// gettokMigrationPaymentSnapshotSQL retains complete financial records and the
// rollback setting. Only the unlabeled plan's currency and update timestamp are
// excluded because migration 323 intentionally backfills those two fields;
// PostgreSQL JSONB equality compares widened amounts by their numeric value.
const gettokMigrationPaymentSnapshotSQL = `SELECT jsonb_build_object(
'orders',(SELECT jsonb_agg(to_jsonb(o) ORDER BY id) FROM payment_orders o WHERE user_id=$1),
'legacy_plan',(SELECT to_jsonb(p)-ARRAY['currency','updated_at']::text[] FROM subscription_plans p WHERE id=$2),
'labeled_plan',(SELECT to_jsonb(p) FROM subscription_plans p WHERE id=$3),
'legacy_rate',(SELECT to_jsonb(s) FROM settings s WHERE key='SUBSCRIPTION_USD_TO_CNY_RATE'))::text`

// gettok_upstream_scenario_integration_test.go exercises both published SQL
// histories against the real embedded migration runner. The common history
// has byte-identical files in both pinned revisions; only the named suffix
// migrations differ. Disposable databases preserve their existing ledger and
// representative product data before the merged history is applied twice.
// Existing product payments cross the currency migration with numeric equality,
// retaining their financial snapshots while unlabeled sale plans gain the
// intended legacy USD currency and current exchange-rate settings.

var (
	// gettokProductMigrations names the product SQL absent from upstream
	// c9e4397a. Omitting every product file reconstructs that published schema,
	// including its absence of central sessions and native payment custody.
	gettokProductMigrations = []string{
		"317_central_identity_sessions.sql",
		"318_central_identity_closures.sql",
		"319_central_identity_lifecycle_inbox.sql",
		"321_gettok_product_brand.sql",
		"322_gettok_shared_billing_usage_outbox.sql",
		"323_gettok_shared_billing_shadow.sql",
		"324_gettok_native_client.sql",
		"325_gettok_native_paid_cycles.sql",
		"326_gettok_native_manual_cycles.sql",
	}
	// gettokUpstreamMigrations names the upstream SQL absent from product
	// 9d27e389. Existing upstream migrations through 320 remain in that product
	// history alongside its immutable GetTok migrations through 326.
	gettokUpstreamMigrations = []string{
		"321_drop_unused_indexes_notx.sql",
		"322_validate_usage_source_attribution.sql",
		"323_payment_currency_exchange_rates.sql",
		"324_deepseek_search_fetch_support.sql",
		"325_widen_payment_monetary_precision.sql",
		"326_provider_stats_model_time_pricing.sql",
		"327_deepseek_ocr_tts_asr_support.sql",
		"328_add_skip_sla_to_error_passthrough.sql",
		"329_group_openai_fast_tiers.sql",
		"330_pricing_ultrafast_replace_flex.sql",
		"331_group_anthropic_policy_remove_global_tier_policies.sql",
		"332_usage_group_model_metrics_hourly.sql",
		"333_group_anthropic_cache_policy.sql",
	}
	// gettokUnpublishedMigrations names product SQL that neither pinned history
	// contains yet. Both upgrade fixtures omit it, so the merged suffix applies it
	// after the immutable native migrations it replaces functions from, on top of
	// the populated native schema.
	gettokUnpublishedMigrations = []string{
		"334_gettok_native_early_renewal.sql",
		"335_gettok_native_checkout_transaction.sql",
		"336_gettok_native_advance_renewal.sql",
		"337_gettok_native_plan_changes.sql",
	}
)

// TestGetTokNativePopulatedLegacyUpgrade starts before either native migration
// exists. Applying the production suffix twice must preserve complete committed
// local financial rows and both old migration ledgers without inventing native
// authority, grants, receipts or admissions for those ordinary customers.
func TestGetTokNativePopulatedLegacyUpgrade(t *testing.T) {
	ctx := context.Background()
	db := newGetTokMigrationDatabase(t)
	names, err := fs.Glob(migrations.FS, "*.sql")
	require.NoError(t, err)
	var omit []string
	for _, name := range names {
		if name >= "324_" {
			omit = append(omit, name)
		}
	}
	require.Contains(t, omit, "324_gettok_native_client.sql")
	require.Contains(t, omit, "325_gettok_native_paid_cycles.sql")
	require.NoError(t, postgresinfra.ApplyMigrations(ctx, db, gettokMigrationHistory(t, omit)))
	var absent bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT
NOT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name LIKE 'gettok_native_%')
AND NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema='public'
 AND table_name='user_subscriptions' AND column_name IN ('native_paid_cycle_id','funding_policy','paid_terms'))
AND NOT EXISTS (SELECT 1 FROM schema_migrations WHERE filename >= '324_')`).Scan(&absent))
	require.True(t, absent, "seeded history must genuinely precede both native migrations")

	var userID, keyID, studioKeyID, providerID, planID, walletOrderID, subscriptionOrderID, subscriptionID, usageID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users
(email,password_hash,balance,created_at,updated_at)
VALUES ('native-upgrade@example.test','fixture-hash',12.50,'2026-10-01T00:00:00Z','2026-10-01T00:01:00Z') RETURNING id`).Scan(&userID))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO api_keys
(user_id,key,name,quota,quota_used,created_at,updated_at)
VALUES ($1,'legacy-ordinary-key','ordinary',25,0.25,'2026-10-01T00:00:00Z','2026-10-01T00:01:00Z') RETURNING id`, userID).Scan(&keyID))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO api_keys
(user_id,key,name,managed_by,created_at,updated_at)
VALUES ($1,'legacy-studio-key','studio','creative_studio','2026-10-01T00:00:00Z','2026-10-01T00:01:00Z') RETURNING id`, userID).Scan(&studioKeyID))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO providers
(name,platform,type,credentials,extra)
VALUES ('legacy-provider','openai','apikey','{}'::jsonb,'{}'::jsonb) RETURNING id`).Scan(&providerID))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO subscription_plans
(name,price,currency,group_ids,group_rate_multipliers,daily_limit_usd,weekly_limit_usd,monthly_limit_usd,created_at,updated_at)
VALUES ('legacy-plan',9.50,'USD','[]'::jsonb,'{}'::jsonb,1,5,10,'2026-10-01T00:00:00Z','2026-10-01T00:01:00Z') RETURNING id`).Scan(&planID))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO payment_orders
(user_id,user_email,amount,pay_amount,order_type,payment_type,payment_trade_no,out_trade_no,status,expires_at,paid_at,completed_at,created_at,updated_at)
VALUES ($1,'native-upgrade@example.test',12.55,12.55,'balance','fixture','legacy-wallet-provider','legacy-wallet-order','COMPLETED',
'2026-10-01T01:00:00Z','2026-10-01T00:01:00Z','2026-10-01T00:02:00Z','2026-10-01T00:00:00Z','2026-10-01T00:02:00Z') RETURNING id`, userID).Scan(&walletOrderID))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO payment_orders
(user_id,user_email,amount,pay_amount,order_type,plan_id,payment_type,payment_trade_no,out_trade_no,status,expires_at,paid_at,completed_at,created_at,updated_at)
VALUES ($1,'native-upgrade@example.test',9.50,9.50,'subscription',$2,'fixture','legacy-subscription-provider','legacy-subscription-order','COMPLETED',
'2026-10-01T01:00:00Z','2026-10-01T00:01:00Z','2026-10-01T00:02:00Z','2026-10-01T00:00:00Z','2026-10-01T00:02:00Z') RETURNING id`, userID, planID).Scan(&subscriptionOrderID))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_subscriptions
(user_id,plan_id,source_order_id,starts_at,expires_at,status,assigned_at,
daily_window_start,weekly_window_start,monthly_window_start,daily_limit_usd,weekly_limit_usd,monthly_limit_usd,
daily_usage_usd,weekly_usage_usd,monthly_usage_usd,created_at,updated_at)
VALUES ($1,$2,$3,'2026-10-01T00:00:00Z','2026-11-01T00:00:00Z','active','2026-10-01T00:02:00Z',
'2026-10-01T00:00:00Z','2026-10-01T00:00:00Z','2026-10-01T00:00:00Z',1,5,10,0.20,0.20,0.20,
'2026-10-01T00:02:00Z','2026-10-01T00:03:00Z') RETURNING id`, userID, planID, subscriptionOrderID).Scan(&subscriptionID))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO usage_logs
(user_id,billing_user_id,api_key_id,provider_id,subscription_id,request_id,model,input_tokens,output_tokens,
total_cost,actual_cost,subscription_amount_usd,balance_amount_usd,billing_type,created_at)
VALUES ($1,$1,$2,$3,$4,'legacy-mixed-request','legacy-model',123,45,0.25,0.25,0.20,0.05,1,'2026-10-01T00:03:00Z') RETURNING id`, userID, keyID, providerID, subscriptionID).Scan(&usageID))
	_, err = db.ExecContext(ctx, `INSERT INTO billing_usage_entries
(usage_log_id,user_id,api_key_id,subscription_id,billing_type,applied,delta_usd,created_at)
VALUES ($1,$2,$3,$4,1,true,0.25,'2026-10-01T00:03:00Z')`, usageID, userID, keyID, subscriptionID)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO usage_billing_dedup
(request_id,api_key_id,request_fingerprint,created_at)
VALUES ('legacy-mixed-request',$1,repeat('f',64),'2026-10-01T00:03:00Z')`, keyID)
	require.NoError(t, err)

	// Compare complete JSONB rows, including all ownership, money, status and
	// timestamp fields. Only the three newly added subscription columns are
	// excluded from the equality projection and asserted independently below.
	snapshotSQL := `SELECT jsonb_build_object(
'user',(SELECT to_jsonb(u) FROM users u WHERE id=$1),
'keys',(SELECT jsonb_agg(to_jsonb(k) ORDER BY id) FROM api_keys k WHERE id IN ($2,$3)),
'provider',(SELECT to_jsonb(p) FROM providers p WHERE id=$4),
'plan',(SELECT to_jsonb(p) FROM subscription_plans p WHERE id=$5),
'orders',(SELECT jsonb_agg(to_jsonb(o) ORDER BY id) FROM payment_orders o WHERE id IN ($6,$7)),
'subscription',(SELECT to_jsonb(s)-ARRAY['native_paid_cycle_id','funding_policy','paid_terms']::text[] FROM user_subscriptions s WHERE id=$8),
'usage',(SELECT to_jsonb(u) FROM usage_logs u WHERE id=$9),
'billing',(SELECT to_jsonb(b) FROM billing_usage_entries b WHERE usage_log_id=$9),
'dedup',(SELECT to_jsonb(d) FROM usage_billing_dedup d WHERE request_id='legacy-mixed-request' AND api_key_id=$2))::text`
	args := []any{userID, keyID, studioKeyID, providerID, planID, walletOrderID, subscriptionOrderID, subscriptionID, usageID}
	var before, oldSQLLedger, oldAtlasLedger string
	require.NoError(t, db.QueryRowContext(ctx, snapshotSQL, args...).Scan(&before))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT jsonb_agg(to_jsonb(m) ORDER BY filename)::text FROM schema_migrations m WHERE filename < '324_'`).Scan(&oldSQLLedger))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT jsonb_agg(to_jsonb(a) ORDER BY version)::text FROM atlas_schema_revisions a`).Scan(&oldAtlasLedger))
	var upgradedSQLLedger string
	for attempt := range 2 {
		require.NoError(t, postgresinfra.ApplyMigrations(ctx, db, migrations.FS))
		assertGetTokMigrationLedger(t, ctx, db)
		var after, sqlLedger, atlasLedger, completeSQLLedger string
		require.NoError(t, db.QueryRowContext(ctx, snapshotSQL, args...).Scan(&after))
		require.Equal(t, before, after, "all committed legacy rows and timestamps survive upgrade and replay")
		require.NoError(t, db.QueryRowContext(ctx, `SELECT jsonb_agg(to_jsonb(m) ORDER BY filename)::text FROM schema_migrations m WHERE filename < '324_'`).Scan(&sqlLedger))
		require.NoError(t, db.QueryRowContext(ctx, `SELECT jsonb_agg(to_jsonb(a) ORDER BY version)::text FROM atlas_schema_revisions a`).Scan(&atlasLedger))
		require.Equal(t, oldSQLLedger, sqlLedger, "old checksums and application timestamps remain intact")
		require.Equal(t, oldAtlasLedger, atlasLedger, "the Atlas baseline is not recreated")
		require.NoError(t, db.QueryRowContext(ctx, `SELECT jsonb_agg(to_jsonb(m) ORDER BY filename)::text FROM schema_migrations m`).Scan(&completeSQLLedger))
		if attempt == 0 {
			upgradedSQLLedger = completeSQLLedger
		} else {
			require.Equal(t, upgradedSQLLedger, completeSQLLedger, "replay preserves every newly applied checksum and timestamp")
		}
		var legacyDefaults bool
		require.NoError(t, db.QueryRowContext(ctx, `SELECT native_paid_cycle_id IS NULL
AND funding_policy='' AND paid_terms IS NULL FROM user_subscriptions WHERE id=$1`, subscriptionID).Scan(&legacyDefaults))
		require.True(t, legacyDefaults, "ordinary subscriptions acquire no native authority or terms")
		for _, table := range []string{
			"gettok_native_authorizations", "gettok_native_grants", "gettok_native_recipients", "gettok_native_revocation_proofs",
			"gettok_native_purchases", "gettok_native_management_requests", "gettok_native_payment_receipts",
			"gettok_native_paid_cycles", "gettok_native_payment_conflicts", "gettok_native_admissions",
		} {
			var count int
			require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&count))
			require.Zero(t, count, "upgrade must not manufacture native custody in %s", table)
		}
	}

	// The new immutable-paid-terms trigger must leave the existing ordinary
	// subscription window mutable. Roll back this deliberate legacy update so
	// the final full-row comparison also verifies cleanup of the test mutation.
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		if rollbackErr := tx.Rollback(); rollbackErr != nil && rollbackErr != sql.ErrTxDone {
			require.NoError(t, rollbackErr)
		}
	})
	var advanced bool
	require.NoError(t, tx.QueryRowContext(ctx, `UPDATE user_subscriptions
SET monthly_window_start=monthly_window_start+interval '30 days',monthly_usage_usd=0
WHERE id=$1 RETURNING monthly_window_start=starts_at+interval '30 days' AND monthly_usage_usd=0`, subscriptionID).Scan(&advanced))
	require.True(t, advanced, "native guard preserves ordinary rolling-window updates")
	require.NoError(t, tx.Rollback())
	var afterRollback string
	require.NoError(t, db.QueryRowContext(ctx, snapshotSQL, args...).Scan(&afterRollback))
	require.Equal(t, before, afterRollback)
}

// TestGetTokUpstreamMigrationHistories validates clean installation, upgrade
// from each pinned history, and replay. The old ledgers and original local
// business identifiers must survive while the missing side becomes available.
// Existing product payments retain their values and complete records through
// monetary widening, while currency backfill changes only the intended plan state.
func TestGetTokUpstreamMigrationHistories(t *testing.T) {
	ctx := context.Background()
	t.Run("clean", func(t *testing.T) {
		assertGetTokMigrationLedger(t, ctx, integrationDB)
		require.NoError(t, postgresinfra.ApplyMigrations(ctx, integrationDB, migrations.FS))
		assertGetTokMigrationLedger(t, ctx, integrationDB)
	})
	for _, tc := range []struct {
		name       string   // published database history
		omit       []string // migrations not present in that history
		hasCentral bool     // existing central binding and session tables
	}{
		{"gettok", slices.Concat(gettokUpstreamMigrations, gettokUnpublishedMigrations), true},
		{"upstream", slices.Concat(gettokProductMigrations, gettokUnpublishedMigrations), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newGetTokMigrationDatabase(t)
			require.NoError(t, postgresinfra.ApplyMigrations(ctx, db, gettokMigrationHistory(t, tc.omit)))
			for _, name := range tc.omit {
				var count int
				require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM schema_migrations WHERE filename=$1", name).Scan(&count))
				require.Zero(t, count, "the upgrade fixture must not pre-apply %s", name)
			}
			var originalLedger string
			require.NoError(t, db.QueryRowContext(ctx, "SELECT jsonb_object_agg(filename,to_jsonb(m))::text FROM schema_migrations m").Scan(&originalLedger))
			var atlasVersion, atlasHash string
			require.NoError(t, db.QueryRowContext(ctx, "SELECT version, hash FROM atlas_schema_revisions").Scan(&atlasVersion, &atlasHash))
			var userID, keyID, providerID, planID, subscriptionID, usageID int64
			var labeledPlanID int64
			var paymentSnapshot, migratedCurrencyState string
			require.NoError(t, db.QueryRowContext(ctx, `
INSERT INTO users (email, password_hash, balance)
VALUES ('upstream-fixture@example.test', 'fixture-hash', 12.5) RETURNING id`).Scan(&userID))
			require.NoError(t, db.QueryRowContext(ctx, `
INSERT INTO api_keys (user_id, key, name)
VALUES ($1, 'fixture-key', 'fixture') RETURNING id`, userID).Scan(&keyID))
			require.NoError(t, db.QueryRowContext(ctx, `
INSERT INTO providers (name, platform, type, credentials, extra)
VALUES ('fixture', 'openai', 'apikey', '{}'::jsonb, '{}'::jsonb) RETURNING id`).Scan(&providerID))
			require.NoError(t, db.QueryRowContext(ctx, `
INSERT INTO subscription_plans (name, price, group_ids, group_rate_multipliers)
VALUES ('fixture', 9.5, '[]'::jsonb, '{}'::jsonb) RETURNING id`).Scan(&planID))
			require.NoError(t, db.QueryRowContext(ctx, `
INSERT INTO user_subscriptions (user_id, plan_id, starts_at, expires_at, assigned_at, daily_usage_usd)
VALUES ($1, $2, now(), now() + interval '30 days', now(), 0.25) RETURNING id`, userID, planID).Scan(&subscriptionID))
			require.NoError(t, db.QueryRowContext(ctx, `
INSERT INTO usage_logs (user_id, billing_user_id, api_key_id, provider_id, request_id, model, input_tokens, actual_cost, created_at)
VALUES ($1, $1, $2, $3, 'fixture-request', 'fixture-model', 123, 0.25, now()) RETURNING id`, userID, keyID, providerID).Scan(&usageID))

			// Only the product history has central and native tables before upgrade.
			// Seed committed ownership and custody records so schema coexistence also
			// proves that pending native credentials and payment evidence survive.
			if tc.hasCentral {
				labeledPlanID, paymentSnapshot = seedGetTokMigrationPayments(t, ctx, db, userID, planID)
				require.NoError(t, seedGetTokMigrationIdentity(ctx, db, userID))
				_, err := db.ExecContext(ctx, `
INSERT INTO gettok_native_grants
(id,user_id,installation_id,client_id,resource,authority_epoch,security_version,access_hash,refresh_hash,expires_at)
VALUES ('migration-native-grant',$1,'migration-installation','agent-teams-desktop',
'https://gettok.example.test','migration-epoch',1,repeat('b',64),repeat('c',64),now()+interval '1 day')`, userID)
				require.NoError(t, err)
				_, err = db.ExecContext(ctx, `
INSERT INTO gettok_native_payment_receipts
(producer_namespace,message_id,body_digest,body,purchase_key,financial_scope,aggregate_type,aggregate_id,revision,disposition)
VALUES ('migration-producer','migration-receipt',repeat('d',64),convert_to('{"fixture":true}','UTF8'),
'migration-purchase','migration-scope','purchase','migration-purchase',1,'received')`)
				require.NoError(t, err)
				seedGetTokMigrationNativePurchases(t, ctx, db, planID)
			} else {
				_, err := db.ExecContext(ctx, `UPDATE usage_logs SET protocol_conversion = '{"fixture":true}'::jsonb WHERE id = $1`, usageID)
				require.NoError(t, err)
			}

			for attempt := range 2 {
				require.NoError(t, postgresinfra.ApplyMigrations(ctx, db, migrations.FS))
				assertGetTokMigrationLedger(t, ctx, db)
				var ok bool
				require.NoError(t, db.QueryRowContext(ctx, "SELECT $1::jsonb <@ jsonb_object_agg(filename,to_jsonb(m)) FROM schema_migrations m", originalLedger).Scan(&ok))
				require.True(t, ok, "published migration checksums and application timestamps survive")
				require.NoError(t, db.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM users WHERE id=$1 AND balance=12.5 AND central_managed=$5)
 AND EXISTS (SELECT 1 FROM api_keys WHERE id=$2 AND user_id=$1 AND key='fixture-key')
 AND EXISTS (SELECT 1 FROM user_subscriptions WHERE id=$3 AND user_id=$1 AND daily_usage_usd=0.25)
 AND EXISTS (SELECT 1 FROM usage_logs WHERE id=$4 AND user_id=$1 AND api_key_id=$2
              AND input_tokens=123 AND actual_cost=0.25)
`, userID, keyID, subscriptionID, usageID, tc.hasCentral).Scan(&ok))
				require.True(t, ok, "local identifiers, balance, key, subscription and usage survive")
				if tc.hasCentral {
					var afterPayments string
					require.NoError(t, db.QueryRowContext(ctx, gettokMigrationPaymentSnapshotSQL, userID, planID, labeledPlanID).Scan(&afterPayments))
					require.NoError(t, db.QueryRowContext(ctx, "SELECT $1::jsonb = $2::jsonb", paymentSnapshot, afterPayments).Scan(&ok))
					require.True(t, ok, "monetary values and complete order, labeled-plan and rollback-setting records survive widening")
					require.NoError(t, db.QueryRowContext(ctx, `SELECT
EXISTS (SELECT 1 FROM subscription_plans WHERE id=$1 AND currency='USD')
AND EXISTS (SELECT 1 FROM settings WHERE key='PAYMENT_BASE_CURRENCY' AND value='CNY')
AND EXISTS (SELECT 1 FROM settings WHERE key='PAYMENT_EXCHANGE_RATES' AND value::jsonb='{"USD":7.25}'::jsonb)
AND 8 = (SELECT count(*) FROM information_schema.columns WHERE table_schema='public'
 AND ((table_name='payment_orders' AND column_name IN ('amount','pay_amount','fee_fixed','fee_rate_amount','fee_amount','refund_amount'))
   OR (table_name='subscription_plans' AND column_name IN ('price','original_price')))
 AND numeric_precision >= 22 AND numeric_scale >= 4)`, planID).Scan(&ok))
					require.True(t, ok, "legacy USD pricing gains explicit currency and exchange rates with widened monetary storage")
					var currencyState string
					require.NoError(t, db.QueryRowContext(ctx, `SELECT jsonb_build_object(
'plan',(SELECT to_jsonb(p) FROM subscription_plans p WHERE id=$1),
'settings',(SELECT jsonb_agg(to_jsonb(s) ORDER BY key) FROM settings s
 WHERE key IN ('SUBSCRIPTION_USD_TO_CNY_RATE','PAYMENT_BASE_CURRENCY','PAYMENT_EXCHANGE_RATES')))::text`, planID).Scan(&currencyState))
					if attempt == 0 {
						migratedCurrencyState = currencyState
					} else {
						require.NoError(t, db.QueryRowContext(ctx, "SELECT $1::jsonb = $2::jsonb", migratedCurrencyState, currencyState).Scan(&ok))
						require.True(t, ok, "replay preserves backfilled currency, rates and their update timestamps")
					}
					require.NoError(t, db.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM central_identity_bindings WHERE local_user_id=$1 AND subject='fixture-subject')
 AND EXISTS (SELECT 1 FROM central_identity_sessions WHERE local_user_id=$1 AND revoked_at IS NOT NULL)
 AND EXISTS (SELECT 1 FROM central_identity_closures WHERE closure_revision=2)
 AND EXISTS (SELECT 1 FROM central_identity_lifecycle_floors WHERE security_epoch=3)
 AND EXISTS (SELECT 1 FROM central_identity_lifecycle_inbox WHERE state='applied')
 AND EXISTS (SELECT 1 FROM gettok_native_grants WHERE id='migration-native-grant'
             AND user_id=$1 AND authority_epoch='migration-epoch' AND access_hash=repeat('b',64)
             AND refresh_hash=repeat('c',64) AND revoked_at IS NULL)
 AND EXISTS (SELECT 1 FROM gettok_native_payment_receipts WHERE producer_namespace='migration-producer'
             AND message_id='migration-receipt' AND body_digest=repeat('d',64)
             AND body=convert_to('{"fixture":true}','UTF8') AND disposition='received')`, userID).Scan(&ok))
				} else {
					require.NoError(t, db.QueryRowContext(ctx, `
SELECT protocol_conversion = '{"fixture":true}'::jsonb FROM usage_logs WHERE id=$1`, usageID).Scan(&ok))
				}
				require.True(t, ok, "published side's security or upstream diagnostic state survives")
				if tc.hasCentral {
					assertGetTokMigrationNativePurchases(t, ctx, db)
				}
				var gotVersion, gotHash string
				require.NoError(t, db.QueryRowContext(ctx, "SELECT version, hash FROM atlas_schema_revisions").Scan(&gotVersion, &gotHash))
				require.Equal(t, atlasVersion, gotVersion)
				require.Equal(t, atlasHash, gotHash)
			}
		})
	}
}

// seedGetTokMigrationPayments adds existing financial rows to the exact product
// history before either upstream monetary migration can run. It reuses the
// scenario's account and unlabeled plan, adds an explicitly labeled plan and
// settled/refunded orders, and returns their preservation snapshot. The legacy
// schema and absence of new currency settings are checked before seeding so
// the test cannot silently move its financial data past the migration boundary.
func seedGetTokMigrationPayments(t *testing.T, ctx context.Context, db *sql.DB, userID, planID int64) (int64, string) {
	t.Helper()
	var legacy bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT
NOT EXISTS (SELECT 1 FROM settings WHERE key IN ('PAYMENT_BASE_CURRENCY','PAYMENT_EXCHANGE_RATES'))
AND 8 = (SELECT count(*) FROM information_schema.columns WHERE table_schema='public'
 AND ((table_name='payment_orders' AND column_name IN ('amount','pay_amount','fee_fixed','fee_rate_amount','fee_amount','refund_amount'))
   OR (table_name='subscription_plans' AND column_name IN ('price','original_price')))
 AND numeric_scale=2)`).Scan(&legacy))
	require.True(t, legacy, "financial fixtures must precede the currency and precision migrations")
	_, err := db.ExecContext(ctx, `UPDATE subscription_plans SET currency='', original_price=12.75,
created_at='2026-10-01T00:00:00Z', updated_at='2026-10-01T00:01:00Z' WHERE id=$1`, planID)
	require.NoError(t, err)
	var labeledPlanID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO subscription_plans
(name,price,original_price,currency,group_ids,group_rate_multipliers,created_at,updated_at)
VALUES ('explicit-currency-fixture',99.95,110.25,'CNY','[]'::jsonb,'{}'::jsonb,
'2026-10-01T00:00:00Z','2026-10-01T00:01:00Z') RETURNING id`).Scan(&labeledPlanID))
	_, err = db.ExecContext(ctx, `INSERT INTO settings (key,value,updated_at)
VALUES ('SUBSCRIPTION_USD_TO_CNY_RATE',' +7.25e0 ','2026-10-01T00:01:00Z')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO payment_orders
(user_id,user_email,amount,pay_amount,fee_rate,fee_fixed,fee_rate_amount,fee_amount,refund_amount,
order_type,plan_id,plan_snapshot,payment_type,payment_trade_no,out_trade_no,status,
expires_at,paid_at,completed_at,refund_at,created_at,updated_at)
VALUES
($1,'upstream-fixture@example.test',12.55,12.95,1.2,0.25,0.15,0.40,0,
'balance',NULL,NULL,'fixture','migration-wallet-provider','migration-wallet-order','COMPLETED',
'2026-10-01T01:00:00Z','2026-10-01T00:01:00Z','2026-10-01T00:02:00Z',NULL,'2026-10-01T00:00:00Z','2026-10-01T00:02:00Z'),
($1,'upstream-fixture@example.test',9.50,68.88,0,0,0,0,68.88,
'subscription',$2,'{"name":"fixture","price":9.50,"currency":""}'::jsonb,
'fixture','migration-subscription-provider','migration-subscription-order','REFUNDED',
'2026-10-01T01:00:00Z','2026-10-01T00:01:00Z','2026-10-01T00:02:00Z','2026-10-01T00:03:00Z','2026-10-01T00:00:00Z','2026-10-01T00:03:00Z')`, userID, planID)
	require.NoError(t, err)
	var snapshot string
	require.NoError(t, db.QueryRowContext(ctx, gettokMigrationPaymentSnapshotSQL, userID, planID, labeledPlanID).Scan(&snapshot))
	return labeledPlanID, snapshot
}

// seedGetTokMigrationNativePurchases adds one-time purchases checked out before the unpublished
// native migrations: one still waiting for payment for days and one already expired. They prove
// the new columns arrive empty on existing rows and that the upgrade note's query finds only the
// abandoned live purchase, which no provider transaction can release automatically. They belong
// to their own payer so the scenario's payment snapshot stays exactly as seeded.
func seedGetTokMigrationNativePurchases(t *testing.T, ctx context.Context, db *sql.DB, planID int64) {
	t.Helper()
	var userID int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users (email, password_hash, balance)
VALUES ('native-purchases@example.test', 'fixture-hash', 0) RETURNING id`).Scan(&userID))
	for _, purchase := range []struct{ id, state string }{{"migration-one-time-pending", "pending"}, {"migration-one-time-expired", "expired"}} {
		var orderID int64
		require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO payment_orders
(user_id,user_email,amount,pay_amount,order_type,plan_id,payment_type,payment_trade_no,out_trade_no,status,expires_at,created_at,updated_at)
VALUES ($1,'native-purchases@example.test',10,10,'subscription',$2,'native','',$3,'PENDING',
'2026-10-02T00:00:00Z','2026-10-01T00:00:00Z','2026-10-01T00:00:00Z') RETURNING id`, userID, planID, purchase.id+"-order").Scan(&orderID))
		_, err := db.ExecContext(ctx, `INSERT INTO gettok_native_purchases
(id,user_id,order_id,plan_id,request_key,financial_scope,scope,offer,terms,expected_minor_units,allowance_usd,state,created_at,updated_at)
VALUES ($1,$2,$3,$4,$5,'migration-manual-scope','{"provider":"nowpayments"}'::jsonb,'{"profile":"one_time"}'::jsonb,'{}'::jsonb,
'1000',10,$6,'2026-10-01T00:00:00Z','2026-10-01T00:00:00Z')`, purchase.id, userID, orderID, planID, "native:"+purchase.id, purchase.state)
		require.NoError(t, err)
	}
}

// assertGetTokMigrationNativePurchases checks the seeded purchases after every upgrade replay.
func assertGetTokMigrationNativePurchases(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	var unchanged bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) = 2 FROM gettok_native_purchases
WHERE id IN ('migration-one-time-pending','migration-one-time-expired') AND checkout_transaction_ref IS NULL
AND renews_purchase_id IS NULL AND state = CASE id WHEN 'migration-one-time-pending' THEN 'pending' ELSE 'expired' END`).Scan(&unchanged))
	require.True(t, unchanged, "existing one-time purchases keep their state and gain no provider transaction or renewal link")
	// The one-off query from the migration 335 upgrade note.
	rows, err := db.QueryContext(ctx, `SELECT p.id, p.user_id, p.state, p.created_at FROM gettok_native_purchases p
WHERE p.offer->>'profile' = 'one_time' AND p.checkout_transaction_ref IS NULL
  AND p.state IN ('pending', 'unknown', 'held') AND p.created_at < NOW() - INTERVAL '2 days'
  AND NOT EXISTS (SELECT 1 FROM gettok_native_paid_cycles c WHERE c.purchase_id = p.id)
ORDER BY p.created_at`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var listed []string
	for rows.Next() {
		var id, state string
		var user int64
		var created time.Time
		require.NoError(t, rows.Scan(&id, &user, &state, &created))
		listed = append(listed, id)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []string{"migration-one-time-pending"}, listed, "the upgrade note lists only abandoned live purchases")
}

// newGetTokMigrationDatabase owns a separate disposable database on the
// package's real PostgreSQL fixture. Cleanup closes its pool before dropping
// the database, even if a migration or seed assertion fails.
func newGetTokMigrationDatabase(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	name := fmt.Sprintf("gettok_upgrade_%d", time.Now().UnixNano())
	_, err := integrationDB.ExecContext(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, dropErr := integrationDB.ExecContext(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		require.NoError(t, dropErr)
	})
	dsn, err := url.Parse(integrationDSN)
	require.NoError(t, err)
	dsn.Path = "/" + name
	db, err := sql.Open("postgres", dsn.String())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db
}

// gettokMigrationHistory copies exact SQL bytes except the named missing
// suffix. Callers provide complete filenames to omit, and the runner receives
// every retained file under its original name without changing SQL content.
func gettokMigrationHistory(t *testing.T, omit []string) fstest.MapFS {
	t.Helper()
	omitted := make(map[string]bool, len(omit))
	for _, name := range omit {
		omitted[name] = true
	}
	names, err := fs.Glob(migrations.FS, "*.sql")
	require.NoError(t, err)
	history := fstest.MapFS{}
	for _, name := range names {
		if omitted[name] {
			continue
		}
		content, readErr := migrations.FS.ReadFile(name)
		require.NoError(t, readErr)
		history[name] = &fstest.MapFile{Data: content}
	}
	return history
}

// assertGetTokMigrationLedger checks every embedded migration's exact
// trimmed-content checksum, including both sides of the shared numeric
// prefixes. Re-entry must neither rerun SQL nor replace the old checksums.
func assertGetTokMigrationLedger(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	rows, err := db.QueryContext(ctx, "SELECT filename, checksum FROM schema_migrations")
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	actual := map[string]string{}
	for rows.Next() {
		var name, checksum string
		require.NoError(t, rows.Scan(&name, &checksum))
		actual[name] = checksum
	}
	require.NoError(t, rows.Err())
	names, err := fs.Glob(migrations.FS, "*.sql")
	require.NoError(t, err)
	expected := map[string]string{}
	for _, name := range names {
		content, readErr := migrations.FS.ReadFile(name)
		require.NoError(t, readErr)
		trimmed := strings.TrimSpace(string(content))
		if trimmed != "" {
			expected[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(trimmed)))
		}
	}
	require.Equal(t, expected, actual)
}

// seedGetTokMigrationIdentity writes representative durable Identity records
// directly into the historical schema, including a revoked session and an
// applied inbox receipt. The fixture is not a login or authority simulation.
func seedGetTokMigrationIdentity(ctx context.Context, db *sql.DB, userID int64) error {
	// The existing account ID and durable ownership marker must not be replaced.
	if _, err := db.ExecContext(ctx, `UPDATE users SET central_managed=true WHERE id=$1`, userID); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO central_identity_bindings (local_user_id, authority_incarnation, account_id, issuer, subject, status_evidence)
VALUES ($1, 'fixture-authority', '11111111-1111-1111-1111-111111111111', 'https://example.test', 'fixture-subject', '{}'::jsonb)`, userID); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO central_identity_sessions (token_hash, local_user_id, session_evidence, created_at, expires_at, revoked_at)
VALUES (repeat('a',64), $1, '{}'::jsonb, now(), now()+interval '5 minutes', now())`, userID); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `
INSERT INTO central_identity_closures (authority_incarnation, account_id, closure_revision, participant_generation, manifest_version)
VALUES ('fixture-authority', '22222222-2222-2222-2222-222222222222', 2, 1, 1);
INSERT INTO central_identity_lifecycle_floors (authority_incarnation, account_id, consumer_id, account_revision, security_epoch, attachment_generation)
VALUES ('fixture-authority', '11111111-1111-1111-1111-111111111111', 'gettok', 2, 3, 1);
INSERT INTO central_identity_lifecycle_inbox (authority_incarnation, event_id, account_id, event_evidence, state, applied_at)
VALUES ('fixture-authority', '33333333-3333-3333-3333-333333333333', '11111111-1111-1111-1111-111111111111', '{}'::jsonb, 'applied', now())`)
	return err
}
