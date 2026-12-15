package config

import (
	"os"
	"strings"
	"testing"
)

// TestNativePaymentsConfigCheckoutProfiles selects checkout profiles with an
// otherwise valid private deployment. It protects explicit sandbox evaluation,
// merchant binding and the refusal of production or unknown checkout profiles.
func TestNativePaymentsConfigCheckoutProfiles(t *testing.T) {
	tests := []struct {
		name      string                      // Subtest admission case.
		configure func(*NativePaymentsConfig) // Selected deployment input mutation.
		wantError string                      // Expected refusal or empty success.
	}{
		{name: "reviewed external sandbox evaluation"},
		{
			name: "existing synthetic sandbox",
			configure: func(c *NativePaymentsConfig) {
				c.QualificationProfile = "synthetic_usd_v1"
				c.PaymentAccountID = "synthetic-account"
			},
		},
		{
			name: "production evaluation",
			configure: func(c *NativePaymentsConfig) {
				c.Environment = "production"
			},
			wantError: "live Paddle profile",
		},
		{
			name: "production synthetic",
			configure: func(c *NativePaymentsConfig) {
				c.Environment = "production"
				c.QualificationProfile = "synthetic_usd_v1"
			},
			wantError: "live Paddle profile",
		},
		{
			// The manual production profile belongs to the manual scope only; recurring
			// checkout cannot borrow it to open production collection.
			name: "production manual profile on recurring checkout",
			configure: func(c *NativePaymentsConfig) {
				c.Environment = "production"
				c.QualificationProfile = ManualNOWPaymentsProductionProfile
			},
			wantError: "live Paddle profile",
		},
		{
			name: "live profile in sandbox",
			configure: func(c *NativePaymentsConfig) {
				c.QualificationProfile = PaddleProductionProfile
				c.PaymentAccountID = "285500"
			},
			wantError: "admitted sandbox profile",
		},
		{
			name: "missing explicit profile",
			configure: func(c *NativePaymentsConfig) {
				c.QualificationProfile = ""
			},
			wantError: "admitted sandbox profile",
		},
		{
			name: "unknown profile",
			configure: func(c *NativePaymentsConfig) {
				c.QualificationProfile = "paddle_sandbox_evaluation_47300_v2"
			},
			wantError: "admitted sandbox profile",
		},
		{
			name: "different merchant",
			configure: func(c *NativePaymentsConfig) {
				c.PaymentAccountID = "47301"
			},
			wantError: "application gettok and merchant 47300",
		},
		{
			name: "different application",
			configure: func(c *NativePaymentsConfig) {
				c.ApplicationID = "another-application"
			},
			wantError: "application gettok and merchant 47300",
		},
		{
			name: "missing catalog",
			configure: func(c *NativePaymentsConfig) {
				c.CatalogFile = ""
			},
			wantError: "requires a catalog",
		},
		{
			name: "shared private credentials",
			configure: func(c *NativePaymentsConfig) {
				c.CallbackSecretEnv = c.ServiceSecretEnv
			},
			wantError: "separate service and receipt credential references",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := nativePaymentsEvaluationConfig()
			if tt.configure != nil {
				tt.configure(&cfg)
			}
			err := cfg.Validate()
			if tt.wantError == "" {
				if err != nil {
					t.Fatalf("Validate() unexpected refusal: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("Validate() = %v, want refusal containing %q", err, tt.wantError)
			}
		})
	}
}

// TestNativePaymentsConfigLiveProfile checks the live Paddle merchant profile.
// The production recurring checkout profile is bound to application gettok
// and seller 285500, and the deployment keeps it closed until checkout_enabled.
func TestNativePaymentsConfigLiveProfile(t *testing.T) {
	tests := []struct {
		name      string                      // Subtest admission case.
		configure func(*NativePaymentsConfig) // Selected deployment input mutation.
		wantError string                      // Expected refusal or empty success.
	}{
		{name: "reviewed live merchant"},
		{
			name:      "different merchant",
			configure: func(c *NativePaymentsConfig) { c.PaymentAccountID = "47300" },
			wantError: "application gettok and merchant 285500",
		},
		{
			name:      "different application",
			configure: func(c *NativePaymentsConfig) { c.ApplicationID = "another-application" },
			wantError: "application gettok and merchant 285500",
		},
		{
			name:      "missing catalog",
			configure: func(c *NativePaymentsConfig) { c.CatalogFile = "" },
			wantError: "requires a catalog",
		},
		{
			name:      "unknown live profile",
			configure: func(c *NativePaymentsConfig) { c.QualificationProfile = "paddle_production_285500_v2" },
			wantError: "live Paddle profile",
		},
		{
			name:      "sandbox evaluation profile",
			configure: func(c *NativePaymentsConfig) { c.QualificationProfile = "paddle_sandbox_evaluation_47300_v1" },
			wantError: "live Paddle profile",
		},
		{
			name: "manual scope beside live checkout",
			configure: func(c *NativePaymentsConfig) {
				c.Manual = NativeManualPaymentsConfig{
					Enabled: true, CheckoutEnabled: true, PaymentAccountID: "synthetic-manual",
					ProducerNamespace: "synthetic-manual-evidence", ServiceSecretEnv: "GETTOK_TEST_MANUAL_SERVICE",
					CallbackSecretEnv: "GETTOK_TEST_MANUAL_CALLBACK", CatalogFile: "synthetic-manual-catalog.json",
					QualificationProfile: ManualSyntheticProfile,
				}
			},
			wantError: "separate sandbox scope",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := nativePaymentsLiveConfig()
			if tt.configure != nil {
				tt.configure(&cfg)
			}
			err := cfg.Validate()
			if tt.wantError == "" {
				if err != nil {
					t.Fatalf("Validate() unexpected refusal: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("Validate() = %v, want refusal containing %q", err, tt.wantError)
			}
		})
	}

	// The prepared live deployment stays closed: only checkout_enabled opens it.
	closed := nativePaymentsLiveConfig()
	closed.CheckoutEnabled = false
	closed.PaymentAccountID = "47300"
	if err := closed.Validate(); err != nil {
		t.Fatalf("Validate() refused closed live custody: %v", err)
	}
}

// TestNativePaymentsLiveExampleOpensWithOneVariable decodes the live example
// block through environment interpolation and configuration validation. Without
// the switch variable checkout stays closed, and the variable alone flips it.
// An empty value falls back to the closed default and "0" is false, while a
// value such as "yes" stops config loading instead of guessing either way. The
// live example always pins the local model tariff. Startup still needs a
// filled-in catalog file either way.
func TestNativePaymentsLiveExampleOpensWithOneVariable(t *testing.T) {
	contents, err := os.ReadFile("../../../deploy/native-payments/paddle-production-285500-v1.gettok-config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name    string            // Subtest deployment state.
		env     map[string]string // GetTok process environment.
		open    bool              // Expected checkout admission.
		refused bool              // Expected config loading failure.
	}{
		{name: "switch unset", env: map[string]string{}},
		{name: "switch empty", env: map[string]string{"GETTOK_NATIVE_CHECKOUT_ENABLED": ""}},
		{name: "switch false", env: map[string]string{"GETTOK_NATIVE_CHECKOUT_ENABLED": "false"}},
		{name: "switch zero", env: map[string]string{"GETTOK_NATIVE_CHECKOUT_ENABLED": "0"}},
		{name: "switch true", env: map[string]string{"GETTOK_NATIVE_CHECKOUT_ENABLED": "true"}, open: true},
		{name: "switch yes", env: map[string]string{"GETTOK_NATIVE_CHECKOUT_ENABLED": "yes"}, refused: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			doc, _, err := parseConfigDocument(contents, "live.yaml")
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := interpolateEnvReferences(doc, func(name string) (string, bool) { v, ok := tt.env[name]; return v, ok })
			if err != nil {
				t.Fatal(err)
			}
			cfg := defaultConfig()
			if _, err := decodeConfigNode(resolved, &cfg); tt.refused || err != nil {
				if tt.refused != (err != nil) || !strings.Contains(err.Error(), "checkout_enabled") {
					t.Fatalf("decode error = %v, want refused=%v naming checkout_enabled", err, tt.refused)
				}
				return
			}
			if !cfg.NativePayments.PinsLocalTariff() {
				t.Fatal("the live example must pin the local model tariff")
			}
			if !cfg.NativePayments.Enabled || cfg.NativePayments.CheckoutEnabled != tt.open {
				t.Fatalf("enabled=%v checkout=%v, want custody with checkout=%v", cfg.NativePayments.Enabled, cfg.NativePayments.CheckoutEnabled, tt.open)
			}
			if err := cfg.NativePayments.Validate(); err != nil {
				t.Fatalf("Validate() refused the live example: %v", err)
			}
		})
	}
}

// TestNativePaymentsConfigDisabledCheckoutPreservesCustody uses an enabled
// custody deployment with checkout disabled. Catalog and checkout qualification
// remain optional for sandbox and production retained-evidence recovery.
func TestNativePaymentsConfigDisabledCheckoutPreservesCustody(t *testing.T) {
	for _, environment := range []string{"sandbox", "production"} {
		t.Run(environment, func(t *testing.T) {
			cfg := nativePaymentsEvaluationConfig()
			cfg.CheckoutEnabled = false
			cfg.Environment = environment
			cfg.CatalogFile = ""
			cfg.PaymentAccountID = "retained-merchant"
			for _, profile := range []string{"", "synthetic_usd_v1", "paddle_sandbox_evaluation_47300_v1", "retained-profile"} {
				cfg.QualificationProfile = profile
				if err := cfg.Validate(); err != nil {
					t.Fatalf("Validate() profile %q refused retained custody: %v", profile, err)
				}
			}
			cfg.CallbackSecretEnv = cfg.ServiceSecretEnv
			if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "separate service and receipt credential references") {
				t.Fatalf("Validate() = %v, want distinct credential refusal", err)
			}
		})
	}
}

