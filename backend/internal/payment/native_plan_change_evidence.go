package payment

import (
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"time"
)

// native_plan_change_evidence.go checks the paid charge of an immediate upgrade, a
// plan_change completion, before native storage raises the current grant by the
// prorated allowance difference. The SDK already proved the charge structurally
// and arithmetically; this file owns the catalog side: the fact must belong to the
// purchase's own binding and stream, start from the plan paid for now and buy the
// target snapshot GetTok stored with the payer's request, and its amounts must be
// the two plan prices times Paddle's proration rate.
//
// All money is exact. Prices are integer minor units and the rate is a decimal
// string, so the expected charge and credit are big.Rat values and a provider line
// may differ from them by at most one minor unit of rounding, on its pre-tax
// subtotal or on its tax-inclusive amount. The extra allowance is the allowance
// difference times the rate, rounded down to the eight decimals the grant columns
// keep; the database check recomputes it from the same snapshots. Nothing here
// reads storage or the clock: the paid period is compared with the paid cycle by
// native storage, which holds the payer and purchase locks.

var (
	// ErrNativePlanChangeUnrecorded holds a plan_change fact for another binding or
	// stream, or one whose source or target plan is not the plan paid for now and
	// the target of a change_plan request this purchase stored.
	ErrNativePlanChangeUnrecorded = fmt.Errorf("%w: plan change was not requested for this purchase", ErrNativeEvidenceHeld)
	// ErrNativePlanChangeAmountMismatch holds a plan_change fact whose rate, charge,
	// credit, discount or total does not fit the two plan prices, or whose target
	// plan grants less allowance than the source plan.
	ErrNativePlanChangeAmountMismatch = fmt.Errorf("%w: plan change amounts do not match the plan prices", ErrNativeEvidenceHeld)
	// nativeProrationRate is the SDK's rate rule, a decimal in (0, 1] with at most
	// 18 decimals, without the lookahead Go's regexp lacks; the parsed value must
	// also be positive.
	nativeProrationRate = regexp.MustCompile(`^(0\.[0-9]{1,18}|1(\.0{1,18})?)$`)
	// nativeSignedMoneyPattern admits the signed minor units of a credit line, whose
	// amount and split parts are negative or zero.
	nativeSignedMoneyPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]{0,17})$`)
	// nativeExtraScale is 10^8, the eight decimals of the grant limit columns.
	nativeExtraScale = big.NewInt(100000000)
)

// NativePlanChangeFact is the planChange part of an SDK plan_change completion.
type NativePlanChangeFact struct {
	OperationID string                  `json:"operationId"`      // SDK plan change operation
	SourceOffer NativeOffer             `json:"sourceOffer"`      // plan paid for before the change
	Rate        string                  `json:"rate"`             // Paddle proration rate in (0, 1]
	Credit      *NativePlanChangeCredit `json:"credit,omitempty"` // unused source plan credit line, when Paddle put one on this transaction
}

// NativePlanChangeCredit is the negative proration line for the unused source plan.
// Its amount and every part of its split are negative or zero minor units.
type NativePlanChangeCredit struct {
	ProviderLineRef string               `json:"providerLineRef"` // original transaction line
	BenefitSlotID   string               `json:"benefitSlotId"`   // source plan allowance slot
	Amount          NativeMoney          `json:"amount"`          // signed line total after tax
	Breakdown       *NativeLineBreakdown `json:"breakdown"`       // signed provider tax split
}

// NativeValidatedPlanChange is a checked upgrade charge ready for native storage.
type NativeValidatedPlanChange struct {
	TransactionRef          string    // unique external paid transaction
	OperationID             string    // SDK plan change operation behind the charge
	ProviderSubscriptionRef string    // pinned external recurring stream
	StartsAt                time.Time // inclusive proration start
	EndsAt                  time.Time // exclusive proration end, the paid period end
	Rate                    string    // Paddle proration rate as reported
	MinorUnits              string    // exact collected total, charge less credit, tax included
	PriceMinorUnits         string    // order amount: the prorated plan prices, charge less credit (nativeProrated)
	ExtraUSD                string    // added allowance, eight decimals, rounded down
}

// nativeSplit is one proration line's absolute amount and pre-tax subtotal.
type nativeSplit struct {
	amount   *big.Int // absolute line total after tax
	subtotal *big.Int // absolute line total before tax
}

// nativeAdjustment holds the adjustment fields NativeProrationCreditTotal reads.
type nativeAdjustment struct {
	TransactionRef string      `json:"transactionRef"` // adjusted provider transaction
	Action         string      `json:"action"`         // provider adjustment action
	Status         string      `json:"status"`         // provider approval status
	Amount         NativeMoney `json:"amount"`         // adjusted total including tax
	Allocations    []struct {
		Type string `json:"type"` // allocation kind, proration for a plan change
	} `json:"allocations"` // per-line allocations of the adjustment
}

// ValidateNativePlanChange checks one plan_change completion against the stored
// request's target snapshot and the plan paid for now (source). expected carries
// the payer, intent, binding and stream of the purchase; its offer and price are
// replaced by the target's.
//
// A fact for another binding or stream, from another source plan or for another
// target is ErrNativePlanChangeUnrecorded. A fact that fails the checks every paid
// fact shares, or names no SDK operation, is ErrNativeEvidenceHeld. Wrong amounts, a negative allowance
// difference or a malformed rate are ErrNativePlanChangeAmountMismatch: the charge
// must be the target price times the rate and a credit line the negative source
// price times the rate, each within one minor unit on its subtotal or amount,
// without discount, and the collected total their positive sum. The order amount
// is the charge less the credit, each on the side that matched its price, so it
// leaves out tax added on top like a cycle order, which records the plan price.
func ValidateNativePlanChange(message *NativeEvidenceEnvelope, expected NativePaymentExpectation, source, target NativeCatalogOffer) (*NativeValidatedPlanChange, error) {
	if message == nil || message.Completion == nil {
		return nil, ErrNativeEvidenceHeld
	}
	fact, change := message.Completion, message.Completion.PlanChange
	if fact.Classification != "plan_change" || change == nil || expected.SDKBindingID == "" || fact.SubscriptionBasisID != expected.SDKBindingID ||
		expected.ProviderSubscriptionRef == "" || fact.ProviderSubscriptionRef != expected.ProviderSubscriptionRef ||
		!sameNativeOffer(change.SourceOffer, source.Offer) || !sameNativeOffer(fact.Offer, target.Offer) {
		return nil, ErrNativePlanChangeUnrecorded
	}
	expected.Offer, expected.ExpectedMinorUnits = target.Offer, target.ExpectedMinorUnits
	if _, ok := nativeCompletionFor(message, expected); !ok || target.Offer.Profile != "monthly" || source.Offer.Profile != "monthly" ||
		len(target.Offer.Lines) == 0 || len(source.Offer.Lines) == 0 || len(fact.Lines) != 1 ||
		(fact.Source.Kind != "verified_webhook" && fact.Source.Kind != "authenticated_api") {
		return nil, ErrNativeEvidenceHeld
	}
	line := fact.Lines[0]
	if line.ProviderLineRef == "" || line.Quantity != 1 || line.BenefitSlotID != target.Offer.Lines[0].BenefitSlotID || line.Period == nil ||
		change.OperationID == "" || len(change.OperationID) > 256 {
		return nil, ErrNativeEvidenceHeld
	}
	start, err := time.Parse(time.RFC3339Nano, line.Period.StartsAt)
	if err != nil {
		return nil, ErrNativeEvidenceHeld
	}
	end, err := time.Parse(time.RFC3339Nano, line.Period.EndsAt)
	if err != nil || !end.After(start) || start.Nanosecond()%1000 != 0 || end.Nanosecond()%1000 != 0 {
		return nil, ErrNativeEvidenceHeld
	}
	rate, ok := new(big.Rat).SetString(change.Rate)
	if !nativeProrationRate.MatchString(change.Rate) || !ok || rate.Sign() <= 0 {
		return nil, ErrNativePlanChangeAmountMismatch
	}
	charge, ok := nativeProrationSplit(line.Amount, line.Breakdown, 1)
	if !ok {
		return nil, ErrNativePlanChangeAmountMismatch
	}
	price, ok := nativeProrated(charge, target.ExpectedMinorUnits, rate)
	if !ok {
		return nil, ErrNativePlanChangeAmountMismatch
	}
	total := new(big.Int).Set(charge.amount)
	if credit := change.Credit; credit != nil {
		parts, ok := nativeProrationSplit(credit.Amount, credit.Breakdown, -1)
		if credit.ProviderLineRef == "" || credit.BenefitSlotID != source.Offer.Lines[0].BenefitSlotID || !ok {
			return nil, ErrNativePlanChangeAmountMismatch
		}
		credited, ok := nativeProrated(parts, source.ExpectedMinorUnits, rate)
		if !ok {
			return nil, ErrNativePlanChangeAmountMismatch
		}
		total.Sub(total, parts.amount)
		price.Sub(price, credited)
	}
	if fact.Total.Currency != "USD" || !nativeMoneyPattern.MatchString(fact.Total.MinorUnits) || total.Sign() <= 0 || total.String() != fact.Total.MinorUnits ||
		price.Sign() <= 0 {
		return nil, ErrNativePlanChangeAmountMismatch
	}
	extra, ok := NativePlanChangeExtra(source.AllowanceUSD, target.AllowanceUSD, change.Rate)
	if !ok {
		return nil, ErrNativePlanChangeAmountMismatch
	}
	return &NativeValidatedPlanChange{
		TransactionRef: fact.TransactionRef, OperationID: change.OperationID, ProviderSubscriptionRef: fact.ProviderSubscriptionRef, StartsAt: start.UTC(), EndsAt: end.UTC(),
		Rate: change.Rate, MinorUnits: fact.Total.MinorUnits, PriceMinorUnits: price.String(), ExtraUSD: extra,
	}, nil
}

// NativePlanChangeExtra returns the allowance an upgrade adds to the current grant:
// (target - source) * rate, rounded down to eight decimals, as a decimal string.
// It reports false for a negative difference, a non-finite allowance or a rate
// outside (0, 1]. The allowances are read from their JSON form, the text the
// stored snapshots keep, so the database check computes the same value.
func NativePlanChangeExtra(source, target float64, rate string) (string, bool) {
	from, okFrom := nativeJSONRat(source)
	to, okTo := nativeJSONRat(target)
	factor, okRate := new(big.Rat).SetString(rate)
	if !okFrom || !okTo || !okRate || !nativeProrationRate.MatchString(rate) || factor.Sign() <= 0 {
		return "", false
	}
	difference := new(big.Rat).Sub(to, from)
	if difference.Sign() < 0 {
		return "", false
	}
	scaled := new(big.Rat).Mul(difference, factor)
	scaled.Mul(scaled, new(big.Rat).SetInt(nativeExtraScale))
	// Euclidean division rounds a non-negative quotient down, which is floor.
	units := new(big.Int).Div(scaled.Num(), scaled.Denom())
	return new(big.Rat).SetFrac(units, nativeExtraScale).FloatString(8), true
}

// NativeProrationCredits reports whether a message carries adjustments and every one
// is an approved proration credit of its own transaction (NativeProrationCreditTotal).
func NativeProrationCredits(message *NativeEvidenceEnvelope) bool {
	_, ok := NativeProrationCreditTotal(message)
	return ok
}

// NativeProrationCreditTotal returns the summed USD minor units of a transaction
// message's adjustments when there is at least one and every one is an approved
// credit of that same transaction, in USD, whose allocations are all proration.
// Paddle books the credit for an upgrade's unused old plan that way on the
// transaction that paid for the old plan; refunds, chargebacks, pending credits,
// credits of another transaction and any other allocation fail. Native storage
// still has to tie the total to a granted upgrade before it stops being adverse.
func NativeProrationCreditTotal(message *NativeEvidenceEnvelope) (*big.Int, bool) {
	if message == nil || message.Aggregate.Type != "transaction" || len(message.Adjustments) == 0 {
		return nil, false
	}
	total := new(big.Int)
	for _, raw := range message.Adjustments {
		var adjustment nativeAdjustment
		if json.Unmarshal(raw, &adjustment) != nil || adjustment.TransactionRef != message.Aggregate.ID || adjustment.Action != "credit" ||
			adjustment.Status != "approved" || len(adjustment.Allocations) == 0 || adjustment.Amount.Currency != "USD" ||
			!nativeMoneyPattern.MatchString(adjustment.Amount.MinorUnits) {
			return nil, false
		}
		for _, allocation := range adjustment.Allocations {
			if allocation.Type != "proration" {
				return nil, false
			}
		}
		amount, ok := new(big.Int).SetString(adjustment.Amount.MinorUnits, 10)
		if !ok {
			return nil, false
		}
		total.Add(total, amount)
	}
	return total, true
}

// NativeProrationCreditBound returns the largest credit, in minor units including
// tax, that Paddle may book for the unused part of a source plan priced sourcePrice
// at proration rate: the price times the rate, scaled up by the tax the payer paid
// on the period, collected over cyclePrice, when that is above one. It reports false
// for a malformed or zero price, collected total or rate.
func NativeProrationCreditBound(sourcePrice, rate, collected, cyclePrice string) (*big.Rat, bool) {
	var values [3]*big.Rat
	for i, minor := range []string{sourcePrice, collected, cyclePrice} {
		value, ok := new(big.Rat).SetString(minor)
		if !nativeMoneyPattern.MatchString(minor) || !ok || value.Sign() <= 0 {
			return nil, false
		}
		values[i] = value
	}
	factor, ok := new(big.Rat).SetString(rate)
	if !nativeProrationRate.MatchString(rate) || !ok || factor.Sign() <= 0 {
		return nil, false
	}
	bound := new(big.Rat).Mul(values[0], factor)
	if values[1].Cmp(values[2]) > 0 {
		bound.Mul(bound, new(big.Rat).Quo(values[1], values[2]))
	}
	return bound, true
}

// nativeProrationSplit reads one proration line in USD. sign is 1 for the charge,
// whose amount and parts are positive or zero, and -1 for a credit, whose amount
// and parts are negative or zero. The split must carry no discount and add up:
// subtotal plus tax is the amount. It returns the absolute amount and subtotal.
func nativeProrationSplit(amount NativeMoney, split *NativeLineBreakdown, sign int) (nativeSplit, bool) {
	if split == nil {
		return nativeSplit{}, false
	}
	var values [4]*big.Int
	for i, part := range []NativeMoney{amount, split.Subtotal, split.Discount, split.Tax} {
		value, ok := new(big.Int).SetString(part.MinorUnits, 10)
		if part.Currency != "USD" || !nativeSignedMoneyPattern.MatchString(part.MinorUnits) || !ok || value.Sign()*sign < 0 {
			return nativeSplit{}, false
		}
		values[i] = value.Abs(value)
	}
	if values[2].Sign() != 0 || new(big.Int).Add(values[1], values[3]).Cmp(values[0]) != 0 {
		return nativeSplit{}, false
	}
	return nativeSplit{amount: values[0], subtotal: values[1]}, true
}

// nativeProrated reports whether a proration line is the plan price times the rate,
// within one minor unit of rounding, on its pre-tax subtotal (tax on top) or on its
// amount (tax included), and returns a copy of that matching part, the subtotal when
// both match. A malformed or zero price never matches.
func nativeProrated(line nativeSplit, price string, rate *big.Rat) (*big.Int, bool) {
	units, ok := new(big.Int).SetString(price, 10)
	if !nativeMoneyPattern.MatchString(price) || !ok || units.Sign() <= 0 {
		return nil, false
	}
	want := new(big.Rat).Mul(new(big.Rat).SetInt(units), rate)
	within := func(value *big.Int) bool {
		gap := new(big.Rat).Sub(new(big.Rat).SetInt(value), want)
		return gap.Abs(gap).Cmp(big.NewRat(1, 1)) <= 0
	}
	for _, part := range []*big.Int{line.subtotal, line.amount} {
		if within(part) {
			return new(big.Int).Set(part), true
		}
	}
	return nil, false
}

// nativeJSONRat parses an allowance from its JSON text, the form stored snapshots keep.
func nativeJSONRat(value float64) (*big.Rat, bool) {
	text, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	parsed, ok := new(big.Rat).SetString(string(text))
	return parsed, ok
}
