package app

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/billing/pricing"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_payments_live_terms_scenario_test.go checks the owner-approved terms of the
// five live plans against the upstream tariff they are sold on. The plan terms
// live in the native catalog example, and the DeepInfra prices and output limits
// live in a separate model catalog supplement, so a provider change edits the
// tariff file and never the plan file.
//
// The test loads both files through the production loaders and runs the same
// output-limit startup check and per-request cost guard that admission uses.
// That keeps the request ceiling honest. Each ceiling is pinned to its approved
// value, because a sold ceiling never changes, and it must still cover the
// dearest model with at least the agreed 1.5x headroom. A tariff edit that raises
// the dearest request past that headroom fails here and calls for a new offer
// version with a higher ceiling; a price drop leaves the sold terms valid. Every
// model must also take its price from the supplement, so a catalog record that
// starts covering one of these IDs cannot silently replace the tariff.

const (
	// nativeLiveTariff is the DeepInfra text tariff supplement that prices the live models.
	nativeLiveTariff = "../../../deploy/native-payments/deepinfra-text-v1.models.example.json"

	// nativeLiveCeilingHeadroom is the agreed margin of each plan's per-request cost
	// ceiling over the most expensive admitted request, so a moderate upstream price
	// rise does not lock paying subscribers out of a model.
	nativeLiveCeilingHeadroom = 1.5

	// nativeLiveCoveredTariff is a downloaded models.dev catalog in which a
	// provider starts listing the sold GLM-5.3 ID at its own lower price.
	nativeLiveCoveredTariff = `{
  "openai": {
    "id": "openai",
    "models": {
      "zai-org/GLM-5.3": {
        "id": "zai-org/GLM-5.3", "canonical_id": "openai/glm-5.3-relay", "type": "chat", "name": "Covered GLM-5.3",
        "capabilities": {"tools": {"supported": true}},
        "modalities": {"input": ["text"], "output": ["text"]},
        "limit": {"context": 1048576, "output": 131072},
        "cost": {"text": {
          "input": {"price": 0.5, "cache": {"read": 0.1, "write": 0}},
          "output": {"price": 2}
        }}
      }
    }
  }
}`
)

var (
	// nativeLiveScope is the live Paddle merchant scope the catalog example sells in.
	nativeLiveScope = payment.NativePaymentScope{ApplicationID: "gettok", Provider: "paddle", PaymentAccountID: "285500", Environment: "production"}

	// nativeLivePlanLimits lists the owner-approved budget and request limits per
	// offer: monthly allowance in USD of upstream cost, outstanding admissions,
	// input bytes and the request ceiling. Every plan shares the model list and the
	// 32768 output cap.
	nativeLivePlanLimits = map[string]struct {
		allowanceUSD float64 // monthly upstream-cost budget
		maxAccepted  int     // parallel outstanding requests
		inputBytes   int     // request body limit in bytes
		ceilingUSD   float64 // per-request cost ceiling
	}{
		"gettok-lite-monthly-usd6":       {3.5, 2, 524288, 1.16},
		"gettok-standard-monthly-usd16":  {10, 4, 1048576, 2.18},
		"gettok-pro-monthly-usd50":       {33, 8, 1048576, 2.18},
		"gettok-pro-plus-monthly-usd100": {68, 12, 1048576, 2.18},
		"gettok-max-monthly-usd200":      {140, 20, 1048576, 2.18},
	}
)

// nativeGroupCard prices every model of one group with an explicit card, the way
// an operator's group price override does.
type nativeGroupCard struct{ groupID int64 }

func (c nativeGroupCard) GetEffectiveConfigModelPricing(_ context.Context, groupID int64, model string) *billing.ModelPricingEntry {
	if groupID != c.groupID {
		return nil
	}
	input := 9e-07
	return &billing.ModelPricingEntry{Models: []string{model}, BillingMode: pricing.BillingModeToken, InputPrice: &input}
}

