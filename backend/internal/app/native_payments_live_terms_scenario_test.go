package app

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/billing"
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
			pricing := catalog.PricingView().GetModelPricing(model)
			require.NotNil(t, pricing, model)
			require.Equal(t, "local_supplement", pricing.Source, model)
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
	_, err = payment.NewNativeRecurring(nativeCatalogOnlyStore{}, nil, nativeLiveScope, offers, false)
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
		_, err := payment.NewNativeRecurring(nativeCatalogOnlyStore{}, nil, nativeLiveScope, []payment.NativeCatalogOffer{offer}, false)
		if accepted {
			require.NoError(t, err, mode)
		} else {
			require.ErrorIs(t, err, payment.ErrNativePurchaseConflict, mode)
		}
	}
}
