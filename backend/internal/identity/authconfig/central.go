package authconfig

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// central.go defines the opt-in deployment boundary for shared authentication.
// These values are startup configuration, separate from mutable generic OIDC
// settings. A deployment chooses its authority continuity, exact browser origin,
// confidential human client and separate workload client before any account can
// become central-managed. Existing installations retain current authentication
// paths when this switch is absent.
//
// Production endpoints require HTTPS and canonical URLs without credentials,
// fragments or query overrides. A separately named TEST loopback profile permits
// local native integration fixtures; it cannot admit remote HTTP endpoints.
// Legacy migration has an additional default-off TEST profile and no production
// alias. Qualifying a recovery policy requires a deliberate configuration and
// contract change instead of interpreting a boolean as independent proof.

// CentralIdentityConfig holds startup-pinned authority, browser and workload authentication inputs.
type CentralIdentityConfig struct {
	Enabled                 bool     `yaml:"enabled"`                   // explicit shared-authentication activation
	Origin                  string   `yaml:"origin"`                    // exact browser origin without trailing slash
	APIURL                  string   `yaml:"api_url"`                   // trusted Identity Connect base URL
	IssuerURL               string   `yaml:"issuer_url"`                // exact Keycloak realm issuer
	AuthorityIncarnation    string   `yaml:"authority_incarnation"`     // configured authority continuity
	ConsumerID              string   `yaml:"consumer_id"`               // logical consumer attachment identifier
	ClientID                string   `yaml:"client_id"`                 // confidential browser-flow client
	ClientSecret            string   `yaml:"client_secret"`             // server-held browser client secret
	WorkloadClientID        string   `yaml:"workload_client_id"`        // distinct consumer status client
	WorkloadClientSecret    string   `yaml:"workload_client_secret"`    // server-held workload secret
	ClosureEnabled          bool     `yaml:"closure_enabled"`           // explicit terminal participation activation
	TerminalClientID        string   `yaml:"terminal_client_id"`        // distinct terminal-purpose confidential client
	TerminalClientSecret    string   `yaml:"terminal_client_secret"`    // server-held terminal client secret
	LifecycleBrokerURL      string   `yaml:"lifecycle_broker_url"`      // exact ordinary-delivery broker endpoint
	LifecycleBrokerUser     string   `yaml:"lifecycle_broker_user"`     // separate scoped broker username
	LifecycleBrokerPassword string   `yaml:"lifecycle_broker_password"` // confidential broker transport credential
	LifecycleStream         string   `yaml:"lifecycle_stream"`          // preprovisioned recipient stream name
	LifecycleDurable        string   `yaml:"lifecycle_durable"`         // preprovisioned persistent recipient name
	ProviderName            string   `yaml:"provider_name"`             // displayed shared identity service label
	Providers               []string `yaml:"providers"`                 // allowlisted Keycloak broker aliases
	TestLoopback            bool     `yaml:"test_loopback"`             // local TEST HTTP and non-Secure cookie profile
	TestBindingProfile      string   `yaml:"test_binding_profile"`      // optional TEST migration candidate
}

// Validate checks deployment inputs only when shared authentication is
// explicitly enabled. Human and workload clients must differ, and all
// configured endpoints must be canonical HTTPS URLs outside the separately
// named loopback TEST profile. Browser origin cannot contain a path or a
// noncanonical port, including an explicit scheme-default port, while
// provider aliases are bounded and unique. The migration candidate is accepted
// only in TEST mode; stronger organizational assurance deliberately has no
// configuration switch that an unqualified returned claim could enable.
// Terminal participation is separately enabled and requires a third client;
// ordinary credentials never fill missing terminal configuration or share its cache.
func (c CentralIdentityConfig) Validate() error {
	if err := c.validateLifecycle(); err != nil {
		return err
	}
	if !c.Enabled {
		if c.ClosureEnabled {
			return fmt.Errorf("central_identity.closure_enabled requires shared identity to be enabled")
		}
		return nil
	}
	for name, value := range map[string]string{"authority_incarnation": c.AuthorityIncarnation, "consumer_id": c.ConsumerID, "client_id": c.ClientID, "client_secret": c.ClientSecret, "workload_client_id": c.WorkloadClientID, "workload_client_secret": c.WorkloadClientSecret} {
		if value == "" || value != strings.TrimSpace(value) || len(value) > 1024 || strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("central_identity.%s must be a bounded nonempty value", name)
		}
	}
	if c.ClientID == c.WorkloadClientID {
		return fmt.Errorf("central_identity requires distinct browser and workload clients")
	}
	if c.ClosureEnabled {
		for name, value := range map[string]string{"terminal_client_id": c.TerminalClientID, "terminal_client_secret": c.TerminalClientSecret} {
			if value == "" || value != strings.TrimSpace(value) || len(value) > 1024 || strings.ContainsAny(value, "\r\n\x00") {
				return fmt.Errorf("central_identity.%s must be a bounded nonempty value", name)
			}
		}
		if c.TerminalClientID == c.ClientID || c.TerminalClientID == c.WorkloadClientID {
			return fmt.Errorf("central_identity requires a distinct terminal-purpose client")
		}
	}
	for name, value := range map[string]string{"origin": c.Origin, "api_url": c.APIURL, "issuer_url": c.IssuerURL} {
		u, err := url.Parse(value)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || value != strings.TrimRight(value, "/") || u.RawPath != "" || len(value) > 2048 {
			return fmt.Errorf("central_identity.%s must be a canonical absolute URL", name)
		}
		loopback := u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
		if c.TestLoopback && !loopback {
			return fmt.Errorf("central_identity.test_loopback only admits loopback endpoints")
		}
		if u.Scheme != "https" && (!c.TestLoopback || u.Scheme != "http" || !loopback) {
			return fmt.Errorf("central_identity.%s requires HTTPS outside the TEST loopback profile", name)
		}
		if name == "origin" && u.Path != "" {
			return fmt.Errorf("central_identity.origin must not contain a path")
		}
		if name == "origin" && strings.HasSuffix(u.Host, ":") {
			return fmt.Errorf("central_identity.origin must not contain an empty port")
		}
		if name == "origin" && u.Port() != "" {
			// Browsers remove default ports and leading zeroes before sending Host and
			// Origin. Reject those configurations instead of changing exact issuer URLs.
			port, err := strconv.ParseUint(u.Port(), 10, 16)
			if err != nil || strconv.FormatUint(port, 10) != u.Port() || u.Scheme == "https" && port == 443 || u.Scheme == "http" && port == 80 {
				return fmt.Errorf("central_identity.origin must use a canonical non-default port or omit it")
			}
		}
	}
	if c.TestBindingProfile != "" && (!c.TestLoopback || c.TestBindingProfile != "test-password-totp-v1") {
		return fmt.Errorf("central_identity.test_binding_profile is an unqualified TEST-only migration candidate")
	}
	if len(c.Providers) > 8 {
		return fmt.Errorf("central_identity.providers exceeds the bounded broker allowlist")
	}
	seen := make(map[string]bool)
	for _, alias := range c.Providers {
		if alias == "" || len(alias) > 64 || seen[alias] {
			return fmt.Errorf("central_identity.providers contains an invalid or repeated alias")
		}
		for _, letter := range alias {
			if (letter < 'a' || letter > 'z') && (letter < '0' || letter > '9') && letter != '-' && letter != '_' {
				return fmt.Errorf("central_identity.providers contains an invalid alias")
			}
		}
		seen[alias] = true
	}
	return nil
}
