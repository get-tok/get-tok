package config

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

// shared_billing.go separates local recording from explicitly configured shadow
// delivery. Zero values preserve the existing settlement path and create no
// provider client or recovery worker. Enabling local recording still requires
// individually enrolled server-owned API-key bindings in the host database;
// configuration alone cannot select or invent a customer's billing identity.
//
// Delivery uses one named provider connection with an explicit environment.
// Operators provision that reference for a dedicated observation environment
// and keep it immutable across tenant, environment, and endpoint changes. New
// routing requires a new reference so accepted events cannot silently move to
// another customer scope. Loopback HTTP supports isolated tests; configured
// remote delivery requires HTTPS and credentials supplied through server config.

// SharedUsageShadowConfig controls separately enrolled legacy usage observations.
type SharedUsageShadowConfig struct {
	Enabled         bool   `yaml:"enabled"`          // durable recording and recovery opt-in
	DispatchEnabled bool   `yaml:"dispatch_enabled"` // external observation delivery opt-in
	ConnectionRef   string `yaml:"connection_ref"`   // immutable tenant and environment connection identity
	TenantRef       string `yaml:"tenant_ref"`       // explicit provider tenant routing scope
	BaseURL         string `yaml:"base_url"`         // full provider API URL ending in /v1
	APIKey          string `yaml:"api_key"`          // server-only provider credential
	EnvironmentID   string `yaml:"environment_id"`   // dedicated provider observation environment
}

// Validate rejects incomplete or unsafe delivery configuration before startup.
// Recording alone needs no network settings; dispatch additionally requires the
// recording gate, a named scope, and a valid credential-bearing API endpoint.
func (c SharedUsageShadowConfig) Validate() error {
	if !c.DispatchEnabled {
		return nil
	}
	if !c.Enabled {
		return errors.New("billing.shared_usage_shadow dispatch requires enabled recording")
	}
	for _, value := range []string{c.ConnectionRef, c.TenantRef, c.EnvironmentID} {
		if value == "" || value != strings.TrimSpace(value) || len(value) > 128 {
			return errors.New("billing.shared_usage_shadow requires canonical connection_ref, tenant_ref and environment_id")
		}
	}
	if strings.TrimSpace(c.APIKey) == "" {
		return errors.New("billing.shared_usage_shadow requires api_key for dispatch")
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || u == nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/v1") {
		return errors.New("billing.shared_usage_shadow base_url must be an absolute provider /v1 endpoint")
	}
	loopback := u.Hostname() == "localhost"
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		loopback = ip.IsLoopback()
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return errors.New("billing.shared_usage_shadow remote delivery requires HTTPS")
	}
	return nil
}