// TestNativePaymentsConfigDisabledNeedsNoCredentials supplies the inactive zero
// configuration. It protects default-off installations from requiring payment
// secrets or admitting checkout merely because an evaluation profile exists.
func TestNativePaymentsConfigDisabledNeedsNoCredentials(t *testing.T) {
	cfg := NativePaymentsConfig{}
	if cfg.Enabled || cfg.CheckoutEnabled {
		t.Fatal("zero configuration enables native payments or checkout")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() refused inactive installation: %v", err)
	}
}

// TestNativePaymentsConfigSeparateManualScope checks coexistence with the reviewed
// Paddle merchant. Sharing custody credentials or selecting a recurring profile
// for the one-time provider must remain invalid even when checkout is enabled.
func TestNativePaymentsConfigSeparateManualScope(t *testing.T) {
	cfg := nativePaymentsEvaluationConfig()
	cfg.Manual = NativeManualPaymentsConfig{
		Enabled:              true,
		CheckoutEnabled:      true,
		PaymentAccountID:     "synthetic-manual",
		ProducerNamespace:    "synthetic-manual-evidence",
		ServiceSecretEnv:     "GETTOK_TEST_MANUAL_SERVICE",
		CallbackSecretEnv:    "GETTOK_TEST_MANUAL_CALLBACK",
		CatalogFile:          "synthetic-manual-catalog.json",
		QualificationProfile: "synthetic_crypto_usd_v1",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("distinct manual scope refused: %v", err)
	}
	shared := cfg
	shared.Manual.ServiceSecretEnv = cfg.ServiceSecretEnv
	if err := shared.Validate(); err == nil {
		t.Fatal("shared service credentials admitted")
	}
	wrong := cfg
	wrong.Manual.QualificationProfile = cfg.QualificationProfile
	if err := wrong.Validate(); err == nil {
		t.Fatal("recurring profile admitted for manual scope")
	}
	evaluation := cfg
	evaluation.Manual.QualificationProfile = ManualNOWPaymentsSandboxProfile
	if err := evaluation.Validate(); err != nil {
		t.Fatalf("NOWPayments sandbox evaluation refused: %v", err)
	}
	production := evaluation
	production.Environment = "production"
	if err := production.Validate(); err == nil {
		t.Fatal("NOWPayments sandbox evaluation admitted outside sandbox")
	}
	// Simulated sandbox collection grants periods no crypto paid for, so only the explicit
	// NOWPayments sandbox evaluation may enable it.
	simulated := evaluation
	simulated.Manual.SimulatedSandboxCollection = true
	if err := simulated.Validate(); err != nil {
		t.Fatalf("simulated collection refused for the NOWPayments sandbox evaluation: %v", err)
	}
	synthetic := cfg
	synthetic.Manual.SimulatedSandboxCollection = true
	if err := synthetic.Validate(); err == nil {
		t.Fatal("simulated collection admitted for the synthetic profile")
	}
	disabled := simulated
	disabled.Manual.Enabled = false
	if err := disabled.Validate(); err == nil {
		t.Fatal("simulated collection admitted without a manual scope")
	}
	unknown := cfg
	unknown.Manual.QualificationProfile = "nowpayments_production_v2"
	if err := unknown.Validate(); err == nil {
		t.Fatal("unknown manual profile admitted")
	}
	// The production profile fixes a production manual scope, which cannot sit next to sandbox custody.
	productionManual := cfg
	productionManual.Manual.QualificationProfile = ManualNOWPaymentsProductionProfile
	if err := productionManual.Validate(); err == nil || !strings.Contains(err.Error(), "separate production scope") {
		t.Fatalf("NOWPayments production profile admitted next to sandbox custody: %v", err)
	}
}

