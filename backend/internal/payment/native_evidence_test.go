package payment

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// simulatedOneTimeEvidence returns a valid one-time completion whose source profile is the SDK's simulated sandbox collection.
func simulatedOneTimeEvidence(scope NativePaymentScope) (*NativeEvidenceEnvelope, NativePaymentExpectation) {
	quote := NativeMoney{Currency: "USD", MinorUnits: "1000"}
	offer := NativeOffer{
		ApplicationID: "gettok", OfferID: "one-time-v1", Version: "1", PolicyVersion: "q4a-1", Profile: "one_time", Currency: "USD",
		Lines: []NativeOfferLine{}, FixedQuote: &NativeFixedQuote{QuoteID: "quote-1", BenefitSlotID: "native_allowance", Amount: quote},
	}
	message := &NativeEvidenceEnvelope{
		EnvelopeVersion: 1, SchemaVersion: 1, Scope: scope, Revision: 1, Kind: "complete",
		MessageID: strings.Repeat("a", 64), Flags: []string{}, Adjustments: []json.RawMessage{},
	}
	message.Aggregate.Type, message.Aggregate.ID = "transaction", "6180314270"
	source := NativeEvidenceSource{
		Kind: "authenticated_api", ReceiptID: "receipt-1", RepresentationDigest: strings.Repeat("b", 64),
		DecoderVersion: "nowpayments-direct-synthetic-v1", APIProfile: "nowpayments-direct-sandbox-simulated-v1",
	}
	message.Completion = &NativeCompletion{
		FactID: "fact-1", Scope: scope, TransactionRef: "6180314270", IntentID: "intent-1", BuyerID: "42",
		Classification: "one_time", Offer: offer, Total: quote, Lines: []NativeCompletionLine{}, Source: source,
	}
	return message, NativePaymentExpectation{UserID: 42, Offer: offer, ExpectedMinorUnits: "1000", SDKIntentID: "intent-1"}
}

// TestNativeSimulatedCollectionNeedsExplicitSandboxOptIn keeps a sandbox-simulated receipt,
// which no crypto paid for, from granting on the payment host's flag alone. Only the
// NOWPayments sandbox with GetTok's own opt-in admits it; real profiles are unaffected.
func TestNativeSimulatedCollectionNeedsExplicitSandboxOptIn(t *testing.T) {
	sandbox := NativePaymentScope{ApplicationID: "gettok", Provider: "nowpayments", PaymentAccountID: "merchant", Environment: "sandbox"}
	accepted := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	message, expected := simulatedOneTimeEvidence(sandbox)
	if _, err := ValidateNativeOneTimeCycle(message, expected, "purchase-1", accepted, time.Time{}); !errors.Is(err, ErrNativeEvidenceHeld) {
		t.Fatalf("simulated collection granted without opt-in: %v", err)
	}
	expected.SimulatedCollection = true
	if cycle, err := ValidateNativeOneTimeCycle(message, expected, "purchase-1", accepted, time.Time{}); err != nil || !cycle.StartsAt.Equal(accepted) {
		t.Fatalf("opted-in sandbox evaluation refused simulated collection: %+v %v", cycle, err)
	}
	for name, change := range map[string]func(*NativeEvidenceEnvelope){
		"production": func(m *NativeEvidenceEnvelope) { m.Scope.Environment = "production"; m.Completion.Scope = m.Scope },
		"paddle":     func(m *NativeEvidenceEnvelope) { m.Scope.Provider = "paddle"; m.Completion.Scope = m.Scope },
	} {
		changed, _ := simulatedOneTimeEvidence(sandbox)
		change(changed)
		if _, ok := nativeCompletionFor(changed, expected); ok {
			t.Fatalf("%s scope admitted simulated collection", name)
		}
	}
	real, _ := simulatedOneTimeEvidence(sandbox)
	real.Completion.Source.APIProfile = "nowpayments-direct-quoted-v1"
	expected.SimulatedCollection = false
	if !NativeSimulatedCollection(message.Completion.Source) || NativeSimulatedCollection(real.Completion.Source) {
		t.Fatal("simulated profile detection is wrong")
	}
	if _, ok := nativeCompletionFor(real, expected); !ok {
		t.Fatal("a real collection profile was held by the simulation gate")
	}
}

