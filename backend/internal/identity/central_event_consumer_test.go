package identity

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

// central_event_consumer_test.go checks the ordinary delivery boundary through
// its public application ports. The tests distinguish receipt persistence from
// current status and completion, including replay after the old observation has
// expired; actual transaction and broker behavior have separate native witnesses.

// centralEventStoreProbe records application order without inventing persistence semantics.
type centralEventStoreProbe struct {
	trace       *[]string // ordered public port observations
	applied     bool      // previously committed receipt result
	receiveErr  error     // exact receipt refusal result
	completeErr error     // independently injected completion refusal
	failure     string    // fixed observable failure category
}

// centralEventAuthorityProbe supplies one bounded observation through the public status port.
type centralEventAuthorityProbe struct {
	trace  *[]string             // ordered public port observations
	status CentralStatusEvidence // explicit current account observation
	err    error                 // existing authority refusal category
}

// ReceiveAccountEvent records receipt admission before any observed remote call.
func (p *centralEventStoreProbe) ReceiveAccountEvent(context.Context, CentralAccountEvent) (bool, error) {
	*p.trace = append(*p.trace, "receive")
	return p.applied, p.receiveErr
}

// CompleteAccountEvent records projection completion after the observation has passed validation.
func (p *centralEventStoreProbe) CompleteAccountEvent(context.Context, CentralAccountEvent, CentralStatusEvidence) error {
	*p.trace = append(*p.trace, "complete")
	return p.completeErr
}

// RecordAccountEventFailure retains the exact public failure category for inspection.
func (p *centralEventStoreProbe) RecordAccountEventFailure(_ context.Context, _ CentralAccountEvent, failure string) error {
	*p.trace = append(*p.trace, "failure")
	p.failure = failure
	return nil
}

// GetAccountStatus records a real application port call and supplies its declared result.
func (p *centralEventAuthorityProbe) GetAccountStatus(context.Context, CentralAccountReference) (CentralStatusEvidence, error) {
	*p.trace = append(*p.trace, "status")
	return p.status, p.err
}

// centralEventFacts constructs an explicit non-contiguous transition and covering status.
// The event is old history while the observation window starts at the test's
// actual injected boundary, so accepting an occurrence as freshness would differ.
func centralEventFacts() (CentralConsumerPolicy, CentralAccountEvent, CentralStatusEvidence, time.Time) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	policy := CentralConsumerPolicy{ConsumerID: "gettok", AuthorityIncarnation: "event-authority-test", OrdinaryPolicyID: "gettok-ordinary-login", OrdinaryPolicyVersion: 1}
	event := CentralAccountEvent{
		EventID: "019a7012-7a17-7000-8000-000000000001", Contract: CentralEventContract, Version: CentralEventVersion,
		Account:    CentralAccountReference{AccountID: "019a7012-7a17-7000-8000-000000000002", AuthorityIncarnation: policy.AuthorityIncarnation},
		ConsumerID: policy.ConsumerID, Kind: CentralEventEligibility, Revision: 91, SecurityEpoch: 4, AttachmentGeneration: 3, OccurredAt: now.Add(-24 * time.Hour),
	}
	status := CentralStatusEvidence{
		Account: event.Account, ConsumerID: event.ConsumerID, Eligibility: CentralEligibilityActive,
		Revision: 103, SecurityEpoch: 4, AttachmentGeneration: 3, ObservedAt: now, ValidUntil: now.Add(CentralSourceLease),
	}
	return policy, event, status, now
}

