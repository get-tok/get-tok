package sharedbilling

import "testing"

func TestStableUsageEventIDIsDeterministicAndScoped(t *testing.T) {
	first, err := StableUsageEventID("account-a", "product-a", "request-1", "ai_tokens", "tokens")
	if err != nil {
		t.Fatal(err)
	}
	retry, err := StableUsageEventID("account-a", "product-a", "request-1", "ai_tokens", "tokens")
	if err != nil {
		t.Fatal(err)
	}
	otherProduct, err := StableUsageEventID("account-a", "product-b", "request-1", "ai_tokens", "tokens")
	if err != nil {
		t.Fatal(err)
	}
	if first != retry {
		t.Fatalf("retry ID changed: %q != %q", first, retry)
	}
	if first == otherProduct {
		t.Fatal("different products produced the same event ID")
	}
	if len(first) != 47 {
		t.Fatalf("event ID length = %d, want 47", len(first))
	}
}

func TestStableUsageEventIDRequiresEveryDimension(t *testing.T) {
	if _, err := StableUsageEventID("account-a", "product-a", "", "ai_tokens", "tokens"); err == nil {
		t.Fatal("expected missing request ID to fail")
	}
}
