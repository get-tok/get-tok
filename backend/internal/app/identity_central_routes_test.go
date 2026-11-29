package app

import (
	"context"
	"net/http"
	"testing"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// identity_central_routes_test.go protects the existing route assurance
// contract independently of the central transport, database, and provider.

// TestCentralRouteAccess checks organizational reads, sensitive mutations,
// administrative and credential routes, and ordinary resource dispatch.
func TestCentralRouteAccess(t *testing.T) {
	cases := []struct {
		route  string
		method string
		want   identity.CentralAccessClass
	}{
		{"/api/v1/team", http.MethodGet, identity.CentralAccessOrganizational},
		{"/api/v1/team/42", http.MethodHead, identity.CentralAccessOrganizational},
		{"/api/v1/team/42", http.MethodPost, identity.CentralAccessSensitive},
		{"/api/v1/admin/users", http.MethodGet, identity.CentralAccessSensitive},
		{"/api/v1/auth/oauth/bind-token", http.MethodPost, identity.CentralAccessSensitive},
		{"/api/v1/user/password", http.MethodPut, identity.CentralAccessSensitive},
		{"/api/v1/user/account-bindings/42", http.MethodDelete, identity.CentralAccessSensitive},
		{"/api/v1/user/auth-identities/42", http.MethodDelete, identity.CentralAccessSensitive},
		{"/api/v1/user/totp/setup", http.MethodPost, identity.CentralAccessSensitive},
		{"/api/v1/user/passkeys", http.MethodGet, identity.CentralAccessSensitive},
		{"/api/v1/usage", http.MethodGet, identity.CentralAccessOrdinary},
		{"/api/v1/keys", http.MethodGet, identity.CentralAccessOrdinary},
		{"/api/v1/teamwork", http.MethodGet, identity.CentralAccessOrdinary},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.route, func(t *testing.T) {
			got, err := centralRouteAccess(context.Background(), 42, tc.route, tc.method)
			if err != nil || got != tc.want {
				t.Fatalf("route assurance = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}
