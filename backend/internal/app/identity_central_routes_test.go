package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/identity/httpapi/authctx"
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

// TestCentralPluginCallerAllowed preserves anonymous/legacy behavior while
// preventing an ordinary central session from acquiring an organizational grant.
func TestCentralPluginCallerAllowed(t *testing.T) {
	for _, tc := range []struct {
		name        string
		kind        string
		permissions []string
		qualified   bool
		want        bool
	}{
		{name: "anonymous", permissions: []string{"usage.self"}, want: true},
		{name: "legacy", kind: "jwt", permissions: []string{"usage.self"}, want: true},
		{name: "ordinary no usage", kind: "central", want: true},
		{name: "ordinary usage", kind: "central", permissions: []string{"usage.self"}},
		{name: "qualified usage", kind: "central", permissions: []string{"usage.self"}, qualified: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.kind != "" {
				authctx.SetPrincipal(c, identity.Principal{UserID: 7, CredentialKind: tc.kind}, 1, "")
			}
			if tc.qualified {
				authctx.SetCentralAccess(c, func(required identity.CentralAccessClass) error {
					if required != identity.CentralAccessOrganizational {
						t.Fatalf("unexpected assurance class %v", required)
					}
					return nil
				})
			}
			if got := centralPluginCallerAllowed(c, tc.permissions); got != tc.want {
				t.Fatalf("caller allowed = %v; want %v", got, tc.want)
			}
			if !tc.want && w.Code != http.StatusForbidden {
				t.Fatalf("refusal status = %d", w.Code)
			}
		})
	}
}
