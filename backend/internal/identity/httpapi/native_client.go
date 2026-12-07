package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/identity/httpapi/authctx"
	"github.com/TokenFlux/TokenRouter/internal/server/httpx"
)

// native_client.go exposes the fixed Desktop protocol beside native browser
// identity. Browser approval uses existing authentication and sensitive-access
// guards before consuming a request. Application bearer credentials remain
// separate from panel sessions, administrator tokens and inference keys.
//
// Strict decoding follows a bounded body reader. Token and credential responses
// disable caching, and the browser receives only a short one-use code. A
// separate revocation lookup can confirm a lost acknowledgement without making
// withdrawn authority usable again. Product-owned status and history remain
// available when a subscription can no longer admit new inference.

// NativeClientHandler exposes scoped authority and native product resource reads.
type NativeClientHandler struct {
	service *identity.NativeClientService // native authorization and resource owner
}

// RegisterNativeClientRoutes mounts the optional profile with existing browser
// guards and bounded public rate limits. A nil service leaves these routes
// unavailable without changing ordinary authentication or inference behavior.
func RegisterNativeClientRoutes(v1 *gin.RouterGroup, service *identity.NativeClientService, guards AuthRouteMiddleware) {
	if service == nil {
		return
	}
	h := &NativeClientHandler{service: service}
	native := v1.Group("/native")
	native.Use(nativeNoStore, guards.Limit("native-client", 180, time.Minute))
	native.POST("/authorize", guards.Limit("native-authorize", 20, time.Minute), h.begin)
	native.POST("/token", guards.Limit("native-token", 30, time.Minute), h.token)
	browser := native.Group("/authorization")
	browser.Use(guards.JWT, guards.BackendUser, guards.Panel)
	browser.GET("/:attempt", h.review)
	browser.POST("/:attempt/approve", h.approve)
	native.GET("/connection", h.connection)
	native.GET("/status", h.status)
	native.GET("/models", h.models)
	native.PUT("/recipients/:binding", h.recipient)
	native.DELETE("/recipients/:binding", h.revokeRecipient)
	native.GET("/recipients/:binding/usage", h.usage)
	native.POST("/revoke", h.revoke)
}

// nativeNoStore bounds request bodies and prevents storage of credential responses.
func nativeNoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.Header("Referrer-Policy", "no-referrer")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32768)
	c.Next()
}

// begin creates a bounded attempt without granting application authority yet.
func (h *NativeClientHandler) begin(c *gin.Context) {
	var request identity.NativeAuthorizeRequest
	if err := httpx.BindJSONStrict(c, &request); err != nil {
		httpx.ErrorFrom(c, identity.ErrNativeInvalid)
		return
	}
	attempt, target, err := h.service.Begin(c.Request.Context(), request)
	if err != nil {
		nativeClientError(c, err)
		return
	}
	httpx.Success(c, gin.H{"attemptId": attempt.ID, "authorizationUrl": target, "expiresAt": attempt.ExpiresAt})
}

// review binds the original browser after existing authentication and sensitive proof.
func (h *NativeClientHandler) review(c *gin.Context) {
	if !authctx.RequireCentralAccess(c, identity.CentralAccessSensitive) {
		return
	}
	subject, ok := authctx.GetPrincipal(c)
	if !ok || subject.UserID <= 0 || subject.SessionID == "" || (subject.CredentialKind != "jwt" && subject.CredentialKind != "central") {
		httpx.ErrorFrom(c, identity.ErrNativeUnauthorized)
		return
	}
	attempt, err := h.service.Review(c.Request.Context(), c.Param("attempt"), subject.UserID, subject.SessionID)
	if err != nil {
		nativeClientError(c, err)
		return
	}
	httpx.Success(c, gin.H{"attemptId": attempt.ID, "applicationName": "Agent Teams", "clientId": attempt.ClientID, "resource": attempt.Resource, "redirectUri": attempt.RedirectURI, "expiresAt": attempt.ExpiresAt, "capabilities": identity.NativeCapabilities(), "accountId": strconv.FormatInt(subject.UserID, 10)})
}

// approve consumes an explicit browser decision under its original session.
// The callback receives only code, state and issuer; denial creates no
// application credential and never changes an existing installation grant.
func (h *NativeClientHandler) approve(c *gin.Context) {
	if !authctx.RequireCentralAccess(c, identity.CentralAccessSensitive) {
		return
	}
	subject, ok := authctx.GetPrincipal(c)
	if !ok || subject.UserID <= 0 || subject.SessionID == "" || (subject.CredentialKind != "jwt" && subject.CredentialKind != "central") {
		httpx.ErrorFrom(c, identity.ErrNativeUnauthorized)
		return
	}
	var request struct {
		Allow *bool `json:"allow"` // explicit browser approval or denial
	}
	if err := httpx.BindJSONStrict(c, &request); err != nil || request.Allow == nil {
		httpx.ErrorFrom(c, identity.ErrNativeInvalid)
		return
	}
	target, err := h.service.Approve(c.Request.Context(), c.Param("attempt"), subject.UserID, subject.SessionID, *request.Allow)
	if err != nil {
		nativeClientError(c, err)
		return
	}
	httpx.Success(c, gin.H{"redirectUri": target})
}

