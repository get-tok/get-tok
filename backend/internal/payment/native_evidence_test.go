package payment

import (
	"crypto/sha256"
	"encoding/hex"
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

// paddleTaxedCycleEvidence returns a valid monthly completion for a 6.00 USD plan whose one
// paid line carries the given split and paid total.
func paddleTaxedCycleEvidence(split *NativeLineBreakdown, paid string) (*NativeEvidenceEnvelope, NativePaymentExpectation) {
	scope := NativePaymentScope{ApplicationID: "gettok", Provider: "paddle", PaymentAccountID: "merchant", Environment: "sandbox"}
	offer := NativeOffer{
		ApplicationID: "gettok", OfferID: "lite-v1", Version: "1", PolicyVersion: "q4a-1", Profile: "monthly", Currency: "USD",
		Lines: []NativeOfferLine{{ProviderPriceRef: "pri_01j00000000000000000000001", BenefitSlotID: "native_allowance", Quantity: 1}},
	}
	message := &NativeEvidenceEnvelope{
		EnvelopeVersion: 1, SchemaVersion: 1, Scope: scope, Revision: 1, Kind: "complete",
		MessageID: strings.Repeat("a", 64), Flags: []string{}, Adjustments: []json.RawMessage{},
	}
	message.Aggregate.Type, message.Aggregate.ID = "transaction", "txn_01j00000000000000000000001"
	total := NativeMoney{Currency: "USD", MinorUnits: paid}
	message.Completion = &NativeCompletion{
		FactID: "fact-1", Scope: scope, TransactionRef: message.Aggregate.ID, IntentID: "intent-1", BuyerID: "42",
		SubscriptionBasisID: "binding-1", ProviderSubscriptionRef: "sub_01j00000000000000000000001", Classification: "initial",
		Offer: offer, Total: total, Source: NativeEvidenceSource{
			Kind: "verified_webhook", ReceiptID: "receipt-1", RepresentationDigest: strings.Repeat("b", 64),
			DecoderVersion: "paddle-supported-profile/4", APIProfile: "paddle-billing-api-1",
		},
		Lines: []NativeCompletionLine{{
			ProviderLineRef: "txnitm_01j00000000000000000000001", BenefitSlotID: "native_allowance", Amount: total, Breakdown: split, Quantity: 1,
			Period: &NativePaidInterval{StartsAt: "2026-12-12T10:00:00.123456Z", EndsAt: "2027-01-12T10:00:00.123456Z"},
		}},
	}
	return message, NativePaymentExpectation{UserID: 42, Offer: offer, ExpectedMinorUnits: "600", SDKIntentID: "intent-1"}
}

// usd builds a test split part.
func usd(minor string) NativeMoney { return NativeMoney{Currency: "USD", MinorUnits: minor} }

// TestNativeCycleChecksThePlanPriceBeforeTax grants a 6.00 plan for exactly one paid line
// whether Paddle added tax on top or kept it inside the price, and keeps every other money
// mismatch held. Only a decoder from before the split may omit it, and then only the exact
// price qualifies. The cycle identity ignores money, so a redelivered or recovered receipt
// names the same single cycle and grant.
func TestNativeCycleChecksThePlanPriceBeforeTax(t *testing.T) {
	split := func(subtotal, discount, tax string) *NativeLineBreakdown {
		return &NativeLineBreakdown{Subtotal: usd(subtotal), Discount: usd(discount), Tax: usd(tax)}
	}
	decoder := func(version string) func(*NativeEvidenceEnvelope) {
		return func(m *NativeEvidenceEnvelope) { m.Completion.Source.DecoderVersion = version }
	}
	granted := map[string]struct {
		split   *NativeLineBreakdown
		paid    string
		decoder string
	}{
		"tax on top":                {split("600", "0", "120"), "720", ""},
		"tax included":              {split("500", "0", "100"), "600", ""},
		"no tax":                    {split("600", "0", "0"), "600", ""},
		"splitless legacy decoder":  {nil, "600", "paddle-supported-profile/3"},
		"legacy decoder with split": {split("600", "0", "120"), "720", "paddle-supported-profile/1"},
	}
	var cycleID string
	for name, vector := range granted {
		message, expected := paddleTaxedCycleEvidence(vector.split, vector.paid)
		if vector.decoder != "" {
			decoder(vector.decoder)(message)
		}
		cycle, err := ValidateNativeCycle(message, expected)
		if err != nil {
			t.Fatalf("%s: paid plan held: %v", name, err)
		}
		if cycle.MinorUnits != vector.paid || (cycleID != "" && cycle.CycleID != cycleID) {
			t.Fatalf("%s: cycle %+v does not keep the collected total and one identity", name, cycle)
		}
		cycleID = cycle.CycleID
	}
	recovered, expected := paddleTaxedCycleEvidence(split("600", "0", "120"), "720")
	recovered.Revision, recovered.MessageID = 2, strings.Repeat("c", 64)
	recovered.Completion.Source.Kind, recovered.Completion.Source.ReceiptID = "authenticated_api", "receipt-2"
	if cycle, err := ValidateNativeCycle(recovered, expected); err != nil || cycle.CycleID != cycleID {
		t.Fatalf("recovered receipt did not name the same cycle: %+v %v", cycle, err)
	}
	euro := func(m *NativeEvidenceEnvelope) {
		m.Completion.Total.Currency = "EUR"
		m.Completion.Lines[0].Amount.Currency = "EUR"
	}
	// missing marks the vectors held as a missing split; every other one is an ordinary hold.
	for name, vector := range map[string]struct {
		split   *NativeLineBreakdown
		paid    string
		change  func(*NativeEvidenceEnvelope)
		missing bool
	}{
		"short inclusive payment":           {split: split("499", "0", "100"), paid: "599"},
		"cheaper price with tax on top":     {split: split("550", "0", "110"), paid: "660"},
		"dearer price":                      {split: split("700", "0", "0"), paid: "700"},
		"split missing from decoder 4":      {split: nil, paid: "600", missing: true},
		"split missing, unknown decoder":    {split: nil, paid: "600", change: decoder("synthetic-1"), missing: true},
		"split missing in another currency": {split: nil, paid: "600", change: euro},
		"legacy decoder with tax":           {split: nil, paid: "720", change: decoder("paddle-supported-profile/3")},
		"discount below the price":          {split: split("600", "100", "100"), paid: "600"},
		"discount hidden by tax":            {split: split("700", "100", "120"), paid: "720"},
		"discount beside a full price":      {split: split("600", "100", "120"), paid: "720"},
		"split not adding up":               {split: split("600", "0", "120"), paid: "700"},
		"split in another currency":         {split: &NativeLineBreakdown{Subtotal: usd("600"), Discount: usd("0"), Tax: NativeMoney{Currency: "EUR", MinorUnits: "120"}}, paid: "720"},
		"another currency":                  {split: split("600", "0", "120"), paid: "720", change: euro},
		"another price": {split: split("600", "0", "120"), paid: "720", change: func(m *NativeEvidenceEnvelope) {
			m.Completion.Offer.Lines = []NativeOfferLine{{ProviderPriceRef: "pri_01j00000000000000000000002", BenefitSlotID: "native_allowance", Quantity: 1}}
		}},
		"line short of the total": {split: split("600", "0", "120"), paid: "720", change: func(m *NativeEvidenceEnvelope) {
			m.Completion.Total.MinorUnits = "820"
		}},
	} {
		message, expected := paddleTaxedCycleEvidence(vector.split, vector.paid)
		if vector.change != nil {
			vector.change(message)
		}
		_, err := ValidateNativeCycle(message, expected)
		if !errors.Is(err, ErrNativeEvidenceHeld) {
			t.Fatalf("%s: mismatched money was granted: %v", name, err)
		}
		if errors.Is(err, ErrNativeEvidenceSplitMissing) != vector.missing {
			t.Fatalf("%s: held as %v, want split missing %t", name, err, vector.missing)
		}
	}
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

// TestNativePlanChangeFactStaysHeld pins the promise that keeps plan changes off by default: a
// plan_change completion, decoded from the exact bytes the SDK sends with its planChange and
// prorationTerms fields, is never granted as a paid cycle; only the plan change path, behind GetTok's
// own switch, may grant it. The same bytes as an initial payment still grant, so the hold comes from
// the classification and not from the new fields, and the decoded planChange keeps the SDK names.
func TestNativePlanChangeFactStaysHeld(t *testing.T) {
	encoded := func(value any) json.RawMessage {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	fields := func(value any) map[string]json.RawMessage {
		var out map[string]json.RawMessage
		if err := json.Unmarshal(encoded(value), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// encode adds the SDK 0.8 fields to the wire form; the Go types declare only planChange.
	encode := func(classification string) []byte {
		message, _ := paddleTaxedCycleEvidence(&NativeLineBreakdown{Subtotal: usd("600"), Discount: usd("0"), Tax: usd("120")}, "720")
		message.ProducerNamespace = "gettok-paddle"
		message.Completion.Source.DecoderVersion = "paddle-supported-profile/5"
		message.Completion.Classification = classification
		period := map[string]any{"startsAt": "2026-12-28T10:00:00.123456Z", "endsAt": "2027-01-12T10:00:00.123456Z"}
		line := fields(message.Completion.Lines[0])
		line["prorationTerms"] = encoded(map[string]any{"rate": "0.5", "period": period})
		completion := fields(message.Completion)
		completion["lines"] = encoded([]any{line})
		completion["planChange"] = encoded(map[string]any{
			"operationId": "operation-1", "sourceOffer": message.Completion.Offer, "rate": "0.5",
			"credit": map[string]any{
				"providerLineRef": "txnitm_credit", "benefitSlotId": "native_allowance",
				"amount": usd("-300"), "breakdown": map[string]any{"subtotal": usd("-250"), "discount": usd("0"), "tax": usd("-50")},
			},
		})
		envelope := fields(message)
		envelope["completion"] = encoded(completion)
		return encoded(envelope)
	}
	original, expected := paddleTaxedCycleEvidence(nil, "600")
	decode := func(raw []byte) *NativeEvidenceEnvelope {
		sum := sha256.Sum256(raw)
		message, err := DecodeNativeEvidence(raw, hex.EncodeToString(sum[:]), original.Scope, "gettok-paddle")
		if err != nil {
			t.Fatalf("SDK 0.8 bytes did not decode: %v", err)
		}
		return message
	}
	if _, err := ValidateNativeCycle(decode(encode("initial")), expected); err != nil {
		t.Fatalf("control initial payment held: %v", err)
	}
	change := decode(encode("plan_change"))
	if _, err := ValidateNativeCycle(change, expected); !errors.Is(err, ErrNativeEvidenceHeld) {
		t.Fatalf("plan change fact was granted: %v", err)
	}
	fact := change.Completion.PlanChange
	if fact == nil || fact.OperationID != "operation-1" || fact.Rate != "0.5" || !sameNativeOffer(fact.SourceOffer, expected.Offer) ||
		fact.Credit == nil || fact.Credit.ProviderLineRef != "txnitm_credit" || fact.Credit.Amount != usd("-300") ||
		fact.Credit.Breakdown == nil || fact.Credit.Breakdown.Tax != usd("-50") {
		t.Fatalf("planChange decoded as %+v", fact)
	}
}

// TestNativeOfferPlanRankIsPartOfTheSnapshot protects the payment host's complete-offer check. A
// snapshot without a rank must serialize exactly as before, so retained orders and catalogs keep
// matching, while a ranked snapshot carries its rank and matches only the same valid rank.
func TestNativeOfferPlanRankIsPartOfTheSnapshot(t *testing.T) {
	_, expected := paddleTaxedCycleEvidence(nil, "600")
	plain := expected.Offer
	encoded, err := json.Marshal(plain)
	if err != nil || strings.Contains(string(encoded), "planRank") {
		t.Fatalf("unranked offer encoded as %s, %v", encoded, err)
	}
	rank := func(value int64) *int64 { return &value }
	ranked := plain
	ranked.PlanRank = rank(2)
	encoded, err = json.Marshal(ranked)
	if err != nil || !strings.Contains(string(encoded), `"planRank":2`) {
		t.Fatalf("ranked offer encoded as %s, %v", encoded, err)
	}
	same := ranked
	same.PlanRank = rank(2)
	if !sameNativeOffer(plain, plain) || !sameNativeOffer(ranked, same) {
		t.Fatal("equal snapshots did not match")
	}
	other := ranked
	other.PlanRank = rank(3)
	if sameNativeOffer(plain, ranked) || sameNativeOffer(ranked, plain) || sameNativeOffer(ranked, other) {
		t.Fatal("snapshots with different ranks matched")
	}
	// A rank the SDK would refuse never matches, even itself, so catalog validation refuses it.
	for _, invalid := range []int64{-1, nativeMaxPlanRank + 1} {
		bad := plain
		bad.PlanRank = rank(invalid)
		if sameNativeOffer(bad, bad) {
			t.Fatalf("rank %d matched itself", invalid)
		}
	}
}
