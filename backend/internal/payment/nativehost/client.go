package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// client.go calls the private Payments SDK host through the GetTok-owned REST
// contract. Native application services supply authorized buyer identity and a
// retained request key; the client preserves those values and returns the SDK's
// explicit pending, rejected or unknown outcomes. It never calls Paddle directly
// and never retries a mutation after a transport failure.
//
// The host owns financial operation custody and provider dispatch. A network
// timeout can occur after durable dispatch, so CallError identifies uncertain
// mutations without claiming rejection. Requests carry the configured application,
// merchant and environment, disable redirects and use bounded deadlines and bodies.
// Exact monetary values remain strings in the separate payment evidence contract.

const (
	// Contract and response bounds protect the private cross-language API while retaining exact SDK result states.
	contractVersion = "1"
	responseLimit   = 2 * 1024 * 1024
	// The host bounds each SDK operation and provider read at 15 seconds. Waiting longer lets
	// the host report its own pending or unknown outcome instead of this client timing out first.
	defaultTimeout = 20 * time.Second
)

// Config supplies one fixed financial namespace and the private host transport.
type Config struct {
	BaseURL          string        // Private payment host origin.
	ServiceSecret    string        // Server-only bearer credential value.
	ApplicationID    string        // Canonical payment application identity.
	PaymentAccountID string        // Canonical merchant account identity.
	Environment      string        // Sandbox or production namespace.
	Timeout          time.Duration // Zero selects the bounded default.
	HTTPClient       *http.Client  // Optional borrowed HTTP transport owner.
}

// Client preserves authorized commands while hiding HTTP and timeout details.
type Client struct {
	config Config       // Validated immutable connection configuration.
	http   *http.Client // Owned copy borrowing its transport.
}

// CallError reports a transport refusal without claiming an uncertain mutation failed.
type CallError struct {
	Status         int   // HTTP status; zero means transport.
	OutcomeUnknown bool  // Mutation may have reached dispatch.
	cause          error // Underlying local transport failure.
}

// Result preserves the SDK operation states without converting uncertainty into rejection.
type Result[T any] struct {
	Kind        string `json:"kind"`                  // SDK result state discriminator.
	Value       *T     `json:"value,omitempty"`       // Present for succeeded results.
	OperationID string `json:"operationId,omitempty"` // Durable pending operation identity.
	Reason      string `json:"reason,omitempty"`      // Deferred mutation-capacity explanation.
	Code        string `json:"code,omitempty"`        // Typed SDK refusal classification.
	Capability  string `json:"capability,omitempty"`  // Unsupported operation capability name.
	RetryAt     string `json:"retryAt,omitempty"`     // Advice; never mutation retry authority.
}

// Purchase identifies one authorized native order and its immutable catalog choice.
type Purchase struct {
	BuyerID    string `json:"buyerId"`    // Authorized native payer identity.
	OfferID    string `json:"offerId"`    // Immutable server-selected offer revision.
	RequestKey string `json:"requestKey"` // Stable persisted native order key.
	// ExpectedOffer retains the exact SDK offer approved in the native order before dispatch; the host checks it against its immutable catalog.
	ExpectedOffer json.RawMessage `json:"expectedOffer"`
}

// OperationQuery limits operation visibility to its authenticated native buyer.
type OperationQuery struct {
	BuyerID     string `json:"buyerId"`     // Authorized native payer identity.
	OperationID string `json:"operationId"` // Retained SDK operation identity.
}

// PurchaseQuery reads the original SDK intent for one authorized payer.
type PurchaseQuery struct {
	BuyerID  string `json:"buyerId"`  // Authorized native payer identity.
	IntentID string `json:"intentId"` // Retained SDK intent identity.
}

// SubscriptionQuery reads only a binding owned by the authorized native payer.
type SubscriptionQuery struct {
	BuyerID   string `json:"buyerId"`   // Authorized native payer identity.
	BindingID string `json:"bindingId"` // Stable SDK recurring binding.
}

// SubscriptionCommand retains one management action against an authorized recurring binding.
type SubscriptionCommand struct {
	BuyerID    string `json:"buyerId"`    // Authorized native payer identity.
	BindingID  string `json:"bindingId"`  // Stable SDK recurring binding.
	RequestKey string `json:"requestKey"` // Persisted management operation identity.
}

