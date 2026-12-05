package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// shared_billing_test.go protects the independent recording and external-delivery
// switches through validation and versioned file loading. Document round trips
// retain the configured provider scope and explicit credential references.
// Fixtures contain only inert credentials and loopback or example URLs;
// validation never opens a network connection or provisions a customer.

// TestSharedUsageShadowConfigDefaultsAfterLoad exercises legacy upgrades and
// current files that omit shadow settings. Neither path may enable recording
// or delivery through defaults or implicitly named environment variables.
func TestSharedUsageShadowConfigDefaultsAfterLoad(t *testing.T) {
	for _, test := range []struct {
		name   string // source version scenario
		source string // isolated configuration input
	}{
		{name: "legacy upgrade", source: "{}\n"},
		{name: "current version", source: "config_version: 2\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newConfigFixture(t)
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(test.source), 0o600))
			fixture.Setenv("CONFIG_FILE", path)
			fixture.Setenv("BILLING_SHARED_USAGE_SHADOW_ENABLED", "true")
			fixture.Setenv("BILLING_SHARED_USAGE_SHADOW_DISPATCH_ENABLED", "true")

			cfg, err := fixture.LoadForBootstrap()
			require.NoError(t, err)
			require.Equal(t, CurrentConfigVersion, cfg.ConfigVersion)
			require.Equal(t, SharedUsageShadowConfig{}, cfg.Billing.SharedUsageShadow)
		})
	}
}

// TestSharedUsageShadowConfigV2RoundTrip loads every shadow setting from current
// YAML and writes the document back. Routing identity survives reloading, while
// the credential remains an explicit reference resolved afresh on each load.
func TestSharedUsageShadowConfigV2RoundTrip(t *testing.T) {
	source := `config_version: 2
billing:
  shared_usage_shadow:
    enabled: true
    dispatch_enabled: true
    connection_ref: observation-v1
    tenant_ref: tenant-fixture
    base_url: https://billing.example/v1
    api_key: ${SHADOW_PROVIDER_API_KEY}
    environment_id: shadow-env
`
	fixture := newConfigFixture(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(source), 0o600))
	fixture.Setenv("CONFIG_FILE", path)
	fixture.Setenv("SHADOW_PROVIDER_API_KEY", "fixture-before-rotation")
	fixture.Setenv("BILLING_SHARED_USAGE_SHADOW_CONNECTION_REF", "unselected-connection")
	want := SharedUsageShadowConfig{
		Enabled:         true,
		DispatchEnabled: true,
		ConnectionRef:   "observation-v1",
		TenantRef:       "tenant-fixture",
		BaseURL:         "https://billing.example/v1",
		APIKey:          "fixture-before-rotation",
		EnvironmentID:   "shadow-env",
	}
	cfg, err := fixture.LoadForBootstrap()
	require.NoError(t, err)
	require.Equal(t, want, cfg.Billing.SharedUsageShadow)
	stored, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, source, string(stored))

	// Re-encode the source document instead of resolved Config values so saved
	// credentials remain references and the next load can consume a rotated value.
	doc, version, err := parseConfigDocument(stored, path)
	require.NoError(t, err)
	require.Equal(t, CurrentConfigVersion, version)
	encoded, err := encodeConfigDocument(doc)
	require.NoError(t, err)
	require.Contains(t, string(encoded), "${SHADOW_PROVIDER_API_KEY}")
	require.NotContains(t, string(encoded), want.APIKey)
	require.NoError(t, WriteConfigFile(path, encoded))
	fixture.Setenv("SHADOW_PROVIDER_API_KEY", "fixture-after-rotation")
	want.APIKey = "fixture-after-rotation"
	reloaded, err := fixture.LoadForBootstrap()
	require.NoError(t, err)
	require.Equal(t, want, reloaded.Billing.SharedUsageShadow)
}

// TestSharedUsageShadowConfigRequiresExplicitDeliveryScope verifies default-off,
// record-only and complete delivery configurations alongside rejected ambiguity.
func TestSharedUsageShadowConfigRequiresExplicitDeliveryScope(t *testing.T) {
	valid := SharedUsageShadowConfig{Enabled: true, DispatchEnabled: true, ConnectionRef: "observation-v1", TenantRef: "tenant-fixture", BaseURL: "https://billing.example/v1", APIKey: "fixture", EnvironmentID: "shadow-env"}
	for _, test := range []struct {
		name      string
		config    SharedUsageShadowConfig
		wantError bool
	}{
		{name: "disabled"},
		{name: "record only", config: SharedUsageShadowConfig{Enabled: true}},
		{name: "delivery", config: valid},
		{name: "dispatch without recording", config: SharedUsageShadowConfig{DispatchEnabled: true}, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.config.Validate(); (err != nil) != test.wantError {
				t.Fatalf("Validate()=%v, want error=%v", err, test.wantError)
			}
		})
	}
	for _, mutate := range []func(*SharedUsageShadowConfig){
		func(c *SharedUsageShadowConfig) { c.ConnectionRef = "" }, func(c *SharedUsageShadowConfig) { c.EnvironmentID = "" },
		func(c *SharedUsageShadowConfig) { c.APIKey = "" }, func(c *SharedUsageShadowConfig) { c.BaseURL = "http://billing.example/v1" },
		func(c *SharedUsageShadowConfig) { c.BaseURL = "https://billing.example/v1?tenant=other" },
	} {
		c := valid
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Fatal("incomplete delivery scope accepted")
		}
	}
	valid.BaseURL = "http://127.0.0.1:8080/v1"
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
}

// TestSharedUsageShadowConnectionPool protects the dedicated advisory-lock
// connection plus query connection required by every aggregation writer.
// A one-connection profile remains valid only when those capabilities are off.
func TestSharedUsageShadowConnectionPool(t *testing.T) {
	for _, test := range []struct {
		name   string
		enable func(*Config)
	}{
		{name: "all aggregation writers disabled"},
		{name: "scheduled aggregation", enable: func(c *Config) { c.Usage.Aggregation.Enabled = true }},
		{name: "manual backfill", enable: func(c *Config) { c.Usage.Aggregation.BackfillEnabled = true }},
		{name: "cleanup repair", enable: func(c *Config) { c.Usage.CleanupTasks.Enabled = true }},
		{name: "shared completion repair", enable: func(c *Config) { c.Billing.SharedUsageShadow.Enabled = true }},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := defaultConfig()
			cfg.Usage.Aggregation.Enabled = false
			cfg.Usage.Aggregation.BackfillEnabled = false
			cfg.Usage.CleanupTasks.Enabled = false
			cfg.Database.MaxOpenConns = 1
			cfg.Database.MaxIdleConns = 1
			if test.enable != nil {
				test.enable(&cfg)
			}
			err := cfg.validateRuntimeDomains()
			if test.enable == nil {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "at least 2") {
				t.Fatalf("one-connection profile: %v", err)
			}
			cfg.Database.MaxOpenConns = 2
			if err := cfg.validateRuntimeDomains(); err != nil {
				t.Fatalf("two-connection profile: %v", err)
			}
		})
	}
}
