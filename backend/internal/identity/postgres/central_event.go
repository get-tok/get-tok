package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// central_event.go persists ordinary lifecycle receipts and minimum account
// counters beside existing local identity ownership. The first transaction
// retains a floor even when no product user exists, preventing an older login
// from creating ownership after delivery. A later transaction merges an
// authenticated complete status and marks that exact receipt applied; network
// reconciliation occurs between those transactions under the application owner.
//
// Event receipt, login and closure acquire the same account advisory lock before
// any binding row. Existing session publication holds the binding before reading
// the floor, so a plain floor read adds no reverse lock dependency. Completed
// duplicates preserve receipt timestamps, while conflicting event identity is
// recorded without replacing the original payload. Floors contain no expiry or
// authentication claim and cannot reopen a terminally fenced account.

// centralEventBinding holds the optional local owner locked for event publication.
type centralEventBinding struct {
	userID int64  // existing local account identifier
	status []byte // stored complete authority observation
}

// ReceiveAccountEvent retains a new receipt and advances its account floor in
// one transaction before reconciliation starts. Existing exact completed
// receipts return true without changing timestamps or observations. Pending
// duplicates return false after verifying their durable floor still exists.
//
// The account lock serializes with first registration, and an existing binding
// lock orders floor publication against in-flight session refresh. Different
// contents under an existing event ID commit a conflict marker before returning
// an error. Neither a failed transaction nor an absent local binding creates a
// user, a new session, or an acknowledgement of incomplete reconciliation.
func (s *CentralSessionStore) ReceiveAccountEvent(ctx context.Context, event identity.CentralAccountEvent) (bool, error) {
	encoded, err := centralEventEvidence(event)
	if err != nil {
		return false, err
	}
	tx, err := s.client.Tx(ctx)
	if err != nil {
		return false, identity.ErrCentralUnavailable
	}
	// The receipt and floor remain one owned transaction. Every early refusal
	// rolls back both writes unless the explicit conflict path commits its marker.
	defer func() { _ = tx.Rollback() }()
	client := tx.Client()
	if err := centralLockAccount(ctx, client, event.Account); err != nil {
		return false, err
	}
	if _, err := centralLockEventBinding(ctx, client, event.Account); err != nil {
		return false, err
	}
	var state string
	var same bool
	err = centralScan(ctx, client, `SELECT state,event_evidence=$3::jsonb AND account_id=$4
 FROM central_identity_lifecycle_inbox WHERE authority_incarnation=$1 AND event_id=$2 FOR UPDATE`,
		[]any{event.Account.AuthorityIncarnation, event.EventID, encoded, event.Account.AccountID}, &state, &same)
	if err == nil {
		if !same || state == "conflict" {
			if err := centralConflictEvent(ctx, client, event); err != nil {
				return false, err
			}
			// The original payload remains intact. Commit only the conflict marker
			// so an operator can distinguish refused reuse from a transient read failure.
			if err := tx.Commit(); err != nil {
				return false, identity.ErrCentralUnavailable
			}
			return false, identity.ErrCentralConflict
		}
		if err := centralRequireEventReceiptFloor(ctx, client, event); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, identity.ErrCentralUnavailable
		}
		return state == "applied", nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, centralStoreError(err)
	}
	if _, err := client.ExecContext(ctx, `INSERT INTO central_identity_lifecycle_inbox
 (authority_incarnation,event_id,account_id,event_evidence) VALUES ($1,$2,$3,$4)`,
		event.Account.AuthorityIncarnation, event.EventID, event.Account.AccountID, encoded); err != nil {
		return false, centralStoreError(err)
	}
	var advanced bool
	err = centralScan(ctx, client, `INSERT INTO central_identity_lifecycle_floors
 (authority_incarnation,account_id,consumer_id,account_revision,security_epoch,attachment_generation)
 VALUES ($1,$2,$3,$4,$5,$6)
 ON CONFLICT (authority_incarnation,account_id) DO UPDATE SET
 account_revision=GREATEST(central_identity_lifecycle_floors.account_revision,EXCLUDED.account_revision),
 security_epoch=GREATEST(central_identity_lifecycle_floors.security_epoch,EXCLUDED.security_epoch),
 attachment_generation=GREATEST(central_identity_lifecycle_floors.attachment_generation,EXCLUDED.attachment_generation),
 updated_at=clock_timestamp()
 WHERE central_identity_lifecycle_floors.consumer_id=EXCLUDED.consumer_id RETURNING true`,
		[]any{
			event.Account.AuthorityIncarnation, event.Account.AccountID, event.ConsumerID,
			int64(event.Revision), int64(event.SecurityEpoch), int64(event.AttachmentGeneration),
		}, &advanced)
	if errors.Is(err, sql.ErrNoRows) {
		if err := centralConflictEvent(ctx, client, event); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, identity.ErrCentralUnavailable
		}
		return false, identity.ErrCentralConflict
	}
	if err != nil || !advanced {
		return false, identity.ErrCentralUnavailable
	}
	return false, centralStoreError(tx.Commit())
}

