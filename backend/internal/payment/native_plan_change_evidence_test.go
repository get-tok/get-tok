package payment

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
)

// native_plan_change_evidence_test.go pins the money rules of an upgrade charge:
// which charge, credit and total amounts a 6.00 to 16.00 upgrade at rate 0.5 may
// carry, which facts are not this purchase's request, the exact extra allowance
// and which adjustments count as Paddle's proration credit rather than a refund.

// planChangeEvidence returns a plan_change fact upgrading a 6.00 plan with allowance 10
// to a 16.00 plan with allowance 30 at rate 0.5, with the given charge line, optional
// credit line and collected total, plus the expectation, source and target it needs.
func planChangeEvidence(charge *NativeLineBreakdown, amount string, credit *NativePlanChangeCredit, total string) (*NativeEvidenceEnvelope, NativePaymentExpectation, NativeCatalogOffer, NativeCatalogOffer) {
	message, expected := paddleTaxedCycleEvidence(charge, amount)
	source := NativeCatalogOffer{Offer: expected.Offer, ExpectedMinorUnits: "600", AllowanceUSD: 10}
	target := NativeCatalogOffer{Offer: expected.Offer, ExpectedMinorUnits: "1600", AllowanceUSD: 30}
	target.Offer.OfferID = "std-v1"
	target.Offer.Lines = []NativeOfferLine{{ProviderPriceRef: "pri_01j00000000000000000000002", BenefitSlotID: "native_allowance", Quantity: 1}}
	fact := message.Completion
	fact.Classification, fact.Offer, fact.Total = "plan_change", target.Offer, usd(total)
	fact.Lines[0].Period = &NativePaidInterval{StartsAt: "2026-12-27T10:00:00.123456Z", EndsAt: "2027-01-12T10:00:00.123456Z"}
	fact.PlanChange = &NativePlanChangeFact{OperationID: "operation-1", SourceOffer: source.Offer, Rate: "0.5", Credit: credit}
	expected.SDKBindingID, expected.ProviderSubscriptionRef = fact.SubscriptionBasisID, fact.ProviderSubscriptionRef
	return message, expected, source, target
}

