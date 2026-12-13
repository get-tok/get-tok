package httpapi

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/identity/httpapi/authctx"
	"github.com/TokenFlux/TokenRouter/internal/payment"
	"github.com/TokenFlux/TokenRouter/internal/server/httpx"
)

// native_payments.go separates authenticated browser payment intentions from the
// private SDK evidence callback. Browser handlers derive payer identity from the
// existing JWT session and retain a stable request key before checkout. They
// cannot submit provider identity, price, paid timestamps or a grant decision.
//
// The callback authenticates an independent private credential, bounds original
// bytes and preserves the SDK's detached digest and native request correlation.
// Only a committed native receipt permits its exact ACK. Conflicting deliveries
// remain unacknowledged after their durable conflict is retained, while ordinary
// held evidence can acknowledge custody without claiming a paid allowance.

// NativeEvidenceRoute binds the optional manual callback to its own authenticated receiver.
type NativeEvidenceRoute struct {
	Receiver payment.NativeEvidenceReceiver
	Secret   string
}

// NativePaymentsHandler carries native use cases and independent callback authentication.
type NativePaymentsHandler struct {
	service  *payment.NativeRecurring       // Native purchase intention owner.
	receiver payment.NativeEvidenceReceiver // Atomic native receipt capability.
	secret   string                         // Independent private callback credential.
	manual   []NativeEvidenceRoute          // Optional synthetic scope; at most one configured by the composition.
}

// NewNativePaymentsHandler connects the native browser and private evidence boundaries.
// Supply a configured service, durable receiver and independent callback secret.
// Authentication middleware remains owned by the application route composition.
func NewNativePaymentsHandler(service *payment.NativeRecurring, receiver payment.NativeEvidenceReceiver, secret string, manual ...NativeEvidenceRoute) *NativePaymentsHandler {
	return &NativePaymentsHandler{service: service, receiver: receiver, secret: secret, manual: append([]NativeEvidenceRoute(nil), manual...)}
}

// RegisterNativePaymentsRoutes mounts optional native browser operations and private receipt custody.
// Browser routes use existing JWT, backend, panel and audit guards. The callback
// accepts only its private bearer and never accepts browser or inference authority.
func RegisterNativePaymentsRoutes(engine *gin.Engine, v1 *gin.RouterGroup, h *NativePaymentsHandler, guards RouteMiddleware) {
	if h == nil {
		return
	}
	group := v1.Group("/subscriptions/native")
	group.Use(guards.JWT, guards.BackendMode, guards.Panel, guards.Audit, nativePaymentsNoStore)
	group.GET("/offers", h.offers)
	group.POST("/purchase", h.purchase)
	group.GET("/current", h.current)
	group.GET("/orders/:id", h.order)
	group.POST("/manage", h.manage)
	group.POST("/change-plan", h.changePlan)
	engine.POST("/internal/payments/evidence", h.Evidence)
	if len(h.manual) == 1 {
		route := h.manual[0]
		engine.POST("/internal/payments/evidence/nowpayments", func(c *gin.Context) {
			receiveNativeEvidence(c, route.Receiver, route.Secret)
		})
	}
}

// nativePaymentsNoStore bounds browser intentions and prevents caching checkout capabilities.
func nativePaymentsNoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024)
	c.Next()
}

// nativePaymentUser derives the payer from the existing authenticated browser context.
func nativePaymentUser(c *gin.Context) (int64, bool) {
	subject, ok := authctx.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		httpx.Error(c, http.StatusUnauthorized, "Authentication required")
		return 0, false
	}
	return subject.UserID, true
}

// nativePaymentFailure maps explicit native payment refusals without exposing storage or provider diagnostics.
func nativePaymentFailure(c *gin.Context, err error) {
	switch {
	case errors.Is(err, payment.ErrNativePurchaseNotFound):
		httpx.Error(c, http.StatusNotFound, "Native purchase not found")
	case errors.Is(err, payment.ErrNativePurchaseExists):
		httpx.Error(c, http.StatusConflict, "A recurring purchase or paid period already exists")
	case errors.Is(err, payment.ErrNativePurchaseConflict):
		httpx.Error(c, http.StatusConflict, "Purchase identity or saved terms conflict")
	case errors.Is(err, payment.ErrNativePaymentsDisabled):
		httpx.Error(c, http.StatusServiceUnavailable, "Native checkout is unavailable")
	default:
		httpx.Error(c, http.StatusServiceUnavailable, "Native payment state is temporarily unavailable")
	}
}

