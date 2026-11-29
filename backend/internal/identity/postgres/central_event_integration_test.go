//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// central_event_integration_test.go checks durable event receipt and admission
// ordering against actual migrated PostgreSQL. These tests use explicit status
// facts at the public application port; the separate native broker scenario
// qualifies provider and wire delivery without replacing these transaction checks.

// centralEventTestStatus adapts one controlled observation barrier to the public authority port.
type centralEventTestStatus func(context.Context, identity.CentralAccountReference) (identity.CentralStatusEvidence, error)

// centralEventReceiptRecord retains independently queried receipt facts for exact replay comparison.
type centralEventReceiptRecord struct {
	state    string         // stored completion or conflict state
	evidence string         // original canonical JSONB transition facts
	received time.Time      // first durable receipt time
	applied  sql.NullTime   // optional first completion time
	failure  sql.NullString // retained fixed repair category
}

// GetAccountStatus delegates to the declared test observation without granting additional authority.
func (read centralEventTestStatus) GetAccountStatus(ctx context.Context, account identity.CentralAccountReference) (identity.CentralStatusEvidence, error) {
	return read(ctx, account)
}

// centralEventFor creates one exact transition using the test's existing account facts.
// Occurrence is explicitly millisecond history, while the independently supplied
// current observation retains its own source window and policy validation.
func centralEventFor(input identity.CentralLoginCompletion, eventID string) identity.CentralAccountEvent {
	return identity.CentralAccountEvent{
		EventID: eventID, Contract: identity.CentralEventContract, Version: identity.CentralEventVersion,
		Account: input.Status.Account, ConsumerID: input.Status.ConsumerID, Kind: identity.CentralEventEligibility,
		Revision: input.Status.Revision, SecurityEpoch: input.Status.SecurityEpoch, AttachmentGeneration: input.Status.AttachmentGeneration,
		OccurredAt: input.Status.ObservedAt.UTC().Truncate(time.Millisecond),
	}
}

// readCentralEventReceipt observes the exact retained row without participating in its writes.
// A missing row fails the test, and nullable completion remains distinct from
// an applied receipt so an unsuccessful transaction cannot appear settled.
func readCentralEventReceipt(t *testing.T, ctx context.Context, db *sql.DB, event identity.CentralAccountEvent) centralEventReceiptRecord {
	t.Helper()
	var result centralEventReceiptRecord
	require.NoError(t, db.QueryRowContext(ctx, `SELECT state,event_evidence::text,received_at,applied_at,last_failure
 FROM central_identity_lifecycle_inbox WHERE authority_incarnation=$1 AND event_id=$2`,
		event.Account.AuthorityIncarnation, event.EventID).Scan(&result.state, &result.evidence, &result.received, &result.applied, &result.failure))
	return result
}

