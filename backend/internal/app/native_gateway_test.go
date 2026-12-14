package app

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/apikey"
	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/gateway/admission"
	"github.com/TokenFlux/TokenRouter/internal/gateway/requeststate"
	"github.com/TokenFlux/TokenRouter/internal/payment"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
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
	require.Equal(t, float64(128), value["max_completion_tokens"])
	require.NotContains(t, value, "max_tokens")
	require.Equal(t, map[string]any{"include_usage": true}, value["stream_options"])
}

// TestNativeChatOpenCodeReasoning covers the controls emitted by pinned OpenCode.
// Its legacy cap and medium reasoning effort must become one total completion
// limit without changing the text messages or the requested usage reporting.
func TestNativeChatOpenCodeReasoning(t *testing.T) {
	raw := []byte(`{"model":"gpt-5.1","messages":[{"role":"system","content":"Answer briefly."},{"role":"user","content":"Say PONG."}],"max_tokens":32000,"reasoning_effort":"medium","stream":true,"stream_options":{"include_usage":true}}`)
	bounded, model, tokens, err := boundNativeChat(raw, 32000)
	require.NoError(t, err)
	require.Equal(t, "gpt-5.1", model)
	require.Equal(t, 32000, tokens)
	require.JSONEq(t, `{"model":"gpt-5.1","messages":[{"role":"system","content":"Answer briefly."},{"role":"user","content":"Say PONG."}],"max_completion_tokens":32000,"reasoning_effort":"medium","stream":true,"stream_options":{"include_usage":true}}`, string(bounded))
}

// TestNativeChatOutputBounds preserves explicit smaller limits and bounds default reasoning.
// Every admitted request uses one total completion limit, including requests
// whose model may reason without an explicit reasoning effort control.
func TestNativeChatOutputBounds(t *testing.T) {
	for _, test := range []struct {
		name     string // input bound scenario
		control  string // optional output field
		expected int    // exact admitted token limit
	}{
		{name: "omitted", expected: 128},
		{name: "legacy smaller", control: `,"max_tokens":7`, expected: 7},
		{name: "completion smaller", control: `,"max_completion_tokens":9`, expected: 9},
		{name: "legacy minimum", control: `,"max_tokens":1`, expected: 1},
		{name: "completion minimum", control: `,"max_completion_tokens":1`, expected: 1},
		{name: "legacy maximum", control: `,"max_tokens":128`, expected: 128},
		{name: "completion maximum", control: `,"max_completion_tokens":128`, expected: 128},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw := []byte(`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}]` + test.control + `}`)
			bounded, _, tokens, err := boundNativeChat(raw, 128)
			require.NoError(t, err)
			require.Equal(t, test.expected, tokens)
			var value map[string]any
			require.NoError(t, json.Unmarshal(bounded, &value))
			require.Equal(t, float64(test.expected), value["max_completion_tokens"])
			require.NotContains(t, value, "max_tokens")
			require.NotContains(t, value, "reasoning_effort")
		})
	}
}

// TestNativeChatRejectsInvalidOutputBounds refuses invalid or excessive client controls.
// Null must not silently select the purchased maximum, and neither legacy nor
// completion bounds may be rounded, increased, or reduced to obtain acceptance.
func TestNativeChatRejectsInvalidOutputBounds(t *testing.T) {
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		for _, invalid := range []string{"null", "0", "-1", "129", "1.5", "1e3", "9223372036854775808", `"12"`, "true", "{}", "[]"} {
			t.Run(field+"/"+invalid, func(t *testing.T) {
				raw := []byte(`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"` + field + `":` + invalid + `}`)
				bounded, _, tokens, err := boundNativeChat(raw, 128)
				require.Error(t, err)
				require.Nil(t, bounded)
				require.Zero(t, tokens)
			})
		}
	}
}