// TestNativePlanChangeChargeMatchesThePlanPrices grants an upgrade charge only when its
// amounts are the plan prices times the rate within one minor unit, with or without tax
// and a credit line, and holds every other amount, rate or allowance difference as an
// amount mismatch. A fact for another binding, stream, source or target is unrecorded,
// and a fact that fails the shared paid checks is held without either reason.
func TestNativePlanChangeChargeMatchesThePlanPrices(t *testing.T) {
	split := func(subtotal, discount, tax string) *NativeLineBreakdown {
		return &NativeLineBreakdown{Subtotal: usd(subtotal), Discount: usd(discount), Tax: usd(tax)}
	}
	credit := func(amount string, parts *NativeLineBreakdown) *NativePlanChangeCredit {
		return &NativePlanChangeCredit{ProviderLineRef: "txnitm_credit", BenefitSlotID: "native_allowance", Amount: usd(amount), Breakdown: parts}
	}
	type vector struct {
		charge *NativeLineBreakdown
		amount string
		credit *NativePlanChangeCredit
		total  string
		price  string // Order amount: the matched charge part less the matched credit part.
		change func(*NativeEvidenceEnvelope, *NativePaymentExpectation, *NativeCatalogOffer)
	}
	run := func(v vector) (*NativeValidatedPlanChange, error) {
		message, expected, source, target := planChangeEvidence(v.charge, v.amount, v.credit, v.total)
		if v.change != nil {
			v.change(message, &expected, &target)
		}
		return ValidateNativePlanChange(message, expected, source, target)
	}
	granted := map[string]vector{
		"tax on top":            {charge: split("800", "0", "160"), amount: "960", total: "960", price: "800"},
		"tax included":          {charge: split("667", "0", "133"), amount: "800", total: "800", price: "800"},
		"rounded up one unit":   {charge: split("801", "0", "0"), amount: "801", total: "801", price: "801"},
		"rounded down one unit": {charge: split("799", "0", "0"), amount: "799", total: "799", price: "799"},
		"credit line":           {charge: split("800", "0", "160"), amount: "960", credit: credit("-360", split("-300", "0", "-60")), total: "600", price: "500"},
		"credit tax included":   {charge: split("667", "0", "133"), amount: "800", credit: credit("-300", split("-250", "0", "-50")), total: "500", price: "500"},
	}
	for name, v := range granted {
		change, err := run(v)
		if err != nil {
			t.Fatalf("%s: upgrade charge held: %v", name, err)
		}
		if change.ExtraUSD != "10.00000000" || change.MinorUnits != v.total || change.PriceMinorUnits != v.price || change.Rate != "0.5" ||
			!change.EndsAt.After(change.StartsAt) {
			t.Fatalf("%s: validated %+v", name, change)
		}
	}
	mismatched := map[string]vector{
		"charge two units off":  {charge: split("802", "0", "0"), amount: "802", total: "802"},
		"discount":              {charge: split("800", "100", "0"), amount: "700", total: "700"},
		"split does not add up": {charge: split("800", "0", "160"), amount: "900", total: "900"},
		"missing split":         {amount: "800", total: "800"},
		"positive credit":       {charge: split("800", "0", "0"), amount: "800", credit: credit("300", split("300", "0", "0")), total: "1100"},
		"credit too large":      {charge: split("800", "0", "0"), amount: "800", credit: credit("-400", split("-400", "0", "0")), total: "400"},
		"total not the sum":     {charge: split("800", "0", "160"), amount: "960", credit: credit("-360", split("-300", "0", "-60")), total: "960"},
		"rate zero": {
			charge: split("800", "0", "0"), amount: "800", total: "800",
			change: func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
				m.Completion.PlanChange.Rate = "0.0"
			},
		},
		"rate above one": {
			charge: split("800", "0", "0"), amount: "800", total: "800",
			change: func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
				m.Completion.PlanChange.Rate = "1.5"
			},
		},
		"total zero": {
			charge: split("300", "0", "0"), amount: "300", credit: credit("-300", split("-300", "0", "0")), total: "0",
			change: func(_ *NativeEvidenceEnvelope, _ *NativePaymentExpectation, target *NativeCatalogOffer) {
				target.ExpectedMinorUnits = "600"
			},
		},
		"lower allowance": {
			charge: split("800", "0", "0"), amount: "800", total: "800",
			change: func(_ *NativeEvidenceEnvelope, _ *NativePaymentExpectation, target *NativeCatalogOffer) {
				target.AllowanceUSD = 5
			},
		},
	}
	for name, v := range mismatched {
		if _, err := run(v); !errors.Is(err, ErrNativePlanChangeAmountMismatch) {
			t.Fatalf("%s: got %v, want amount mismatch", name, err)
		}
	}
	paid := vector{charge: split("800", "0", "0"), amount: "800", total: "800"}
	unrecorded := map[string]func(*NativeEvidenceEnvelope, *NativePaymentExpectation, *NativeCatalogOffer){
		"other binding": func(_ *NativeEvidenceEnvelope, e *NativePaymentExpectation, _ *NativeCatalogOffer) {
			e.SDKBindingID = "binding-2"
		},
		"other stream": func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
			m.Completion.ProviderSubscriptionRef = "sub_other"
		},
		"other source": func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
			m.Completion.PlanChange.SourceOffer.Version = "2"
		},
		"other target": func(_ *NativeEvidenceEnvelope, _ *NativePaymentExpectation, target *NativeCatalogOffer) {
			target.Offer.Version = "2"
		},
		"no plan change": func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
			m.Completion.PlanChange = nil
		},
		"renewal": func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
			m.Completion.Classification = "renewal"
		},
	}
	for name, change := range unrecorded {
		paid.change = change
		if _, err := run(paid); !errors.Is(err, ErrNativePlanChangeUnrecorded) {
			t.Fatalf("%s: got %v, want unrecorded", name, err)
		}
	}
	held := map[string]func(*NativeEvidenceEnvelope, *NativePaymentExpectation, *NativeCatalogOffer){
		"refund adjustment": func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
			m.Adjustments = []json.RawMessage{json.RawMessage(`{"action":"refund","status":"approved"}`)}
		},
		"adverse flag": func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
			m.Flags = []string{"pending_adverse"}
		},
		"two units": func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
			m.Completion.Lines[0].Quantity = 2
		},
		"other intent": func(_ *NativeEvidenceEnvelope, e *NativePaymentExpectation, _ *NativeCatalogOffer) {
			e.SDKIntentID = "intent-2"
		},
		"empty period": func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
			m.Completion.Lines[0].Period.EndsAt = m.Completion.Lines[0].Period.StartsAt
		},
		"other payer": func(_ *NativeEvidenceEnvelope, e *NativePaymentExpectation, _ *NativeCatalogOffer) { e.UserID = 43 },
		"other slot": func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
			m.Completion.Lines[0].BenefitSlotID = "other"
		},
		"no source kind": func(m *NativeEvidenceEnvelope, _ *NativePaymentExpectation, _ *NativeCatalogOffer) {
			m.Completion.Source.Kind = ""
		},
	}
	for name, change := range held {
		paid.change = change
		_, err := run(paid)
		if !errors.Is(err, ErrNativeEvidenceHeld) || errors.Is(err, ErrNativePlanChangeAmountMismatch) || errors.Is(err, ErrNativePlanChangeUnrecorded) {
			t.Fatalf("%s: got %v, want a plain hold", name, err)
		}
	}
}

