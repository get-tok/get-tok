package sharedbilling

import (
	"context"
	"errors"
	"strings"
	"time"
)

const (
	maxUsageEventIDLength = 128
	// UsageEventSchemaVersion identifies the durable shared billing usage envelope.
	UsageEventSchemaVersion = 1
)

var (
	ErrInvalidCustomerRef = errors.New("sharedbilling: invalid customer reference")
	ErrInvalidUsageEvent  = errors.New("sharedbilling: invalid usage event")
)

// CustomerRef is a server-resolved mapping. Values must never come directly from
// an untrusted request header or body.
type CustomerRef struct {
	// ExternalID is the stable customer identifier registered with the billing provider.
	ExternalID string
	// WalletLookupKey is the provider-side lookup key used to resolve the customer's wallets.
	WalletLookupKey string
}

// WalletBalance is a read-only balance observation, not a reservation or spend authorization.
type WalletBalance struct {
	WalletID         string
	Currency         string
	Balance          string
	CreditBalance    string
	BalanceUpdatedAt *time.Time
	Fresh            bool
}

// GrantAllowance is one provider-reported allowance window.
type GrantAllowance struct {
	GrantID        string
	Measure        string
	Unlimited      bool
	Quota          string
	Usage          string
	Remaining      *string
	ValidFrom      time.Time
	ValidTo        time.Time
	Status         string
	Active         bool
	LastComputedAt *time.Time
}

// FeatureEntitlement is the provider-neutral view of one product feature allowance.
type FeatureEntitlement struct {
	FeatureID        string
	FeatureLookupKey string
	Enabled          bool
	GrantAllowances  []GrantAllowance
}

// EntitlementsSnapshot is a read projection. It is not an atomic reservation.
type EntitlementsSnapshot struct {
	CustomerID string
	Features   []FeatureEntitlement
	ReadAt     time.Time
}

// UsageEvent is an immutable commercial usage fact submitted through bounded delivery.
type UsageEvent struct {
	// SchemaVersion selects the immutable durable payload contract.
	SchemaVersion int `json:"schema_version"`
	// BillingAccountRef is the opaque, server-resolved Commerce payer reference.
	BillingAccountRef string `json:"billing_account_ref"`
	// ProductID scopes the event to one product; it is never inferred from email.
	ProductID string `json:"product_id"`
	// ResourceID identifies the metered resource within the product.
	ResourceID         string         `json:"resource_id"`
	EventID            string         `json:"event_id"`
	EventName          string         `json:"event_name"`
	ExternalCustomerID string         `json:"external_customer_id"`
	Timestamp          time.Time      `json:"timestamp"`
	Source             string         `json:"source,omitempty"`
	Properties         map[string]any `json:"properties,omitempty"`
}

// IngestResult confirms provider acceptance, not downstream aggregation or invoicing.
type IngestResult struct {
	EventID  string
	Accepted bool
}

// CustomerStateReader exposes provider read projections without exposing provider DTOs.
type CustomerStateReader interface {
	GetWalletBalances(context.Context, CustomerRef) ([]WalletBalance, error)
	GetEntitlements(context.Context, CustomerRef, bool) (*EntitlementsSnapshot, error)
}

// UsageSink accepts immutable usage events. Implementations must preserve EventID
// across every retry; an ambiguous response must never cause a new event identity.
type UsageSink interface {
	IngestUsage(context.Context, UsageEvent) (*IngestResult, error)
}

// BillingClient is the narrow application-facing surface for commercial billing.
type BillingClient interface {
	CustomerStateReader
	UsageSink
}

// Validate checks only the provider-neutral event envelope. Product-specific
// property schemas are owned by the configured meter contract, not this package.
func (e UsageEvent) Validate() error {
	if e.SchemaVersion != UsageEventSchemaVersion ||
		strings.TrimSpace(e.EventID) == "" ||
		e.EventID != strings.TrimSpace(e.EventID) ||
		len(e.EventID) > maxUsageEventIDLength ||
		strings.ContainsRune(e.EventID, '\x00') ||
		strings.TrimSpace(e.BillingAccountRef) == "" ||
		e.BillingAccountRef != strings.TrimSpace(e.BillingAccountRef) ||
		strings.ContainsRune(e.BillingAccountRef, '\x00') ||
		strings.TrimSpace(e.ProductID) == "" ||
		e.ProductID != strings.TrimSpace(e.ProductID) ||
		strings.ContainsRune(e.ProductID, '\x00') ||
		strings.TrimSpace(e.ResourceID) == "" ||
		e.ResourceID != strings.TrimSpace(e.ResourceID) ||
		strings.ContainsRune(e.ResourceID, '\x00') ||
		strings.TrimSpace(e.EventName) == "" ||
		e.EventName != strings.TrimSpace(e.EventName) ||
		strings.ContainsRune(e.EventName, '\x00') ||
		strings.TrimSpace(e.ExternalCustomerID) == "" ||
		e.ExternalCustomerID != strings.TrimSpace(e.ExternalCustomerID) ||
		strings.ContainsRune(e.ExternalCustomerID, '\x00') ||
		e.Timestamp.IsZero() {
		return ErrInvalidUsageEvent
	}
	return nil
}

// ValidateExternalID checks the server-resolved external customer mapping.
func (r CustomerRef) ValidateExternalID() error {
	if strings.TrimSpace(r.ExternalID) == "" ||
		r.ExternalID != strings.TrimSpace(r.ExternalID) ||
		strings.ContainsRune(r.ExternalID, '\x00') {
		return ErrInvalidCustomerRef
	}
	return nil
}

// ValidateWalletLookupKey checks the server-resolved wallet lookup mapping.
func (r CustomerRef) ValidateWalletLookupKey() error {
	if strings.TrimSpace(r.WalletLookupKey) == "" ||
		r.WalletLookupKey != strings.TrimSpace(r.WalletLookupKey) ||
		strings.ContainsRune(r.WalletLookupKey, '\x00') {
		return ErrInvalidCustomerRef
	}
	return nil
}
