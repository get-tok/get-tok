package app

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_payments_live_scenario_test.go pins the live Paddle merchant 285500
// binding: the five live prices, their amounts and the identity of each offer
// in the native catalog example and the payment host example. The plan rows and
// routing groups are records of each deployment, so the example must keep
// failing catalog validation until a deployment binds them. The approved plan
// terms themselves are checked in native_payments_live_terms_scenario_test.go.
//
// provideNativePayments passes checkout_enabled to NewNativeRecurring, so the
// closed-checkout call below is the real startup path: GetTok refuses to start
// with the unbound example whether checkout is open or closed.

const (
	// nativeLiveCatalog is the live native catalog example with unbound plan rows and groups.
	nativeLiveCatalog = "../../../deploy/native-payments/paddle-production-285500-v1.catalog.example.json"

	// nativeLiveHostConfig is the matching payment host configuration example.
	nativeLiveHostConfig = "../../../deploy/native-payments/paddle-production-285500-v1.host-config.example.json"
)

// nativeLivePrices lists the live Paddle prices created for the five plans,
// each a monthly USD price with quantity one, from the cheapest to the dearest.
var nativeLivePrices = []struct {
	offerID, priceID, minorUnits string
}{
	{"gettok-lite-monthly-usd6", "pri_01m9knmc41ty0bxp01axxa4fjc", "600"},
	{"gettok-standard-monthly-usd16", "pri_01m9knp6xx4k3vmw7eb3ks8dvb", "1600"},
	{"gettok-pro-monthly-usd50", "pri_01m9knqgnem8nedbtq771vad8f", "5000"},
	{"gettok-pro-plus-monthly-usd100", "pri_01m9knrntphe0aec2gdsk67hmk", "10000"},
	{"gettok-max-monthly-usd200", "pri_01m9knsw2enq6ywjctcth5t2dx", "20000"},
}

// TestNativeLivePaddleCatalogBinding loads the live example through the
// production loader. Every offer must carry its live price and amount, the
// host must sell exactly the same offer revisions in the live scope, and the
// unbound plan rows and groups must keep GetTok from starting until a deployment
// binds them. Plan ranks must rise with price, because the payment host bills a
// change to a higher rank now and every other change at the next renewal.
func TestNativeLivePaddleCatalogBinding(t *testing.T) {
	offers, err := readNativePaymentCatalog(nativeLiveCatalog)
	require.NoError(t, err)
	require.Len(t, offers, len(nativeLivePrices))
	catalogOffers := make([]payment.NativeOffer, 0, len(offers))
	previousRank := int64(-1)
	for i, want := range nativeLivePrices {
		offer := offers[i]
		require.NotNil(t, offer.Offer.PlanRank, want.offerID)
		require.Greater(t, *offer.Offer.PlanRank, previousRank, "plan ranks must rise with the listed prices")
		previousRank = *offer.Offer.PlanRank
		require.Equal(t, want.offerID, offer.Offer.OfferID)
		require.Equal(t, want.minorUnits, offer.ExpectedMinorUnits)
		require.Equal(t, "monthly", offer.Offer.Profile)
		require.Equal(t, "USD", offer.Offer.Currency)
		require.Len(t, offer.Offer.Lines, 1)
		require.Equal(t, want.priceID, offer.Offer.Lines[0].ProviderPriceRef)
		require.Equal(t, 1, offer.Offer.Lines[0].Quantity)
		require.Equal(t, offer.Offer.OfferID, offer.Terms.OfferID)
		require.Equal(t, offer.Offer.Version, offer.Terms.OfferVersion)
		require.Equal(t, offer.Offer.PolicyVersion, offer.Terms.PolicyVersion)
		catalogOffers = append(catalogOffers, offer.Offer)
	}

	contents, err := os.ReadFile(nativeLiveHostConfig)
	require.NoError(t, err)
	var host struct {
		Scope             payment.NativePaymentScope `json:"scope"`
		WebhookEndpointID string                     `json:"webhookEndpointId"`
		Offers            []payment.NativeOffer      `json:"offers"`
	}
	require.NoError(t, json.Unmarshal(contents, &host))
	require.Equal(t, "ntfset_01m9nsqndjyhryfh2zb3635596", host.WebhookEndpointID, "live notification destination")
	scope := payment.NativePaymentScope{ApplicationID: "gettok", Provider: "paddle", PaymentAccountID: "285500", Environment: "production"}
	require.Equal(t, scope, host.Scope)
	require.Equal(t, catalogOffers, host.Offers)

	for _, checkout := range []bool{false, true} {
		_, err = payment.NewNativeRecurring(payment.NativePaymentConnection{Store: nativeCatalogOnlyStore{}, Scope: scope, Offers: offers, Enabled: checkout})
		require.ErrorIs(t, err, payment.ErrNativePurchaseConflict, "unbound plan rows and groups must refuse startup (checkout %v)", checkout)
	}

	// The same binding is valid in the live scope once the terms are complete.
	for i := range offers {
		offers[i].PlanID = int64(i + 1)
		offers[i].AllowanceUSD = 1
		offers[i].Terms = billing.NativePaidTerms{
			PlanName: offers[i].Terms.PlanName, OfferID: offers[i].Terms.OfferID,
			OfferVersion: offers[i].Terms.OfferVersion, PolicyVersion: offers[i].Terms.PolicyVersion,
			GroupIDs: []int64{1}, Models: []string{"fixture-model"},
			MaxInputBytes: 1024, MaxOutputTokens: 1024, MaxAccepted: 1, MaxRequestCostUSD: 0.01,
		}
	}
	_, err = payment.NewNativeRecurring(payment.NativePaymentConnection{Store: nativeCatalogOnlyStore{}, Scope: scope, Offers: offers})
	require.NoError(t, err)
}