// writeNativePurchase exposes the payer's exact retained browser intention for recovery,
// and the same view of an unpaid advance purchase attached as renewal. Decimal order IDs
// remain strings across JavaScript. Malformed owner prefixes or a renewal of another payer
// fail instead of publishing a replacement request key or another payer's key.
func writeNativePurchase(c *gin.Context, p *payment.NativePurchase) {
	view, ok := nativePurchaseView(p)
	if ok && p.Renewal != nil {
		var renewal gin.H
		renewal, ok = nativePurchaseView(p.Renewal)
		ok = ok && p.Renewal.UserID == p.UserID
		view["renewal"] = renewal
	}
	if !ok {
		nativePaymentFailure(c, payment.ErrNativePurchaseConflict)
		return
	}
	httpx.Success(c, view)
}

// nativePurchaseView builds one purchase's response fields. It reports false for a purchase
// without a payer, or whose purchase or plan change request key does not carry that
// payer's owner prefix. currentOfferId and currentPlanName name the plan paid for now,
// which differs from offerId after an upgrade; the pending fields describe a scheduled
// downgrade, and planChange the latest plan change request with its browser key.
// The retained purchase scope identifies the environment of its transfer instructions.
func nativePurchaseView(p *payment.NativePurchase) (gin.H, bool) {
	if p == nil || p.UserID <= 0 {
		return nil, false
	}
	key, owned := nativeBrowserKey(p.RequestKey, "native:"+strconv.FormatInt(p.UserID, 10)+":")
	if !owned {
		return nil, false
	}
	paid := p.PaidPlan()
	view := gin.H{
		"purchaseId": p.ID, "orderId": strconv.FormatInt(p.OrderID, 10), "offerId": p.Catalog.Offer.OfferID, "planName": p.Catalog.Terms.PlanName,
		"requestKey": key, "state": p.State, "checkoutUrl": p.CheckoutURL, "cancellationEffectiveAt": p.CancellationEffectiveAt,
		"profile": p.Catalog.Offer.Profile, "checkoutTransfer": p.CheckoutTransfer, "paidUntil": p.PaidUntil,
		"environment":    p.Scope.Environment,
		"renewalOpensAt": p.RenewalOpensAt, "currentOfferId": paid.Offer.OfferID, "currentPlanName": paid.Terms.PlanName,
		"pendingOfferId": nil, "pendingPlanName": nil, "pendingEffectiveAt": nil, "planChange": nil, "planChangeBlocked": nil,
	}
	if p.PendingCatalog != nil {
		view["pendingOfferId"], view["pendingPlanName"], view["pendingEffectiveAt"] = p.PendingCatalog.Offer.OfferID, p.PendingCatalog.Terms.PlanName, p.PendingEffectiveAt
	}
	if p.PlanChangeBlocked != "" {
		view["planChangeBlocked"] = p.PlanChangeBlocked
	}
	if change := p.PlanChange; change != nil {
		changeKey, owned := nativeBrowserKey(change.RequestKey, payment.NativeManagementKey(p.UserID, ""))
		if !owned {
			return nil, false
		}
		request := gin.H{"requestKey": changeKey, "offerId": change.Target.Offer.OfferID, "state": change.State}
		if change.Billing != "" {
			request["billing"] = change.Billing
		}
		view["planChange"] = request
	}
	return view, true
}

// nativeBrowserKey strips a stored key's payer prefix and returns the browser key.
// It reports false when the prefix is missing or the rest breaks the request key rule.
func nativeBrowserKey(stored, prefix string) (string, bool) {
	key, owned := strings.CutPrefix(stored, prefix)
	return key, owned && len(key) >= 16 && len(key) <= 128 && !strings.ContainsFunc(key, func(r rune) bool { return r <= 32 || r == 127 })
}