// TestNativePaymentsConfigProductionManualProfile checks the NOWPayments production
// profile next to production recurring custody. The manual profile requires its own
// financial identities and credentials. It refuses checkout until the provider
// qualifies, as well as simulated collection and a sandbox neighbor.
func TestNativePaymentsConfigProductionManualProfile(t *testing.T) {
	tests := []struct {
		name      string                      // Subtest admission case.
		configure func(*NativePaymentsConfig) // Selected deployment input mutation.
		wantError string                      // Expected refusal or empty success.
	}{
		{
			name:      "open production manual checkout",
			wantError: "requires a qualified NOWPayments production provider",
		},
		{
			name:      "closed production manual checkout",
			configure: func(c *NativePaymentsConfig) { c.Manual.CheckoutEnabled = false },
		},
		{
			name:      "closed production manual checkout without a catalog",
			configure: func(c *NativePaymentsConfig) { c.Manual.CheckoutEnabled = false; c.Manual.CatalogFile = "" },
		},
		{
			name:      "missing catalog",
			configure: func(c *NativePaymentsConfig) { c.Manual.CatalogFile = "" },
			wantError: "requires a catalog",
		},
		{
			name:      "sandbox recurring custody",
			configure: func(c *NativePaymentsConfig) { c.Environment = "sandbox" },
			wantError: "separate production scope",
		},
		{
			name:      "sandbox evaluation next to production",
			configure: func(c *NativePaymentsConfig) { c.Manual.QualificationProfile = ManualNOWPaymentsSandboxProfile },
			wantError: "separate sandbox scope",
		},
		{
			name:      "synthetic manual profile next to production",
			configure: func(c *NativePaymentsConfig) { c.Manual.QualificationProfile = ManualSyntheticProfile },
			wantError: "separate sandbox scope",
		},
		{
			name:      "simulated sandbox collection",
			configure: func(c *NativePaymentsConfig) { c.Manual.SimulatedSandboxCollection = true },
			wantError: "requires the NOWPayments sandbox evaluation profile",
		},
		{
			name:      "shared merchant",
			configure: func(c *NativePaymentsConfig) { c.Manual.PaymentAccountID = c.PaymentAccountID },
			wantError: "separate production scope",
		},
		{
			name:      "shared credentials",
			configure: func(c *NativePaymentsConfig) { c.Manual.CallbackSecretEnv = c.CallbackSecretEnv },
			wantError: "separate production scope",
		},
		{
			name:      "recurring custody disabled",
			configure: func(c *NativePaymentsConfig) { c.Enabled = false },
			wantError: "separate production scope",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := nativePaymentsProductionManualConfig()
			if tt.configure != nil {
				tt.configure(&cfg)
			}
			err := cfg.Validate()
			if tt.wantError == "" {
				if err != nil {
					t.Fatalf("Validate() unexpected refusal: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("Validate() = %v, want refusal containing %q", err, tt.wantError)
			}
		})
	}
	if got := nativePaymentsProductionManualConfig().ManualSettings().Environment; got != "production" {
		t.Fatalf("manual production profile resolved environment %q", got)
	}
}

// TestNativePaymentsNOWPaymentsProductionExampleRefusesOpenCheckout decodes the
// example through environment interpolation. The manual switch cannot open
// unqualified production checkout; closed recurring custody remains valid.
func TestNativePaymentsNOWPaymentsProductionExampleRefusesOpenCheckout(t *testing.T) {
	contents, err := os.ReadFile("../../../deploy/native-payments/nowpayments-production-v1.gettok-config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string            // Subtest deployment state.
		env  map[string]string // GetTok process environment.
		open bool              // Requested manual checkout state before validation.
	}{
		{name: "switch unset", env: map[string]string{}},
		{name: "switch false", env: map[string]string{"GETTOK_NATIVE_MANUAL_CHECKOUT_ENABLED": "false"}},
		{name: "switch true", env: map[string]string{"GETTOK_NATIVE_MANUAL_CHECKOUT_ENABLED": "true"}, open: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			doc, _, err := parseConfigDocument(contents, "nowpayments-production.yaml")
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := interpolateEnvReferences(doc, func(name string) (string, bool) { v, ok := tt.env[name]; return v, ok })
			if err != nil {
				t.Fatal(err)
			}
			cfg := defaultConfig()
			if _, err := decodeConfigNode(resolved, &cfg); err != nil {
				t.Fatal(err)
			}
			native := cfg.NativePayments
			if !native.Enabled || native.CheckoutEnabled || !native.Manual.Enabled || native.Manual.CheckoutEnabled != tt.open ||
				native.Manual.QualificationProfile != ManualNOWPaymentsProductionProfile || native.Manual.SimulatedSandboxCollection {
				t.Fatalf("native payments %+v, want production custody with manual checkout=%v", native, tt.open)
			}
			err = native.Validate()
			if tt.open {
				if err == nil || !strings.Contains(err.Error(), "requires a qualified NOWPayments production provider") {
					t.Fatalf("Validate() = %v, want unqualified production checkout refusal", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() refused the production example: %v", err)
			}
		})
	}
}

// nativePaymentsProductionManualConfig returns production recurring custody with closed
// recurring checkout and a requested (not yet admitted) production manual checkout.
func nativePaymentsProductionManualConfig() NativePaymentsConfig {
	cfg := nativePaymentsEvaluationConfig()
	cfg.CheckoutEnabled = false
	cfg.PaymentAccountID = "285500"
	cfg.Environment = "production"
	cfg.ProducerNamespace = "gettok-paddle-production-285500-v1"
	cfg.Manual = NativeManualPaymentsConfig{
		Enabled: true, CheckoutEnabled: true, PaymentAccountID: "nowpayments-production",
		ProducerNamespace: "gettok-nowpayments-production-v1", ServiceSecretEnv: "GETTOK_TEST_MANUAL_SERVICE",
		CallbackSecretEnv: "GETTOK_TEST_MANUAL_CALLBACK", CatalogFile: "nowpayments-production-catalog.json",
		QualificationProfile: ManualNOWPaymentsProductionProfile,
	}
	return cfg
}

// nativePaymentsLiveConfig returns the prepared live deployment with checkout opened.
func nativePaymentsLiveConfig() NativePaymentsConfig {
	cfg := nativePaymentsEvaluationConfig()
	cfg.HostURL = "http://127.0.0.1:8787"
	cfg.PaymentAccountID = "285500"
	cfg.Environment = "production"
	cfg.ProducerNamespace = "gettok-paddle-production-285500-v1"
	cfg.CatalogFile = "/app/data/native-payments/paddle-production-285500-v1.catalog.json"
	cfg.QualificationProfile = PaddleProductionProfile
	return cfg
}

// nativePaymentsEvaluationConfig returns a complete deployment without reading payment secrets.
func nativePaymentsEvaluationConfig() NativePaymentsConfig {
	return NativePaymentsConfig{
		Enabled:              true,
		CheckoutEnabled:      true,
		HostURL:              "http://127.0.0.1:18425",
		ApplicationID:        "gettok",
		PaymentAccountID:     "47300",
		Environment:          "sandbox",
		ProducerNamespace:    "gettok-paddle-sandbox-47300-v1",
		ServiceSecretEnv:     "GETTOK_TEST_PAYMENT_SERVICE",
		CallbackSecretEnv:    "GETTOK_TEST_PAYMENT_CALLBACK",
		CatalogFile:          "reviewed-sandbox-catalog.json",
		QualificationProfile: "paddle_sandbox_evaluation_47300_v1",
	}
}
