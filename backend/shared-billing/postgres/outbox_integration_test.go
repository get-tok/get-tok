//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"

	sharedbilling "github.com/get-tok/get-tok/backend/shared-billing"
)

// outbox_integration_test.go exercises atomic completion participation and
// delivery recovery against PostgreSQL. Exact replay, conflicting payloads,
// preserved numeric quantities, lease fencing, and uncertain dispatch states
// are checked together so storage behavior remains consistent across transitions.

// TestPostgresOutboxInsertClaimRetryAndLeaseFencing commits and retries usage
// through a real database. It protects atomic rollback, exact evidence replay,
// numeric precision, and the separation between expired claims and uncertain sends.
func TestPostgresOutboxInsertClaimRetryAndLeaseFencing(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("SHARED_BILLING_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("SHARED_BILLING_TEST_POSTGRES_DSN is not configured")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(8)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), "DROP TABLE IF EXISTS shared_billing_usage_outbox")
		_ = db.Close()
	})
	if err := db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}

	migration, err := os.ReadFile("../../migrations/322_gettok_shared_billing_usage_outbox.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.SplitN(string(migration), "-- +goose Down", 2)[0]
	up = strings.TrimSpace(strings.TrimPrefix(up, "-- +goose Up"))
	if _, err := db.ExecContext(ctx, up); err != nil {
		t.Fatalf("apply shared billing outbox migration: %v", err)
	}

	store, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}

	// The outbox insert participates in the caller's transaction: rollback of
	// the completion transaction must also remove the pending usage event.
	rolledBack := integrationEvent("evt-postgres-rollback")
	rollbackTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InsertTx(ctx, rollbackTx, rolledBack); err != nil {
		_ = rollbackTx.Rollback()
		t.Fatal(err)
	}
	if err := rollbackTx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var rolledBackCount int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM shared_billing_usage_outbox WHERE event_id = $1", rolledBack.EventID).Scan(&rolledBackCount); err != nil {
		t.Fatal(err)
	}
	if rolledBackCount != 0 {
		t.Fatalf("rolled-back completion left %d outbox rows", rolledBackCount)
	}

	first := integrationEvent("evt-postgres-first")
	first.Properties["sequence"] = int64(9007199254740993)
	first.Properties["precise_quantity"] = json.Number("0.1234567890123456789")
	insertEventTx(t, ctx, db, store, first)

	// A replay with the exact immutable body is idempotent; a conflicting body
	// for the same event ID is rejected without changing the original payload.
	insertEventTx(t, ctx, db, store, first)
	conflict := first
	conflict.Properties = map[string]any{"input_tokens": 999}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InsertTx(ctx, tx, conflict); !errors.Is(err, ErrPayloadConflict) {
		_ = tx.Rollback()
		t.Fatalf("conflicting replay error = %v, want ErrPayloadConflict", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	claimed, err := store.Claim(ctx, 10, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(claimed) != 1 || claimed[0].Event.EventID != first.EventID || claimed[0].Attempts != 1 {
		t.Fatalf("unexpected first claim: %+v", claimed)
	}
	if claimed[0].Event.SchemaVersion != sharedbilling.UsageEventSchemaVersion {
		t.Fatalf("schema version = %d, want %d", claimed[0].Event.SchemaVersion, sharedbilling.UsageEventSchemaVersion)
	}
	if claimed[0].CreatedAt.IsZero() {
		t.Fatal("claimed outbox row did not include its creation timestamp")
	}
	if claimed[0].ClaimedAt.IsZero() || claimed[0].ClaimedAt.Before(claimed[0].CreatedAt) {
		t.Fatalf("claimed outbox row has invalid database claim timestamp: created=%s claimed=%s", claimed[0].CreatedAt, claimed[0].ClaimedAt)
	}
	if claimed[0].Event.ExternalCustomerID != first.ExternalCustomerID {
		t.Fatalf("external customer ID = %q, want %q", claimed[0].Event.ExternalCustomerID, first.ExternalCustomerID)
	}
	if got, ok := claimed[0].Event.Properties["input_tokens"].(json.Number); !ok || got != "10" {
		t.Fatalf("persisted usage properties = %#v, want input_tokens=10", claimed[0].Event.Properties)
	}
	if claimed[0].Event.Properties["sequence"] != json.Number("9007199254740993") ||
		claimed[0].Event.Properties["precise_quantity"] != json.Number("0.1234567890123456789") {
		t.Fatalf("claim rounded persisted meter quantities: %#v", claimed[0].Event.Properties)
	}
	if err := store.MarkDispatchStarted(ctx, claimed[0], time.Minute, 0); err != nil {
		t.Fatalf("mark dispatch started: %v", err)
	}
	if err := store.MarkDelivered(ctx, claimed[0]); err != nil {
		t.Fatalf("mark delivered: %v", err)
	}

	second := integrationEvent("evt-postgres-lease")
	insertEventTx(t, ctx, db, store, second)
	oldLease, err := store.Claim(ctx, 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(oldLease) != 1 || oldLease[0].Event.EventID != second.EventID {
		t.Fatalf("unexpected second claim: %+v", oldLease)
	}
	if _, err := db.ExecContext(ctx, "UPDATE shared_billing_usage_outbox SET lease_until = NOW() - INTERVAL '1 second' WHERE event_id = $1", second.EventID); err != nil {
		t.Fatal(err)
	}
	newLease, err := store.Claim(ctx, 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(newLease) != 1 || newLease[0].Attempts != oldLease[0].Attempts+1 {
		t.Fatalf("expired lease was not reclaimed with a new fence: old=%+v new=%+v", oldLease, newLease)
	}
	if err := store.MarkDispatchStarted(ctx, newLease[0], time.Minute, 0); err != nil {
		t.Fatalf("mark new dispatch started: %v", err)
	}
	if err := store.MarkDelivered(ctx, oldLease[0]); !errors.Is(err, sharedbilling.ErrOutboxLeaseLost) {
		t.Fatalf("stale worker update = %v, want ErrOutboxLeaseLost", err)
	}
	if err := store.ScheduleRetry(ctx, newLease[0], 0, "retry after lease recovery"); err != nil {
		t.Fatalf("schedule retry: %v", err)
	}
	retryLease, err := store.Claim(ctx, 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(retryLease) != 1 || retryLease[0].Attempts != newLease[0].Attempts+1 {
		t.Fatalf("retry row was not reclaimed: %+v", retryLease)
	}
	if err := store.MarkDispatchStarted(ctx, retryLease[0], time.Minute, 0); err != nil {
		t.Fatalf("mark retry dispatch started: %v", err)
	}
	if err := store.MarkHeld(ctx, retryLease[0], "integration test complete"); err != nil {
		t.Fatalf("mark held: %v", err)
	}

	// Once the dispatch marker is durable, an expired lease must not be
	// reclaimed automatically: the provider may have accepted the mutation
	// before a worker crash or lost acknowledgement.
	uncertain := integrationEvent("evt-postgres-dispatch-unknown")
	insertEventTx(t, ctx, db, store, uncertain)
	uncertainLease, err := store.Claim(ctx, 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(uncertainLease) != 1 || uncertainLease[0].Event.EventID != uncertain.EventID {
		t.Fatalf("unexpected uncertain-event claim: %+v", uncertainLease)
	}
	if err := store.MarkDispatchStarted(ctx, uncertainLease[0], time.Minute, 0); err != nil {
		t.Fatalf("mark uncertain dispatch started: %v", err)
	}
	if _, err := db.ExecContext(ctx, "UPDATE shared_billing_usage_outbox SET lease_until = NOW() - INTERVAL '1 second' WHERE event_id = $1", uncertain.EventID); err != nil {
		t.Fatal(err)
	}
	uncertainReclaim, err := store.Claim(ctx, 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(uncertainReclaim) != 0 {
		t.Fatalf("dispatch-started event was automatically reclaimed: %+v", uncertainReclaim)
	}
	if err := store.MarkHeld(ctx, uncertainLease[0], "integration test reconciled uncertain dispatch"); err != nil {
		t.Fatalf("hold uncertain dispatch: %v", err)
	}

	// A row held by another transaction must be skipped, not block the worker
	// or be returned alongside a concurrently claimed row.
	// Model time spent behind an earlier batch item without sleeping. Claim was
	// within the horizon, but admission must use the database's current evidence.
	expired := integrationEvent("evt-postgres-age-at-send")
	insertEventTx(t, ctx, db, store, expired)
	expiredLease, err := store.Claim(ctx, 1, time.Minute)
	if err != nil || len(expiredLease) != 1 {
		t.Fatalf("claim age fixture: %v %+v", err, expiredLease)
	}
	if _, err := db.ExecContext(ctx, "UPDATE shared_billing_usage_outbox SET created_at=NOW()-INTERVAL '2 hours' WHERE event_id=$1", expired.EventID); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDispatchStarted(ctx, expiredLease[0], time.Minute, time.Hour); !errors.Is(err, sharedbilling.ErrOutboxDeliveryExpired) {
		t.Fatalf("dispatch age recheck returned %v", err)
	}
	var expiredStatus string
	if err := db.QueryRowContext(ctx, "SELECT status FROM shared_billing_usage_outbox WHERE event_id=$1", expired.EventID).Scan(&expiredStatus); err != nil || expiredStatus != "held" {
		t.Fatalf("expired event status=%q error=%v", expiredStatus, err)
	}

	lockedFirst := integrationEvent("evt-postgres-skip-locked-first")
	lockedSecond := integrationEvent("evt-postgres-skip-locked-second")
	insertEventTx(t, ctx, db, store, lockedFirst)
	insertEventTx(t, ctx, db, store, lockedSecond)
	lockTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var lockedID int64
	if err := lockTx.QueryRowContext(ctx, `
		SELECT id
		FROM shared_billing_usage_outbox
		WHERE event_id IN ($1, $2)
		ORDER BY next_attempt_at, id
		LIMIT 1
		FOR UPDATE
	`, lockedFirst.EventID, lockedSecond.EventID).Scan(&lockedID); err != nil {
		_ = lockTx.Rollback()
		t.Fatal(err)
	}
	skippedClaim, err := store.Claim(ctx, 1, time.Minute)
	if err != nil {
		_ = lockTx.Rollback()
		t.Fatal(err)
	}
	if len(skippedClaim) != 1 || skippedClaim[0].ID == strconv.FormatInt(lockedID, 10) {
		_ = lockTx.Rollback()
		t.Fatalf("claim did not skip row locked by another transaction: locked=%d claimed=%+v", lockedID, skippedClaim)
	}
	if err := lockTx.Rollback(); err != nil {
		t.Fatal(err)
	}
	reclaimedClaim, err := store.Claim(ctx, 1, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(reclaimedClaim) != 1 || reclaimedClaim[0].ID != strconv.FormatInt(lockedID, 10) {
		t.Fatalf("released locked row was not claimable: locked=%d claimed=%+v", lockedID, reclaimedClaim)
	}
	if err := store.MarkHeld(ctx, skippedClaim[0], "skip locked integration complete"); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkHeld(ctx, reclaimedClaim[0], "skip locked integration complete"); err != nil {
		t.Fatal(err)
	}

	var delivered, held int
	// Hold an actual row lock across the horizon. Its blocked statement began
	// before expiry, so NOW() would be stale even inside a later SQL expression.
	lockAge := integrationEvent("evt-postgres-age-after-lock")
	insertEventTx(t, ctx, db, store, lockAge)
	lockLease, err := store.Claim(ctx, 1, time.Minute)
	if err != nil || len(lockLease) != 1 {
		t.Fatalf("claim lock-age fixture: %v %+v", err, lockLease)
	}
	ageTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ageTx.Rollback() }()
	if _, err := ageTx.ExecContext(ctx, "SELECT id FROM shared_billing_usage_outbox WHERE event_id=$1 FOR UPDATE", lockAge.EventID); err != nil {
		t.Fatal(err)
	}
	admitted := make(chan error, 1)
	go func() { admitted <- store.MarkDispatchStarted(ctx, lockLease[0], time.Minute, time.Hour) }()
	var statementStart time.Time
	deadline := time.Now().Add(2 * time.Second)
	for {
		err = db.QueryRowContext(ctx, `SELECT query_start FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '%WITH locked AS MATERIALIZED%' AND pid<>pg_backend_pid() LIMIT 1`).Scan(&statementStart)
		if err == nil {
			break
		}
		if !errors.Is(err, sql.ErrNoRows) || time.Now().After(deadline) {
			t.Fatalf("observe blocked dispatch: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := ageTx.ExecContext(ctx, "UPDATE shared_billing_usage_outbox SET created_at=$2::timestamptz-INTERVAL '1 hour'+INTERVAL '50 milliseconds' WHERE event_id=$1", lockAge.EventID, statementStart); err != nil {
		t.Fatal(err)
	}
	if _, err := ageTx.ExecContext(ctx, "SELECT pg_sleep(0.1)"); err != nil {
		t.Fatal(err)
	}
	if err := ageTx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-admitted; !errors.Is(err, sharedbilling.ErrOutboxDeliveryExpired) {
		t.Fatalf("post-lock dispatch age: %v", err)
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FILTER (WHERE status = 'delivered'), COUNT(*) FILTER (WHERE status = 'held') FROM shared_billing_usage_outbox").Scan(&delivered, &held); err != nil {
		t.Fatal(err)
	}
	if delivered != 1 || held != 6 {
		t.Fatalf("final states delivered=%d held=%d, want 1 delivered and 6 held", delivered, held)
	}
}

func insertEventTx(t *testing.T, ctx context.Context, db *sql.DB, store *Store, event sharedbilling.UsageEvent) {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InsertTx(ctx, tx, event); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func integrationEvent(id string) sharedbilling.UsageEvent {
	return sharedbilling.UsageEvent{
		SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            id,
		EventName:          "ai_tokens",
		ExternalCustomerID: "billing-user-42",
		Timestamp:          time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
		Source:             "integration-test",
		Properties:         map[string]any{"input_tokens": 10, "output_tokens": 5},
	}
}
