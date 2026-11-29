package identity

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// central_closure_consumer_test.go verifies the durable commit and remote
// acknowledgement boundary without replacing its storage integration tests.
// Controlled ports expose ordering, malformed pages, lost acknowledgements and
// cancellation; virtual-time polling checks bounded work and shutdown ownership.
//
// Recording ports distinguish a successfully committed fence from an accepted
// remote report, allowing response loss to retain its original tuple without
// claiming distributed atomicity. The polling test uses the language's virtual
// time facility only for its owned timer and context deadlines; real PostgreSQL
// and native joined tests separately qualify physical locks, transactions and
// remote authority. Every asynchronous test operation has a completion channel
// and cancellation owner so test success cannot conceal unfinished work.

// centralClosureAuthorityStub supplies explicit pending and report outcomes for one test.
type centralClosureAuthorityStub struct {
	pending func(context.Context, string) (CentralClosurePage, error) // recipient-scoped page observation
	report  func(context.Context, CentralClosureReference) error      // exact repair acknowledgement attempt
}

// centralClosureStoreStub observes the durable persistence boundary before reporting.
type centralClosureStoreStub func(context.Context, CentralClosureReference) error

// ListPendingClosures delegates one bounded read to the owning test scenario.
func (s centralClosureAuthorityStub) ListPendingClosures(ctx context.Context, after string) (CentralClosurePage, error) {
	return s.pending(ctx, after)
}

// ReportRepairRequired delegates one exact unresolved-cleanup report to its test.
func (s centralClosureAuthorityStub) ReportRepairRequired(ctx context.Context, reference CentralClosureReference) error {
	return s.report(ctx, reference)
}

// RecordClosure exposes the local commit result independently of authority reporting.
func (s centralClosureStoreStub) RecordClosure(ctx context.Context, reference CentralClosureReference) error {
	return s(ctx, reference)
}

// centralClosureFixture builds an immutable recipient reference for core boundary tests.
func centralClosureFixture(account string) CentralClosureReference {
	return CentralClosureReference{Account: CentralAccountReference{AccountID: account, AuthorityIncarnation: "authority-test"}, ClosureRevision: 2, ParticipantGeneration: 1, ManifestVersion: CentralClosureManifestVersion}
}

// TestCentralClosureConsumerRetainsFenceAfterLostReport loses the first remote
// acknowledgement after local persistence succeeds. Retrying must retain the
// exact tuple and never report before the corresponding local commit completes.
func TestCentralClosureConsumerRetainsFenceAfterLostReport(t *testing.T) {
	reference := centralClosureFixture("account-one")
	var events []string
	reports := 0
	authority := centralClosureAuthorityStub{
		pending: func(context.Context, string) (CentralClosurePage, error) {
			return CentralClosurePage{Participants: []CentralClosureReference{reference}}, nil
		},
		report: func(_ context.Context, got CentralClosureReference) error {
			require.Equal(t, reference, got)
			events = append(events, "report")
			reports++
			if reports == 1 {
				return ErrCentralUnavailable
			}
			return nil
		},
	}
	store := centralClosureStoreStub(func(_ context.Context, got CentralClosureReference) error {
		require.Equal(t, reference, got)
		events = append(events, "commit")
		return nil
	})
	consumer, err := NewCentralClosureConsumer(authority, store, "authority-test")
	require.NoError(t, err)
	batch, err := consumer.ConsumePending(t.Context(), "")
	require.ErrorIs(t, err, ErrCentralUnavailable)
	require.Zero(t, batch.Processed)
	require.Empty(t, batch.NextAfterAccountID)
	batch, err = consumer.ConsumePending(t.Context(), "")
	require.NoError(t, err)
	require.Equal(t, 1, batch.Processed)
	require.Equal(t, []string{"commit", "report", "commit", "report"}, events)
}

// TestCentralClosureConsumerRejectsWholeInvalidPage puts malformed or foreign
// evidence after a valid participant. No local write or acknowledgement may
// occur until the entire page and its cursor relationship have been validated.
func TestCentralClosureConsumerRejectsWholeInvalidPage(t *testing.T) {
	first, second := centralClosureFixture("account-a"), centralClosureFixture("account-b")
	foreign := second
	foreign.Account.AuthorityIncarnation = "another-authority"
	unknown := second
	unknown.ManifestVersion = 2
	for _, row := range []struct {
		name  string             // rejected page relationship
		page  CentralClosurePage // complete remote page evidence
		after string             // previously consumed page cursor
	}{
		{"foreign second", CentralClosurePage{Participants: []CentralClosureReference{first, foreign}}, ""},
		{"unknown version", CentralClosurePage{Participants: []CentralClosureReference{first, unknown}}, ""},
		{"duplicate account", CentralClosurePage{Participants: []CentralClosureReference{first, first}}, ""},
		{"reversed order", CentralClosurePage{Participants: []CentralClosureReference{second, first}}, ""},
		{"cursor regression", CentralClosurePage{Participants: []CentralClosureReference{first}}, first.Account.AccountID},
		{"invented next page", CentralClosurePage{Participants: []CentralClosureReference{first}, NextAfterAccountID: first.Account.AccountID}, ""},
		{"oversized page", CentralClosurePage{Participants: make([]CentralClosureReference, CentralClosurePageLimit+1)}, ""},
	} {
		t.Run(row.name, func(t *testing.T) {
			writes, reports := 0, 0
			authority := centralClosureAuthorityStub{
				pending: func(context.Context, string) (CentralClosurePage, error) { return row.page, nil },
				report:  func(context.Context, CentralClosureReference) error { reports++; return nil },
			}
			consumer, err := NewCentralClosureConsumer(authority, centralClosureStoreStub(func(context.Context, CentralClosureReference) error { writes++; return nil }), "authority-test")
			require.NoError(t, err)
			_, err = consumer.ConsumePending(t.Context(), row.after)
			require.ErrorIs(t, err, ErrCentralEvidenceInvalid)
			require.Zero(t, writes)
			require.Zero(t, reports)
		})
	}
}

