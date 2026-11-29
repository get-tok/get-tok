package app

import (
	"context"
	"net/http"
	"strings"

	"github.com/TokenFlux/TokenRouter/internal/identity"
)

// identity_central_routes.go owns GetTok-specific assurance selection at the
// native application boundary. It does not grant a product role or resource
// ownership and must not become an optional runtime plugin.

// centralRouteAccess classifies wholly protected route families before
// ordinary product authorization. Mixed personal and team handlers must
// evaluate their server-selected resource downstream; this classification
// grants neither local roles nor ownership.
func centralRouteAccess(_ context.Context, _ int64, route, method string) (identity.CentralAccessClass, error) {
	if route == "/api/v1/team" || strings.HasPrefix(route, "/api/v1/team/") {
		if method == http.MethodGet || method == http.MethodHead {
			return identity.CentralAccessOrganizational, nil
		}
		return identity.CentralAccessSensitive, nil
	}
	if strings.HasPrefix(route, "/api/v1/admin/") || route == "/api/v1/auth/oauth/bind-token" || route == "/api/v1/user/password" || strings.HasPrefix(route, "/api/v1/user/account-bindings/") || strings.HasPrefix(route, "/api/v1/user/auth-identities/") || strings.HasPrefix(route, "/api/v1/user/totp/") || strings.HasPrefix(route, "/api/v1/user/passkeys") {
		return identity.CentralAccessSensitive, nil
	}
	return identity.CentralAccessOrdinary, nil
}