// TestNativeLivePlanTermsMatchTheTariff loads the live catalog and the DeepInfra
// tariff the way a deployment does and binds a placeholder plan row and group.
// Every plan must carry the approved limits, the same models, location tax mode and
// no daily or weekly cap, pass the startup output-limit check, price every model
// from the supplement, and keep its approved request ceiling at least 1.5x the
// dearest model's guarded cost, rounded up to a cent.
func TestNativeLivePlanTermsMatchTheTariff(t *testing.T) {
	offers, err := readNativePaymentCatalog(nativeLiveCatalog)
	require.NoError(t, err)
	require.Len(t, offers, len(nativeLivePlanLimits))

	cfg := &config.Config{}
	cfg.Storage.Dir = t.TempDir()
	cfg.ModelCatalog.SupplementFile = nativeLiveTariff
	catalog, err := provideModelCatalogService(cfg, nil)
	require.NoError(t, err)
	require.NoError(t, catalog.Initialize())
	t.Cleanup(catalog.Stop)
	resolver := billing.NewPriceResolver(nil, billing.NewCalculator(catalog, billing.CalculatorOptions{}), nil, nil)

	groupID := int64(1)
	for i := range offers {
		offer := &offers[i]
		want, known := nativeLivePlanLimits[offer.Offer.OfferID]
		require.True(t, known, offer.Offer.OfferID)
		require.Equal(t, offers[0].Terms.Models, offer.Terms.Models, "every plan admits the same models")
		require.Equal(t, payment.NativeTaxModeLocation, offer.TaxMode, "the live prices add or include tax by buyer location")
		require.Nil(t, offer.DailyLimitUSD, "daily caps start disabled")
		require.Nil(t, offer.WeeklyLimitUSD, "weekly caps start disabled")
		require.Equal(t, want.allowanceUSD, offer.AllowanceUSD)
		require.Equal(t, want.maxAccepted, offer.Terms.MaxAccepted)
		require.Equal(t, want.inputBytes, offer.Terms.MaxInputBytes)
		require.Equal(t, 32768, offer.Terms.MaxOutputTokens)
		require.Equal(t, want.ceilingUSD, offer.Terms.MaxRequestCostUSD)

		// Plan rows and routing groups are deployment records; bind placeholders
		// so the production validators can run on otherwise unchanged terms.
		offer.PlanID = int64(i + 1)
		offer.Terms.GroupIDs = []int64{groupID}
		offer.Terms.GroupRates = map[int64]float64{groupID: 1}

		dearest := 0.0
		for _, model := range offer.Terms.Models {
			listed := catalog.PricingView().GetModelPricing(model)
			require.NotNil(t, listed, model)
			require.Equal(t, billing.NativePinnedTariffSource, listed.Source, model)
			resolved := resolver.Resolve(t.Context(), billing.PricingInput{Model: model, GroupID: &groupID})
			bound, err := billing.NativeTextCostUpperBound(resolved, offer.Terms, groupID)
			require.NoError(t, err, model)
			require.Positive(t, bound, model)
			dearest = math.Max(dearest, bound)
		}
		ceiling := math.Ceil(math.Round(dearest*nativeLiveCeilingHeadroom*1e6)/1e4) / 100
		require.GreaterOrEqual(t, offer.Terms.MaxRequestCostUSD+1e-9, ceiling, offer.Offer.OfferID)
	}
	require.NoError(t, validateNativeOfferOutputLimits(offers, catalog))
	_, err = payment.NewNativeRecurring(payment.NativePaymentConnection{Store: nativeCatalogOnlyStore{}, Scope: nativeLiveScope, Offers: offers})
	require.NoError(t, err)
}

