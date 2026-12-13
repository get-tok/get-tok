package config

import (
	"cmp"
	"errors"
	"net/url"
	"regexp"
)

// native_payments.go validates the optional native recurring and manual payment deployment.
// Checkout enablement is independent from receipt custody and management, so an
// operator can stop new collection while retaining recovery for existing orders.
// Recurring checkout admits the reviewed Paddle merchant for each environment.
// Manual checkout uses independent accounts and credentials. Its profile fixes the
// environment, which must match the recurring scope. Both checkout switches default off.

const (
	// ManualSyntheticProfile is the controlled fixture profile with non-payable transfer destinations.
	ManualSyntheticProfile = "synthetic_crypto_usd_v1"
	// ManualNOWPaymentsSandboxProfile admits provider-issued NOWPayments sandbox TRC20 destinations.
	// It is a bounded external sandbox evaluation, not provider qualification or production admission.
	ManualNOWPaymentsSandboxProfile = "nowpayments_sandbox_evaluation_v1"
	// ManualNOWPaymentsProductionProfile admits provider-issued NOWPayments TRC20 destinations on
	// mainnet for real one-time payments. Checkout and the host both refuse the profile
	// until a qualified production provider is integrated.
	ManualNOWPaymentsProductionProfile = "nowpayments_production_v1"
	// PaddleProductionProfile admits live Paddle checkout for application gettok
	// and the live merchant (Paddle seller 285500) in the production environment.
	PaddleProductionProfile = "paddle_production_285500_v1"
	// paddleProductionMerchant is the live Paddle seller ID bound to PaddleProductionProfile.
	paddleProductionMerchant = "285500"
	// recurringFixtureProfile is the recurring scope's own synthetic fixture profile.
	recurringFixtureProfile = "synthetic_usd_v1"
)

// nativePaymentEnvironmentName limits credential references to ordinary environment variable names supplied by deployment.
var nativePaymentEnvironmentName = regexp.MustCompile(`^[A-Z][A-Z0-9_]{2,127}$`)

// NativeManualPaymentsConfig supplies the optional one-time scope. It is disabled unless explicitly enabled.
type NativeManualPaymentsConfig struct {
	Enabled              bool   `yaml:"enabled"`
	CheckoutEnabled      bool   `yaml:"checkout_enabled"`
	PaymentAccountID     string `yaml:"payment_account_id"`
	ProducerNamespace    string `yaml:"producer_namespace"`
	ServiceSecretEnv     string `yaml:"service_secret_env"`
	CallbackSecretEnv    string `yaml:"callback_secret_env"`
	CatalogFile          string `yaml:"catalog_file"`
	QualificationProfile string `yaml:"qualification_profile"`
	// SimulatedSandboxCollection lets a NOWPayments sandbox payment that finished without
	// receiving crypto grant its period. It is valid only with ManualNOWPaymentsSandboxProfile
	// and must match the payment host's own simulation option; GetTok never trusts the host alone.
	SimulatedSandboxCollection bool `yaml:"simulated_sandbox_collection"`
}

// NativePaymentsConfig supplies deployment identities without storing provider credentials in browser configuration.
type NativePaymentsConfig struct {
	Enabled              bool                       `yaml:"enabled"`               // Explicit payment profile enablement.
	CheckoutEnabled      bool                       `yaml:"checkout_enabled"`      // New native order admission.
	HostURL              string                     `yaml:"host_url"`              // Private payment host origin.
	ApplicationID        string                     `yaml:"application_id"`        // Configured SDK application identity.
	PaymentAccountID     string                     `yaml:"payment_account_id"`    // Canonical merchant account identity.
	Environment          string                     `yaml:"environment"`           // Sandbox or production custody.
	ProducerNamespace    string                     `yaml:"producer_namespace"`    // Stable SDK evidence namespace.
	ServiceSecretEnv     string                     `yaml:"service_secret_env"`    // Private command credential reference.
	CallbackSecretEnv    string                     `yaml:"callback_secret_env"`   // Independent receipt credential reference.
	CatalogFile          string                     `yaml:"catalog_file"`          // Bounded server-owned immutable catalog.
	QualificationProfile string                     `yaml:"qualification_profile"` // Explicit supported fixture qualification.
	Manual               NativeManualPaymentsConfig `yaml:"manual"`                // Optional separate one-time custody scope.
	// PlanChanges opens mid-period plan changes for recurring purchases. Payers can
	// request one only while checkout_enabled is also on, and the payment host must
	// have its own planChanges flag on. The manual scope never takes it. Default false.
	PlanChanges bool `yaml:"plan_changes"`
}

