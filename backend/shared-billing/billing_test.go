package sharedbilling

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestUsageEventJSONUsesVersionedStableFieldNames(t *testing.T) {
	event := UsageEvent{
		SchemaVersion:      UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-stable",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-42",
		Timestamp:          time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
		Properties:         map[string]any{"input_tokens": 10},
	}
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema_version", "event_id", "event_name", "external_customer_id", "timestamp", "properties"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("durable payload is missing %q: %s", key, payload)
		}
	}
	for _, key := range []string{"SchemaVersion", "EventID", "EventName", "ExternalCustomerID"} {
		if _, ok := fields[key]; ok {
			t.Fatalf("durable payload contains Go field name %q: %s", key, payload)
		}
	}
	var decoded UsageEvent
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.SchemaVersion != event.SchemaVersion ||
		decoded.EventID != event.EventID ||
		decoded.EventName != event.EventName ||
		decoded.ExternalCustomerID != event.ExternalCustomerID ||
		!decoded.Timestamp.Equal(event.Timestamp) ||
		decoded.Properties["input_tokens"] != float64(10) {
		t.Fatalf("durable event did not round-trip: %+v", decoded)
	}
}

func TestUsageEventValidateRejectsUnsupportedSchemaVersion(t *testing.T) {
	event := UsageEvent{
		SchemaVersion:      UsageEventSchemaVersion + 1,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-future",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-42",
		Timestamp:          time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
	}
	if err := event.Validate(); err == nil {
		t.Fatal("expected unsupported usage event schema version to be rejected")
	}
}

func TestUsageEventValidateEnforcesEventIDStorageContract(t *testing.T) {
	base := func(eventID string) UsageEvent {
		return UsageEvent{
			SchemaVersion:      UsageEventSchemaVersion,
			BillingAccountRef:  "billing-account-42",
			ProductID:          "gettok",
			ResourceID:         "tokens",
			EventID:            eventID,
			EventName:          "ai_tokens",
			ExternalCustomerID: "customer-42",
			Timestamp:          time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
			Source:             "test",
		}
	}

	tests := []struct {
		name    string
		eventID string
		wantErr bool
	}{
		{name: "maximum length", eventID: strings.Repeat("e", maxUsageEventIDLength)},
		{name: "over maximum length", eventID: strings.Repeat("e", maxUsageEventIDLength+1), wantErr: true},
		{name: "NUL byte", eventID: "event\x00id", wantErr: true},
		{name: "empty", eventID: " ", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := base(tt.eventID).Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestUsageEventValidateRejectsMalformedEventAndCustomerIdentifiers(t *testing.T) {
	base := UsageEvent{
		SchemaVersion:      UsageEventSchemaVersion,
		BillingAccountRef:  "billing-account-42",
		ProductID:          "gettok",
		ResourceID:         "tokens",
		EventID:            "evt-valid",
		EventName:          "ai_tokens",
		ExternalCustomerID: "customer-42",
		Timestamp:          time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC),
	}
	tests := []struct {
		name   string
		mutate func(*UsageEvent)
	}{
		{name: "event ID leading whitespace", mutate: func(e *UsageEvent) { e.EventID = " evt-valid" }},
		{name: "event ID trailing whitespace", mutate: func(e *UsageEvent) { e.EventID = "evt-valid " }},
		{name: "event name surrounding whitespace", mutate: func(e *UsageEvent) { e.EventName = " ai_tokens " }},
		{name: "event name NUL byte", mutate: func(e *UsageEvent) { e.EventName = "ai\x00tokens" }},
		{name: "customer ID surrounding whitespace", mutate: func(e *UsageEvent) { e.ExternalCustomerID = " customer-42 " }},
		{name: "customer ID NUL byte", mutate: func(e *UsageEvent) { e.ExternalCustomerID = "customer\x0042" }},
		{name: "billing account surrounding whitespace", mutate: func(e *UsageEvent) { e.BillingAccountRef = " billing-account-42 " }},
		{name: "billing account NUL byte", mutate: func(e *UsageEvent) { e.BillingAccountRef = "billing-account\x0042" }},
		{name: "product ID surrounding whitespace", mutate: func(e *UsageEvent) { e.ProductID = " gettok " }},
		{name: "product ID NUL byte", mutate: func(e *UsageEvent) { e.ProductID = "get\x00tok" }},
		{name: "resource ID surrounding whitespace", mutate: func(e *UsageEvent) { e.ResourceID = " tokens " }},
		{name: "resource ID NUL byte", mutate: func(e *UsageEvent) { e.ResourceID = "to\x00kens" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event := base
			tt.mutate(&event)
			if err := event.Validate(); err == nil {
				t.Fatal("expected malformed identifier to be rejected")
			}
		})
	}
}

func TestCustomerRefValidationRejectsMalformedProviderIdentifiers(t *testing.T) {
	tests := []struct {
		name  string
		ref   CustomerRef
		check func(CustomerRef) error
	}{
		{name: "external ID surrounding whitespace", ref: CustomerRef{ExternalID: " customer-1 "}, check: func(r CustomerRef) error { return r.ValidateExternalID() }},
		{name: "external ID NUL byte", ref: CustomerRef{ExternalID: "customer\x001"}, check: func(r CustomerRef) error { return r.ValidateExternalID() }},
		{name: "wallet key surrounding whitespace", ref: CustomerRef{WalletLookupKey: " wallet-1 "}, check: func(r CustomerRef) error { return r.ValidateWalletLookupKey() }},
		{name: "wallet key NUL byte", ref: CustomerRef{WalletLookupKey: "wallet\x001"}, check: func(r CustomerRef) error { return r.ValidateWalletLookupKey() }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.check(tt.ref); err == nil {
				t.Fatal("expected malformed provider identifier to be rejected")
			}
		})
	}
}
