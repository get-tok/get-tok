package payment

import "testing"

// TestValidNativeOfferScopeProduction pins what each scope may sell. Sandbox keeps
// both profiles; production admits Paddle recurring offers and NOWPayments one-time
// quotes only, so neither provider can sell the other's profile in production and
// no other provider gains a production scope.
func TestValidNativeOfferScopeProduction(t *testing.T) {
	monthly := NativeCatalogOffer{ExpectedMinorUnits: "1600", Offer: NativeOffer{
		ApplicationID: "gettok", OfferID: "monthly-v1", Version: "1", PolicyVersion: "p1", Profile: "monthly", Currency: "USD",
		Lines: []NativeOfferLine{{ProviderPriceRef: "pri_fixture", BenefitSlotID: "native_allowance", Quantity: 1}},
	}}
	oneTime := NativeCatalogOffer{ExpectedMinorUnits: "1600", Offer: NativeOffer{
		ApplicationID: "gettok", OfferID: "one-time-v1", Version: "1", PolicyVersion: "p1", Profile: "one_time", Currency: "USD",
		Lines: []NativeOfferLine{}, FixedQuote: &NativeFixedQuote{QuoteID: "quote-1", BenefitSlotID: "native_allowance", Amount: NativeMoney{Currency: "USD", MinorUnits: "1600"}},
	}}
	mismatched := oneTime
	mismatched.ExpectedMinorUnits = "1500"
	tests := []struct {
		name        string             // Subtest scope and offer pairing.
		provider    string             // Scope payment provider.
		environment string             // Scope environment.
		offer       NativeCatalogOffer // Offer the scope would sell.
		want        bool               // Expected admission.
	}{
		{"sandbox paddle recurring", "paddle", "sandbox", monthly, true},
		{"sandbox NOWPayments one-time", "nowpayments", "sandbox", oneTime, true},
		{"production paddle recurring", "paddle", "production", monthly, true},
		{"production paddle one-time refused", "paddle", "production", oneTime, false},
		{"production NOWPayments one-time", "nowpayments", "production", oneTime, true},
		{"production NOWPayments recurring refused", "nowpayments", "production", monthly, false},
		{"production NOWPayments quote mismatch refused", "nowpayments", "production", mismatched, false},
		{"production unknown provider refused", "other-provider", "production", oneTime, false},
		{"unknown environment refused", "nowpayments", "live", oneTime, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			scope := NativePaymentScope{ApplicationID: "gettok", Provider: tc.provider, PaymentAccountID: "merchant", Environment: tc.environment}
			if got := ValidNativeOfferScope(scope, tc.offer); got != tc.want {
				t.Fatalf("ValidNativeOfferScope(%+v, %s) = %v, want %v", scope, tc.offer.Offer.Profile, got, tc.want)
			}
		})
	}
}
