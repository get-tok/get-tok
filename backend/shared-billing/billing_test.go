package sharedbilling

import (
	"strings"
	"testing"
	"time"
)

func TestUsageEventValidateEnforcesEventIDStorageContract(t *testing.T) {
	base := func(eventID string) UsageEvent {
		return UsageEvent{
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
