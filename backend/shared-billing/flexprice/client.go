package flexprice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	sharedbilling "github.com/get-tok/get-tok/backend/shared-billing"
)

const (
	maxRequestBytes  = 1 << 20
	maxResponseBytes = 4 << 20
)

var _ sharedbilling.BillingClient = (*Client)(nil)

// Config contains server-side Flexprice connection settings.
type Config struct {
	// BaseURL is the full API base, including /v1, with no trailing slash.
	BaseURL       string
	APIKey        string
	EnvironmentID string
	HTTPClient    *http.Client
}

// Client calls only documented Flexprice public endpoints.
type Client struct {
	baseURL       string
	apiKey        string
	environmentID string
	httpClient    *http.Client
}

// APIError describes a non-successful Flexprice response. OutcomeUnknown is true
// when a mutation may have been accepted even though the response was unsuccessful.
type APIError struct {
	StatusCode     int
	Retryable      bool
	OutcomeUnknown bool
}

// RequestError represents a transport failure. For POST /events, the request may
// have reached Flexprice even when the response was lost.
type RequestError struct {
	Err            error
	OutcomeUnknown bool
}

func NewClient(cfg Config) (*Client, error) {
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"))
	if err != nil || base == nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("flexprice: BaseURL must be an absolute http(s) URL including /v1")
	}
	if !strings.HasSuffix(base.Path, "/v1") && base.Path != "/v1" {
		return nil, errors.New("flexprice: BaseURL must include the /v1 API prefix")
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("flexprice: API key is required")
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}
	// Never forward the x-api-key header to a redirect target. A copied client
	// preserves the caller's transport, timeout and cookie jar while disabling
	// redirects for this credential-bearing API client.
	cloned := *httpClient
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	httpClient = &cloned
	return &Client{
		baseURL:       strings.TrimRight(base.String(), "/"),
		apiKey:        cfg.APIKey,
		environmentID: strings.TrimSpace(cfg.EnvironmentID),
		httpClient:    httpClient,
	}, nil
}

func (e *APIError) Error() string {
	if e == nil {
		return "flexprice: API error"
	}
	return fmt.Sprintf("flexprice: API returned HTTP %d", e.StatusCode)
}

func (e *RequestError) Error() string {
	return "flexprice: request failed"
}

func (e *RequestError) Unwrap() error { return e.Err }

// DeliveryDisposition reports whether the provider response is retryable or ambiguous.
func (e *APIError) DeliveryDisposition() (retryable bool, outcomeUnknown bool) {
	if e == nil {
		return false, false
	}
	return e.Retryable, e.OutcomeUnknown
}

// DeliveryDisposition reports that a transport failure may have reached the provider.
func (e *RequestError) DeliveryDisposition() (retryable bool, outcomeUnknown bool) {
	if e == nil {
		return false, false
	}
	return e.OutcomeUnknown, e.OutcomeUnknown
}

// do performs one HTTP attempt. It intentionally does not retry: callers own
// retry scheduling and stable event identity, especially for POST /events.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, out any, mutationMayHaveBeenAccepted bool, extraHeaders http.Header) error {
	endpoint := c.baseURL + "/" + strings.TrimLeft(path, "/")
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	var requestBody io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("flexprice: encode request: %w", err)
		}
		if len(encoded) > maxRequestBytes {
			return errors.New("flexprice: request exceeds size limit")
		}
		requestBody = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, requestBody)
	if err != nil {
		return fmt.Errorf("flexprice: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("x-api-key", c.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.environmentID != "" {
		req.Header.Set("X-Environment-ID", c.environmentID)
	}
	for key, values := range extraHeaders {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		var netErr net.Error
		unknown := mutationMayHaveBeenAccepted
		if errors.As(err, &netErr) && netErr.Timeout() && mutationMayHaveBeenAccepted {
			unknown = true
		}
		return &RequestError{Err: err, OutcomeUnknown: unknown}
	}
	defer func() { _ = resp.Body.Close() }()

	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if readErr != nil {
		if mutationMayHaveBeenAccepted {
			return &RequestError{Err: readErr, OutcomeUnknown: true}
		}
		return fmt.Errorf("flexprice: read response: %w", readErr)
	}
	if len(data) > maxResponseBytes {
		err := errors.New("flexprice: response exceeds size limit")
		if mutationMayHaveBeenAccepted {
			return &RequestError{Err: err, OutcomeUnknown: true}
		}
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		unknown := mutationMayHaveBeenAccepted && resp.StatusCode >= 500
		return &APIError{StatusCode: resp.StatusCode, Retryable: retryable, OutcomeUnknown: unknown}
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		if mutationMayHaveBeenAccepted {
			return &RequestError{Err: err, OutcomeUnknown: true}
		}
		return fmt.Errorf("flexprice: decode response: %w", err)
	}
	return nil
}

