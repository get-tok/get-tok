package config

import (
	"errors"
	"net/url"
	"regexp"
)

// native_payments.go validates the optional native recurring payment deployment.
// Checkout enablement is independent from receipt custody and management, so an
// operator can stop new collection while retaining recovery for existing orders.
// Private host origins and independent credential references are checked before
// enabled installations can admit either checkout profile.
//
// New checkout requires an explicitly admitted sandbox profile and a separate
// catalog. The merchant-specific Paddle evaluation profile permits testing; it
// makes no provider qualification or production-readiness claim. Native catalog
// and evidence validation continue to own commercial terms and paid grants.

// nativePaymentEnvironmentName limits credential references to ordinary environment variable names supplied by deployment.
var nativePaymentEnvironmentName = regexp.MustCompile(`^[A-Z][A-Z0-9_]{2,127}$`)

// NativePaymentsConfig supplies deployment identities without storing provider credentials in browser configuration.
type NativePaymentsConfig struct {
	Enabled           bool   `yaml:"enabled"`             // Explicit payment profile enablement.
	CheckoutEnabled   bool   `yaml:"checkout_enabled"`    // New native order admission.
	HostURL           string `yaml:"host_url"`            // Private payment host origin.
	ApplicationID     string `yaml:"application_id"`      // Configured SDK application identity.
	PaymentAccountID  string `yaml:"payment_account_id"`  // Canonical merchant account identity.
	Environment       string `yaml:"environment"`         // Sandbox or production custody.
	ProducerNamespace string `yaml:"producer_namespace"`  // Stable SDK evidence namespace.
	ServiceSecretEnv  string `yaml:"service_secret_env"`  // Private command credential reference.
	CallbackSecretEnv string `yaml:"callback_secret_env"` // Independent receipt credential reference.
	CatalogFile       string `yaml:"catalog_file"`        // Bounded server-owned immutable catalog.

	// QualificationProfile selects an admitted checkout profile only when checkout
	// is enabled. Evaluation permission does not establish provider qualification.
	QualificationProfile string `yaml:"qualification_profile"`
}

// Validate rejects incomplete private transport or unsupported new collection configuration.
// Disabled installations require no payment secrets. Enabled custody supports
// retained production evidence independently of the checkout profile. New checkout
// requires a catalog and an explicit sandbox profile; external evaluation is
// restricted to the reviewed GetTok application and Paddle sandbox merchant.
// Unknown profiles fail closed when checkout is enabled, without affecting
// retained-evidence custody when checkout is disabled.
func (c NativePaymentsConfig) Validate() error {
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
	if c.CatalogFile == "" || c.Environment != "sandbox" {
		return errors.New("native_payments checkout requires a catalog and sandbox environment")
	}
	switch c.QualificationProfile {
	case "synthetic_usd_v1":
	case "paddle_sandbox_evaluation_47300_v1":
		if c.ApplicationID != "gettok" || c.PaymentAccountID != "47300" {
			return errors.New("native_payments sandbox evaluation requires application gettok and merchant 47300")
		}
	default:
		return errors.New("native_payments checkout requires an admitted sandbox profile")
	}
	return nil
}