// PlanChangeCommand asks for one recurring binding to move to another catalog offer.
// It carries no billing: the host picks it from the catalog plan ranks.
type PlanChangeCommand struct {
	BuyerID    string `json:"buyerId"`    // Authorized native payer identity.
	BindingID  string `json:"bindingId"`  // Stable SDK recurring binding.
	RequestKey string `json:"requestKey"` // Persisted management operation identity.
	OfferID    string `json:"offerId"`    // Target server catalog offer.
}

// PlanChangeOutcome is the SDK's succeeded plan change: the billing the host chose,
// prorated_now or next_renewal, and the provider price the subscription now holds.
type PlanChangeOutcome struct {
	Billing          string `json:"billing"`          // Host-chosen billing mode.
	ProviderPriceRef string `json:"providerPriceRef"` // Provider price after the change.
}

// Checkout carries SDK checkout instructions without declaring the payment completed.
type TransferInstructions struct {
	Address string `json:"address"`
	Asset   string `json:"asset"`
	Amount  string `json:"amount"`
}

type Checkout struct {
	IntentID       string `json:"intentId"`       // SDK immutable purchase intent.
	TransactionRef string `json:"transactionRef"` // Provider transaction correlation only.
	Checkout       struct {
		URL      string                `json:"url,omitempty"`      // Optional trusted checkout destination.
		Token    string                `json:"token,omitempty"`    // Optional checkout capability token.
		Transfer *TransferInstructions `json:"transfer,omitempty"` // Synthetic direct transfer instructions.
	} `json:"checkout"` // Provider-issued checkout instructions.
	Purpose string `json:"purpose,omitempty"` // Payment update or recovery purpose.
}

// Operation records buyer-scoped SDK operation progress needed for native recovery.
type Operation struct {
	OperationID           string          `json:"operationId"`                     // Durable SDK operation identity.
	BuyerID               string          `json:"buyerId"`                         // Owning native payer identity.
	RequestKey            string          `json:"requestKey"`                      // Original persisted caller identity.
	State                 string          `json:"state"`                           // Durable SDK dispatch outcome.
	IntentID              string          `json:"intentId,omitempty"`              // Optional original purchase intent.
	SubscriptionBindingID string          `json:"subscriptionBindingId,omitempty"` // Optional recurring owner binding.
	Result                json.RawMessage `json:"result,omitempty"`                // Retained SDK outcome representation.
}

// Cancellation reports observed provider cancellation without issuing any native refund.
type Cancellation struct {
	Kind           string `json:"kind"`                     // Scheduled or applied outcome.
	EffectiveAt    string `json:"effectiveAt,omitempty"`    // Exact scheduled cancellation instant.
	ObservedStatus string `json:"observedStatus,omitempty"` // Observed immediate provider status.
}

// New constructs a private client after validating its namespace and credential destination.
// HTTP is permitted only for loopback fixtures; deployed private endpoints use
// HTTPS. The client copies HTTP settings, disables redirects and leaves the
// supplied transport's lifetime with its existing owner.
func New(config Config) (*Client, error) {
	base, err := url.Parse(config.BaseURL)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Path != "" && base.Path != "/") {
		return nil, errors.New("invalid payment host origin")
	}
	loopback := base.Hostname() == "localhost" || base.Hostname() == "127.0.0.1" || base.Hostname() == "::1"
	if base.Scheme != "https" && (base.Scheme != "http" || !loopback) {
		return nil, errors.New("payment host requires HTTPS or loopback HTTP")
	}
	if len(config.ServiceSecret) < 32 || len(config.ServiceSecret) > 1024 || strings.ContainsFunc(config.ServiceSecret, func(value rune) bool { return value <= 32 || value == 127 }) {
		return nil, errors.New("invalid payment host service credential")
	}
	if !validIdentifier(config.ApplicationID) || !validIdentifier(config.PaymentAccountID) || (config.Environment != "sandbox" && config.Environment != "production") {
		return nil, errors.New("invalid payment host scope")
	}
	if config.Timeout == 0 {
		config.Timeout = defaultTimeout
	}
	if config.Timeout < time.Millisecond || config.Timeout > time.Minute {
		return nil, errors.New("invalid payment host timeout")
	}
	transport := http.Client{}
	if config.HTTPClient != nil {
		transport = *config.HTTPClient
	}
	transport.Timeout = config.Timeout
	transport.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	config.BaseURL = strings.TrimSuffix(config.BaseURL, "/")
	return &Client{config: config, http: &transport}, nil
}

