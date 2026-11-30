package app

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/identity/httpapi/authctx"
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

// centralPluginCredentialAttempt selects normal panel verification for a
// public contribution with an explicit central browser proof. A cookie
// alone does not turn public access into an authenticated action.
func centralPluginCredentialAttempt(c *gin.Context) bool {
	return c.GetHeader("X-CSRF-Token") != ""
}

// centralPluginCallerAllowed protects caller-scoped usage reports, whose native
// reader includes owned-team usage. Until the SDK offers a personal-only
// projection, a central caller must have organizational assurance before
// the host issues a ticket for an installation with usage.self. Broad
// administrator-approved plugin capabilities remain a separate trust boundary.
func centralPluginCallerAllowed(c *gin.Context, permissions []string) bool {
	return !slices.Contains(permissions, "usage.self") ||
		authctx.RequireCentralAccess(c, identity.CentralAccessOrganizational)
}