// GetWalletBalances resolves the customer's wallets by an explicitly mapped
// Flexprice lookup key. A balance is fresh only when Flexprice explicitly says
// is_cached_fallback=false; an omitted flag is treated as stale per API contract.
// maxLiveSeconds is sent in the x-max-live header, not as a query parameter.
func (c *Client) GetWalletBalances(ctx context.Context, customer sharedbilling.CustomerRef, maxLiveSeconds int64) ([]sharedbilling.WalletBalance, error) {
	if err := customer.ValidateWalletLookupKey(); err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Set("lookup_key", customer.WalletLookupKey)
	query.Set("include_real_time_balance", "true")
	headers := make(http.Header)
	if maxLiveSeconds > 0 {
		headers.Set("x-max-live", strconv.FormatInt(maxLiveSeconds, 10))
	}
	var raw []walletResponse
	if err := c.do(ctx, http.MethodGet, "/customers/wallets", query, nil, &raw, false, headers); err != nil {
		return nil, err
	}
	result := make([]sharedbilling.WalletBalance, 0, len(raw))
	for _, item := range raw {
		fresh := item.IsCachedFallback != nil && !*item.IsCachedFallback
		result = append(result, sharedbilling.WalletBalance{
			WalletID:         item.ID,
			Currency:         item.Currency,
			Balance:          item.RealTimeBalance,
			CreditBalance:    item.RealTimeCreditBalance,
			BalanceUpdatedAt: item.BalanceUpdatedAt,
			Fresh:            fresh,
		})
	}
	return result, nil
}

// GetEntitlements reads the customer entitlement projection. refreshGrants asks
// Flexprice to evaluate grant state during the read; this is slower and still
// does not provide an atomic spend reservation.
func (c *Client) GetEntitlements(ctx context.Context, customer sharedbilling.CustomerRef, refreshGrants bool) (*sharedbilling.EntitlementsSnapshot, error) {
	if err := customer.ValidateExternalID(); err != nil {
		return nil, err
	}
	query := url.Values{}
	if refreshGrants {
		query.Set("refresh_grants", "true")
	}
	path := "/customers/external/" + url.PathEscape(customer.ExternalID) + "/entitlements"
	var raw entitlementsResponse
	if err := c.do(ctx, http.MethodGet, path, query, nil, &raw, false, nil); err != nil {
		return nil, err
	}
	result := &sharedbilling.EntitlementsSnapshot{CustomerID: raw.CustomerID, ReadAt: time.Now().UTC()}
	for _, feature := range raw.Features {
		if feature == nil || feature.Feature == nil {
			continue
		}
		item := sharedbilling.FeatureEntitlement{
			FeatureID:        feature.Feature.ID,
			FeatureLookupKey: feature.Feature.LookupKey,
		}
		if feature.Entitlement != nil {
			item.Enabled = feature.Entitlement.IsEnabled
			if feature.Entitlement.GrantState != nil {
				for _, allowance := range feature.Entitlement.GrantState.Allowances {
					if allowance == nil {
						continue
					}
					item.GrantAllowances = append(item.GrantAllowances, sharedbilling.GrantAllowance{
						GrantID:        allowance.GrantID,
						Measure:        allowance.Measure,
						Unlimited:      allowance.Unlimited,
						Quota:          allowance.Quota,
						Usage:          allowance.Usage,
						Remaining:      allowance.Remaining,
						ValidFrom:      allowance.ValidFrom,
						ValidTo:        allowance.ValidTo,
						Status:         allowance.Status,
						Active:         allowance.IsActive,
						LastComputedAt: allowance.LastComputedAt,
					})
				}
			}
		}
		result.Features = append(result.Features, item)
	}
	return result, nil
}

// flexpriceUsageProperties adds reserved, server-resolved identity dimensions
// without mutating caller-owned properties.
func flexpriceUsageProperties(event sharedbilling.UsageEvent) (map[string]any, error) {
	const (
		billingAccountKey = "billing_account_ref"
		productKey        = "product_id"
		resourceKey       = "resource_id"
	)
	properties := make(map[string]any, len(event.Properties)+3)
	for key, value := range event.Properties {
		switch key {
		case billingAccountKey, productKey, resourceKey:
			return nil, fmt.Errorf("%w: property %q is reserved for server-resolved identity", sharedbilling.ErrInvalidUsageEvent, key)
		default:
			properties[key] = value
		}
	}
	properties[billingAccountKey] = event.BillingAccountRef
	properties[productKey] = event.ProductID
	properties[resourceKey] = event.ResourceID
	return properties, nil
}

// IngestUsage sends a stable usage event. The caller owns retry scheduling and
// must reuse EventID after timeouts/5xx responses because Flexprice may already
// have accepted the event before the response was lost.
func (c *Client) IngestUsage(ctx context.Context, event sharedbilling.UsageEvent) (*sharedbilling.IngestResult, error) {
	if err := event.Validate(); err != nil {
		return nil, err
	}
	properties, err := flexpriceUsageProperties(event)
	if err != nil {
		return nil, err
	}
	body := ingestEventRequest{
		EventName:          event.EventName,
		EventID:            event.EventID,
		ExternalCustomerID: event.ExternalCustomerID,
		Timestamp:          event.Timestamp.UTC(),
		Source:             event.Source,
		Properties:         properties,
	}
	var response ingestEventResponse
	if err := c.do(ctx, http.MethodPost, "/events", nil, body, &response, true, nil); err != nil {
		return nil, err
	}
	if response.EventID == "" || response.EventID != event.EventID {
		return nil, &APIError{StatusCode: http.StatusAccepted, OutcomeUnknown: true}
	}
	return &sharedbilling.IngestResult{EventID: event.EventID, Accepted: true}, nil
}
