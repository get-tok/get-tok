package httpapi

import (
	"github.com/gin-gonic/gin"

	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/identity/httpapi/authctx"
)

// authentication.go groups login handlers and selects the current session owner
// for withdrawal. Authentication routes bind ordinary operations directly to
// child handlers so validation, pending state, and response writing stay with
// the owner of each flow. Logout and account-wide withdrawal retain explicit
// dispatch because legacy refresh credentials and central browser sessions
// use separate revocation owners.
//
// A retained central cookie can outlive its session and accompany a later
// legacy login. Public logout consults durable session state before permitting
// legacy refresh withdrawal; authenticated withdrawal follows the principal
// already established by middleware. Neither operation can use an inert cookie
// to redirect the current user into another account's session owner.

// AuthenticationHandler groups the assembled login handlers registered by
// identity authentication and session routes.
type AuthenticationHandler struct {
	// Each handler is retained across requests. Application assembly initializes
	// the child for every registered route before serving; route registration
	// binds child methods directly and does not supply replacements.
	Session  *SessionHandler      // password and session HTTP operations
	Central  *CentralHandler      // optional central cookie authentication
	Pending  *PendingHandler      // browser pending identity operations
	Bind     *OAuthBindHandler    // temporary current-user binding cookies
	LinuxDo  *LinuxDoHandler      // LinuxDo OAuth HTTP operations
	OIDC     *OIDCHandler         // OIDC OAuth HTTP operations
	Email    *EmailOAuthHandler   // GitHub and Google email OAuth
	Google   *GoogleOneTapHandler // Google One Tap HTTP operations
	WeChat   *WeChatHandler       // WeChat OAuth HTTP operations
	DingTalk *DingTalkHandler     // DingTalk OAuth HTTP operations
}

// Logout routes withdrawal to the legacy handler when no central cookie exists
// or durable storage confirms that its session is revoked or expired.
// Legacy logout accepts its optional refresh payload without an access token;
// every live or unobserved central cookie retains the central proof checks.
// The registered public route uses this dispatch before either session owner
// decodes or revokes credentials. Storage uncertainty must not turn a retained
// central cookie into permission to withdraw unrelated legacy credentials.
func (h *AuthenticationHandler) Logout(c *gin.Context) {
	if h.Central != nil && h.Central.HasCookie(c) && !h.Central.hasInertCookie(c) {
		h.Central.Logout(c)
		return
	}
	// The legacy handler owns optional refresh decoding and pending cleanup, so
	// selection leaves the request body untouched for that established contract.
	h.Session.Logout(c)
}

// RevokeAllSessions selects withdrawal from the principal already established
// by authentication middleware. A retained cookie cannot redirect a current
// legacy owner into another account's central handler, and a central principal
// without its assembled handler fails closed.
// Callers install the principal resolver before this route and leave the request
// identity unchanged afterward. The selected handler still performs its own
// proof and revocation checks, retaining separate central and refresh-token
// persistence contracts for the same account-wide HTTP operation.
func (h *AuthenticationHandler) RevokeAllSessions(c *gin.Context) {
	if authctx.IsCentral(c) {
		if h.Central == nil {
			centralHTTPError(c, identity.ErrCentralUnavailable)
			return
		}
		h.Central.RevokeAll(c)
		return
	}
	h.Session.RevokeAllSessions(c)
}
