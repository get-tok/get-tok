package app

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/apikey"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/gateway/admission"
	"github.com/TokenFlux/TokenRouter/internal/protocol"
)

// native_gateway_test.go exercises the bounded Chat Completions profile used by
// native admission. Text and ordinary client functions retain their supported
// representation, while media, multiple answers and unbounded output requests
// fail before occupying a paid slot. Transport and PostgreSQL suites separately
// qualify physical dispatch and financial effects on their actual boundaries.

// TestNativeChatBounds permits the qualified text flow and writes the server limit.
// A streaming request retains usage reporting, and a client function reply remains
// ordinary text rather than becoming an extra provider-billed tool operation.
func TestNativeChatBounds(t *testing.T) {
	raw := []byte(`{"model":"synthetic-text","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":null,"tool_calls":[{"type":"function","id":"c1","function":{"name":"read","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"result"}],"stream":true}`)
	bounded, model, tokens, err := boundNativeChat(raw, 128)
	require.NoError(t, err)
	require.Equal(t, "synthetic-text", model)
	require.Equal(t, 128, tokens)
	var value map[string]any
	require.NoError(t, json.Unmarshal(bounded, &value))
	require.Equal(t, float64(128), value["max_tokens"])
	require.Equal(t, map[string]any{"include_usage": true}, value["stream_options"])
}

// TestNativeChatRejectsUnboundedResources covers malformed messages and remote media.
// Each refusal happens in payload qualification, before any database admission
// or network exchange, including mixed text/image arrays and unknown extensions.
func TestNativeChatRejectsUnboundedResources(t *testing.T) {
	for _, raw := range []string{
		`{"model":"synthetic-text","messages":[]}`,
		`{"model":"synthetic-text","messages":[{"role":"user","content":null}]}`,
		`{"model":"synthetic-text","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/image"}}]}]}`,
		`{"model":"synthetic-text","messages":[{"role":"user","content":[{"type":"text","text":"ok","image_url":"https://example.invalid/image"}]}]}`,
		`{"model":"synthetic-text","messages":[{"role":"user","content":"hello","audio":{}}]}`,
		`{"model":"synthetic-text","messages":[{"role":"user","content":"hello"}],"n":2}`,
		`{"model":"synthetic-text","messages":[{"role":"user","content":"hello"}],"max_tokens":129}`,
		`{"model":"synthetic-text","messages":[{"role":"user","content":"hello"}],"max_tokens":12,"max_completion_tokens":12}`,
		`{"model":"synthetic-text","messages":[{"role":"user","content":"hello"}],"tools":[{"type":"web_search"}]}`,
		`{"model":"synthetic-text","messages":[{"role":"user","content":"hello"}],"provider_extension":{}}`,
	} {
		_, _, _, err := boundNativeChat([]byte(raw), 128)
		require.Error(t, err, raw)
	}
}

// TestNativeGroupFallbackPreservesAdmission refuses a different group's financial basis.
// The existing fallback entrypoint must stop before destination resolution, so
// it cannot borrow another tariff or subscription after durable native acceptance.
func TestNativeGroupFallbackPreservesAdmission(t *testing.T) {
	resolve := provideGroupFallbackResolver(&apikey.APIKeyService{}, &admission.FundingAdmission{}, nil, nil, false)
	key := &apikey.APIKey{NativeUsage: &billing.NativeUsageAttribution{AdmissionID: "accepted"}}
	resolved, subscription, err := resolve(t.Context(), key, 2, protocol.ProtocolOpenAIChatCompletions)
	require.Error(t, err)
	require.Contains(t, err.Error(), "admitted group")
	require.Nil(t, resolved)
	require.Nil(t, subscription)
}