// TestNativeChatReasoningEffort accepts only reviewed text reasoning choices.
// Each choice retains the same total completion bound, while unknown values
// and non-string shapes fail before any native admission can be created.
func TestNativeChatReasoningEffort(t *testing.T) {
	for _, effort := range []string{"none", "low", "medium", "high"} {
		t.Run(effort, func(t *testing.T) {
			raw := []byte(`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_tokens":7,"reasoning_effort":"` + effort + `"}`)
			bounded, _, tokens, err := boundNativeChat(raw, 128)
			require.NoError(t, err)
			require.Equal(t, 7, tokens)
			var value map[string]any
			require.NoError(t, json.Unmarshal(bounded, &value))
			require.Equal(t, effort, value["reasoning_effort"])
			require.Equal(t, float64(7), value["max_completion_tokens"])
			require.NotContains(t, value, "max_tokens")
		})
	}
	for _, invalid := range []string{`""`, `"minimal"`, `"xhigh"`, `"max"`, `"MEDIUM"`, `"unlimited"`, "null", "true", "1", "{}", "[]"} {
		t.Run("invalid/"+invalid, func(t *testing.T) {
			raw := []byte(`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"reasoning_effort":` + invalid + `}`)
			_, _, _, err := boundNativeChat(raw, 128)
			require.Error(t, err)
		})
	}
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

// TestNativeDispatchPreservesQualifiedBytes accepts the admitted model and finite limits.
// Final wire validation must retain exact text, whitespace and a smaller explicit
// total cap rather than adopting the admission helper's regenerated JSON body.
func TestNativeDispatchPreservesQualifiedBytes(t *testing.T) {
	for _, raw := range []string{
		`{ "model": "gpt-5.1", "messages": [{"role":"user","content":"hello"}], "max_completion_tokens": 7 }`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"reasoning_effort":"medium","max_completion_tokens":3}`,
	} {
		request, err := http.NewRequest(http.MethodPost, "https://example.invalid/v1/chat/completions", strings.NewReader(raw))
		require.NoError(t, err)
		request.Header.Set("Content-Type", "application/json; charset=utf-8")
		require.NoError(t, validateNativeDispatch(request, len(raw), 7, "gpt-5.1"))
		forwarded, err := io.ReadAll(request.Body)
		require.NoError(t, err)
		require.NoError(t, request.Body.Close())
		require.Equal(t, raw, string(forwarded))
		require.Equal(t, int64(len(raw)), request.ContentLength)
	}
}

// TestNativeDispatchRejectsRewrittenProfile refuses late changes to the admitted cost basis.
// Missing or alternate caps are never repaired, while unknown resources, ambiguous
// controls and a different priced model fail before a dispatch marker is allowed.
func TestNativeDispatchRejectsRewrittenProfile(t *testing.T) {
	for _, raw := range []string{
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}]}`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_tokens":7}`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_output_tokens":7}`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_tokens":7,"max_completion_tokens":7}`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_completion_tokens":8}`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_completion_tokens":null}`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_completion_tokens":1000,"max_completion_tokens":7}`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_completion_tokens":7,"provider_extension":{}}`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_completion_tokens":7,"tools":[{"type":"web_search"}]}`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/image"}}]}],"max_completion_tokens":7}`,
		`{"model":"mapped-model","messages":[{"role":"user","content":"hello"}],"max_completion_tokens":7}`,
	} {
		request, err := http.NewRequest(http.MethodPost, "https://example.invalid/v1/chat/completions", strings.NewReader(raw))
		require.NoError(t, err)
		request.Header.Set("Content-Type", "application/json")
		require.Error(t, validateNativeDispatch(request, len(raw), 7, "gpt-5.1"), raw)
	}
}

// TestNativeDispatchRejectsUnsupportedEnvelope bounds the final protocol and actual body read.
// Encoded or non-Chat requests cannot inherit admission, and body growth or read
// failure must stop dispatch even when the earlier admitted payload was valid.
func TestNativeDispatchRejectsUnsupportedEnvelope(t *testing.T) {
	raw := `{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_completion_tokens":7}`
	for _, test := range []struct {
		name   string              // outgoing envelope change
		mutate func(*http.Request) // provider rewrite under test
	}{
		{name: "method", mutate: func(request *http.Request) { request.Method = http.MethodGet }},
		{name: "protocol", mutate: func(request *http.Request) { request.URL.Path = "/v1/responses" }},
		{name: "encoding", mutate: func(request *http.Request) { request.Header.Set("Content-Encoding", "gzip") }},
		{name: "content type", mutate: func(request *http.Request) { request.Header.Set("Content-Type", "text/plain") }},
		{name: "missing body", mutate: func(request *http.Request) { request.Body = nil }},
		{name: "read error", mutate: func(request *http.Request) {
			request.Body = io.NopCloser(iotest.ErrReader(errors.New("synthetic body read failure")))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request, err := http.NewRequest(http.MethodPost, "https://example.invalid/v1/chat/completions", strings.NewReader(raw))
			require.NoError(t, err)
			request.Header.Set("Content-Type", "application/json")
			test.mutate(request)
			require.Error(t, validateNativeDispatch(request, len(raw), 7, "gpt-5.1"))
			if request.Body != nil {
				require.NoError(t, request.Body.Close())
			}
		})
	}
	request, err := http.NewRequest(http.MethodPost, "https://example.invalid/v1/chat/completions", strings.NewReader(raw))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	require.Error(t, validateNativeDispatch(request, len(raw)-1, 7, "gpt-5.1"))
}

