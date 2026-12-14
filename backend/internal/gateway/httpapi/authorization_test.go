package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/apikey"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/gateway/admission"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
)

// Key request admission translates the limiter result into either standard or
// Google errors and releases successful HTTP leases after use. Responses upgrades
// defer admission to individual turns, while non-consuming paths bypass the limiter.

// gatewayLimitCache returns a configured admission result and counts lease releases.
type gatewayLimitCache struct {
	apikey.APIKeyCache       // unused cache methods
	err                error // configured reservation failure
	// calls and released record reservations and cleanup independently. Ambiguous
	// store failures can require cleanup despite failed admission, unlike known limit rejections.
	calls    int // reservation call count
	released int // lease release count
}

// ReserveRequest records admission and returns the configured reservation result.
// The fixed wait is one and a half seconds so the HTTP assertion can verify
// upward rounding of Retry-After for either protocol's limit error.
func (s *gatewayLimitCache) ReserveRequest(context.Context, int64, string, int, int) (time.Duration, error) {
	s.calls++
	// Exercise fractional-second waits in HTTP retry-header rounding.
	return 1500 * time.Millisecond, s.err
}

// RefreshRequest lets admitted test leases renew through the service's normal lifecycle.
func (s *gatewayLimitCache) RefreshRequest(context.Context, int64, string) error { return nil }

// ReleaseRequest records a cleanup attempt and reports a successful test release.
func (s *gatewayLimitCache) ReleaseRequest(context.Context, int64, string) error {
	s.released++
	return nil
}

// TestKeyRequestAdmissionHTTP exercises standard and Google admission options
// across allowed, limited, unavailable-store, and non-consuming requests.
// Each case checks status, reservation count, and cleanup count; limit rejections
// also require a whole-second Retry-After rounded upward from the reported duration.
func TestKeyRequestAdmissionHTTP(t *testing.T) {
	for _, google := range []bool{false, true} {
		for _, tc := range []struct {
			// name identifies the case, while method and path select the admission
			// route; the same scenario runs through standard and Google error output.
			name, method, path string // name: case label; method: request verb; path: endpoint path
			err                error  // simulated store result
			// status, calls, and released describe one complete admission attempt.
			// Cleanup may occur after an uncertain store error even when the request is rejected.
			status, calls, released int // status: HTTP result; calls: reservation count; released: cleanup count
		}{
			{"allowed", "POST", "/v1/responses", nil, 200, 1, 1},
			{"concurrency", "POST", "/v1/responses", apikey.ErrKeyConcurrencyExceeded, 429, 1, 0},
			{"rpm", "POST", "/v1/responses", apikey.ErrKeyRPMExceeded, 429, 1, 0},
			{"unavailable", "POST", "/v1/responses", apikey.ErrKeyLimiterUnavailable, 503, 1, 1},
			{"usage", "GET", "/v1/usage", apikey.ErrKeyRPMExceeded, 200, 0, 0},
			{"models", "GET", "/v1/models", apikey.ErrKeyRPMExceeded, 200, 0, 0},
			{"cancel", "POST", "/v1/images/batches/1/cancel", apikey.ErrKeyRPMExceeded, 200, 0, 0},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cache := &gatewayLimitCache{err: tc.err}
				keys := apikey.NewAPIKeyService(nil, nil, nil, nil, nil, cache, nil)
				// Stop the service after each case so lease renewal workers finish
				// before the next case observes its independent reservation and release counts.
				defer keys.Stop()
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(tc.method, tc.path, nil)
				options := APIKeyAuthorizationOptions{}
				options.Authentication.Google = google
				release, ok := acquireKeyRequest(c, keys, &apikey.APIKey{ID: 1, ConcurrencyLimit: 2, RPMLimit: 3}, options)
				if ok {
					// Return admitted capacity before checking counts. Release joins its
					// renewal worker and records cleanup synchronously, so these reads include completed cleanup.
					release()
				}
				require.Equal(t, tc.status, recorder.Code)
				require.Equal(t, tc.calls, cache.calls)
				require.Equal(t, tc.released, cache.released)
				if tc.status == 429 {
					require.Equal(t, "2", recorder.Header().Get("Retry-After"))
				}
			})
		}
	}
}

