package nativehost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// client_test.go exercises the private host boundary using disposable HTTP
// listeners and synthetic identities. The cases preserve unknown mutation
// outcomes, exact buyer and request identities, namespace refusals and redirect
// isolation without making payment-provider calls or using real credentials.

// TestClientPreservesOutcomeAndScope sends a real HTTP purchase with a stable native identity.
// The result remains pending and carries its original operation, while headers bind the intended financial namespace.
func TestClientPreservesOutcomeAndScope(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/purchases" || r.Header.Get("Authorization") != "Bearer "+testSecret() || r.Header.Get("X-Payments-Contract") != "1" ||
			r.Header.Get("X-Payments-Application") != "native-test" || r.Header.Get("X-Payments-Account") != "merchant-test" || r.Header.Get("X-Payments-Environment") != "sandbox" {
			t.Error("private request scope or identity changed")
		}
		var command Purchase
		if err := json.NewDecoder(r.Body).Decode(&command); err != nil || (command.BuyerID != "payer-a" || command.OfferID != "fixed-v1" || command.RequestKey != "order-123" || string(command.ExpectedOffer) != string(testOffer())) {
			t.Error("native request identity changed")
		}
		w.Header().Set("X-Payments-Contract", "1")
		fmt.Fprint(w, `{"kind":"pending","operationId":"operation-123"}`)
	}))
	defer server.Close()
	client := testClient(t, server.URL)
	result, err := client.StartPurchase(context.Background(), Purchase{BuyerID: "payer-a", OfferID: "fixed-v1", RequestKey: "order-123", ExpectedOffer: testOffer()})
	if err != nil || result.Kind != "pending" || result.OperationID != "operation-123" || result.Value != nil {
		t.Fatalf("expected original pending operation: %#v, %v", result, err)
	}
}

// TestClientDoesNotRedispatchLostMutationResponse drops a response after observing the original purchase request.
// The client returns uncertainty and performs exactly one dispatch, leaving reconciliation with the durable operation owner.
func TestClientDoesNotRedispatchLostMutationResponse(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Error("lost-response fixture requires HTTP hijacking")
			return
		}
		connection, _, err := hijacker.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		// Close after receipt to model a response lost after dispatch; the original charge may already exist at the owner.
		if err := connection.Close(); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	_, err := testClient(t, server.URL).StartPurchase(context.Background(), Purchase{BuyerID: "payer-a", OfferID: "fixed-v1", RequestKey: "order-lost", ExpectedOffer: testOffer()})
	var failure *CallError
	if !errors.As(err, &failure) || !failure.OutcomeUnknown || requests.Load() != 1 {
		t.Fatalf("lost response must remain unknown after one request: calls=%d, error=%v", requests.Load(), err)
	}
}

// TestClientRejectsRedirects keeps service credentials at their configured origin when a host redirects.
// The second disposable listener receives no request, and the caller retains the original uncertain mutation identity.
func TestClientRejectsRedirects(t *testing.T) {
	t.Parallel()
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	_, err := testClient(t, source.URL).StartPurchase(context.Background(), Purchase{BuyerID: "payer-a", OfferID: "fixed-v1", RequestKey: "order-redirect", ExpectedOffer: testOffer()})
	if err == nil || redirected.Load() != 0 {
		t.Fatalf("redirect must not receive credentials: calls=%d, error=%v", redirected.Load(), err)
	}
}

// TestClientRejectsIncompleteSuccessAndPreservesUnknownMoney exercises malformed success and exact string values through real HTTP.
// The adapter rejects a missing value and retains a monetary integer larger than floating-point precision without rounding it.
func TestClientRejectsIncompleteSuccessAndPreservesUnknownMoney(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Payments-Contract", "1")
		if r.URL.Path == "/v1/purchases" {
			fmt.Fprint(w, `{"kind":"succeeded"}`)
			return
		}
		fmt.Fprint(w, `{"kind":"succeeded","value":{"intent":{"intentId":"intent-a"},"transactions":[{"completion":{"total":{"currency":"USD","minorUnits":"9007199254740993"}}}]}}`)
	}))
	defer server.Close()
	client := testClient(t, server.URL)
	if _, err := client.StartPurchase(context.Background(), Purchase{BuyerID: "payer-a", OfferID: "fixed-v1", RequestKey: "order-invalid", ExpectedOffer: testOffer()}); err == nil {
		t.Fatal("missing successful value must fail")
	}
	result, err := client.ReadPurchase(context.Background(), PurchaseQuery{BuyerID: "payer-a", IntentID: "intent-a"})
	if err != nil || result.Value == nil {
		t.Fatalf("expected exact public purchase bytes: %v", err)
	}
	var value struct {
		Transactions []struct {
			Completion struct {
				Total struct {
					MinorUnits string `json:"minorUnits"` // Exact public monetary integer.
				} `json:"total"` // Immutable completion money object.
			} `json:"completion"` // Persisted SDK completion fact.
		} `json:"transactions"` // Public purchase transaction observations.
	}
	if err := json.Unmarshal(*result.Value, &value); err != nil || len(value.Transactions) != 1 || value.Transactions[0].Completion.Total.MinorUnits != "9007199254740993" {
		t.Fatal("exact string money was not preserved")
	}
}

// testSecret supplies a synthetic credential shared only by disposable local HTTP fixtures.
func testSecret() string {
	return "native-test-service-secret-000000000000"
}

// testClient constructs a bounded client for one disposable loopback server.
// The synthetic namespace is fixed across these tests, and each caller owns
// server shutdown independently of this client's borrowed HTTP transport.
func testClient(t *testing.T, origin string) *Client {
	t.Helper()
	client, err := New(Config{BaseURL: origin, ServiceSecret: testSecret(), ApplicationID: "native-test", PaymentAccountID: "merchant-test", Environment: "sandbox", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// testOffer supplies the immutable server catalog snapshot retained by a synthetic native order.
func testOffer() json.RawMessage {
	return json.RawMessage(`{"applicationId":"native-test","offerId":"fixed-v1","version":"1","policyVersion":"q4a-1","profile":"monthly","currency":"USD","allowZeroTotal":false,"lines":[{"providerPriceRef":"pri_fixture","benefitSlotId":"allowance","quantity":1}]}`)
}

// TestClientRefreshPurchaseUsesBuyerScopedRoute checks the lost-notification recovery call.
// It must carry only the buyer and intent identities and must never be treated as a mutation.
func TestClientRefreshPurchaseUsesBuyerScopedRoute(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.URL.Path != "/v1/purchases/refresh" || json.NewDecoder(r.Body).Decode(&body) != nil ||
			len(body) != 2 || body["buyerId"] != "payer-a" || body["intentId"] != "intent-a" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("X-Payments-Contract", "1")
		fmt.Fprint(w, `{"kind":"succeeded","value":2}`)
	}))
	defer server.Close()
	client := testClient(t, server.URL)
	result, err := client.RefreshPurchase(context.Background(), PurchaseQuery{BuyerID: "payer-a", IntentID: "intent-a"})
	if err != nil || result.Kind != "succeeded" || result.Value == nil || *result.Value != 2 {
		t.Fatalf("refresh result: %+v err=%v", result, err)
	}
	if _, err := client.RefreshPurchase(context.Background(), PurchaseQuery{BuyerID: "payer-a"}); err == nil {
		t.Fatal("missing intent identity was sent")
	}
}