// TestNativeDispatchRefusalPrecedesMark leaves dispatch unmarked after invalid rewriting.
// The actual final-profile validator prevents the durable marker, and the shared
// fence cannot authorize a corrected second attempt after the first local refusal.
func TestNativeDispatchRefusalPrecedesMark(t *testing.T) {
	marks := 0
	ctx := requeststate.WithNativeDispatch(t.Context(), func(request *http.Request) error {
		if err := validateNativeDispatch(request, 1024, 7, "gpt-5.1"); err != nil {
			return err
		}
		marks++
		return nil
	})
	fence := requeststate.NativeDispatchFromContext(ctx)
	for _, raw := range []string{
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}]}`,
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"max_completion_tokens":7}`,
	} {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.invalid/v1/chat/completions", strings.NewReader(raw))
		require.NoError(t, err)
		request.Header.Set("Content-Type", "application/json")
		require.Error(t, fence.Before(request))
		require.NoError(t, request.Body.Close())
	}
	require.Zero(t, marks)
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

// TestNativeLockedAdmissionRefusal answers the final locked admission. An
// exhausted window gets the terminal 402 with the plan link, while other
// failures such as full accepted-request capacity stay a retryable 429.
func TestNativeLockedAdmissionRefusal(t *testing.T) {
	policy := &nativeGatewayPolicy{upgradeURL: "https://gettok.example/subscriptions?intent=upgrade"}
	for _, tc := range []struct {
		err    error
		status int
		body   string
	}{
		{billing.ErrDailyLimitExceeded, http.StatusPaymentRequired, `"upgrade_url":"https://gettok.example/subscriptions?intent=upgrade"`},
		{billing.ErrNativeAdmissionInvalid, http.StatusTooManyRequests, `"code":"NATIVE_ALLOWANCE_UNAVAILABLE"`},
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		policy.refuseAdmission(c, tc.err)
		require.True(t, c.IsAborted())
		require.Equal(t, tc.status, recorder.Code)
		require.Contains(t, recorder.Body.String(), tc.body)
	}
}

// TestNativeGatewayPolicyUpgradeURL builds the plan link that exhausted-allowance
// refusals publish: the configured public origin plus the cabinet plan page
// when native authority is enabled, and no link when it is disabled.
func TestNativeGatewayPolicyUpgradeURL(t *testing.T) {
	for _, tc := range []struct {
		enabled bool
		want    string
	}{
		{true, "https://gettok.example/subscriptions?intent=upgrade"},
		{false, ""},
	} {
		cfg := &config.Config{}
		cfg.NativeClient.Enabled = tc.enabled
		cfg.NativeClient.Origin = "https://gettok.example"
		policy := provideNativeGatewayPolicy(nil, nil, nil, nil, cfg, nil, nil, lifecycle.New(), timezone.NewCalendar(time.UTC))
		require.Equal(t, tc.want, policy.upgradeURL)
	}
}

// TestNativeGatewayPolicyPinsLiveTariff turns the per-request tariff pin on for
// the production payment environment only, so removing it from the composition
// fails here even though the startup check would still pass.
func TestNativeGatewayPolicyPinsLiveTariff(t *testing.T) {
	for environment, pinned := range map[string]bool{"production": true, "sandbox": false, "": false} {
		cfg := &config.Config{}
		cfg.NativePayments.Environment = environment
		policy := provideNativeGatewayPolicy(nil, nil, nil, nil, cfg, nil, nil, lifecycle.New(), timezone.NewCalendar(time.UTC))
		require.Equal(t, pinned, policy.pinnedTariff, environment)
	}
}

// TestNativeOfferNamesStayTerminal refuses purchasable plan names that would
// make OpenCode retry the exhausted-allowance refusal that repeats them.
func TestNativeOfferNamesStayTerminal(t *testing.T) {
	offer := func(name string) payment.NativeCatalogOffer {
		return payment.NativeCatalogOffer{Offer: payment.NativeOffer{OfferID: "gettok-test"}, Terms: billing.NativePaidTerms{PlanName: name}}
	}
	require.NoError(t, validateNativeOfferNames([]payment.NativeCatalogOffer{offer("Agent Teams Lite"), offer("Agent Teams Pro Plus")}))
	for _, name := range []string{"Pro 500", "Rate Limit Plus", "Overloaded", "Too Many Tokens"} {
		require.ErrorContains(t, validateNativeOfferNames([]payment.NativeCatalogOffer{offer("Agent Teams Lite"), offer(name)}), "retry automatically", name)
	}
}