// nativePlanChangeView builds the plan change response; billing and reason appear only when set.
func nativePlanChangeView(result payment.NativePlanChange) gin.H {
	view := gin.H{"state": result.State}
	if result.Billing != "" {
		view["billing"] = result.Billing
	}
	if result.Reason != "" {
		view["reason"] = result.Reason
	}
	return view
}

// offers presents server-owned commercial choices without accepting a caller-supplied quote.
// Each offer names the environment of the scope that sells it, so the panel can mark sandbox offers as tests.
func (h *NativePaymentsHandler) offers(c *gin.Context) {
	if _, ok := nativePaymentUser(c); !ok {
		return
	}
	catalog, enabled := h.service.Offers()
	offers := make([]gin.H, 0, len(catalog))
	for _, offer := range catalog {
		item := gin.H{
			"id": offer.Offer.OfferID, "name": offer.Terms.PlanName, "currency": offer.Offer.Currency,
			"profile": offer.Offer.Profile, "amountMinor": offer.ExpectedMinorUnits, "allowanceUsd": offer.AllowanceUSD, "dailyLimitUsd": offer.DailyLimitUSD, "weeklyLimitUsd": offer.WeeklyLimitUSD,
			"environment": h.service.OfferEnvironment(offer.Offer.OfferID),
		}
		if offer.Offer.PlanRank != nil {
			item["planRank"] = *offer.Offer.PlanRank
		}
		offers = append(offers, item)
	}
	httpx.Success(c, gin.H{"enabled": enabled, "offers": offers, "planChanges": h.service.PlanChangesEnabled()})
}

// purchase saves one sensitive browser intention before the SDK can collect payment.
// Retries must keep their original request key. The browser cannot override price,
// payer identity or any immutable paid grant terms selected by the server.
func (h *NativePaymentsHandler) purchase(c *gin.Context) {
	if !authctx.RequireCentralAccess(c, identity.CentralAccessSensitive) {
		return
	}
	userID, ok := nativePaymentUser(c)
	if !ok {
		return
	}
	var request struct {
		OfferID    string `json:"offerId"`    // Server-owned immutable offer identity.
		RequestKey string `json:"requestKey"` // Stable browser purchase intention.
	}
	if err := httpx.BindJSONStrict(c, &request); err != nil {
		httpx.Error(c, http.StatusBadRequest, "Invalid native purchase request")
		return
	}
	purchase, err := h.service.Purchase(c.Request.Context(), userID, request.OfferID, request.RequestKey)
	if err != nil {
		nativePaymentFailure(c, err)
		return
	}
	writeNativePurchase(c, purchase)
}

// current returns authoritative native purchase state even while new checkout is disabled.
func (h *NativePaymentsHandler) current(c *gin.Context) {
	userID, ok := nativePaymentUser(c)
	if !ok {
		return
	}
	purchase, err := h.service.Current(c.Request.Context(), userID)
	if errors.Is(err, payment.ErrNativePurchaseNotFound) {
		httpx.Success(c, nil)
		return
	}
	if err != nil {
		nativePaymentFailure(c, err)
		return
	}
	writeNativePurchase(c, purchase)
}

// order returns only an original or renewal order owned by the authenticated payer.
func (h *NativePaymentsHandler) order(c *gin.Context) {
	userID, ok := nativePaymentUser(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.Error(c, http.StatusBadRequest, "Invalid native order identity")
		return
	}
	purchase, err := h.service.Order(c.Request.Context(), userID, id)
	if err != nil {
		nativePaymentFailure(c, err)
		return
	}
	writeNativePurchase(c, purchase)
}

// manage retains a sensitive cancellation or payment-update intention against the payer's binding.
// Repeating an uncertain action preserves its request key. A distinct later user
// intention can use a new key without creating another recurring purchase.
func (h *NativePaymentsHandler) manage(c *gin.Context) {
	if !authctx.RequireCentralAccess(c, identity.CentralAccessSensitive) {
		return
	}
	userID, ok := nativePaymentUser(c)
	if !ok {
		return
	}
	var request struct {
		Action     string `json:"action"`     // Cancel or payment-update intention.
		RequestKey string `json:"requestKey"` // Stable user management intention.
	}
	if err := httpx.BindJSONStrict(c, &request); err != nil {
		httpx.Error(c, http.StatusBadRequest, "Invalid native management request")
		return
	}
	result, err := h.service.Manage(c.Request.Context(), userID, request.Action, request.RequestKey)
	if err != nil {
		nativePaymentFailure(c, err)
		return
	}
	httpx.Success(c, gin.H{"state": result.State, "checkoutUrl": result.CheckoutURL, "effectiveAt": result.EffectiveAt})
}

