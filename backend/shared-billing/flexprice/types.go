package flexprice

import "time"

type walletResponse struct {
	ID                    string     \`json:"id"\`
	Currency              string     \`json:"currency"\`
	RealTimeBalance       string     \`json:"real_time_balance"\`
	RealTimeCreditBalance string     \`json:"real_time_credit_balance"\`
	BalanceUpdatedAt      *time.Time \`json:"balance_updated_at"\`
	IsCachedFallback      *bool      \`json:"is_cached_fallback"\`
}

type ingestEventRequest struct {
	EventName          string         \`json:"event_name"\`
	EventID            string         \`json:"event_id"\`
	ExternalCustomerID string         \`json:"external_customer_id"\`
	Timestamp          time.Time      \`json:"timestamp"\`
	Source             string         \`json:"source,omitempty"\`
	Properties         map[string]any \`json:"properties,omitempty"\`
}

type entitlementsResponse struct {
	CustomerID string               \`json:"customer_id"\`
	Features   []*aggregatedFeature \`json:"features"\`
}

type aggregatedFeature struct {
	Feature     *featureResponse       \`json:"feature"\`
	Entitlement *aggregatedEntitlement \`json:"entitlement"\`
}

type featureResponse struct {
	ID        string \`json:"id"\`
	LookupKey string \`json:"lookup_key"\`
}

type aggregatedEntitlement struct {
	IsEnabled  bool        \`json:"is_enabled"\`
	GrantState *grantState \`json:"grant_state"\`
}

type grantState struct {
	Allowances []*grantAllowance \`json:"allowances"\`
}

type grantAllowance struct {
	GrantID        string     \`json:"grant_id"\`
	Measure        string     \`json:"measure"\`
	Unlimited      bool       \`json:"unlimited"\`
	Quota          string     \`json:"quota"\`
	Usage          string     \`json:"usage"\`
	Remaining      *string    \`json:"remaining"\`
	ValidFrom      time.Time  \`json:"valid_from"\`
	ValidTo        time.Time  \`json:"valid_to"\`
	Status         string     \`json:"status"\`
	IsActive       bool       \`json:"is_active"\`
	LastComputedAt *time.Time \`json:"last_computed_at"\`
}

type ingestEventResponse struct {
	Message string \`json:"message"\`
	EventID string \`json:"event_id"\`
}