// Validate rejects incomplete private transport or unqualified new collection configuration.
// Disabled installations require no payment secrets. Enabled custody supports
// retained production evidence, while new checkout requires an admitted profile
// for its environment. The optional manual scope must remain isolated from
// recurring custody and share its environment, so a sandbox evaluation can never
// run next to production custody and production crypto never next to a sandbox.
func (c NativePaymentsConfig) Validate() error {
	if c.Manual.Enabled {
		manual := c.ManualSettings()
		profile := c.Manual.QualificationProfile
		if !c.Enabled || manual.Environment == "" || manual.Environment != c.Environment ||
			manual.PaymentAccountID == c.PaymentAccountID || manual.ProducerNamespace == c.ProducerNamespace ||
			manual.ServiceSecretEnv == c.ServiceSecretEnv || manual.ServiceSecretEnv == c.CallbackSecretEnv ||
			manual.CallbackSecretEnv == c.ServiceSecretEnv || manual.CallbackSecretEnv == c.CallbackSecretEnv {
			// The message names the environment the selected profile needs, so an operator who put
			// a sandbox profile next to production custody, or the reverse, sees which side to fix.
			// An unknown profile has no environment and keeps the original sandbox wording.
			return errors.New("native_payments.manual requires a separate " + cmp.Or(manual.Environment, "sandbox") + " scope with an admitted manual profile")
		}
		if c.Manual.SimulatedSandboxCollection && profile != ManualNOWPaymentsSandboxProfile {
			return errors.New("native_payments.manual.simulated_sandbox_collection requires the NOWPayments sandbox evaluation profile")
		}
		if err := manual.validateProfile(profile); err != nil {
			return err
		}
	} else if c.Manual.SimulatedSandboxCollection {
		return errors.New("native_payments.manual.simulated_sandbox_collection requires an enabled manual scope")
	}
	return c.validateProfile(recurringFixtureProfile)
}

// ManualSettings retains the same host and application, but never the recurring financial namespace.
// The manual profile, not the recurring block, selects the manual environment; an unknown
// profile yields an empty environment that validation and the payment host client refuse.
func (c NativePaymentsConfig) ManualSettings() NativePaymentsConfig {
	m := c.Manual
	return NativePaymentsConfig{
		Enabled: m.Enabled, CheckoutEnabled: m.CheckoutEnabled, HostURL: c.HostURL,
		ApplicationID: c.ApplicationID, PaymentAccountID: m.PaymentAccountID, Environment: manualProfileEnvironment(m.QualificationProfile),
		ProducerNamespace: m.ProducerNamespace, ServiceSecretEnv: m.ServiceSecretEnv, CallbackSecretEnv: m.CallbackSecretEnv,
		CatalogFile: m.CatalogFile, QualificationProfile: m.QualificationProfile,
	}
}

// manualProfileEnvironment names the only environment an admitted manual profile runs in,
// or "" for a profile that is not admitted.
func manualProfileEnvironment(profile string) string {
	switch profile {
	case ManualSyntheticProfile, ManualNOWPaymentsSandboxProfile:
		return "sandbox"
	case ManualNOWPaymentsProductionProfile:
		return "production"
	default:
		return ""
	}
}

// PinsLocalTariff reports whether native admission requires every model price to
// stay the local tariff the plans were sold on. Production plans are priced from
// a local supplement, so admission and startup refuse a model whose price a
// catalog refresh or a group card has taken over. Sandbox evaluation sells
// against ordinary catalog prices and keeps them. Only the environment counts, so
// a production deployment that switches the payment profile off still guards the
// grants it already sold. The pin covers the whole environment, not one offer: a
// future live plan priced by the remote catalog needs its own pin rule first.
func (c NativePaymentsConfig) PinsLocalTariff() bool {
	return c.Environment == "production"
}

// validateProfile admits private custody and checks the selected checkout scope.
// Only recurring custody can use the reviewed Paddle merchants, the sandbox one
// in sandbox and the live one in production; manual custody must match its own
// selected profile and cannot inherit either exception.
func (c NativePaymentsConfig) validateProfile(profile string) error {
	if !c.Enabled {
		return nil
	}
	u, err := url.Parse(c.HostURL)
	validOrigin := err == nil && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/") &&
		(u.Scheme == "https" || (u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")))
	if !validOrigin {
		return errors.New("native_payments.host_url requires HTTPS or loopback HTTP")
	}
	if c.ApplicationID == "" || len(c.ApplicationID) > 256 || c.PaymentAccountID == "" || len(c.PaymentAccountID) > 256 || c.ProducerNamespace == "" || len(c.ProducerNamespace) > 256 ||
		(c.Environment != "sandbox" && c.Environment != "production") {
		return errors.New("native_payments requires a fixed financial namespace")
	}
	if !nativePaymentEnvironmentName.MatchString(c.ServiceSecretEnv) || !nativePaymentEnvironmentName.MatchString(c.CallbackSecretEnv) || c.ServiceSecretEnv == c.CallbackSecretEnv {
		return errors.New("native_payments requires separate service and receipt credential references")
	}
	if !c.CheckoutEnabled {
		return nil
	}
	if c.CatalogFile == "" {
		return errors.New("native_payments checkout requires a catalog")
	}
	if c.Environment == "production" {
		if profile == ManualNOWPaymentsProductionProfile && c.QualificationProfile == profile {
			return errors.New("native_payments.manual.checkout_enabled requires a qualified NOWPayments production provider")
		}
		if profile != recurringFixtureProfile || c.QualificationProfile != PaddleProductionProfile {
			return errors.New("native_payments production checkout requires the live Paddle profile")
		}
		if c.ApplicationID != "gettok" || c.PaymentAccountID != paddleProductionMerchant {
			return errors.New("native_payments live Paddle checkout requires application gettok and merchant 285500")
		}
		return nil
	}
	switch {
	case c.QualificationProfile == profile:
	case profile == recurringFixtureProfile && c.QualificationProfile == "paddle_sandbox_evaluation_47300_v1":
		if c.ApplicationID != "gettok" || c.PaymentAccountID != "47300" {
			return errors.New("native_payments sandbox evaluation requires application gettok and merchant 47300")
		}
	default:
		return errors.New("native_payments checkout requires an admitted sandbox profile")
	}
	return nil
}
