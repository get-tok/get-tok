package flexprice

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sharedbilling "github.com/get-tok/get-tok/backend/shared-billing"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newTestClient(t *testing.T, server *httptest.Server) *Client {
	t.Helper()
	client, err := NewClient(Config{
		BaseURL:       server.URL + "/v1",
		APIKey:        "test-api-key",
		EnvironmentID: "env-test",
		HTTPClient:    server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestNewClientRequiresVersionedAbsoluteURLAndKey(t *testing.T) {
	for _, cfg := range []Config{
		{BaseURL: "relative/v1", APIKey: "key"},
		{BaseURL: "https://billing.example.com", APIKey: "key"},
		{BaseURL: "https://billing.example.com/v1", APIKey: ""},
	} {
		if _, err := NewClient(cfg); err == nil {
			t.Fatalf("NewClient(%+v) succeeded; want validation error", cfg)
		}
	}
}

func TestGetWalletBalancesUsesFreshnessAndServerResolvedLookupKey(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/customers/wallets" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		if r.URL.Query().Get("lookup_key") != "billing-account-1" {
			t.Fatalf("lookup_key = %q", r.URL.Query().Get("lookup_key"))
		}
		if r.URL.Query().Get("include_real_time_balance") != "true" {
			t.Fatal("real-time balance was not requested")
		}
		if r.Header.Get("x-api-key") != "test-api-key" {
			t.Fatal("missing API key header")
		}
		if r.Header.Get("X-Environment-ID") != "env-test" {
			t.Fatal("missing environment header")
		}
		if r.URL.Query().Get("from_cache") != "" || r.Header.Get("x-max-live") != "" {
			t.Fatal("live wallet observation unexpectedly requested a bounded cache read")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"wallet-1","currency":"USD","real_time_balance":"12.50","real_time_credit_balance":"12.50","balance_updated_at":"2026-12-04T10:00:00Z","is_cached_fallback":false},{"id":"wallet-2","currency":"USD","real_time_balance":"5.00","is_cached_fallback":true},{"id":"wallet-3","currency":"USD","real_time_balance":"1.00"}]`))
	}))
	defer server.Close()

	client := newTestClient(t, server)
	got, err := client.GetWalletBalances(context.Background(), sharedbilling.CustomerRef{WalletLookupKey: "billing-account-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("wallet count = %d, want 3", len(got))
	}
	if !got[0].Fresh || got[0].Balance != "12.50" || got[0].WalletID != "wallet-1" {
		t.Fatalf("unexpected live wallet: %+v", got[0])
	}
	if got[1].Fresh {
		t.Fatal("cached fallback was treated as fresh")
	}
	if got[2].Fresh {
		t.Fatal("missing is_cached_fallback was treated as fresh")
	}
}

func TestGetEntitlementsRequestsGrantRefresh(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("method = %s", r.Method)
		}
		if !strings.Contains(r.URL.EscapedPath(), "/customers/external/customer%20one/entitlements") {
			t.Fatalf("escaped path = %q", r.URL.EscapedPath())
		}
		if r.URL.Query().Get("refresh_grants") != "true" {
			t.Fatal("refresh_grants not enabled")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"customer_id":"customer-1","features":[{"feature":{"id":"feature-1","lookup_key":"tokens"},"entitlement":{"is_enabled":true,"grant_state":{"allowances":[{"grant_id":"grant-1","measure":"amount","quota":"100","usage":"25","remaining":"75","valid_from":"2026-12-01T00:00:00Z","valid_to":"2027-01-01T00:00:00Z","status":"active","is_active":true,"last_computed_at":"2026-12-04T10:00:00Z"}]}}}]}`))
	}))
	defer server.Close()

	client := newTestClient(t, server)
	got, err := client.GetEntitlements(context.Background(), sharedbilling.CustomerRef{ExternalID: "customer one"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.CustomerID != "customer-1" || len(got.Features) != 1 || len(got.Features[0].GrantAllowances) != 1 {
		t.Fatalf("unexpected entitlement response: %+v", got)
	}
	allowance := got.Features[0].GrantAllowances[0]
	if allowance.Remaining == nil || *allowance.Remaining != "75" || !allowance.Active {
		t.Fatalf("unexpected allowance: %+v", allowance)
	}
}

func TestIngestUsageSendsStableEventAndConfirmsAcceptance(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodPost || r.URL.Path != "/v1/events" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
		if r.Header.Get("x-api-key") != "test-api-key" {
			t.Fatal("missing API key")
		}
		var body ingestEventRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.EventID != "evt-stable" || body.ExternalCustomerID != "customer-1" || body.EventName != "ai_tokens" {
			t.Fatalf("unexpected event: %+v", body)
		}
		if body.Properties["billing_account_ref"] != "billing-account-42" ||
			body.Properties["product_id"] != "gettok" ||
			body.Properties["resource_id"] != "tokens" {
			t.Fatalf("server-resolved identity dimensions missing from provider event: %#v", body.Properties)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"message":"Event accepted for processing","event_id":"evt-stable"}`))
	}))
	defer server.Close()

	client := newTestClient(t, server)
	got, err := client.IngestUsage(context.Background(), sharedbilling.UsageEvent{
		SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-stable",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-1",
		Timestamp:          time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
		Source:             "api",
		Properties:         map[string]any{"input_tokens": 10, "output_tokens": 5},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Accepted || got.EventID != "evt-stable" || requests != 1 {
		t.Fatalf("unexpected ingest result: %+v, requests=%d", got, requests)
	}
}

func TestIngestUsageKeepsProductAndAccountScopesDistinct(t *testing.T) {
	expected := map[string]struct {
		account  string
		product  string
		customer string
	}{
		"evt-product-a": {account: "account-a", product: "product-a", customer: "customer-a"},
		"evt-product-b": {account: "account-b", product: "product-b", customer: "customer-b"},
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var body ingestEventRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode usage event: %v", err)
			return
		}
		want, ok := expected[body.EventID]
		if !ok {
			t.Errorf("unexpected event ID %q", body.EventID)
			return
		}
		if body.ExternalCustomerID != want.customer ||
			body.Properties["billing_account_ref"] != want.account ||
			body.Properties["product_id"] != want.product {
			t.Errorf("event %q crossed account/product scope: customer=%q properties=%#v", body.EventID, body.ExternalCustomerID, body.Properties)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		if err := json.NewEncoder(w).Encode(map[string]string{"event_id": body.EventID}); err != nil {
			t.Errorf("encode accepted event response: %v", err)
		}
	}))
	defer server.Close()

	client := newTestClient(t, server)
	events := []sharedbilling.UsageEvent{
		{
			SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
			BillingAccountRef:  "account-a",
			ProductID:          "product-a",
			ResourceID:         "tokens",
			EventID:            "evt-product-a",
			EventName:          "ai_tokens",
			ExternalCustomerID: "customer-a",
			Timestamp:          time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
		},
		{
			SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
			BillingAccountRef:  "account-b",
			ProductID:          "product-b",
			ResourceID:         "tokens",
			EventID:            "evt-product-b",
			EventName:          "ai_tokens",
			ExternalCustomerID: "customer-b",
			Timestamp:          time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
		},
	}
	for _, event := range events {
		got, err := client.IngestUsage(context.Background(), event)
		if err != nil {
			t.Fatal(err)
		}
		if got == nil || !got.Accepted || got.EventID != event.EventID {
			t.Fatalf("unexpected result for %q: %+v", event.EventID, got)
		}
	}
	if requests != len(expected) {
		t.Fatalf("request count = %d, want %d", requests, len(expected))
	}
}

func TestIngestUsageRejectsCallerOverrideOfReservedIdentityProperties(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	client := newTestClient(t, server)
	_, err := client.IngestUsage(context.Background(), sharedbilling.UsageEvent{
		SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-reserved",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-1",
		Timestamp:          time.Now().UTC(),
		Properties:         map[string]any{"product_id": "attacker-product"},
	})
	if !errors.Is(err, sharedbilling.ErrInvalidUsageEvent) {
		t.Fatalf("error = %v, want ErrInvalidUsageEvent", err)
	}
	if requests != 0 {
		t.Fatalf("reserved property override reached Flexprice: %d requests", requests)
	}
}

func TestIngestUsageMarksServerFailureOutcomeUnknownAndDoesNotRetry(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	client := newTestClient(t, server)
	_, err := client.IngestUsage(context.Background(), sharedbilling.UsageEvent{
		SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-same-on-retry",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-1",
		Timestamp:          time.Now().UTC(),
	})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || !apiErr.OutcomeUnknown || !apiErr.Retryable {
		t.Fatalf("error = %#v, want retryable unknown outcome", err)
	}
	if requests != 1 {
		t.Fatalf("client performed %d attempts, want exactly one", requests)
	}
}

func TestIngestUsageMarksTransportFailureAsUnknownWithoutRetry(t *testing.T) {
	requests := 0
	transport := roundTripperFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return nil, context.DeadlineExceeded
	})
	httpClient := &http.Client{Transport: transport}
	client, err := NewClient(Config{
		BaseURL:    "https://flexprice.example/v1",
		APIKey:     "test-api-key",
		HTTPClient: httpClient,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.IngestUsage(context.Background(), sharedbilling.UsageEvent{
		SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-timeout-unknown",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-1",
		Timestamp:          time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
	})
	var requestErr *RequestError
	if !errors.As(err, &requestErr) || !requestErr.OutcomeUnknown {
		t.Fatalf("error = %#v, want unknown transport outcome", err)
	}
	retryable, unknown := requestErr.DeliveryDisposition()
	if !retryable || !unknown {
		t.Fatalf("delivery disposition = (%v,%v), want (true,true)", retryable, unknown)
	}
	if requests != 1 {
		t.Fatalf("client performed %d attempts, want exactly one", requests)
	}
}

func TestClientDoesNotFollowRedirectWithAPIKey(t *testing.T) {
	targetRequests := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetRequests++
		if r.Header.Get("x-api-key") != "" {
			t.Error("API key was forwarded to redirect target")
		}
	}))
	defer target.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/customers/wallets", http.StatusTemporaryRedirect)
	}))
	defer source.Close()

	client, err := NewClient(Config{BaseURL: source.URL + "/v1", APIKey: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.GetWalletBalances(context.Background(), sharedbilling.CustomerRef{WalletLookupKey: "lookup"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusTemporaryRedirect {
		t.Fatalf("error = %#v, want HTTP 307 APIError", err)
	}
	if targetRequests != 0 {
		t.Fatalf("redirect target received %d requests", targetRequests)
	}
}

func TestIngestUsageRejectsOversizedPayloadBeforeNetworkCall(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	client := newTestClient(t, server)
	_, err := client.IngestUsage(context.Background(), sharedbilling.UsageEvent{
		SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-large",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-1",
		Timestamp:          time.Now().UTC(),
		Properties:         map[string]any{"dimension": strings.Repeat("x", 2<<20)},
	})
	if err == nil {
		t.Fatal("expected oversized event to be rejected")
	}
	if requests != 0 {
		t.Fatalf("oversized event reached Flexprice: %d requests", requests)
	}
}

func TestIngestUsageMarksMalformedAcceptedResponseAsUnknown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("accepted-but-invalid-json"))
	}))
	defer server.Close()

	client := newTestClient(t, server)
	_, err := client.IngestUsage(context.Background(), sharedbilling.UsageEvent{
		SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-malformed-response",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-1",
		Timestamp:          time.Now().UTC(),
	})
	var requestErr *RequestError
	if !errors.As(err, &requestErr) || !requestErr.OutcomeUnknown {
		t.Fatalf("error = %#v, want unknown request outcome", err)
	}
}

func TestIngestUsageMarksOversizedAcceptedResponseAsUnknown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(strings.Repeat("x", maxResponseBytes+1)))
	}))
	defer server.Close()

	client := newTestClient(t, server)
	_, err := client.IngestUsage(context.Background(), sharedbilling.UsageEvent{
		SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-oversized-response",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-1",
		Timestamp:          time.Now().UTC(),
	})
	var requestErr *RequestError
	if !errors.As(err, &requestErr) || !requestErr.OutcomeUnknown {
		t.Fatalf("error = %#v, want unknown request outcome", err)
	}
}

func TestIngestUsageTreatsMismatchedAcceptedEventIDAsUnknown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"message":"accepted","event_id":"evt-different"}`))
	}))
	defer server.Close()

	client := newTestClient(t, server)
	_, err := client.IngestUsage(context.Background(), sharedbilling.UsageEvent{
		SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-expected",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-1",
		Timestamp:          time.Now().UTC(),
	})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusAccepted || !apiErr.OutcomeUnknown {
		t.Fatalf("error = %#v, want HTTP 202 with unknown event identity", err)
	}
}

