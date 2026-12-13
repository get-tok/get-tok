package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// native_payments_test.go verifies the purchase view that publishes retained request keys.
// An attached advance renewal and the latest plan change request expose their own keys
// only when they belong to the same payer.

// TestWriteNativePurchaseRenewalStaysWithThePayer shows a same-payer renewal with its own
// recoverable key, and refuses the whole view when the renewal names another payer.
func TestWriteNativePurchaseRenewalStaysWithThePayer(t *testing.T) {
	running := func() *payment.NativePurchase {
		return &payment.NativePurchase{ID: "running", UserID: 7, OrderID: 4, RequestKey: "native:7:running-request-0001", State: "active"}
	}
	write := func(p *payment.NativePurchase) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		writeNativePurchase(c, p)
		return recorder
	}

	owned := running()
	owned.Renewal = &payment.NativePurchase{ID: "next", UserID: 7, OrderID: 5, RequestKey: "native:7:renewal-request-0001", State: "pending"}
	recorder := write(owned)
	require.Equal(t, http.StatusOK, recorder.Code)
	var body struct {
		Data struct {
			PurchaseID string `json:"purchaseId"`
			RequestKey string `json:"requestKey"`
			Renewal    struct {
				PurchaseID string `json:"purchaseId"`
				RequestKey string `json:"requestKey"`
				State      string `json:"state"`
			} `json:"renewal"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, "running", body.Data.PurchaseID)
	require.Equal(t, "running-request-0001", body.Data.RequestKey)
	require.Equal(t, "next", body.Data.Renewal.PurchaseID)
	require.Equal(t, "renewal-request-0001", body.Data.Renewal.RequestKey)
	require.Equal(t, "pending", body.Data.Renewal.State)

	foreign := running()
	foreign.Renewal = &payment.NativePurchase{ID: "next", UserID: 8, OrderID: 5, RequestKey: "native:8:renewal-request-0001", State: "pending"}
	recorder = write(foreign)
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.NotContains(t, recorder.Body.String(), "renewal-request-0001")
}

// TestWriteNativePurchasePlanChangeKeyStaysWithThePayer shows the latest plan change
// with the payer's browser key, the plan paid for now and an empty pending plan. A
// stored plan change key under another payer's prefix refuses the whole view.
func TestWriteNativePurchasePlanChangeKeyStaysWithThePayer(t *testing.T) {
	purchase := func(key string) *payment.NativePurchase {
		paid := payment.NativeCatalogOffer{Offer: payment.NativeOffer{OfferID: "monthly-std"}}
		paid.Terms.PlanName = "Standard"
		p := &payment.NativePurchase{ID: "running", UserID: 7, OrderID: 4, RequestKey: "native:7:running-request-0001", State: "active", PlanCatalog: &paid}
		p.Catalog.Offer.OfferID = "monthly-lite"
		p.PlanChange = &payment.NativePlanChangeRequest{RequestKey: key, Target: paid, State: "succeeded", Billing: "prorated_now"}
		return p
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	writeNativePurchase(c, purchase(payment.NativeManagementKey(7, "plan-change-key-0001")))
	require.Equal(t, http.StatusOK, recorder.Code)
	var body struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	require.Equal(t, "monthly-lite", body.Data["offerId"])
	require.Equal(t, "monthly-std", body.Data["currentOfferId"])
	require.Equal(t, "Standard", body.Data["currentPlanName"])
	require.Nil(t, body.Data["pendingOfferId"])
	require.Nil(t, body.Data["planChangeBlocked"])
	require.Equal(t, map[string]any{"requestKey": "plan-change-key-0001", "offerId": "monthly-std", "state": "succeeded", "billing": "prorated_now"}, body.Data["planChange"])

	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	writeNativePurchase(c, purchase(payment.NativeManagementKey(8, "plan-change-key-0001")))
	require.Equal(t, http.StatusConflict, recorder.Code)
	require.NotContains(t, recorder.Body.String(), "plan-change-key-0001")
}
