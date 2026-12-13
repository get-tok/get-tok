package billing

import (
	"math"

	"github.com/TokenFlux/TokenRouter/internal/billing/pricing"
)

// native_price.go checks the purchased native exposure bound against the existing
// price resolver. The initial text profile accepts only fixed token prices whose
// input, output and cache buckets have a finite upper bound. Admission and
// dispatch reject a currently configured price above the purchased ceiling.
//
// Qualified routes must bound total input tokens, including protocol framing, by
// the purchased wire-byte limit and honor the requested total output limit. This
// is an explicit route qualification requirement, not a tokenizer assumption for
// arbitrary providers. Dynamic tariffs and additional modalities remain excluded.
// The ordinary calculator supplies every cost; this guard creates no price card.
// Qualification also requires a stable tariff until accepted work has drained,
// because the existing completion owner resolves its cost after provider work.

// NativePinnedTariffSource is the label the model catalog writes on a price
// record that a local supplement introduced. The upstream catalog code keeps it
// as a literal, so the native check names it here.
const NativePinnedTariffSource = "local_supplement"

// NativeTariffPinned reports whether resolved pricing is the local tariff a live
// plan was sold on: catalog resolution of a record that a local supplement
// introduced, with no group price configuration for the model. A supplement only
// fills fields that a remote catalog record lacks, and that record keeps its own
// source, so a catalog refresh that starts covering a sold model fails here
// instead of changing what each request costs. Group configuration fails as
// well: a card inherits its unset buckets from the same record, a modifier-only
// card changes the catalog price, and a model reference bills another model's
// tariff even when that tariff is itself pinned.
func NativeTariffPinned(resolved *ResolvedPricing) bool {
	return resolved != nil && resolved.Source == PricingSourceCatalog && resolved.BasePricing != nil &&
		resolved.BasePricing.CatalogSource == NativePinnedTariffSource &&
		resolved.ConfigPricing == nil && !resolved.ConfiguredReference
}

// NativeTextCostUpperBound returns the largest qualified fixed-price request cost.
// Callers supply resolved ordinary pricing and immutable purchased terms. Missing,
// dynamic or non-token pricing fails closed before upstream dispatch.
//
// The input budget is evaluated entirely in each possible text or cache bucket,
// with maximum output retained in every case. Taking the greatest calculated
// amount bounds any mixture of those fixed rates. The route's separate token
// qualification establishes the input bound; this function cannot establish it
// from a model name or infer support for a dynamic tariff.
func NativeTextCostUpperBound(resolved *ResolvedPricing, terms NativePaidTerms, groupID int64) (float64, error) {
	if resolved == nil || resolved.Mode != pricing.BillingModeToken || resolved.BasePricing == nil ||
		resolved.BasePricingUnavailable || resolved.Source == PricingSourceUnpriced || len(resolved.Intervals) != 0 ||
		len(resolved.RequestTiers) != 0 || terms.Validate() != nil {
		return 0, ErrNativeAdmissionInvalid
	}
	base := resolved.BasePricing
	if len(base.ContextPrices) != 0 || len(base.ServiceTierPrices) != 0 || base.TimePricing != nil ||
		base.LongContextInputThreshold > 0 || base.MaxReasoningEffortMultiplier != nil ||
		(resolved.ConfigPricing != nil && resolved.ConfigPricing.TimePricing != nil) {
		return 0, ErrNativeAdmissionInvalid
	}
	rate := 1.0
	if purchased, exists := terms.GroupRates[groupID]; exists {
		rate = purchased
	}
	input, output := terms.MaxInputBytes, terms.MaxOutputTokens
	counts := []pricing.UsageTokens{
		{InputTokens: input, OutputTokens: output},
		{CacheReadTokens: input, OutputTokens: output},
		{CacheCreationTokens: input, CacheCreation5mTokens: input, OutputTokens: output},
		{CacheCreationTokens: input, CacheCreation1hTokens: input, OutputTokens: output},
		{CacheCreationTokens: input, CacheCreation30mTokens: &input, OutputTokens: output},
		{CacheCreationTokens: input, CacheCreation12hTokens: &input, OutputTokens: output},
	}
	maximum := 0.0
	for _, tokens := range counts {
		cost, err := pricing.CalculateCost(resolved, pricing.CostInput{Tokens: tokens, RateMultiplier: rate})
		if err != nil || cost == nil || cost.ActualCost < 0 || math.IsNaN(cost.ActualCost) || math.IsInf(cost.ActualCost, 0) {
			return 0, ErrNativeAdmissionInvalid
		}
		maximum = math.Max(maximum, cost.ActualCost)
	}
	return maximum, nil
}
