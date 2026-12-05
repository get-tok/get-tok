package config

import (
	"strings"
	"testing"
)

// shared_billing_test.go protects the independent recording and external-delivery
// switches. Fixtures contain only inert credentials and loopback or example
// URLs; validation never opens a network connection or provisions a customer.

// TestSharedUsageShadowConfigRequiresExplicitDeliveryScope verifies default-off,
// record-only and complete delivery configurations alongside rejected ambiguity.
func TestSharedUsageShadowConfigRequiresExplicitDeliveryScope(t *testing.T) {
	valid := SharedUsageShadowConfig{Enabled: true, DispatchEnabled: true, ConnectionRef: "observation-v1", TenantRef: "tenant-fixture", BaseURL: "https://billing.example/v1", APIKey: "fixture", EnvironmentID: "shadow-env"}
	for _, test := range []struct {
		name      string
		config    SharedUsageShadowConfig
		wantError bool
	}{
		{name: "disabled"}, {name: "record only", config: SharedUsageShadowConfig{Enabled: true}}, {name: "delivery", config: valid},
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