// TestCentralEventFloorPrecedesLocalOwnership retains a transition before the
// first local binding. Old admission must create nothing, while a genuinely
// covering observation can register one owner without losing the durable floor.
func TestCentralEventFloorPrecedesLocalOwnership(t *testing.T) {
	store, db, now := centralStoreFixture(t)
	ctx := t.Context()
	input := centralCompletion(now, "019a7012-7a17-7000-8000-000000000010", "event-unbound@example.invalid", "event-unbound-session")
	event := centralEventFor(input, "019a7012-7a17-7000-8000-000000000011")
	event.Revision, event.SecurityEpoch, event.AttachmentGeneration = 9_007_199_254_740_993, 2, 3
	applied, err := store.ReceiveAccountEvent(ctx, event)
	require.NoError(t, err)
	require.False(t, applied)
	_, err = store.CompleteLogin(ctx, input)
	require.ErrorIs(t, err, identity.ErrCentralEvidenceStale)
	var users int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&users))
	require.Zero(t, users)
	current := input.Status
	current.Revision, current.SecurityEpoch, current.AttachmentGeneration = event.Revision+2, event.SecurityEpoch, event.AttachmentGeneration
	require.NoError(t, store.CompleteAccountEvent(ctx, event, current))
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&users))
	require.Zero(t, users, "reconciling an unbound event must not create local ownership")
	receipt := readCentralEventReceipt(t, ctx, db, event)
	require.Equal(t, "applied", receipt.state)
	require.True(t, receipt.applied.Valid)
	newer := input
	newer.Status = current
	newer.Session.SecurityEpoch, newer.Session.AttachmentGeneration = current.SecurityEpoch, current.AttachmentGeneration
	newer.Session.Digest = identity.CentralSecretDigest("event-covering-session")
	commit, err := store.CompleteLogin(ctx, newer)
	require.NoError(t, err)
	require.True(t, commit.Created)
	require.Equal(t, float64(17), commit.User.Balance)
	require.Equal(t, "user", commit.User.Role)
	_, err = store.CompleteLogin(ctx, input)
	require.ErrorIs(t, err, identity.ErrCentralEvidenceStale)
	var revision, generation uint64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT account_revision,attachment_generation
 FROM central_identity_lifecycle_floors WHERE authority_incarnation=$1 AND account_id=$2`,
		event.Account.AuthorityIncarnation, event.Account.AccountID).Scan(&revision, &generation))
	require.Equal(t, event.Revision, revision)
	require.Equal(t, event.AttachmentGeneration, generation)
}

// TestCentralEventProjectionPreservesOriginalSessionAndReceipt applies a real
// persisted denial after a live session was issued. Exact replay changes no
// receipt time or proof, and conflicting event identity remains observable.
func TestCentralEventProjectionPreservesOriginalSessionAndReceipt(t *testing.T) {
	store, db, now := centralStoreFixture(t)
	ctx := t.Context()
	input := centralCompletion(now, "019a7012-7a17-7000-8000-000000000020", "event-owner@example.invalid", "event-owner-session")
	commit, err := store.CompleteLogin(ctx, input)
	require.NoError(t, err)
	original, err := store.ReadSession(ctx, commit.Session.Digest)
	require.NoError(t, err)
	event := centralEventFor(input, "019a7012-7a17-7000-8000-000000000021")
	event.Revision, event.SecurityEpoch = 17, 2
	applied, err := store.ReceiveAccountEvent(ctx, event)
	require.NoError(t, err)
	require.False(t, applied)
	_, _, _, err = store.PublishAndRead(ctx, original.Digest, input.Status)
	require.ErrorIs(t, err, identity.ErrCentralEvidenceStale)
	require.ErrorIs(t, store.RecordAccountStatus(ctx, input.Status), identity.ErrCentralEvidenceStale)
	current := input.Status
	current.Revision, current.SecurityEpoch = event.Revision, event.SecurityEpoch
	current.Eligibility, current.AuthenticationCutoff = identity.CentralEligibilitySuspended, now
	require.NoError(t, store.CompleteAccountEvent(ctx, event, current))
	receipt := readCentralEventReceipt(t, ctx, db, event)
	require.Equal(t, "applied", receipt.state)
	replayed, err := store.ReadSession(ctx, original.Digest)
	require.NoError(t, err)
	require.Equal(t, original, replayed, "account delivery must not rewrite issued session facts")
	session, status, user, err := store.PublishAndRead(ctx, original.Digest, current)
	require.NoError(t, err)
	require.ErrorIs(t, identity.AuthorizeCentralSession(input.Policy, session, status, now, now, identity.CentralAccessOrdinary), identity.ErrCentralAccountInactive)
	require.Equal(t, commit.User.ID, user.ID)
	require.Equal(t, float64(17), user.Balance)
	require.Equal(t, "user", user.Role)
	applied, err = store.ReceiveAccountEvent(ctx, event)
	require.NoError(t, err)
	require.True(t, applied)
	require.Equal(t, receipt, readCentralEventReceipt(t, ctx, db, event))
	conflict := event
	conflict.Revision++
	_, err = store.ReceiveAccountEvent(ctx, conflict)
	require.ErrorIs(t, err, identity.ErrCentralConflict)
	refused := readCentralEventReceipt(t, ctx, db, event)
	require.Equal(t, "conflict", refused.state)
	require.Equal(t, "conflict", refused.failure.String)
	require.Equal(t, receipt.evidence, refused.evidence)
	require.Equal(t, receipt.received, refused.received)
	require.Equal(t, receipt.applied, refused.applied)
	_, err = store.ReceiveAccountEvent(ctx, event)
	require.ErrorIs(t, err, identity.ErrCentralConflict)
}

// TestCentralEventConcurrentStatusCannotPassNewerFloor pauses the public status
// read after its receipt committed. A second real transaction raises the floor;
// the resumed older response must remain pending without publishing stale facts.
func TestCentralEventConcurrentStatusCannotPassNewerFloor(t *testing.T) {
	store, db, now := centralStoreFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	var work sync.WaitGroup
	defer func() { cancel(); work.Wait() }()
	input := centralCompletion(now, "019a7012-7a17-7000-8000-000000000030", "event-race@example.invalid", "event-race-session")
	commit, err := store.CompleteLogin(ctx, input)
	require.NoError(t, err)
	first := centralEventFor(input, "019a7012-7a17-7000-8000-000000000031")
	first.Revision, first.SecurityEpoch = 3, 2
	oldStatus := input.Status
	oldStatus.Revision, oldStatus.SecurityEpoch = first.Revision, first.SecurityEpoch
	entered, release := make(chan struct{}), make(chan struct{})
	authority := centralEventTestStatus(func(call context.Context, _ identity.CentralAccountReference) (identity.CentralStatusEvidence, error) {
		close(entered)
		select {
		case <-release:
			return oldStatus, nil
		case <-call.Done():
			return identity.CentralStatusEvidence{}, identity.ErrCentralUnavailable
		}
	})
	consumer, err := identity.NewCentralEventConsumer(authority, store, input.Policy, func() time.Time { return now })
	require.NoError(t, err)
	done := make(chan error, 1)
	work.Go(func() { done <- consumer.ConsumeAccountEvent(ctx, first) })
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the actual application did not reach its status boundary")
	}
	require.Equal(t, "pending", readCentralEventReceipt(t, ctx, db, first).state)
	second := first
	second.EventID = "019a7012-7a17-7000-8000-000000000032"
	second.Revision, second.SecurityEpoch = 8, 3
	applied, err := store.ReceiveAccountEvent(ctx, second)
	require.NoError(t, err)
	require.False(t, applied)
	close(release)
	require.ErrorIs(t, receiveCentralStoreResult(ctx, done), identity.ErrCentralEvidenceStale)
	work.Wait()
	pending := readCentralEventReceipt(t, ctx, db, first)
	require.Equal(t, "pending", pending.state)
	require.False(t, pending.applied.Valid)
	require.Equal(t, "evidence-stale", pending.failure.String)
	var retained uint64
	require.NoError(t, db.QueryRowContext(ctx, "SELECT (status_evidence->>'Revision')::bigint FROM central_identity_bindings WHERE local_user_id=$1", commit.User.ID).Scan(&retained))
	require.Equal(t, input.Status.Revision, retained)
	current := oldStatus
	current.Revision, current.SecurityEpoch = second.Revision, second.SecurityEpoch
	current.Eligibility, current.AuthenticationCutoff = identity.CentralEligibilitySuspended, now
	retry, err := identity.NewCentralEventConsumer(centralEventTestStatus(func(context.Context, identity.CentralAccountReference) (identity.CentralStatusEvidence, error) {
		return current, nil
	}), store, input.Policy, func() time.Time { return now })
	require.NoError(t, err)
	require.NoError(t, retry.ConsumeAccountEvent(ctx, first))
	require.NoError(t, retry.ConsumeAccountEvent(ctx, second))
	require.Equal(t, "applied", readCentralEventReceipt(t, ctx, db, first).state)
	require.Equal(t, "applied", readCentralEventReceipt(t, ctx, db, second).state)
}

// TestCentralEventProjectionAndReceiptRollbackTogether refuses the final receipt
// write after projection began. Neither partial projection nor completion may
// survive, while the earlier independently committed floor still fences admission.
func TestCentralEventProjectionAndReceiptRollbackTogether(t *testing.T) {
	store, db, now := centralStoreFixture(t)
	ctx := t.Context()
	input := centralCompletion(now, "019a7012-7a17-7000-8000-000000000040", "event-rollback@example.invalid", "event-rollback-session")
	commit, err := store.CompleteLogin(ctx, input)
	require.NoError(t, err)
	event := centralEventFor(input, "019a7012-7a17-7000-8000-000000000041")
	event.Revision, event.SecurityEpoch = 2, 2
	_, err = store.ReceiveAccountEvent(ctx, event)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "ALTER TABLE central_identity_lifecycle_inbox ADD CONSTRAINT event_fixture_completion_guard CHECK (state <> 'applied')")
	require.NoError(t, err)
	current := input.Status
	current.Revision, current.SecurityEpoch, current.Eligibility = event.Revision, event.SecurityEpoch, identity.CentralEligibilitySuspended
	require.ErrorIs(t, store.CompleteAccountEvent(ctx, event, current), identity.ErrCentralUnavailable)
	var retained uint64
	require.NoError(t, db.QueryRowContext(ctx, "SELECT (status_evidence->>'Revision')::bigint FROM central_identity_bindings WHERE local_user_id=$1", commit.User.ID).Scan(&retained))
	require.Equal(t, input.Status.Revision, retained)
	pending := readCentralEventReceipt(t, ctx, db, event)
	require.Equal(t, "pending", pending.state)
	require.False(t, pending.applied.Valid)
	_, _, _, err = store.PublishAndRead(ctx, input.Session.Digest, input.Status)
	require.ErrorIs(t, err, identity.ErrCentralEvidenceStale)
	_, err = db.ExecContext(ctx, "ALTER TABLE central_identity_lifecycle_inbox DROP CONSTRAINT event_fixture_completion_guard")
	require.NoError(t, err)
	require.NoError(t, store.CompleteAccountEvent(ctx, event, current))
	require.Equal(t, "applied", readCentralEventReceipt(t, ctx, db, event).state)
}

// TestCentralEventAndFirstLoginHaveOneCommitOrder observes both account-lock
// orders with real PostgreSQL barriers. A received floor wins over later old
// admission, while an earlier login keeps its owner and immutable issued proof.
func TestCentralEventAndFirstLoginHaveOneCommitOrder(t *testing.T) {
	for _, eventFirst := range []bool{true, false} {
		name := "login-commits-first"
		if eventFirst {
			name = "event-commits-first"
		}
		t.Run(name, func(t *testing.T) {
			store, db, now := centralStoreFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			var work sync.WaitGroup
			defer func() { cancel(); work.Wait() }()
			input := centralCompletion(now, "019a7012-7a17-7000-8000-000000000050", "event-lock-order@example.invalid", "event-lock-order-session")
			event := centralEventFor(input, "019a7012-7a17-7000-8000-000000000051")
			event.Revision, event.SecurityEpoch = 4, 2
			holder, err := db.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = holder.Rollback() }()
			statement, insertion := "LOCK TABLE central_identity_sessions IN SHARE MODE", "INSERT INTO central_identity_sessions"
			if eventFirst {
				statement, insertion = "LOCK TABLE central_identity_lifecycle_inbox IN SHARE MODE", "INSERT INTO central_identity_lifecycle_inbox"
			}
			_, err = holder.ExecContext(ctx, statement)
			require.NoError(t, err)
			var blocker int
			require.NoError(t, holder.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&blocker))
			loginDone, eventDone := make(chan error, 1), make(chan error, 1)
			login := func() {
				_, err := store.CompleteLogin(ctx, input)
				loginDone <- err
			}
			delivery := func() {
				_, err := store.ReceiveAccountEvent(ctx, event)
				eventDone <- err
			}
			if eventFirst {
				work.Go(delivery)
			} else {
				work.Go(login)
			}
			firstPID := waitCentralStoreLock(t, ctx, db, blocker, insertion)
			if eventFirst {
				work.Go(login)
			} else {
				work.Go(delivery)
			}
			waitCentralStoreLock(t, ctx, db, firstPID, "pg_advisory_xact_lock")
			require.NoError(t, holder.Commit())
			require.NoError(t, receiveCentralStoreResult(ctx, eventDone))
			loginError := receiveCentralStoreResult(ctx, loginDone)
			work.Wait()
			var users int
			require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM users").Scan(&users))
			if eventFirst {
				require.True(t, errors.Is(loginError, identity.ErrCentralEvidenceStale))
				require.Zero(t, users)
				return
			}
			require.NoError(t, loginError)
			require.Equal(t, 1, users)
			issued, err := store.ReadSession(ctx, input.Session.Digest)
			require.NoError(t, err)
			require.Equal(t, input.Session.SecurityEpoch, issued.SecurityEpoch)
			require.Equal(t, input.Session.Admission, issued.Admission)
			require.Equal(t, input.Session.ExpiresAt, issued.ExpiresAt)
			_, _, _, err = store.PublishAndRead(ctx, issued.Digest, input.Status)
			require.ErrorIs(t, err, identity.ErrCentralEvidenceStale)
		})
	}
}
