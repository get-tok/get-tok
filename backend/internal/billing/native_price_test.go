package billing_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/billing/pricing"
)

// native_price_test.go checks exposure admission against the ordinary cost owner.
// The examples include cache writes, which can cost more than uncached input,
// and tariff shapes excluded from the first qualified profile. Unsupported or
// nonfinite prices must not become a guessed free request.

// TestNativeTextCostUpperBound includes the most expensive input bucket and purchased rate.
// Increasing the resolved output price increases the bound without changing the
// purchased maximum, allowing dispatch to refuse a later price increase.
func TestNativeTextCostUpperBound(t *testing.T) {
	terms := billing.NativePaidTerms{PlanName: "fixture", OfferID: "fixture", OfferVersion: "1", PolicyVersion: "1", GroupIDs: []int64{1}, GroupRates: map[int64]float64{1: 2}, Models: []string{"synthetic-text"}, MaxInputBytes: 100, MaxOutputTokens: 10, MaxAccepted: 2, MaxRequestCostUSD: 5}
	resolved := &billing.ResolvedPricing{Mode: pricing.BillingModeToken, Source: pricing.PricingSourceConfig, BasePricing: &billing.ModelPricing{InputPricePerToken: .001, OutputPricePerToken: .01, CacheReadPricePerToken: .0005, CacheCreationPricePerToken: .002, CacheCreation5mPrice: .002, CacheCreation1hPrice: .004, SupportsCacheBreakdown: true}}
	maximum, err := billing.NativeTextCostUpperBound(resolved, terms, 1)
	require.NoError(t, err)
	require.InDelta(t, 1, maximum, 1e-9)
	resolved.BasePricing.OutputPricePerToken = 1
	maximum, err = billing.NativeTextCostUpperBound(resolved, terms, 1)
	require.NoError(t, err)
	require.Greater(t, maximum, terms.MaxRequestCostUSD)
}

// TestNativeTextCostUpperBoundRejectsUnknownTariffs keeps unsupported prices outside admission.
// Each case changes a valid fixed token card; none substitutes zero or falls
// back to another pricing mode when the original selected tariff is unavailable.
func TestNativeTextCostUpperBoundRejectsUnknownTariffs(t *testing.T) {
	terms := billing.NativePaidTerms{PlanName: "fixture", OfferID: "fixture", OfferVersion: "1", PolicyVersion: "1", GroupIDs: []int64{1}, Models: []string{"synthetic-text"}, MaxInputBytes: 100, MaxOutputTokens: 10, MaxAccepted: 2, MaxRequestCostUSD: 5}
	for name, change := range map[string]func(*billing.ResolvedPricing){
		"unpriced":     func(p *billing.ResolvedPricing) { p.Source = billing.PricingSourceUnpriced },
		"missing":      func(p *billing.ResolvedPricing) { p.BasePricing = nil },
		"request mode": func(p *billing.ResolvedPricing) { p.Mode = pricing.BillingModePerRequest },
		"interval":     func(p *billing.ResolvedPricing) { p.Intervals = []pricing.PricingInterval{{MinTokens: 10}} },
		"scheduled":    func(p *billing.ResolvedPricing) { p.BasePricing.TimePricing = &pricing.TimePricingConfig{} },
		"context":      func(p *billing.ResolvedPricing) { p.BasePricing.LongContextInputThreshold = 10 },
		"nonfinite":    func(p *billing.ResolvedPricing) { p.BasePricing.OutputPricePerToken = math.Inf(1) },
	} {
		t.Run(name, func(t *testing.T) {
			resolved := &billing.ResolvedPricing{Mode: pricing.BillingModeToken, Source: pricing.PricingSourceConfig, BasePricing: &billing.ModelPricing{InputPricePerToken: .001, OutputPricePerToken: .01}}
			change(resolved)
			_, err := billing.NativeTextCostUpperBound(resolved, terms, 1)
			require.ErrorIs(t, err, billing.ErrNativeAdmissionInvalid)
		})
	}
}

// TestNativeTariffPinned accepts only catalog resolution of a record a local
// supplement introduced. A remote record, which keeps its own source even when
// the supplement fills its gaps, is refused, and so is any group configuration:
// a price card, a modifier-only card and a reference to another model's pinned
// tariff. Unpriced and missing resolutions are refused too.
func TestNativeTariffPinned(t *testing.T) {
	local := func() *billing.ResolvedPricing {
		return &billing.ResolvedPricing{Mode: pricing.BillingModeToken, Source: billing.PricingSourceCatalog, BasePricing: &billing.ModelPricing{InputPricePerToken: .001, OutputPricePerToken: .01, CatalogSource: billing.NativePinnedTariffSource}}
	}
	require.True(t, billing.NativeTariffPinned(local()))
	for name, change := range map[string]func(*billing.ResolvedPricing){
		"remote record": func(p *billing.ResolvedPricing) { p.BasePricing.CatalogSource = "models.dev" },
		"group card":    func(p *billing.ResolvedPricing) { p.Source = pricing.PricingSourceConfig },
		"modifier card": func(p *billing.ResolvedPricing) { p.ConfigPricing = &billing.ModelPricingEntry{} },
		"reference":     func(p *billing.ResolvedPricing) { p.ConfiguredReference = true },
		"unpriced":      func(p *billing.ResolvedPricing) { p.Source = billing.PricingSourceUnpriced },
		"missing":       func(p *billing.ResolvedPricing) { p.BasePricing = nil },
	} {
		resolved := local()
		change(resolved)
		require.False(t, billing.NativeTariffPinned(resolved), name)
	}
	require.False(t, billing.NativeTariffPinned(nil))
}