// TestCentralEventReconcilesAfterReceiptAndSkipsAppliedReplay proves that an old
// non-contiguous event needs current status once. An applied duplicate after that
// source window expires must return without fetching or extending any observation.
func TestCentralEventReconcilesAfterReceiptAndSkipsAppliedReplay(t *testing.T) {
	policy, event, status, now := centralEventFacts()
	trace := []string{}
	store := &centralEventStoreProbe{trace: &trace}
	authority := &centralEventAuthorityProbe{trace: &trace, status: status}
	consumer, err := NewCentralEventConsumer(authority, store, policy, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if err := consumer.ConsumeAccountEvent(t.Context(), event); err != nil || !reflect.DeepEqual(trace, []string{"receive", "status", "complete"}) {
		t.Fatalf("receipt/status order changed: %v %v", trace, err)
	}
	store.applied = true
	now = now.Add(time.Hour)
	authority.err = ErrCentralUnavailable
	trace = nil
	if err := consumer.ConsumeAccountEvent(t.Context(), event); err != nil || !reflect.DeepEqual(trace, []string{"receive"}) {
		t.Fatalf("applied replay contacted status: %v %v", trace, err)
	}
}

// TestCentralEventRefusesUnknownScopeBeforeReceipt changes one admitted fact at
// a time. Every malformed or foreign message must fail before either local
// persistence or a remote authority call can create an observable side effect.
func TestCentralEventRefusesUnknownScopeBeforeReceipt(t *testing.T) {
	cases := []struct {
		name   string                     // rejected contract case name
		change func(*CentralAccountEvent) // one isolated invalid envelope field
	}{
		{"contract", func(e *CentralAccountEvent) { e.Contract = "other" }},
		{"version", func(e *CentralAccountEvent) { e.Version++ }},
		{"event identity", func(e *CentralAccountEvent) { e.EventID = "not-an-event" }},
		{"account identity", func(e *CentralAccountEvent) { e.Account.AccountID = "not-an-account" }},
		{"consumer", func(e *CentralAccountEvent) { e.ConsumerID = "other" }},
		{"incarnation", func(e *CentralAccountEvent) { e.Account.AuthorityIncarnation = "other" }},
		{"kind", func(e *CentralAccountEvent) { e.Kind = "future-event" }},
		{"zero revision", func(e *CentralAccountEvent) { e.Revision = 0 }},
		{"counter range", func(e *CentralAccountEvent) { e.SecurityEpoch = 1 << 63 }},
		{"missing occurrence", func(e *CentralAccountEvent) { e.OccurredAt = time.Time{} }},
		{"fractional occurrence", func(e *CentralAccountEvent) { e.OccurredAt = e.OccurredAt.Add(time.Nanosecond) }},
	}
	for _, row := range cases {
		t.Run(row.name, func(t *testing.T) {
			policy, event, status, now := centralEventFacts()
			row.change(&event)
			trace := []string{}
			store := &centralEventStoreProbe{trace: &trace}
			consumer, err := NewCentralEventConsumer(&centralEventAuthorityProbe{trace: &trace, status: status}, store, policy, func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			if err := consumer.ConsumeAccountEvent(t.Context(), event); !errors.Is(err, ErrCentralEvidenceInvalid) || len(trace) != 0 {
				t.Fatalf("invalid event crossed boundary: %v %v", trace, err)
			}
		})
	}
}

// TestCentralEventFailureRetainsUncompletedReceipt distinguishes authority failure,
// stale generation and a later store fence. Each refusal records a fixed reason
// without allowing the broker owner to treat the application call as complete.
func TestCentralEventFailureRetainsUncompletedReceipt(t *testing.T) {
	cases := []struct {
		name            string                       // distinct causal refusal case
		authorityError  error                        // remote refusal supplied by fixture
		completionError error                        // concurrent floor or transaction refusal
		change          func(*CentralStatusEvidence) // optional observation contradiction
		want            error                        // original public refusal category
		failure         string                       // retained static repair category
		wantTrace       []string                     // exact completed application boundary sequence
	}{
		{"authority unavailable", ErrCentralUnavailable, nil, nil, ErrCentralUnavailable, "unavailable", []string{"receive", "status", "failure"}},
		{"old generation", nil, nil, func(s *CentralStatusEvidence) { s.AttachmentGeneration-- }, ErrCentralEvidenceStale, "evidence-stale", []string{"receive", "status", "failure"}},
		{"expired observation", nil, nil, func(s *CentralStatusEvidence) { s.ValidUntil = s.ObservedAt.Add(CentralClockUncertainty) }, ErrCentralEvidenceStale, "evidence-stale", []string{"receive", "status", "failure"}},
		{"newer concurrent floor", nil, ErrCentralEvidenceStale, nil, ErrCentralEvidenceStale, "evidence-stale", []string{"receive", "status", "complete", "failure"}},
	}
	for _, row := range cases {
		t.Run(row.name, func(t *testing.T) {
			policy, event, status, now := centralEventFacts()
			if row.change != nil {
				row.change(&status)
			}
			trace := []string{}
			store := &centralEventStoreProbe{trace: &trace, completeErr: row.completionError}
			authority := &centralEventAuthorityProbe{trace: &trace, status: status, err: row.authorityError}
			consumer, err := NewCentralEventConsumer(authority, store, policy, func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			if err := consumer.ConsumeAccountEvent(t.Context(), event); !errors.Is(err, row.want) || store.failure != row.failure || !reflect.DeepEqual(trace, row.wantTrace) {
				t.Fatalf("incomplete receipt was lost: %v %q %v", trace, store.failure, err)
			}
		})
	}
}