// CompleteAccountEvent applies a validated complete observation to the existing
// binding and completes its exact pending receipt atomically. It accepts an
// absent binding without creating a user because the earlier account floor
// already protects future ownership. Completed replay changes no timestamp.
//
// The application performs the status request outside this transaction. A
// concurrent delivery can therefore raise a floor before this method obtains
// the account lock; the incoming observation must cover that newer floor too.
// Binding publication preserves immutable sessions and rechecks the original
// source expiry after lock waits, so persistence cannot turn delay into a fresh
// status window or mark a contradictory response as complete.
func (s *CentralSessionStore) CompleteAccountEvent(ctx context.Context, event identity.CentralAccountEvent, status identity.CentralStatusEvidence) error {
	encoded, err := centralEventEvidence(event)
	if err != nil {
		return err
	}
	if status.Account != event.Account || status.ConsumerID != event.ConsumerID ||
		status.Revision < event.Revision || status.SecurityEpoch < event.SecurityEpoch || status.AttachmentGeneration < event.AttachmentGeneration {
		return identity.ErrCentralEvidenceInvalid
	}
	tx, err := s.client.Tx(ctx)
	if err != nil {
		return identity.ErrCentralUnavailable
	}
	// A failed merge or expired observation must not complete the receipt. The
	// previously committed minimum floor survives this independent transaction's rollback.
	defer func() { _ = tx.Rollback() }()
	client := tx.Client()
	if err := centralLockAccount(ctx, client, event.Account); err != nil {
		return err
	}
	binding, err := centralLockEventBinding(ctx, client, event.Account)
	if err != nil {
		return err
	}
	var state string
	var same bool
	if err := centralScan(ctx, client, `SELECT state,event_evidence=$3::jsonb AND account_id=$4
 FROM central_identity_lifecycle_inbox WHERE authority_incarnation=$1 AND event_id=$2 FOR UPDATE`,
		[]any{event.Account.AuthorityIncarnation, event.EventID, encoded, event.Account.AccountID}, &state, &same); err != nil {
		return centralStoreError(err)
	}
	if !same || state == "conflict" {
		return identity.ErrCentralConflict
	}
	if state == "applied" {
		return nil
	}
	if err := centralRequireEventReceiptFloor(ctx, client, event); err != nil {
		return err
	}
	if err := centralRequireEventFloor(ctx, client, status); err != nil {
		return err
	}
	if binding.userID != 0 {
		var current identity.CentralStatusEvidence
		if json.Unmarshal(binding.status, &current) != nil {
			return identity.ErrCentralEvidenceInvalid
		}
		merged, err := identity.MergeCentralStatus(current, status)
		if err != nil {
			return err
		}
		if err := centralPublish(ctx, client, binding.userID, merged); err != nil {
			return err
		}
	}
	// Waiting for persistence consumes the same source expiry. The event carries
	// no replacement lease and the current observation cannot renew human proof.
	if !s.now().Add(identity.CentralClockUncertainty).Before(status.ValidUntil) {
		return identity.ErrCentralEvidenceStale
	}
	if _, err := client.ExecContext(ctx, `UPDATE central_identity_lifecycle_inbox
 SET state='applied',applied_at=COALESCE(applied_at,clock_timestamp())
 WHERE authority_incarnation=$1 AND event_id=$2`, event.Account.AuthorityIncarnation, event.EventID); err != nil {
		return identity.ErrCentralUnavailable
	}
	return centralStoreError(tx.Commit())
}

// RecordAccountEventFailure stores a fixed refusal category on the same pending
// receipt. It preserves the first failure time and cannot clear floors, change
// event contents, or turn a cancelled reconciliation into completed delivery.
func (s *CentralSessionStore) RecordAccountEventFailure(ctx context.Context, event identity.CentralAccountEvent, failure string) error {
	encoded, err := centralEventEvidence(event)
	if err != nil {
		return err
	}
	if failure != "unavailable" && failure != "evidence-invalid" && failure != "evidence-stale" && failure != "conflict" {
		return identity.ErrCentralEvidenceInvalid
	}
	_, err = s.db.ExecContext(ctx, `UPDATE central_identity_lifecycle_inbox
 SET last_failure=$4,failed_at=COALESCE(failed_at,clock_timestamp())
 WHERE authority_incarnation=$1 AND event_id=$2 AND event_evidence=$3::jsonb AND state='pending'`,
		event.Account.AuthorityIncarnation, event.EventID, encoded, failure)
	return centralStoreError(err)
}

