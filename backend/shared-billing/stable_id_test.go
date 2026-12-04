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
	otherDimensions := []struct {
		name string
		args [5]string
	}{
		{name: "account", args: [5]string{"account-b", "product-a", "request-1", "ai_tokens", "tokens"}},
		{name: "product", args: [5]string{"account-a", "product-b", "request-1", "ai_tokens", "tokens"}},
		{name: "request", args: [5]string{"account-a", "product-a", "request-2", "ai_tokens", "tokens"}},
		{name: "event", args: [5]string{"account-a", "product-a", "request-1", "ai_images", "tokens"}},
		{name: "resource", args: [5]string{"account-a", "product-a", "request-1", "ai_tokens", "images"}},
	}
	if first != retry {
		t.Fatalf("retry ID changed: %q != %q", first, retry)
	}
	for _, dimension := range otherDimensions {
		t.Run(dimension.name, func(t *testing.T) {
			other, err := StableUsageEventID(dimension.args[0], dimension.args[1], dimension.args[2], dimension.args[3], dimension.args[4])
			if err != nil {
				t.Fatal(err)
			}
			if first == other {
				t.Fatalf("different %s dimension produced the same event ID", dimension.name)
			}
		})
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

func TestStableUsageEventIDRejectsNoncanonicalDimensions(t *testing.T) {
	valid := []string{"account-a", "product-a", "request-1", "ai_tokens", "tokens"}
	for index, dimension := range []string{"account", "product", "request", "event name", "resource"} {
		t.Run(dimension+" whitespace", func(t *testing.T) {
			parts := append([]string(nil), valid...)
			parts[index] = " " + parts[index]
			if _, err := StableUsageEventID(parts[0], parts[1], parts[2], parts[3], parts[4]); err == nil {
				t.Fatal("expected surrounding whitespace to be rejected")
			}
		})
		t.Run(dimension+" NUL", func(t *testing.T) {
			parts := append([]string(nil), valid...)
			parts[index] += "\x00suffix"
			if _, err := StableUsageEventID(parts[0], parts[1], parts[2], parts[3], parts[4]); err == nil {
				t.Fatal("expected NUL byte to be rejected")
			}
		})
	}
}
