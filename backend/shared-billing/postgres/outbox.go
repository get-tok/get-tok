package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	sharedbilling "github.com/get-tok/get-tok/backend/shared-billing"
)

const (
	maxClaimBatchSize = 500
	maxOutboxPayload  = 1 << 20
)

var (
	ErrPayloadConflict                           = errors.New("sharedbilling postgres: event ID already exists with a different payload")
	_                  sharedbilling.OutboxStore = (*Store)(nil)
)

// Store persists shared billing usage events in the host application's PostgreSQL database.
type Store struct {
	db *sql.DB
}

// NewStore binds the outbox adapter to a host-managed PostgreSQL pool.
// The adapter never opens, migrates, or closes the database.
func NewStore(db *sql.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("sharedbilling postgres: database is required")
	}
	return &Store{db: db}, nil
}

// InsertTx inserts one immutable event in the caller's completion transaction.
// A replay with the same event ID and payload is accepted; a conflicting payload
// fails the caller's transaction instead of silently overwriting the first event.
func (s *Store) InsertTx(ctx context.Context, tx *sql.Tx, event sharedbilling.UsageEvent) error {
	if s == nil || s.db == nil {
		return errors.New("sharedbilling postgres: database is unavailable")
	}
	if tx == nil {
		return errors.New("sharedbilling postgres: transaction is required")
	}
	if err := event.Validate(); err != nil {
		return err
	}
	// Normalize the durable event timestamp so equivalent instants serialized
	// from different worker time zones retain the same immutable fingerprint.
	event.Timestamp = event.Timestamp.UTC()
	payload, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("sharedbilling postgres: encode usage event: %w", err)
	}
	if len(payload) > maxOutboxPayload {
		return fmt.Errorf("sharedbilling postgres: usage event exceeds %d bytes", maxOutboxPayload)
	}
	sum := sha256.Sum256(payload)
	fingerprint := hex.EncodeToString(sum[:])

	var id int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO shared_billing_usage_outbox (
			event_id, payload, payload_fingerprint, status, attempts, next_attempt_at
		)
		VALUES ($1, $2::jsonb, $3, 'pending', 0, NOW())
		ON CONFLICT (event_id) DO NOTHING
		RETURNING id
	`, event.EventID, string(payload), fingerprint).Scan(&id)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("sharedbilling postgres: insert usage outbox event: %w", err)
	}

	var existingFingerprint string
	if err := tx.QueryRowContext(ctx, `
		SELECT payload_fingerprint
		FROM shared_billing_usage_outbox
		WHERE event_id = $1
	`, event.EventID).Scan(&existingFingerprint); err != nil {
		return fmt.Errorf("sharedbilling postgres: read existing usage outbox event: %w", err)
	}
	if existingFingerprint != fingerprint {
		return fmt.Errorf("%w: %s", ErrPayloadConflict, event.EventID)
	}
	return nil
}

// Claim atomically leases the next bounded batch. Attempts is incremented in
// the same statement and acts as a fencing token: stale workers cannot update
// a row after a newer lease has been issued.
func (s *Store) Claim(ctx context.Context, limit int, lease time.Duration) ([]sharedbilling.OutboxItem, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("sharedbilling postgres: database is unavailable")
	}
	if limit <= 0 {
		return nil, errors.New("sharedbilling postgres: claim limit must be positive")
	}
	if limit > maxClaimBatchSize {
		limit = maxClaimBatchSize
	}
	if lease <= 0 {
		return nil, errors.New("sharedbilling postgres: lease duration must be positive")
	}
	leaseMicros := lease.Microseconds()
	if leaseMicros <= 0 {
		leaseMicros = 1
	}

	rows, err := s.db.QueryContext(ctx, `
		WITH candidates AS (
			SELECT id
			FROM shared_billing_usage_outbox
			WHERE (
				status IN ('pending', 'retry')
				AND next_attempt_at <= NOW()
			) OR (
				status = 'in_progress'
				AND (lease_until IS NULL OR lease_until <= NOW())
			)
			ORDER BY next_attempt_at ASC, id ASC
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE shared_billing_usage_outbox AS outbox
		SET
			status = 'in_progress',
			attempts = outbox.attempts + 1,
			lease_until = NOW() + ($2 * INTERVAL '1 microsecond'),
			updated_at = NOW()
		FROM candidates
		WHERE outbox.id = candidates.id
		RETURNING outbox.id, outbox.event_id, outbox.payload, outbox.attempts, outbox.created_at, NOW()
	`, limit, leaseMicros)
	if err != nil {
		return nil, fmt.Errorf("sharedbilling postgres: claim usage outbox: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]sharedbilling.OutboxItem, 0, limit)
	for rows.Next() {
		var id int64
		var eventID string
		var payload []byte
		var attempts int
		var createdAt, claimedAt time.Time
		if err := rows.Scan(&id, &eventID, &payload, &attempts, &createdAt, &claimedAt); err != nil {
			return nil, fmt.Errorf("sharedbilling postgres: scan claimed usage outbox: %w", err)
		}
		item := sharedbilling.OutboxItem{
			ID:        strconv.FormatInt(id, 10),
			Attempts:  attempts,
			CreatedAt: createdAt,
			ClaimedAt: claimedAt,
		}
		if err := json.Unmarshal(payload, &item.Event); err != nil || item.Event.EventID != eventID {
			// Keep the row leased and let the dispatcher move this malformed
			// payload to held. Returning an empty event preserves batch progress.
			item.Event = sharedbilling.UsageEvent{}
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("sharedbilling postgres: iterate claimed usage outbox: %w", err)
	}
	return items, nil
}

// MarkDispatchStarted durably records that the external mutation may now be sent.
// Expired dispatch_started rows are intentionally never reclaimed automatically.
func (s *Store) MarkDispatchStarted(ctx context.Context, item sharedbilling.OutboxItem, lease time.Duration) error {
	if lease <= 0 {
		return errors.New("sharedbilling postgres: dispatch lease duration must be positive")
	}
	leaseMicros := lease.Microseconds()
	if leaseMicros <= 0 {
		leaseMicros = 1
	}
	return s.updateLease(ctx, item, `
		UPDATE shared_billing_usage_outbox
		SET status = 'dispatch_started', lease_until = NOW() + ($3 * INTERVAL '1 microsecond'), updated_at = NOW()
		WHERE id = $1 AND status = 'in_progress' AND attempts = $2
	`, []any{leaseMicros})
}

// MarkDelivered acknowledges only the exact dispatch attempt returned by Claim.
func (s *Store) MarkDelivered(ctx context.Context, item sharedbilling.OutboxItem) error {
	return s.updateLease(ctx, item, `
		UPDATE shared_billing_usage_outbox
		SET status = 'delivered', delivered_at = NOW(), lease_until = NULL,
		    last_error = NULL, updated_at = NOW()
		WHERE id = $1 AND status = 'dispatch_started' AND attempts = $2
	`, nil)
}

// ScheduleRetry releases the exact lease and schedules a bounded retry.
func (s *Store) ScheduleRetry(ctx context.Context, item sharedbilling.OutboxItem, delay time.Duration, reason string) error {
	if delay < 0 {
		return errors.New("sharedbilling postgres: retry delay cannot be negative")
	}
	return s.updateLease(ctx, item, `
		UPDATE shared_billing_usage_outbox
		SET status = 'retry',
		    next_attempt_at = NOW() + ($3 * INTERVAL '1 microsecond'),
		    lease_until = NULL, last_error = $4, updated_at = NOW()
		WHERE id = $1 AND status = 'dispatch_started' AND attempts = $2
	`, []any{delay.Microseconds(), truncateReason(reason)})
}

// MarkHeld moves a permanent or exhausted event out of automatic delivery.
func (s *Store) MarkHeld(ctx context.Context, item sharedbilling.OutboxItem, reason string) error {
	return s.updateLease(ctx, item, `
		UPDATE shared_billing_usage_outbox
		SET status = 'held', lease_until = NULL, last_error = $3, updated_at = NOW()
		WHERE id = $1 AND status IN ('in_progress', 'dispatch_started') AND attempts = $2
	`, []any{truncateReason(reason)})
}

func (s *Store) updateLease(ctx context.Context, item sharedbilling.OutboxItem, query string, extra []any) error {
	if s == nil || s.db == nil {
		return errors.New("sharedbilling postgres: database is unavailable")
	}
	id, err := strconv.ParseInt(item.ID, 10, 64)
	if err != nil || id <= 0 || item.Attempts <= 0 {
		return errors.New("sharedbilling postgres: invalid outbox lease identity")
	}
	args := []any{id, item.Attempts}
	args = append(args, extra...)
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("sharedbilling postgres: update usage outbox lease: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("sharedbilling postgres: read usage outbox update result: %w", err)
	}
	if affected == 0 {
		return sharedbilling.ErrOutboxLeaseLost
	}
	return nil
}

// truncateReason keeps the stored diagnostic within the migration's 512-character column.
func truncateReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) <= 512 {
		return reason
	}
	return string([]rune(reason)[:512])
}