// changePlan retains a sensitive plan change of the payer's recurring purchase and
// returns its outcome. The browser names only the target offer and a stable request
// key it repeats on retry; the server picks the billing. While plan changes are off
// it answers like disabled checkout, and refusals found before dispatch come back
// as rejected outcomes with a reason rather than HTTP errors.
func (h *NativePaymentsHandler) changePlan(c *gin.Context) {
	if !authctx.RequireCentralAccess(c, identity.CentralAccessSensitive) {
		return
	}
	userID, ok := nativePaymentUser(c)
	if !ok {
		return
	}
	var request struct {
		OfferID    string `json:"offerId"`    // Server-owned target offer identity.
		RequestKey string `json:"requestKey"` // Stable browser plan change intention.
	}
	if err := httpx.BindJSONStrict(c, &request); err != nil {
		httpx.Error(c, http.StatusBadRequest, "Invalid native plan change request")
		return
	}
	result, err := h.service.ChangePlan(c.Request.Context(), userID, request.OfferID, request.RequestKey)
	if err != nil {
		nativePaymentFailure(c, err)
		return
	}
	httpx.Success(c, nativePlanChangeView(result))
}

// Evidence authenticates original SDK bytes and acknowledges only a committed native receipt.
// Detached correlation is base64url UTF-8 and is never inferred from payer or
// offer fields. An exact digest, credential and contract version precede native
// processing. Held custody may acknowledge safely, but conflicting body or purchase
// identities return a refusal so the SDK retains its delivery obligation. Response
// loss after commit is recovered by replaying this same original message.
func (h *NativePaymentsHandler) Evidence(c *gin.Context) {
	receiveNativeEvidence(c, h.receiver, h.secret)
}

// receiveNativeEvidence is the shared authenticated receipt boundary for both scoped SDK producers.
func receiveNativeEvidence(c *gin.Context, receiver payment.NativeEvidenceReceiver, secret string) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Payments-Contract", "1")
	if receiver == nil || len(secret) < 32 || len(c.Request.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(c.GetHeader("Authorization")), []byte("Bearer "+secret)) != 1 {
		c.Status(http.StatusUnauthorized)
		return
	}
	if c.GetHeader("X-Payments-Contract") != "1" {
		c.Status(http.StatusConflict)
		return
	}
	if c.ContentType() != "application/json" {
		c.Status(http.StatusUnsupportedMediaType)
		return
	}
	if len(c.Request.Header.Values("X-Payments-Body-Digest")) != 1 || len(c.Request.Header.Values("X-GetTok-Purchase-Key")) > 1 {
		c.Status(http.StatusBadRequest)
		return
	}
	var key string
	if encoded := c.GetHeader("X-GetTok-Purchase-Key"); encoded != "" {
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
		if err != nil || len(decoded) > 256 || !utf8.Valid(decoded) {
			c.Status(http.StatusBadRequest)
			return
		}
		key = string(decoded)
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2*1024*1024)
	raw, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.Status(http.StatusRequestEntityTooLarge)
		return
	}
	receipt, err := receiver.Receive(c.Request.Context(), raw, c.GetHeader("X-Payments-Body-Digest"), key)
	if err != nil {
		if errors.Is(err, payment.ErrNativeEvidenceInvalid) {
			c.Status(http.StatusBadRequest)
		} else if errors.Is(err, payment.ErrNativeEvidenceHeld) {
			c.Status(http.StatusConflict)
		} else {
			c.Status(http.StatusServiceUnavailable)
		}
		return
	}
	// The receiver returned only after native SQL commit; the exact receipt now permits the SDK's independent delivery acknowledgment.
	c.JSON(http.StatusOK, receipt)
}