// StartPurchase submits the previously retained native request identity to the payment owner.
// A transport error leaves the original request uncertain. The caller must
// reconcile or retry that same key, never create a replacement charge identity.
func (c *Client) StartPurchase(ctx context.Context, command Purchase) (Result[Checkout], error) {
	if !validIdentifier(command.BuyerID) || !validIdentifier(command.OfferID) || !validIdentifier(command.RequestKey) || !json.Valid(command.ExpectedOffer) {
		return Result[Checkout]{}, errors.New("invalid native purchase identity")
	}
	return call[Checkout](ctx, c, "/v1/purchases", command, true)
}

// ReadOperation observes one operation only under its original authorized buyer identity.
// Missing and foreign operations return the same typed ownership refusal from
// the host. Read failures permit later reads but never authorize another mutation.
func (c *Client) ReadOperation(ctx context.Context, query OperationQuery) (Result[Operation], error) {
	if !validIdentifier(query.BuyerID) || !validIdentifier(query.OperationID) {
		return Result[Operation]{}, errors.New("invalid payment operation identity")
	}
	return call[Operation](ctx, c, "/v1/operations/read", query, false)
}

// ReadPurchase returns the original public SDK purchase snapshot for native correlation.
// The outer adapter retains the exact JSON representation because it includes
// observations outside this client's command contract. Domain grants consume the
// independently validated evidence callback, never this read snapshot alone.
func (c *Client) ReadPurchase(ctx context.Context, query PurchaseQuery) (Result[json.RawMessage], error) {
	if !validIdentifier(query.BuyerID) || !validIdentifier(query.IntentID) {
		return Result[json.RawMessage]{}, errors.New("invalid payment purchase identity")
	}
	return call[json.RawMessage](ctx, c, "/v1/purchases/read", query, false)
}

// RefreshPurchase asks the host to read the buyer's own purchase transactions from the
// provider and admit them through SDK custody. It recovers a lost or delayed provider
// notification. The returned count is diagnostic; quota still comes only from the
// independently validated evidence callback.
func (c *Client) RefreshPurchase(ctx context.Context, query PurchaseQuery) (Result[int64], error) {
	if !validIdentifier(query.BuyerID) || !validIdentifier(query.IntentID) {
		return Result[int64]{}, errors.New("invalid payment purchase identity")
	}
	return call[int64](ctx, c, "/v1/purchases/refresh", query, false)
}

// ReadSubscription returns the SDK's buyer-scoped public recurring observation snapshot.
// Absence and unsupported fields remain part of that SDK representation. This
// read cannot activate native allowance or replace the original paid-cycle evidence.
func (c *Client) ReadSubscription(ctx context.Context, query SubscriptionQuery) (Result[json.RawMessage], error) {
	if !validIdentifier(query.BuyerID) || !validIdentifier(query.BindingID) {
		return Result[json.RawMessage]{}, errors.New("invalid recurring binding identity")
	}
	return call[json.RawMessage](ctx, c, "/v1/subscriptions/read", query, false)
}

// CancelSubscription requests cancellation at the paid period's end through the single payment owner.
// It uses the retained management request key. Cancellation never initiates a
// refund or removes the already paid native interval from historical accounting.
func (c *Client) CancelSubscription(ctx context.Context, command SubscriptionCommand) (Result[Cancellation], error) {
	if !validSubscriptionCommand(command) {
		return Result[Cancellation]{}, errors.New("invalid recurring management identity")
	}
	return call[Cancellation](ctx, c, "/v1/subscriptions/cancel", command, true)
}

// OpenPaymentUpdate requests the narrow supported payment-method recovery action for one recurring binding.
// It does not request an account-wide provider portal capability. The same
// retained request key must survive uncertain responses and subsequent recovery.
func (c *Client) OpenPaymentUpdate(ctx context.Context, command SubscriptionCommand) (Result[Checkout], error) {
	if !validSubscriptionCommand(command) {
		return Result[Checkout]{}, errors.New("invalid recurring management identity")
	}
	return call[Checkout](ctx, c, "/v1/subscriptions/payment-update", command, true)
}