// TestNativeOneTimeCycleProductionScopes checks which production scope may grant a one-time
// period. A real NOWPayments production collection grants, while the same evidence in a
// production Paddle scope or with an unknown environment is held, and a sandbox-simulated
// collection stays held in production even when the expectation opts in.
func TestNativeOneTimeCycleProductionScopes(t *testing.T) {
	production := NativePaymentScope{ApplicationID: "gettok", Provider: "nowpayments", PaymentAccountID: "nowpayments-production", Environment: "production"}
	accepted := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	paid, expected := simulatedOneTimeEvidence(production)
	paid.Completion.Source.APIProfile = "nowpayments-direct-quoted-v1"
	if cycle, err := ValidateNativeOneTimeCycle(paid, expected, "purchase-1", accepted, time.Time{}); err != nil || !cycle.StartsAt.Equal(accepted) {
		t.Fatalf("production NOWPayments collection refused: %+v %v", cycle, err)
	}
	for name, change := range map[string]func(*NativeEvidenceEnvelope){
		"production paddle":   func(m *NativeEvidenceEnvelope) { m.Scope.Provider = "paddle"; m.Completion.Scope = m.Scope },
		"unknown environment": func(m *NativeEvidenceEnvelope) { m.Scope.Environment = "live"; m.Completion.Scope = m.Scope },
	} {
		changed, _ := simulatedOneTimeEvidence(production)
		changed.Completion.Source.APIProfile = "nowpayments-direct-quoted-v1"
		change(changed)
		if _, err := ValidateNativeOneTimeCycle(changed, expected, "purchase-1", accepted, time.Time{}); !errors.Is(err, ErrNativeEvidenceHeld) {
			t.Fatalf("%s one-time collection was not held: %v", name, err)
		}
	}
	simulated, opted := simulatedOneTimeEvidence(production)
	opted.SimulatedCollection = true
	if _, err := ValidateNativeOneTimeCycle(simulated, opted, "purchase-1", accepted, time.Time{}); !errors.Is(err, ErrNativeEvidenceHeld) {
		t.Fatalf("production granted a sandbox-simulated collection: %v", err)
	}
}

// TestNativePaidMonthAfterKeepsTheChainAnchor walks a chain of advance renewals that starts on
// January 31. Each period ends on the 31st or the month's last day, never drifting to the 28th,
// and an anchor that the period's start does not follow neither shortens nor stretches it.
func TestNativePaidMonthAfterKeepsTheChainAnchor(t *testing.T) {
	anchor := time.Date(2027, time.January, 31, 10, 30, 0, 0, time.UTC)
	start := anchor
	for _, want := range []time.Time{
		time.Date(2027, time.February, 28, 10, 30, 0, 0, time.UTC),
		time.Date(2027, time.March, 31, 10, 30, 0, 0, time.UTC),
		time.Date(2027, time.April, 30, 10, 30, 0, 0, time.UTC),
		time.Date(2027, time.May, 31, 10, 30, 0, 0, time.UTC),
	} {
		end := nativePaidMonthAfter(anchor, start)
		if !end.Equal(want) {
			t.Fatalf("period from %s ends %s, want %s", start, end, want)
		}
		start = end
	}
	// A period that does not continue a chain counts from its own start.
	if end := nativePaidMonthAfter(time.Time{}, time.Date(2027, time.February, 28, 9, 0, 0, 0, time.UTC)); !end.Equal(time.Date(2027, time.March, 28, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("unchained period ends %s", end)
	}
	if end := nativePaidMonthAfter(time.Date(2027, time.December, 31, 0, 0, 0, 0, time.UTC), time.Date(2028, time.January, 31, 0, 0, 0, 0, time.UTC)); !end.Equal(time.Date(2028, time.February, 29, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("leap-year period ends %s", end)
	}
	// An anchor that does not fit the period never shortens it below one calendar month.
	if end := nativePaidMonthAfter(time.Date(2027, time.March, 3, 0, 0, 0, 0, time.UTC), time.Date(2027, time.March, 31, 0, 0, 0, 0, time.UTC)); !end.Equal(time.Date(2027, time.April, 30, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("misaligned anchor period ends %s", end)
	}
	// Nor does it lengthen one: a start off the anchor's monthly schedule pays one month from that start.
	if end := nativePaidMonthAfter(anchor, time.Date(2027, time.March, 15, 10, 30, 0, 0, time.UTC)); !end.Equal(time.Date(2027, time.April, 15, 10, 30, 0, 0, time.UTC)) {
		t.Fatalf("off-schedule start stretched the period to %s", end)
	}
}