// centralEventEvidence validates structural facts and encodes one stable receipt.
// Authentication remains with the calling application and broker adapter; UTC
// normalization makes equivalent millisecond occurrences compare as one payload.
func centralEventEvidence(event identity.CentralAccountEvent) ([]byte, error) {
	if err := event.Validate(); err != nil {
		return nil, err
	}
	event.OccurredAt = event.OccurredAt.UTC()
	encoded, err := json.Marshal(event)
	if err != nil {
		return nil, identity.ErrCentralEvidenceInvalid
	}
	return encoded, nil
}

// centralLockEventBinding orders event publication against an existing session
// refresh without inventing a local owner. Callers hold the account advisory
// lock first; an absent binding is an ordinary successful result.
func centralLockEventBinding(ctx context.Context, query SQLExecutor, account identity.CentralAccountReference) (centralEventBinding, error) {
	var binding centralEventBinding
	err := centralScan(ctx, query, `SELECT local_user_id,status_evidence FROM central_identity_bindings
 WHERE authority_incarnation=$1 AND account_id=$2 FOR UPDATE`,
		[]any{account.AuthorityIncarnation, account.AccountID}, &binding.userID, &binding.status)
	if errors.Is(err, sql.ErrNoRows) {
		return binding, nil
	}
	return binding, centralStoreError(err)
}

// centralConflictEvent marks refused event identity without replacing its original facts.
// The caller retains transaction ownership and commits this marker explicitly
// before reporting conflict; any prior applied timestamp remains historical evidence.
func centralConflictEvent(ctx context.Context, query SQLExecutor, event identity.CentralAccountEvent) error {
	_, err := query.ExecContext(ctx, `UPDATE central_identity_lifecycle_inbox
 SET state='conflict',last_failure='conflict',failed_at=COALESCE(failed_at,clock_timestamp())
 WHERE authority_incarnation=$1 AND event_id=$2`, event.Account.AuthorityIncarnation, event.EventID)
	return centralStoreError(err)
}

// centralRequireEventReceiptFloor verifies that a retained receipt still has its
// atomic account floor. Missing durable state is refused instead of rebuilding
// a lower history from one duplicate and concealing a damaged restoration.
func centralRequireEventReceiptFloor(ctx context.Context, query SQLExecutor, event identity.CentralAccountEvent) error {
	var retained bool
	if err := centralScan(ctx, query, `SELECT consumer_id=$3 AND account_revision >= $4
 AND security_epoch >= $5 AND attachment_generation >= $6 FROM central_identity_lifecycle_floors
 WHERE authority_incarnation=$1 AND account_id=$2`,
		[]any{
			event.Account.AuthorityIncarnation, event.Account.AccountID, event.ConsumerID,
			int64(event.Revision), int64(event.SecurityEpoch), int64(event.AttachmentGeneration),
		}, &retained); err != nil || !retained {
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return centralStoreError(err)
		}
		return identity.ErrCentralEvidenceInvalid
	}
	return nil
}

// centralRequireEventFloor rejects observations older than any durably received
// transition. Callers hold the account or binding lock before this plain read;
// no floor row lock is acquired in the reverse direction, and missing rows mean
// this account has not yet received an ordinary event.
func centralRequireEventFloor(ctx context.Context, query SQLExecutor, status identity.CentralStatusEvidence) error {
	var consumerID string
	var revision, epoch, generation int64
	err := centralScan(ctx, query, `SELECT consumer_id,account_revision,security_epoch,attachment_generation
 FROM central_identity_lifecycle_floors WHERE authority_incarnation=$1 AND account_id=$2`,
		[]any{status.Account.AuthorityIncarnation, status.Account.AccountID}, &consumerID, &revision, &epoch, &generation)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return centralStoreError(err)
	}
	if consumerID != status.ConsumerID {
		return identity.ErrCentralEvidenceInvalid
	}
	if status.Revision < uint64(revision) || status.SecurityEpoch < uint64(epoch) || status.AttachmentGeneration < uint64(generation) {
		return identity.ErrCentralEvidenceStale
	}
	return nil
}
