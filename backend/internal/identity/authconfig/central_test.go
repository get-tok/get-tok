package authconfig

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// central_test.go checks the startup boundary for optional terminal
// participation. A deployment must provide a third confidential client before
// polling can start; browser and ordinary workload credentials cannot fill
// missing terminal settings or silently acquire the terminal-purpose role.

// TestCentralTerminalConfigurationRequiresDistinctCredentials checks terminal
// startup independently of ordinary browser admission. Missing, malformed and
// reused credentials must fail while the disabled rollout remains compatible.
func TestCentralTerminalConfigurationRequiresDistinctCredentials(t *testing.T) {
	base := CentralIdentityConfig{Enabled: true, Origin: "https://gettok.example.test", APIURL: "https://identity.example.test", IssuerURL: "https://identity.example.test/realms/test", AuthorityIncarnation: "authority-test", ConsumerID: "gettok", ClientID: "gettok-human", ClientSecret: "human-secret", WorkloadClientID: "gettok-status", WorkloadClientSecret: "status-secret"}
	require.NoError(t, base.Validate())
	base.ClosureEnabled, base.TerminalClientID, base.TerminalClientSecret = true, "gettok-terminal", "terminal-secret"
	require.NoError(t, base.Validate())
	for _, row := range []struct {
		name   string                       // rejected startup configuration
		change func(*CentralIdentityConfig) // mutation of the separate terminal inputs
	}{
		{"shared identity disabled", func(c *CentralIdentityConfig) { c.Enabled = false }},
		{"missing terminal client", func(c *CentralIdentityConfig) { c.TerminalClientID = "" }},
		{"missing terminal secret", func(c *CentralIdentityConfig) { c.TerminalClientSecret = "" }},
		{"browser client reused", func(c *CentralIdentityConfig) { c.TerminalClientID = c.ClientID }},
		{"status client reused", func(c *CentralIdentityConfig) { c.TerminalClientID = c.WorkloadClientID }},
		{"padded terminal client", func(c *CentralIdentityConfig) { c.TerminalClientID += " " }},
		{"control in secret", func(c *CentralIdentityConfig) { c.TerminalClientSecret += "\n" }},
		{"oversized secret", func(c *CentralIdentityConfig) { c.TerminalClientSecret = strings.Repeat("x", 1025) }},
	} {
		t.Run(row.name, func(t *testing.T) {
			invalid := base
			row.change(&invalid)
			require.Error(t, invalid.Validate())
		})
	}
}

// TestCentralLifecycleConfigurationRequiresScopedTransport checks the existing
// central mode before any broker is opened. Missing configuration cannot borrow
// browser credentials, and TEST plaintext must remain on literal loopback.
func TestCentralLifecycleConfigurationRequiresScopedTransport(t *testing.T) {
	base := CentralIdentityConfig{
		Enabled: true, Origin: "https://gettok.example.test", APIURL: "https://identity.example.test",
		IssuerURL: "https://identity.example.test/realms/test", AuthorityIncarnation: "authority-test", ConsumerID: "gettok",
		ClientID: "gettok-human", ClientSecret: "human-secret", WorkloadClientID: "gettok-status", WorkloadClientSecret: "status-secret",
		LifecycleBrokerURL: "tls://broker.example.test:4222", LifecycleBrokerUser: "gettok-delivery", LifecycleBrokerPassword: "broker-secret",
		LifecycleStream: "GETTOK_IDENTITY", LifecycleDurable: "gettok_identity",
	}
	require.NoError(t, base.Validate())
	for _, row := range []struct {
		name   string                       // rejected resource ownership choice
		change func(*CentralIdentityConfig) // exact deployment mutation under test
	}{
		{"central mode disabled", func(c *CentralIdentityConfig) { c.Enabled = false }},
		{"missing broker secret", func(c *CentralIdentityConfig) { c.LifecycleBrokerPassword = "" }},
		{"missing broker endpoint", func(c *CentralIdentityConfig) { c.LifecycleBrokerURL = "" }},
		{"missing durable", func(c *CentralIdentityConfig) { c.LifecycleDurable = "" }},
		{"wildcard stream", func(c *CentralIdentityConfig) { c.LifecycleStream = "GETTOK_>" }},
		{"plaintext deployment", func(c *CentralIdentityConfig) { c.LifecycleBrokerURL = "nats://broker.example.test:4222" }},
		{"embedded credential", func(c *CentralIdentityConfig) { c.LifecycleBrokerURL = "tls://user:secret@broker.example.test:4222" }},
		{"endpoint query", func(c *CentralIdentityConfig) { c.LifecycleBrokerURL += "?servers=other" }},
		{"multiple endpoints", func(c *CentralIdentityConfig) { c.LifecycleBrokerURL += ",tls://other.example.test:4222" }},
		{"future recipient token", func(c *CentralIdentityConfig) { c.ConsumerID = "gettok.>" }},
	} {
		t.Run(row.name, func(t *testing.T) {
			invalid := base
			row.change(&invalid)
			require.Error(t, invalid.Validate())
		})
	}
	base.TestLoopback = true
	base.Origin, base.APIURL, base.IssuerURL = "http://127.0.0.1:18082", "http://127.0.0.1:18083", "http://127.0.0.1:18080/realms/test"
	base.LifecycleBrokerURL = "nats://127.0.0.1:18222"
	require.NoError(t, base.Validate())
	base.LifecycleBrokerURL = "nats://localhost:18222"
	require.Error(t, base.Validate(), "TEST permission never trusts a DNS alias")
	base.LifecycleBrokerURL = "tls://broker.example.test:4222"
	require.Error(t, base.Validate(), "explicit TEST remains confined to its literal loopback resources")
}
