package httpapi

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// routes_test.go verifies legacy payment registration and the native provider callback boundaries.
// Its synthetic receivers prove the manual NOWPayments endpoint uses a distinct credential and store,
// while the primary callback remains bound to its original receiver and secret.

// routePlansStub supplies no-op billing plan endpoints used solely while
// registering payment routes.
type routePlansStub struct{}

// nativeEvidenceReceiverStub records calls to one authenticated callback receiver.
type nativeEvidenceReceiverStub struct {
	calls  int    // Number of committed callback deliveries.
	body   []byte // Exact original SDK callback bytes.
	digest string // Detached SDK body digest.
	key    string // Original native purchase correlation.
}

// TestPaymentRoutesDoNotExposeAIChannels registers payment handlers with
// pass-through guards and inspects Gin's route table. It requires
// checkout-info, force-expire, and draft-provider test routes, verifies that
// EPUSDT accepts GET and POST while Infini accepts POST only, and confirms the
// payment channels route remains absent.
func TestPaymentRoutesDoNotExposeAIChannels(t *testing.T) {
	router := gin.New()
	passThrough := func(c *gin.Context) { c.Next() }

	RegisterRoutes(
		router.Group("/api/v1"),
		&PaymentHandler{},
		&PaymentWebhookHandler{},
		&AdminHandler{},
		&routePlansStub{},
		RouteMiddleware{JWT: passThrough, BackendMode: passThrough, Panel: passThrough, Admin: passThrough, Audit: passThrough},
	)

	registered := make(map[string]bool)
	for _, route := range router.Routes() {
		registered[route.Method+" "+route.Path] = true
	}

	require.True(t, registered[http.MethodPost+" /api/v1/payment/webhook/epusdt"])
	require.True(t, registered[http.MethodGet+" /api/v1/payment/webhook/epusdt"])
	require.True(t, registered[http.MethodPost+" /api/v1/payment/webhook/infini"])
	require.False(t, registered[http.MethodGet+" /api/v1/payment/webhook/infini"])
	require.False(t, registered[http.MethodGet+" /api/v1/payment/channels"])
	require.True(t, registered[http.MethodGet+" /api/v1/payment/checkout-info"])
	require.True(t, registered[http.MethodPost+" /api/v1/admin/payment/orders/:id/force-expire"])
	require.True(t, registered[http.MethodPost+" /api/v1/admin/payment/providers/test"])
}

// TestNativePaymentsManualEvidenceUsesSeparateCredential verifies the provider-specific callback route.
// A primary credential must fail there, and the manual credential must not authenticate the primary endpoint.
func TestNativePaymentsManualEvidenceUsesSeparateCredential(t *testing.T) {
	router := gin.New()
	passThrough := func(c *gin.Context) { c.Next() }
	primary := &nativeEvidenceReceiverStub{}
	manual := &nativeEvidenceReceiverStub{}
	primarySecret := "synthetic-primary-callback-secret-0000000000"
	manualSecret := "synthetic-manual-callback-secret-0000000000"
	handler := NewNativePaymentsHandler(nil, primary, primarySecret, NativeEvidenceRoute{
		Receiver: manual,
		Secret:   manualSecret,
	})
	RegisterNativePaymentsRoutes(router, router.Group("/api/v1"), handler, RouteMiddleware{
		JWT: passThrough, BackendMode: passThrough, Panel: passThrough, Admin: passThrough, Audit: passThrough,
	})
	const body = `{"message":"synthetic"}`
	digest := strings.Repeat("a", 64)
	purchaseKey := base64.RawURLEncoding.EncodeToString([]byte("native:1:request-key"))
	post := func(path, secret string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+secret)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Payments-Contract", "1")
		request.Header.Set("X-Payments-Body-Digest", digest)
		request.Header.Set("X-GetTok-Purchase-Key", purchaseKey)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}

	require.Equal(t, http.StatusUnauthorized, post("/internal/payments/evidence/nowpayments", primarySecret).Code)
	require.Zero(t, manual.calls)
	require.Zero(t, primary.calls)

	manualResponse := post("/internal/payments/evidence/nowpayments", manualSecret)
	require.Equal(t, http.StatusOK, manualResponse.Code, manualResponse.Body.String())
	require.Equal(t, 1, manual.calls)
	require.Zero(t, primary.calls)
	require.Equal(t, body, string(manual.body))
	require.Equal(t, digest, manual.digest)
	require.Equal(t, "native:1:request-key", manual.key)

	require.Equal(t, http.StatusUnauthorized, post("/internal/payments/evidence", manualSecret).Code)
	require.Zero(t, primary.calls)
	primaryResponse := post("/internal/payments/evidence", primarySecret)
	require.Equal(t, http.StatusOK, primaryResponse.Code, primaryResponse.Body.String())
	require.Equal(t, 1, primary.calls)
	require.Equal(t, 1, manual.calls)
}

// Receive records the exact SDK bytes, detached digest and purchase key before returning its configured receipt.
// The route test reads those values to prove which authenticated endpoint selected the receiver.
func (s *nativeEvidenceReceiverStub) Receive(_ context.Context, body []byte, digest, key string) (payment.NativeEvidenceReceipt, error) {
	s.calls++
	s.body = append([]byte(nil), body...)
	s.digest = digest
	s.key = key
	return payment.NativeEvidenceReceipt{MessageID: "synthetic-message", BodyDigest: digest, Disposition: "applied"}, nil
}

// GetPlans supplies the no-op buyer sale listing handler for route
// registration.
func (*routePlansStub) GetPlans(*gin.Context) {}

// ListPlans supplies the no-op administrator plan listing handler for route
// registration.
func (*routePlansStub) ListPlans(*gin.Context) {}

// CreatePlan supplies the no-op administrator plan creation handler for route
// registration.
func (*routePlansStub) CreatePlan(*gin.Context) {}

// UpdatePlan supplies the no-op administrator plan update handler for route
// registration.
func (*routePlansStub) UpdatePlan(*gin.Context) {}

// DeletePlan supplies the no-op administrator plan deletion handler for route
// registration.
func (*routePlansStub) DeletePlan(*gin.Context) {}