// TestResponsesAdmissionUsesTurns checks that only Responses WebSocket upgrades use per-turn admission.
// Supported GET roots must match when upgrade headers are present; ordinary
// GET, POST, and another WebSocket path must retain their own admission timing.
func TestResponsesAdmissionUsesTurns(t *testing.T) {
	for _, tc := range []struct {
		// method and path choose the request target. upgrade supplies WebSocket
		// headers, and want records whether this combination defers admission to turns.
		method, path  string // method: request verb; path: endpoint path
		upgrade, want bool   // upgrade: header presence; want: turn-admission result
	}{
		{"GET", "/responses", true, true},
		{"GET", "/v1/responses", true, true},
		{"GET", "/backend-api/codex/responses", true, true},
		{"POST", "/v1/responses", true, false},
		{"GET", "/v1/responses", false, false},
		{"GET", "/realtime", true, false},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(tc.method, tc.path, nil)
		if tc.upgrade {
			c.Request.Header.Set("Upgrade", "websocket")
			c.Request.Header.Set("Connection", "Upgrade")
		}
		require.Equal(t, tc.want, isResponsesTurnAdmission(c))
	}
}

// TestGetAPIKeyIDFromContext supplies absent, mistyped, and nil-pointer context values.
// Each unusable value must return the zero sentinel, while a stored APIKey
// exposes its identifier for request observation.
func TestGetAPIKeyIDFromContext(t *testing.T) {
	t.Run("context 为 nil", func(t *testing.T) {
		require.Equal(t, int64(0), APIKeyIDFromContext(nil))
	})

	t.Run("上下文没有 api_key", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		require.Equal(t, int64(0), APIKeyIDFromContext(c))
	})

	t.Run("api_key 类型错误", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("api_key", "not-api-key")
		require.Equal(t, int64(0), APIKeyIDFromContext(c))
	})

	t.Run("api_key 指针为空", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		var k *apikey.APIKey
		c.Set("api_key", k)
		require.Equal(t, int64(0), APIKeyIDFromContext(c))
	})

	t.Run("正常读取 api_key_id", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("api_key", &apikey.APIKey{ID: 12345})
		require.Equal(t, int64(12345), APIKeyIDFromContext(c))
	})
}

// TestSubscriptionLimitRefusalSeparatesNativePaymentFromThrottling verifies
// that known native Chat exhaustion is terminal and reaches the native owner.
// Ordinary subscriptions and other endpoints retain their original 429 shape,
// and a missing native owner still produces the terminal 402 code.
func TestSubscriptionLimitRefusalSeparatesNativePaymentFromThrottling(t *testing.T) {
	cycle := "paid-cycle"
	native := &billing.UserSubscription{
		NativePaidCycleID: &cycle,
		FundingPolicy:     billing.NativeSubscriptionOnlyV1,
		StartsAt:          time.Unix(1000, 0),
		ExpiresAt:         time.Unix(2000, 0),
	}
	failure := &admission.ConsumptionFailure{Kind: admission.SubscriptionLimitExceeded, Cause: billing.ErrMonthlyLimitExceeded}
	for _, tc := range []struct {
		name         string
		method       string
		path         string
		subscription *billing.UserSubscription
		status       int
		nativeChat   bool
	}{
		{"native chat", http.MethodPost, "/v1/chat/completions", native, http.StatusPaymentRequired, true},
		{"ordinary chat", http.MethodPost, "/v1/chat/completions", &billing.UserSubscription{}, http.StatusTooManyRequests, false},
		{"native other endpoint", http.MethodPost, "/v1/responses", native, http.StatusTooManyRequests, false},
		{"native read", http.MethodGet, "/v1/chat/completions", native, http.StatusTooManyRequests, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(tc.method, tc.path, nil)
			var owned *billing.UserSubscription
			abortSubscriptionLimitExceeded(c, tc.subscription, failure, func(c *gin.Context, sub *billing.UserSubscription, err error) {
				owned = sub
				require.ErrorIs(t, err, billing.ErrMonthlyLimitExceeded)
				AbortNativePaidQuotaError(c, err, "")
			})
			require.True(t, c.IsAborted())
			require.Equal(t, tc.status, recorder.Code)
			if tc.nativeChat {
				require.Same(t, native, owned)
				require.Contains(t, recorder.Body.String(), NativeAllowanceExhaustedCode)
				require.NotContains(t, recorder.Body.String(), "429")
			} else {
				require.Nil(t, owned)
				require.Contains(t, recorder.Body.String(), "USAGE_LIMIT_EXCEEDED")
				require.Contains(t, recorder.Body.String(), "429")
				require.NotContains(t, recorder.Body.String(), "insufficient_quota")
			}
		})
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	abortSubscriptionLimitExceeded(c, native, failure, nil)
	require.Equal(t, http.StatusPaymentRequired, recorder.Code)
	require.Contains(t, recorder.Body.String(), NativeAllowanceExhaustedCode)
}

