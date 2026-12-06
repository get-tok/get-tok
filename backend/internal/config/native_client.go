package config

import (
	"errors"
	"net/url"
	"strings"
)

// native_client.go validates the optional Desktop application authority profile.
// Its external authority epoch must be rotated before restoring database traffic.
// Disabled deployments create no native authorization routes or credential worker;
// existing browser and inference configuration retain their previous behavior.

// NativeClientConfig fixes application origin and restore authority at startup.
type NativeClientConfig struct {
	Enabled        bool   `yaml:"enabled"`         // explicit native profile enablement
	Origin         string `yaml:"origin"`          // canonical public GetTok origin
	AuthorityEpoch string `yaml:"authority_epoch"` // deployment value outside database backups
}

// Validate rejects incomplete authority configuration before native traffic starts.
// Only explicit loopback HTTP is accepted for local profiles; remote service
// origins require HTTPS and cannot contain credentials, paths or query parameters.
func (c NativeClientConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	u, err := url.Parse(c.Origin)
	validOrigin := err == nil && u.Host != "" && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" &&
		(u.Scheme == "https" || (u.Scheme == "http" && u.Hostname() == "127.0.0.1"))
	if !validOrigin {
		return errors.New("native_client.origin must be a canonical HTTPS origin or explicit loopback HTTP origin")
	}
	if len(c.AuthorityEpoch) < 32 || len(c.AuthorityEpoch) > 128 || strings.TrimSpace(c.AuthorityEpoch) != c.AuthorityEpoch {
		return errors.New("native_client.authority_epoch requires an external deployment value of 32 to 128 characters")
	}
	return nil
}
