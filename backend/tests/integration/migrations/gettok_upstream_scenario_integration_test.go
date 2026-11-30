//go:build integration

package migrations_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/require"

	postgresinfra "github.com/TokenFlux/TokenRouter/internal/infra/postgres"
	"github.com/TokenFlux/TokenRouter/migrations"
)

// gettok_upstream_scenario_integration_test.go exercises both published SQL
// histories against the real embedded migration runner. The common history
// has byte-identical files in both pinned revisions; only the named suffix
// migrations differ. Disposable databases preserve their existing ledger and
// representative product data before the merged history is applied twice.

var (
	// gettokIdentityMigrations names the three immutable published product files
	// omitted when constructing the upstream-only database history for upgrade tests.
	gettokIdentityMigrations = []string{
		"317_central_identity_sessions.sql",
		"318_central_identity_closures.sql",
		"319_central_identity_lifecycle_inbox.sql",
	}
	// gettokUpstreamMigrations names the four independent upstream suffix files
	// omitted when reconstructing the published GetTok database history before upgrade.
	gettokUpstreamMigrations = []string{
		"317_usage_protocol_conversion.sql",
		"318_ops_error_logs_client_status_code.sql",
		"319_ops_error_log_status_fallback.sql",
		"320_drop_pricing_config_free_openai_fast.sql",
	}
)

// TestGetTokUpstreamMigrationHistories validates clean installation, upgrade
// from each pinned history, and replay. The old ledgers and original local
// business identifiers must survive while the missing side becomes available.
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
		{"gettok", gettokUpstreamMigrations, true},
		{"upstream", gettokIdentityMigrations, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newGetTokMigrationDatabase(t)
			require.NoError(t, postgresinfra.ApplyMigrations(ctx, db, gettokMigrationHistory(t, tc.omit)))
			var atlasVersion, atlasHash string
			require.NoError(t, db.QueryRowContext(ctx, "SELECT version, hash FROM atlas_schema_revisions").Scan(&atlasVersion, &atlasHash))
			var userID, keyID, providerID, planID, subscriptionID, usageID int64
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

			// Only the product history has central tables before upgrade. Seed
			// committed security fences, binding, revoked session and receipt.
			if tc.hasCentral {
				require.NoError(t, seedGetTokMigrationIdentity(ctx, db, userID))
			} else {
				_, err := db.ExecContext(ctx, `UPDATE usage_logs SET protocol_conversion = '{"fixture":true}'::jsonb WHERE id = $1`, usageID)
				require.NoError(t, err)
			}

			for range 2 {
				require.NoError(t, postgresinfra.ApplyMigrations(ctx, db, migrations.FS))
				assertGetTokMigrationLedger(t, ctx, db)
				var ok bool
				require.NoError(t, db.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM users WHERE id=$1 AND balance=12.5 AND central_managed=$5)
 AND EXISTS (SELECT 1 FROM api_keys WHERE id=$2 AND user_id=$1 AND key='fixture-key')
 AND EXISTS (SELECT 1 FROM user_subscriptions WHERE id=$3 AND user_id=$1 AND daily_usage_usd=0.25)
 AND EXISTS (SELECT 1 FROM usage_logs WHERE id=$4 AND user_id=$1 AND api_key_id=$2
              AND input_tokens=123 AND actual_cost=0.25)
`, userID, keyID, subscriptionID, usageID, tc.hasCentral).Scan(&ok))
				require.True(t, ok, "local identifiers, balance, key, subscription and usage survive")
				if tc.hasCentral {
					require.NoError(t, db.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM central_identity_bindings WHERE local_user_id=$1 AND subject='fixture-subject')
 AND EXISTS (SELECT 1 FROM central_identity_sessions WHERE local_user_id=$1 AND revoked_at IS NOT NULL)
 AND EXISTS (SELECT 1 FROM central_identity_closures WHERE closure_revision=2)
 AND EXISTS (SELECT 1 FROM central_identity_lifecycle_floors WHERE security_epoch=3)
 AND EXISTS (SELECT 1 FROM central_identity_lifecycle_inbox WHERE state='applied')`, userID).Scan(&ok))
				} else {
					require.NoError(t, db.QueryRowContext(ctx, `
SELECT protocol_conversion = '{"fixture":true}'::jsonb FROM usage_logs WHERE id=$1`, usageID).Scan(&ok))
				}
				require.True(t, ok, "published side's security or upstream diagnostic state survives")
				var gotVersion, gotHash string
				require.NoError(t, db.QueryRowContext(ctx, "SELECT version, hash FROM atlas_schema_revisions").Scan(&gotVersion, &gotHash))
				require.Equal(t, atlasVersion, gotVersion)
				require.Equal(t, atlasHash, gotHash)
			}
		})
	}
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