// TestNativePlanChangeExtraIsExactAndRoundedDown computes the extra allowance from the
// decimal text of both allowances, never from float arithmetic, and rounds it down to
// eight decimals. A negative difference, a non-finite allowance or a rate outside
// (0, 1] has no extra at all.
func TestNativePlanChangeExtraIsExactAndRoundedDown(t *testing.T) {
	exact := []struct {
		source, target float64
		rate, want     string
	}{
		{10, 30, "0.5", "10.00000000"},
		{10, 30, "0.90513", "18.10260000"},
		{10, 30, "1", "20.00000000"},
		{10, 10, "0.5", "0.00000000"},
		{6, 16.7, "0.123456789", "1.32098764"},
		{0.1, 0.3, "0.333333333333333333", "0.06666666"},
		// Float arithmetic gives 0.7-0.1 = 0.59999999999999998, which would round down to 0.17999999.
		{0.1, 0.7, "0.3", "0.18000000"},
		{10, 30, "0.000000000000000001", "0.00000000"},
	}
	for _, v := range exact {
		got, ok := NativePlanChangeExtra(v.source, v.target, v.rate)
		if !ok || got != v.want {
			t.Fatalf("extra from %v to %v at %s = %q %v, want %q", v.source, v.target, v.rate, got, ok, v.want)
		}
	}
	refused := []struct {
		source, target float64
		rate           string
	}{
		{30, 10, "0.5"},
		{10, 30, "0"},
		{10, 30, "0.0"},
		{10, 30, "1.5"},
		{10, 30, "1e-1"},
		{10, 30, ".5"},
		{math.NaN(), 30, "0.5"},
		{10, math.Inf(1), "0.5"},
	}
	for _, v := range refused {
		if got, ok := NativePlanChangeExtra(v.source, v.target, v.rate); ok {
			t.Fatalf("extra from %v to %v at %s = %q, want none", v.source, v.target, v.rate, got)
		}
	}
}