// TestNativeCatalogAcceptsOnlyCheckedTaxModes loads one completed live offer with each
// tax mode. The evidence check compares the plan price before tax, so "internal" and
// "location" load and empty keeps the inclusive meaning; "external" is not offered and
// "account_setting" follows a changeable account default, so both are refused at startup.
func TestNativeCatalogAcceptsOnlyCheckedTaxModes(t *testing.T) {
	offers, err := readNativePaymentCatalog(nativeLiveCatalog)
	require.NoError(t, err)
	offer := offers[0]
	offer.PlanID = 1
	offer.Terms.GroupIDs = []int64{1}
	for mode, accepted := range map[string]bool{"": true, payment.NativeTaxModeInternal: true, payment.NativeTaxModeLocation: true, "external": false, "account_setting": false, "Location": false} {
		offer.TaxMode = mode
		_, err := payment.NewNativeRecurring(payment.NativePaymentConnection{Store: nativeCatalogOnlyStore{}, Scope: nativeLiveScope, Offers: []payment.NativeCatalogOffer{offer}})
		if accepted {
			require.NoError(t, err, mode)
		} else {
			require.ErrorIs(t, err, payment.ErrNativePurchaseConflict, mode)
		}
	}
}

// TestNativeLiveTariffStaysPinned runs the live startup price check and the
// production admission check on the live offers and the DeepInfra tariff. Both
// pass as shipped. When the model catalog starts listing a sold model ID at
// another price, its record wins over the fill-only supplement; the live checks
// then refuse that model, and admission returns only the bare sentinel, while the
// sandbox check still admits the catalog price. A group price card and a missing
// resolver are refused as well.
func TestNativeLiveTariffStaysPinned(t *testing.T) {
	offers, err := readNativePaymentCatalog(nativeLiveCatalog)
	require.NoError(t, err)
	groupID := int64(1)
	for i := range offers {
		offers[i].PlanID = int64(i + 1)
		offers[i].Terms.GroupIDs = []int64{groupID}
	}
	shipped, calculator := nativeLiveResolver(t, "")
	require.NoError(t, validateNativeOfferTariffs(t.Context(), offers, shipped))
	live := &nativeGatewayPolicy{prices: shipped, pinnedTariff: true}
	for _, model := range offers[0].Terms.Models {
		require.NoError(t, live.checkPrice(t.Context(), offers[0].Terms, groupID, model), model)
	}

	covered, _ := nativeLiveResolver(t, nativeLiveCoveredTariff)
	live.prices = covered
	require.ErrorIs(t, validateNativeOfferTariffs(t.Context(), offers, covered), errNativeTariffUnpinned)
	require.Equal(t, billing.ErrNativeAdmissionInvalid, live.checkPrice(t.Context(), offers[0].Terms, groupID, "zai-org/GLM-5.3"))
	sandbox := &nativeGatewayPolicy{prices: covered}
	require.NoError(t, sandbox.checkPrice(t.Context(), offers[0].Terms, groupID, "zai-org/GLM-5.3"), "sandbox admission keeps catalog prices")

	carded := billing.NewPriceResolver(nativeGroupCard{groupID: groupID}, calculator, nil, nil)
	require.ErrorIs(t, validateNativeOfferTariffs(t.Context(), offers, carded), errNativeTariffUnpinned)
	require.ErrorIs(t, validateNativeOfferTariffs(t.Context(), offers, nil), billing.ErrNativeAdmissionInvalid)
}

// nativeLiveResolver loads the DeepInfra tariff over the embedded model catalog,
// or over the given models.dev catalog body as the downloaded cache, and returns
// the ordinary price resolver and its calculator. With a cache it also checks that
// the covered GLM-5.3 record now comes from the catalog, not the supplement.
func nativeLiveResolver(t *testing.T, cache string) (*billing.PriceResolver, *billing.Calculator) {
	t.Helper()
	cfg := &config.Config{}
	cfg.Storage.Dir = t.TempDir()
	cfg.ModelCatalog.SupplementFile = nativeLiveTariff
	if cache != "" {
		require.NoError(t, os.WriteFile(filepath.Join(cfg.Storage.Dir, "models_dev_catalog_v2.json"), []byte(cache), 0o400))
	}
	catalog := nativeOfferV2ModelCatalog(t, cfg)
	if cache != "" {
		listed := catalog.PricingView().GetModelPricing("zai-org/GLM-5.3")
		require.NotNil(t, listed)
		require.NotEqual(t, billing.NativePinnedTariffSource, listed.Source)
	}
	calculator := billing.NewCalculator(catalog, billing.CalculatorOptions{})
	return billing.NewPriceResolver(nil, calculator, nil, nil), calculator
}
