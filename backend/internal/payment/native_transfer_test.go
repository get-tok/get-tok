package payment

import "testing"

// TestNativeTransferPolicyBoundary protects the money boundary of direct-transfer
// checkout. A synthetic deployment must never retain a payable address, and the
// sandbox evaluation must reject a mistyped address before the buyer can see it.
func TestNativeTransferPolicyBoundary(t *testing.T) {
	const tron = "TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD6z" // synthetic address with a valid Base58Check checksum, not a real account
	tests := []struct {
		name     string
		policy   NativeTransferPolicy
		transfer NativeTransfer
		want     bool
	}{
		{"synthetic fixture", NativeTransferSynthetic, NativeTransfer{Address: "syntheticTRONaddress123456789", Asset: "usdttrc20", Amount: "0.25"}, true},
		{"synthetic refuses payable address", NativeTransferSynthetic, NativeTransfer{Address: tron, Asset: "usdttrc20", Amount: "20"}, false},
		{"sandbox accepts provider address", NativeTransferSandboxTron, NativeTransfer{Address: tron, Asset: "usdttrc20", Amount: "20.123456"}, true},
		{"sandbox refuses fixture address", NativeTransferSandboxTron, NativeTransfer{Address: "syntheticTRONaddress123456789", Asset: "usdttrc20", Amount: "1"}, false},
		{"sandbox refuses checksum typo", NativeTransferSandboxTron, NativeTransfer{Address: "TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD61", Asset: "usdttrc20", Amount: "1"}, false},
		{"sandbox refuses non-base58 character", NativeTransferSandboxTron, NativeTransfer{Address: "TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD60", Asset: "usdttrc20", Amount: "1"}, false},
		{"sandbox refuses other network", NativeTransferSandboxTron, NativeTransfer{Address: tron, Asset: "usdterc20", Amount: "1"}, false},
		{"sandbox refuses zero amount", NativeTransferSandboxTron, NativeTransfer{Address: tron, Asset: "usdttrc20", Amount: "0.000"}, false},
		{"sandbox refuses exponent amount", NativeTransferSandboxTron, NativeTransfer{Address: tron, Asset: "usdttrc20", Amount: "1e2"}, false},
		{"production accepts provider address", NativeTransferProductionTron, NativeTransfer{Address: tron, Asset: "usdttrc20", Amount: "16.000000"}, true},
		{"production refuses fixture address", NativeTransferProductionTron, NativeTransfer{Address: "syntheticTRONaddress123456789", Asset: "usdttrc20", Amount: "1"}, false},
		{"production refuses checksum typo", NativeTransferProductionTron, NativeTransfer{Address: "TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD61", Asset: "usdttrc20", Amount: "1"}, false},
		{"production refuses other network", NativeTransferProductionTron, NativeTransfer{Address: tron, Asset: "usdterc20", Amount: "1"}, false},
		{"unknown policy refuses everything", NativeTransferPolicy("production"), NativeTransfer{Address: tron, Asset: "usdttrc20", Amount: "1"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.transfer.ValidFor(tc.policy); got != tc.want {
				t.Fatalf("ValidFor(%q) = %v, want %v", tc.policy, got, tc.want)
			}
		})
	}
}

// TestNativeTransferPolicyScopes pins which store scope may hold each policy. The
// production NOWPayments scope must accept only the production policy, so it can
// never fall back to fixture or sandbox destinations, and no sandbox scope or other
// production provider may hold the production policy.
func TestNativeTransferPolicyScopes(t *testing.T) {
	scope := func(provider, environment string) NativePaymentScope {
		return NativePaymentScope{ApplicationID: "gettok", Provider: provider, PaymentAccountID: "merchant", Environment: environment}
	}
	tests := []struct {
		name   string               // Subtest store selection.
		policy NativeTransferPolicy // Configured transfer policy.
		scope  NativePaymentScope   // Store financial scope.
		want   bool                 // Expected admission.
	}{
		{"synthetic in sandbox", NativeTransferSynthetic, scope("nowpayments", "sandbox"), true},
		{"synthetic beside production recurring", NativeTransferSynthetic, scope("paddle", "production"), true},
		{"synthetic refused for production NOWPayments", NativeTransferSynthetic, scope("nowpayments", "production"), false},
		{"sandbox policy in sandbox", NativeTransferSandboxTron, scope("nowpayments", "sandbox"), true},
		{"sandbox policy refused for production NOWPayments", NativeTransferSandboxTron, scope("nowpayments", "production"), false},
		{"sandbox policy refused for production recurring", NativeTransferSandboxTron, scope("paddle", "production"), false},
		{"production policy for production NOWPayments", NativeTransferProductionTron, scope("nowpayments", "production"), true},
		{"production policy refused in sandbox", NativeTransferProductionTron, scope("nowpayments", "sandbox"), false},
		{"production policy refused for production recurring", NativeTransferProductionTron, scope("paddle", "production"), false},
		{"unknown policy refused", NativeTransferPolicy("production"), scope("nowpayments", "production"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.policy.AdmitsScope(tc.scope); got != tc.want {
				t.Fatalf("AdmitsScope(%+v) for %q = %v, want %v", tc.scope, tc.policy, got, tc.want)
			}
		})
	}
}