// token exchanges a bound code or rotates one application refresh credential.
func (h *NativeClientHandler) token(c *gin.Context) {
	var request identity.NativeTokenRequest
	if err := httpx.BindJSONStrict(c, &request); err != nil {
		httpx.ErrorFrom(c, identity.ErrNativeInvalid)
		return
	}
	result, err := h.service.Token(c.Request.Context(), request)
	if err != nil {
		nativeClientError(c, err)
		return
	}
	httpx.Success(c, result)
}

// authorized resolves only scoped native bearer authority for product handlers.
func (h *NativeClientHandler) authorized(c *gin.Context) (*identity.NativeConnection, bool) {
	connection, err := h.service.Authenticate(c.Request.Context(), identity.NativeBearer(c.GetHeader("Authorization")))
	if err != nil {
		nativeClientError(c, err)
		return nil, false
	}
	return connection, true
}

// connection returns the approved account and fixed capabilities without secrets.
func (h *NativeClientHandler) connection(c *gin.Context) {
	connection, ok := h.authorized(c)
	if ok {
		httpx.Success(c, connection)
	}
}

// status reads authoritative funding without requiring a spendable inference key.
func (h *NativeClientHandler) status(c *gin.Context) {
	connection, ok := h.authorized(c)
	if !ok {
		return
	}
	result, err := h.service.Status(c.Request.Context(), *connection)
	if err != nil {
		nativeClientError(c, err)
		return
	}
	httpx.Success(c, result)
}

// models returns permitted qualified runtime and model combinations for this account.
func (h *NativeClientHandler) models(c *gin.Context) {
	connection, ok := h.authorized(c)
	if !ok {
		return
	}
	result, err := h.service.Models(c.Request.Context(), *connection)
	if err != nil {
		nativeClientError(c, err)
		return
	}
	httpx.Success(c, result)
}

// recipient ensures an owned credential under its original durable operation.
func (h *NativeClientHandler) recipient(c *gin.Context) {
	connection, ok := h.authorized(c)
	if !ok {
		return
	}
	var request identity.NativeRecipientRequest
	if err := httpx.BindJSONStrict(c, &request); err != nil {
		httpx.ErrorFrom(c, identity.ErrNativeInvalid)
		return
	}
	result, err := h.service.EnsureRecipient(c.Request.Context(), *connection, c.Param("binding"), request)
	if err != nil {
		nativeClientError(c, err)
		return
	}
	httpx.Success(c, result)
}

// revokeRecipient retires the exact owned binding at its observed revision.
func (h *NativeClientHandler) revokeRecipient(c *gin.Context) {
	connection, ok := h.authorized(c)
	if !ok {
		return
	}
	var request struct {
		OperationID      string `json:"operationId"`      // retained client withdrawal operation identity
		ExpectedRevision int64  `json:"expectedRevision"` // exact observed credential generation
	}
	if err := httpx.BindJSONStrict(c, &request); err != nil || request.OperationID == "" || request.ExpectedRevision <= 0 {
		httpx.ErrorFrom(c, identity.ErrNativeInvalid)
		return
	}
	pending, err := h.service.Revoke(c.Request.Context(), *connection, c.Param("binding"), request.ExpectedRevision)
	if err != nil {
		nativeClientError(c, err)
		return
	}
	httpx.Success(c, gin.H{"revoked": true, "cleanupPending": pending})
}

// revoke accepts retained tokens solely to confirm the same grant withdrawal.
func (h *NativeClientHandler) revoke(c *gin.Context) {
	connection, err := h.service.AuthenticateForRevocation(c.Request.Context(), identity.NativeBearer(c.GetHeader("Authorization")))
	if err != nil {
		nativeClientError(c, err)
		return
	}
	pending, err := h.service.Revoke(c.Request.Context(), *connection, "", 0)
	if err != nil {
		nativeClientError(c, err)
		return
	}
	httpx.Success(c, gin.H{"revoked": true, "cleanupPending": pending})
}

// usage preserves the original owned source while selecting an explicit UTC range.
func (h *NativeClientHandler) usage(c *gin.Context) {
	connection, ok := h.authorized(c)
	if !ok {
		return
	}
	if c.Query("timezone") != "UTC" {
		httpx.ErrorFrom(c, identity.ErrNativeInvalid)
		return
	}
	result, err := h.service.Usage(c.Request.Context(), *connection, c.Param("binding"), c.Query("key_id"), c.Query("start_date"), c.Query("end_date"))
	if err != nil {
		nativeClientError(c, err)
		return
	}
	httpx.Success(c, result)
}

// nativeClientError preserves the existing Identity error categories for callers.
// Central assurance, expired proof and unavailable status remain distinct from
// product conflicts or native credential errors. This mapping reuses the browser
// owner's public categories instead of reporting a failed identity dependency
// as an internal error or silently selecting legacy authentication. Responses
// remain sanitized and contain no session reference or provider diagnostics.
func nativeClientError(c *gin.Context, err error) {
	if errors.Is(err, identity.ErrCentralProofRequired) || errors.Is(err, identity.ErrCentralSessionExpired) || errors.Is(err, identity.ErrCentralAccountInactive) || errors.Is(err, identity.ErrCentralEvidenceInvalid) || errors.Is(err, identity.ErrCentralEvidenceStale) || errors.Is(err, identity.ErrCentralUnavailable) {
		centralHTTPError(c, err)
		return
	}
	httpx.ErrorFrom(c, err)
}