func TestIngestUsageClassifiesRateLimitAndPermanentClientFailure(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		wantRetry   bool
		wantUnknown bool
	}{
		{name: "rate limited", status: http.StatusTooManyRequests, wantRetry: true},
		{name: "permanent client error", status: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				w.WriteHeader(tc.status)
			}))
			defer server.Close()

			client := newTestClient(t, server)
			_, err := client.IngestUsage(context.Background(), sharedbilling.UsageEvent{
				SchemaVersion:      sharedbilling.UsageEventSchemaVersion,
				BillingAccountRef:  "billing-account-42",
				ProductID:          "gettok",
				ResourceID:         "tokens",
				EventID:            "evt-classification",
				EventName:          "ai_tokens",
				ExternalCustomerID: "customer-1",
				Timestamp:          time.Now().UTC(),
			})
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("error = %#v, want APIError", err)
			}
			retryable, unknown := apiErr.DeliveryDisposition()
			if retryable != tc.wantRetry || unknown != tc.wantUnknown {
				t.Fatalf("disposition = (%v,%v), want (%v,%v)", retryable, unknown, tc.wantRetry, tc.wantUnknown)
			}
			if requests != 1 {
				t.Fatalf("client performed %d attempts, want exactly one", requests)
			}
		})
	}
}