// TestNativeProrationCreditsAreOnlyApprovedProrationCredits accepts only approved USD
// credit adjustments of the message's own transaction whose every allocation is
// proration, and sums them. Refunds, chargebacks, pending credits, credits of another
// transaction, other allocations and malformed bodies are adverse as before, and a
// paid cycle admits proration credits only when its expectation asks for them.
func TestNativeProrationCreditsAreOnlyApprovedProrationCredits(t *testing.T) {
	adjustment := func(transaction, currency, minor, allocation string) string {
		return `{"kind":"adjustment","adjustmentRef":"adj_1","transactionRef":"` + transaction + `","action":"credit","status":"approved","type":"partial",` +
			`"amount":{"currency":"` + currency + `","minorUnits":"` + minor + `"},` +
			`"allocations":[{"providerLineRef":"txnitm_1","amount":{"currency":"USD","minorUnits":"` + minor + `"},"type":"` + allocation + `"}]}`
	}
	own := "txn_01j00000000000000000000001"
	credit := adjustment(own, "USD", "300", "proration")
	with := func(bodies ...string) *NativeEvidenceEnvelope {
		message, _ := paddleTaxedCycleEvidence(&NativeLineBreakdown{Subtotal: usd("600"), Discount: usd("0"), Tax: usd("0")}, "600")
		message.Adjustments = []json.RawMessage{}
		for _, body := range bodies {
			message.Adjustments = append(message.Adjustments, json.RawMessage(body))
		}
		return message
	}
	if total, ok := NativeProrationCreditTotal(with(credit, credit)); !ok || total.String() != "600" || !NativeProrationCredits(with(credit)) {
		t.Fatalf("approved proration credits were not recognized: %v %v", total, ok)
	}
	for name, bodies := range map[string][]string{
		"none":              nil,
		"refund":            {`{"transactionRef":"` + own + `","action":"refund","status":"approved","amount":{"currency":"USD","minorUnits":"300"},"allocations":[{"type":"proration"}]}`},
		"chargeback":        {`{"transactionRef":"` + own + `","action":"chargeback","status":"approved","amount":{"currency":"USD","minorUnits":"300"},"allocations":[{"type":"proration"}]}`},
		"pending credit":    {`{"transactionRef":"` + own + `","action":"credit","status":"pending_approval","amount":{"currency":"USD","minorUnits":"300"},"allocations":[{"type":"proration"}]}`},
		"full credit":       {adjustment(own, "USD", "300", "full")},
		"other transaction": {adjustment("txn_01j00000000000000000000009", "USD", "300", "proration")},
		"no transaction":    {`{"action":"credit","status":"approved","amount":{"currency":"USD","minorUnits":"300"},"allocations":[{"type":"proration"}]}`},
		"other currency":    {adjustment(own, "EUR", "300", "proration")},
		"negative amount":   {adjustment(own, "USD", "-300", "proration")},
		"mixed allocations": {`{"transactionRef":"` + own + `","action":"credit","status":"approved","amount":{"currency":"USD","minorUnits":"300"},"allocations":[{"type":"proration"},{"type":"partial"}]}`},
		"no allocations":    {`{"transactionRef":"` + own + `","action":"credit","status":"approved","amount":{"currency":"USD","minorUnits":"300"},"allocations":[]}`},
		"with a refund":     {credit, `{"transactionRef":"` + own + `","action":"refund","status":"approved"}`},
		"malformed":         {`{"action":`},
	} {
		if NativeProrationCredits(with(bodies...)) {
			t.Fatalf("%s: counted as a proration credit", name)
		}
	}
	message, expected := paddleTaxedCycleEvidence(&NativeLineBreakdown{Subtotal: usd("600"), Discount: usd("0"), Tax: usd("0")}, "600")
	message.Adjustments = []json.RawMessage{json.RawMessage(credit)}
	if _, err := ValidateNativeCycle(message, expected); !errors.Is(err, ErrNativeEvidenceHeld) {
		t.Fatalf("a credited cycle passed without the expectation: %v", err)
	}
	expected.ProrationCredits = true
	if _, err := ValidateNativeCycle(message, expected); err != nil {
		t.Fatalf("a proration-credited cycle was held: %v", err)
	}
}

// TestNativeProrationCreditBoundFollowsThePaidTax bounds the credit for an unused 10.00
// plan at rate 0.5 by 5.00, scaled up only by the tax the payer paid on the period, so
// a credit including 20% tax on top fits and a larger one does not. Malformed prices,
// totals and rates have no bound at all.
func TestNativeProrationCreditBoundFollowsThePaidTax(t *testing.T) {
	for _, v := range []struct {
		collected, cycle, want string
	}{
		{"1000", "1000", "500"}, // no tax
		{"1200", "1000", "600"}, // 20% tax on top of the period's price
		{"1000", "1200", "500"}, // tax included: never below the price times the rate
	} {
		bound, ok := NativeProrationCreditBound("1000", "0.5", v.collected, v.cycle)
		if !ok || bound.RatString() != v.want {
			t.Fatalf("bound with %s collected for %s = %v %v, want %s", v.collected, v.cycle, bound, ok, v.want)
		}
	}
	for _, args := range [][4]string{
		{"0", "0.5", "1000", "1000"},
		{"1000", "0", "1000", "1000"},
		{"1000", "1.5", "1000", "1000"},
		{"1000", "0.5", "0", "1000"},
		{"1000", "0.5", "1000", ""},
		{"-1000", "0.5", "1000", "1000"},
	} {
		if bound, ok := NativeProrationCreditBound(args[0], args[1], args[2], args[3]); ok {
			t.Fatalf("bound for %v = %v, want none", args, bound)
		}
	}
}