// TestNativeAdmissionCapacityRefusalKeeps429 verifies the ambiguous post-check
// capacity refusal remains retryable while exposing the owner's exact code.
func TestNativeAdmissionCapacityRefusalKeeps429(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	AbortOpenAIAdmissionError(c, http.StatusTooManyRequests, "rate_limit_error", "NATIVE_ALLOWANCE_UNAVAILABLE", "The paid allowance or accepted-request capacity is unavailable.")
	require.True(t, c.IsAborted())
	require.Equal(t, http.StatusTooManyRequests, recorder.Code)
	require.JSONEq(t, `{"error":{"type":"rate_limit_error","code":"NATIVE_ALLOWANCE_UNAVAILABLE","message":"The paid allowance or accepted-request capacity is unavailable.","param":null}}`, recorder.Body.String())
}

// TestNativeLockedQuotaRefusalUsesPublicMessage verifies that bare final-admission
// sentinels keep the terminal 402 code and public message with null details.
// This is the fallback when a caller has no grant to describe. Any other cause
// gets a fixed phrase: the generic "internal error" text would be retried.
func TestNativeLockedQuotaRefusalUsesPublicMessage(t *testing.T) {
	for _, tc := range []struct {
		cause   error
		message string
	}{
		{billing.ErrMonthlyLimitExceeded, "monthly usage limit exceeded"},
		{billing.ErrDailyLimitExceeded, "daily usage limit exceeded"},
		{billing.ErrWeeklyLimitExceeded, "weekly usage limit exceeded"},
		{fmt.Errorf("checking allowance: %w", billing.ErrWeeklyLimitExceeded), "weekly usage limit exceeded"},
		{errors.New("unexpected cause"), "usage limit exceeded"},
	} {
		t.Run(tc.message, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			AbortNativePaidQuotaError(c, tc.cause, "")
			require.True(t, c.IsAborted())
			require.Equal(t, http.StatusPaymentRequired, recorder.Code)
			require.Equal(t, NativeAllowanceExhaustedCode, recorder.Header().Get("X-GetTok-Error-Code"))
			require.JSONEq(t, `{"error":{"type":"insufficient_quota","code":"native_subscription_allowance_exhausted","message":"`+tc.message+`","param":null,
				"gettok":{"window":null,"resets_at":null,"period_ends_at":null,"plan":null,"upgrade_url":null}}}`, recorder.Body.String())
		})
	}
}