// ChangePlan sends one plan change of an authorized recurring binding under its retained
// management key. The host refuses it as unsupported unless its own plan change flag is on;
// a repeated key returns the original operation's result. A transport error leaves the
// change uncertain, so the caller keeps the key for a later replay and never treats it
// as refused.
func (c *Client) ChangePlan(ctx context.Context, command PlanChangeCommand) (Result[PlanChangeOutcome], error) {
	if !validIdentifier(command.BuyerID) || !validIdentifier(command.BindingID) || !validIdentifier(command.RequestKey) || !validIdentifier(command.OfferID) {
		return Result[PlanChangeOutcome]{}, errors.New("invalid recurring plan change identity")
	}
	return call[PlanChangeOutcome](ctx, c, "/v1/subscriptions/change-plan", command, true)
}

// Error returns only a safe boundary description without exposing private payloads.
func (e *CallError) Error() string {
	return fmt.Sprintf("payment host request unavailable (status=%d, outcome_unknown=%t)", e.Status, e.OutcomeUnknown)
}

// Unwrap exposes the original transport cause for context cancellation inspection.
func (e *CallError) Unwrap() error {
	return e.cause
}

// call exchanges one bounded typed request without acquiring ownership of mutation retries.
// HTTP failures and malformed responses can follow provider dispatch, so mutation
// callers receive an uncertain CallError while read callers receive an unavailable
// result. The function checks the wire version and union discriminator before
// returning values. Exact string fields remain strings, and a missing successful
// value is never treated as a completed checkout or empty valid operation.
func call[T any](ctx context.Context, client *Client, path string, command any, mutation bool) (Result[T], error) {
	var result Result[T]
	body, err := json.Marshal(command)
	if err != nil {
		return result, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.config.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return result, err
	}
	request.Header.Set("Authorization", "Bearer "+client.config.ServiceSecret)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Payments-Contract", contractVersion)
	request.Header.Set("X-Payments-Application", client.config.ApplicationID)
	request.Header.Set("X-Payments-Account", client.config.PaymentAccountID)
	request.Header.Set("X-Payments-Environment", client.config.Environment)
	response, err := client.http.Do(request)
	if err != nil {
		return result, &CallError{OutcomeUnknown: mutation, cause: err}
	}
	defer func() { _ = response.Body.Close() }()
	// Retain uncertainty after any incomplete response, because the host may already have durably dispatched the original operation.
	data, err := io.ReadAll(io.LimitReader(response.Body, responseLimit+1))
	if err != nil || len(data) > responseLimit {
		return result, &CallError{Status: response.StatusCode, OutcomeUnknown: mutation, cause: err}
	}
	if response.StatusCode != http.StatusOK || response.Header.Get("X-Payments-Contract") != contractVersion {
		return result, &CallError{Status: response.StatusCode, OutcomeUnknown: mutation}
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return Result[T]{}, &CallError{Status: response.StatusCode, OutcomeUnknown: mutation, cause: err}
	}
	if !validResult(result) {
		return Result[T]{}, &CallError{Status: response.StatusCode, OutcomeUnknown: mutation, cause: errors.New("invalid payment result")}
	}
	return result, nil
}

// validResult verifies the fields required by each supported public SDK outcome.
func validResult[T any](result Result[T]) bool {
	switch result.Kind {
	case "succeeded":
		return result.Value != nil
	case "pending", "outcome_unknown":
		return validIdentifier(result.OperationID)
	case "deferred":
		return validIdentifier(result.OperationID) && result.Reason == "mutation_capacity"
	case "rejected":
		return validIdentifier(result.Code)
	case "unsupported":
		return validIdentifier(result.Capability)
	default:
		return false
	}
}

// validSubscriptionCommand checks all retained identities before requesting recurring management.
func validSubscriptionCommand(command SubscriptionCommand) bool {
	return validIdentifier(command.BuyerID) && validIdentifier(command.BindingID) && validIdentifier(command.RequestKey)
}

// validIdentifier rejects missing, oversized or control-bearing private API identity strings.
func validIdentifier(value string) bool {
	if value == "" || len(value) > 256 {
		return false
	}
	for _, character := range value {
		if character < 32 {
			return false
		}
	}
	return true
}