// TestCentralClosureConsumerDoesNotReportFailedOrCancelledCommit separates
// local persistence refusal from cancellation after a successful commit. Neither
// case may advance the cursor or attempt an upstream cleanup acknowledgement.
func TestCentralClosureConsumerDoesNotReportFailedOrCancelledCommit(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelled=%t", cancelled), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reports := 0
			authority := centralClosureAuthorityStub{
				pending: func(context.Context, string) (CentralClosurePage, error) {
					return CentralClosurePage{Participants: []CentralClosureReference{centralClosureFixture("account-one")}}, nil
				},
				report: func(context.Context, CentralClosureReference) error { reports++; return nil },
			}
			store := centralClosureStoreStub(func(context.Context, CentralClosureReference) error {
				if cancelled {
					cancel()
					return nil
				}
				return ErrCentralUnavailable
			})
			consumer, err := NewCentralClosureConsumer(authority, store, "authority-test")
			require.NoError(t, err)
			batch, err := consumer.ConsumePending(ctx, "")
			require.ErrorIs(t, err, ErrCentralUnavailable)
			require.Zero(t, batch.Processed)
			require.Empty(t, batch.NextAfterAccountID)
			require.Zero(t, reports)
		})
	}
}

// TestCentralClosureConsumerAdvancesOnlyCompletePages observes a full bounded
// batch followed by an empty page. Only accepted reports advance the cursor,
// and exhausting the sweep must return the next poll to its beginning.
func TestCentralClosureConsumerAdvancesOnlyCompletePages(t *testing.T) {
	page := CentralClosurePage{}
	for i := range CentralClosurePageLimit {
		page.Participants = append(page.Participants, centralClosureFixture(fmt.Sprintf("account-%02d", i)))
	}
	page.NextAfterAccountID = page.Participants[len(page.Participants)-1].Account.AccountID
	var cursors []string
	committed, reported := 0, 0
	authority := centralClosureAuthorityStub{
		pending: func(_ context.Context, after string) (CentralClosurePage, error) {
			cursors = append(cursors, after)
			if after == "" {
				return page, nil
			}
			return CentralClosurePage{}, nil
		},
		report: func(context.Context, CentralClosureReference) error { reported++; return nil },
	}
	consumer, err := NewCentralClosureConsumer(authority, centralClosureStoreStub(func(context.Context, CentralClosureReference) error { committed++; return nil }), "authority-test")
	require.NoError(t, err)
	batch, err := consumer.ConsumePending(t.Context(), "")
	require.NoError(t, err)
	require.Equal(t, CentralClosurePageLimit, batch.Processed)
	require.Equal(t, page.NextAfterAccountID, batch.NextAfterAccountID)
	last, err := consumer.ConsumePending(t.Context(), batch.NextAfterAccountID)
	require.NoError(t, err)
	require.Equal(t, CentralClosureBatch{}, last)
	require.Equal(t, CentralClosurePageLimit, committed)
	require.Equal(t, committed, reported)
	require.Equal(t, []string{"", page.NextAfterAccountID}, cursors)
}

// TestCentralClosurePollingBoundsWorkAndWaitsForCancellation holds the real
// application polling call inside its authority port. Virtual time verifies
// the page deadline and retry interval, then cancellation must release the loop.
func TestCentralClosurePollingBoundsWorkAndWaitsForCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var calls atomic.Int32
		failures := make(chan error, 1)
		authority := centralClosureAuthorityStub{
			pending: func(ctx context.Context, _ string) (CentralClosurePage, error) {
				calls.Add(1)
				<-ctx.Done()
				return CentralClosurePage{}, ErrCentralUnavailable
			},
			report: func(context.Context, CentralClosureReference) error { return ErrCentralEvidenceInvalid },
		}
		consumer, err := NewCentralClosureConsumer(authority, centralClosureStoreStub(func(context.Context, CentralClosureReference) error { return ErrCentralEvidenceInvalid }), "authority-test")
		require.NoError(t, err)
		done := make(chan struct{})
		go func() { defer close(done); consumer.Run(ctx, func(err error) { failures <- err }) }()
		synctest.Wait()
		require.EqualValues(t, 1, calls.Load())
		time.Sleep(centralClosurePageBudget)
		synctest.Wait()
		require.ErrorIs(t, <-failures, ErrCentralUnavailable)
		require.EqualValues(t, 1, calls.Load())
		time.Sleep(centralClosurePollInterval)
		synctest.Wait()
		require.EqualValues(t, 2, calls.Load())
		cancel()
		<-done
		require.Empty(t, failures, "shutdown cancellation must not report another service failure")
	})
}