// TestNativeAllowanceRefusalPublishesPlanDetails pins the wire contract read by
// Desktop: code, binding window, refill, period end, plan and plan link. A full
// paid period wins over a full daily window and has no refill, and no response
// carries Retry-After or any text OpenCode retries automatically.
func TestNativeAllowanceRefusalPublishesPlanDetails(t *testing.T) {
	cycle := "paid-cycle"
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	today := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	daily, period := 2.0, 6.0
	grant := func(dailyUsed, periodUsed float64) *billing.UserSubscription {
		return &billing.UserSubscription{
			PlanID:            500,
			NativePaidCycleID: &cycle,
			FundingPolicy:     billing.NativeSubscriptionOnlyV1,
			StartsAt:          start,
			ExpiresAt:         start.AddDate(0, 1, 0),
			DailyWindowStart:  &today,
			DailyLimitUSD:     &daily,
			MonthlyLimitUSD:   &period,
			DailyUsageUSD:     dailyUsed,
			MonthlyUsageUSD:   periodUsed,
			PaidTerms:         billing.NativePaidTerms{PlanName: "Lite", OfferID: "gettok-lite"},
		}
	}
	calendar := timezone.NewCalendar(time.UTC)
	const upgrade = "https://gettok.example/subscriptions?intent=upgrade"
	refuse := func(sub *billing.UserSubscription, cause error) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		AbortNativePaidQuotaError(c, billing.NewNativeAllowanceExhausted(sub, cause, calendar), upgrade)
		require.Equal(t, http.StatusPaymentRequired, recorder.Code)
		require.Empty(t, recorder.Header().Get("Retry-After"))
		require.False(t, TriggersClientRetry(recorder.Body.String()), recorder.Body.String())
		return recorder
	}
	// The copied OpenCode lists must keep catching their documented triggers,
	// including the 1.19.5 forms without word boundaries and context overflow.
	for _, text := range []string{"HTTP 503", "Rate limit reached", "Internal server error", "socket hang up", "timeout", "read timed out", "thread timeout", "RESOURCE_EXHAUSTED", "Try again later", "try again inside", "currently at capacity", "Too many tokens", "Token limit exceeded", "maximum context length is 8192 tokens"} {
		require.True(t, TriggersClientRetry(text), text)
	}
	require.False(t, TriggersClientRetry("Your Agent Teams Pro Plus plan reached its limit: weekly usage limit exceeded."))

	// The precheck reports the daily sentinel first; the paid period still binds.
	period6 := refuse(grant(2, 6), billing.ErrDailyLimitExceeded)
	require.JSONEq(t, `{"error":{"type":"insufficient_quota","code":"native_subscription_allowance_exhausted","param":null,
		"message":"Your Lite plan reached its limit: monthly usage limit exceeded. The paid period ends at 2027-01-01 10:00 UTC. Manage your plan: `+upgrade+`",
		"gettok":{"window":"paid_period","resets_at":null,"period_ends_at":"2027-01-01T10:00:00Z","plan":{"name":"Lite"},"upgrade_url":"`+upgrade+`"}}}`, period6.Body.String())

	day := refuse(grant(2, 1), billing.ErrDailyLimitExceeded)
	require.JSONEq(t, `{"error":{"type":"insufficient_quota","code":"native_subscription_allowance_exhausted","param":null,
		"message":"Your Lite plan reached its limit: daily usage limit exceeded. It resets at 2026-12-11 00:00 UTC. Manage your plan: `+upgrade+`",
		"gettok":{"window":"daily","resets_at":"2026-12-11T00:00:00Z","period_ends_at":"2027-01-01T10:00:00Z","plan":{"name":"Lite"},"upgrade_url":"`+upgrade+`"}}}`, day.Body.String())
}

// TestSubscriptionLimitRefusalDescribesCheckedRecord verifies that the native
// owner receives the record the failed check observed after window maintenance,
// not the stale selection, so the refusal reports its current usage.
func TestSubscriptionLimitRefusalDescribesCheckedRecord(t *testing.T) {
	cycle := "paid-cycle"
	selected := &billing.UserSubscription{NativePaidCycleID: &cycle, FundingPolicy: billing.NativeSubscriptionOnlyV1, StartsAt: time.Unix(1000, 0), ExpiresAt: time.Unix(2000, 0)}
	checked := *selected
	failure := &admission.ConsumptionFailure{Kind: admission.SubscriptionLimitExceeded, Cause: billing.ErrDailyLimitExceeded, Subscription: &checked}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	var owned *billing.UserSubscription
	abortSubscriptionLimitExceeded(c, selected, failure, func(c *gin.Context, sub *billing.UserSubscription, err error) {
		owned = sub
		AbortNativePaidQuotaError(c, err, "")
	})
	require.Same(t, &checked, owned)
}
