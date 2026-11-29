package authconfig

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// central_lifecycle.go validates the transport configuration for ordinary
// central account events. The existing shared-identity mode owns this recipient;
// there is no second enable switch, mutable provider setting or message-selected
// destination. Supplying an endpoint requires the complete separately scoped
// broker credential and the names of already provisioned durable resources.
//
// Production connections use verified TLS, while the existing TEST profile can
// use a literal loopback NATS listener. Configuration does not grant broker
// management rights or a new Identity workload scope. The product continues to
// obtain current observations through its existing status-read authority, and
// inbox storage records only delivery facts rather than new user permissions.

// validateLifecycle checks one complete ordinary-delivery configuration before
// resource construction. All empty fields leave the transport unconfigured;
// any partial configuration is refused rather than borrowing OAuth credentials.
func (c CentralIdentityConfig) validateLifecycle() error {
	values := []string{c.LifecycleBrokerURL, c.LifecycleBrokerUser, c.LifecycleBrokerPassword, c.LifecycleStream, c.LifecycleDurable}
	present := false
	for _, value := range values {
		present = present || value != ""
	}
	if !present {
		return nil
	}
	if !c.Enabled {
		return fmt.Errorf("central lifecycle delivery requires shared identity")
	}
	for _, value := range values {
		if value == "" || value != strings.TrimSpace(value) || len(value) > 1024 || strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("central lifecycle delivery requires complete bounded configuration")
		}
	}
	endpoint, err := url.Parse(c.LifecycleBrokerURL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Opaque != "" ||
		endpoint.Path != "" || endpoint.RawPath != "" || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" ||
		len(c.LifecycleBrokerURL) > 512 || strings.Contains(c.LifecycleBrokerURL, ",") {
		return fmt.Errorf("central lifecycle broker requires one canonical endpoint")
	}
	loopback := endpoint.Hostname() == "127.0.0.1" || endpoint.Hostname() == "::1"
	if c.TestLoopback && !loopback || endpoint.Scheme != "tls" && (!c.TestLoopback || !loopback || endpoint.Scheme != "nats") {
		return fmt.Errorf("central lifecycle broker requires verified TLS outside literal loopback TEST")
	}
	if !regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`).MatchString(c.LifecycleStream) ||
		!regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`).MatchString(c.LifecycleDurable) ||
		!regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`).MatchString(c.LifecycleBrokerUser) ||
		!regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`).MatchString(c.ConsumerID) {
		return fmt.Errorf("central lifecycle delivery requires exact bounded resource names")
	}
	return nil
}
