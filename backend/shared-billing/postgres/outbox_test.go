package postgres

import (
	"strings"
	"testing"
)

func TestNewStoreRequiresDatabase(t *testing.T) {
	if _, err := NewStore(nil); err == nil {
		t.Fatal("expected nil database to be rejected")
	}
}

func TestTruncateReasonLimitsStoredText(t *testing.T) {
	reason := strings.Repeat("é", 600)
	got := truncateReason(reason)
	if len([]rune(got)) != 512 {
		t.Fatalf("rune length = %d, want 512", len([]rune(got)))
	}
}
