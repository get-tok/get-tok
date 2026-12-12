package httpapi

import (
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/pkg/apperror"
)

// native_allowance_error.go writes the terminal OpenAI-compatible refusal for
// an exhausted native paid allowance. Desktop reads the stable code and the
// additive gettok object to show the plan, the refill or period end and a link
// to the plan page, while ordinary OpenAI clients still see insufficient_quota.
//
// The refusal must not be retried blindly. The status is 402 because OpenCode
// and the AI SDK retry 429 automatically. OpenCode also retries any error whose
// message or body matches its retry phrases, such as 500 or "rate limit", and
// waits for a Retry-After header. The response therefore sends no Retry-After
// and carries no numeric identifiers; its timestamps have at most four
// consecutive digits. Text it embeds, the purchased plan name and the public
// origin, must stay clear of those phrases too; startup refuses purchasable
// plan names that match them.
// The English message repeats the lowercase "<window> usage limit exceeded"
// sentinel phrase and the plan link, because some runtimes surface only the
// message text to Desktop and older Desktop builds match that phrase.

// Native allowance refusal identifiers are stable wire values that clients
// match exactly; the header repeats the code for clients that cannot read bodies.
const (
	NativeAllowanceExhaustedCode   = "native_subscription_allowance_exhausted" // public error code
	nativeAllowanceErrorCodeHeader = "X-GetTok-Error-Code"                     // response header name
)

// clientRetryPhrases copies the error patterns OpenCode 1.19.4 retries
// automatically. OpenCode matches them case-insensitively against both the
// error message and the whole response body. Update the copy when the pinned
// Desktop runtime moves to an OpenCode release with a different list.
var clientRetryPhrases = regexp.MustCompile(`(?i)429|500|502|503|504|524` +
	`|rate increased too quickly|rate limit|rate-limit|rate_limit|too many requests` +
	`|overloaded|service unavailable|service_unavailable|service-unavailable|internal error|internal_error|internal server error|server error|server_error|server-error|provider returned error|provider_returned_error|provider-returned-error` +
	`|terminated|fetch failed|failed to fetch|network[-_\s]error|upstream connect|connection error|connection refused|connection lost|socket connection was closed|socket hang up|reset before headers|getaddrinfo|enotfound|eai_again|econnrefused|econnreset|etimedout` +
	`|^timeout$|\b(?:request|response|connection|network|stream|read) (?:timeout|timed out|time out)\b` +
	`|try your request again|retry your request|resource exhausted|resource_exhausted` +
	`|\btry again (?:later|in\b)|\b(?:currently|temporarily) at capacity\b`)

// nativeAllowanceErrorBody is the OpenAI error envelope with GetTok details.
type nativeAllowanceErrorBody struct {
	Error nativeAllowanceError `json:"error"` // OpenAI-compatible error object
}

// nativeAllowanceError keeps the OpenAI fields and adds the gettok object.
// The type stays insufficient_quota, so OpenAI clients that know nothing about
// GetTok still treat the refusal as a quota problem instead of a server failure.
type nativeAllowanceError struct {
	Message string                      `json:"message"` // English text with window and plan link
	Type    string                      `json:"type"`    // OpenAI insufficient_quota type
	Param   *string                     `json:"param"`   // OpenAI parameter, always null
	Code    string                      `json:"code"`    // stable native refusal code
	GetTok  nativeAllowanceErrorDetails `json:"gettok"`  // machine-readable refusal facts
}

// nativeAllowanceErrorDetails lists the refusal facts Desktop renders. Window,
// PeriodEndsAt and Plan are null together when the error carries no grant
// description; ResetsAt is also null when the window does not refill before
// the period ends. UpgradeURL is null when no public origin is configured.
type nativeAllowanceErrorDetails struct {
	Window       *string                   `json:"window"`         // binding paid_period, weekly or daily window
	ResetsAt     *string                   `json:"resets_at"`      // RFC 3339 UTC refill inside the period
	PeriodEndsAt *string                   `json:"period_ends_at"` // RFC 3339 UTC paid period end
	Plan         *nativeAllowanceErrorPlan `json:"plan"`           // purchased plan display facts
	UpgradeURL   *string                   `json:"upgrade_url"`    // absolute cabinet plan page
}

// nativeAllowanceErrorPlan names the purchased plan of the exhausted grant.
// Numeric plan identifiers stay out of the body; the status API publishes them.
type nativeAllowanceErrorPlan struct {
	Name string `json:"name"` // purchased plan display name
}

// TriggersClientRetry reports whether text would make OpenCode retry an error
// that contains it. Configuration that ends up in the exhausted-allowance
// refusal uses it to keep that refusal terminal.
func TriggersClientRetry(text string) bool {
	return clientRetryPhrases.MatchString(text)
}

// AbortNativePaidQuotaError writes the terminal 402 response for a confirmed
// native quota refusal and aborts the Gin chain. Both the HTTP precheck and the
// locked billing owner call it; a transient capacity refusal must not, because
// clients would then stop retrying.
//
// err should wrap *billing.NativeAllowanceExhausted to publish the window and
// plan; a bare daily, weekly or monthly sentinel still produces the same code
// with null details. upgradeURL is the absolute cabinet URL, or empty when the
// deployment has no public origin, in which case the link is omitted.
func AbortNativePaidQuotaError(c *gin.Context, err error, upgradeURL string) {
	body := nativeAllowanceError{
		Message: apperror.Message(err),
		Type:    "insufficient_quota",
		Code:    NativeAllowanceExhaustedCode,
	}
	if upgradeURL != "" {
		body.GetTok.UpgradeURL = &upgradeURL
	}
	if exhausted, ok := errors.AsType[*billing.NativeAllowanceExhausted](err); ok {
		ends := exhausted.PeriodEndsAt.UTC().Format(time.RFC3339)
		body.GetTok.Window = &exhausted.Window
		body.GetTok.PeriodEndsAt = &ends
		body.GetTok.Plan = &nativeAllowanceErrorPlan{Name: exhausted.PlanName}
		if exhausted.ResetsAt != nil {
			resets := exhausted.ResetsAt.UTC().Format(time.RFC3339)
			body.GetTok.ResetsAt = &resets
		}
		body.Message = nativeAllowanceMessage(exhausted, upgradeURL)
	}
	c.Header(nativeAllowanceErrorCodeHeader, NativeAllowanceExhaustedCode)
	c.JSON(http.StatusPaymentRequired, nativeAllowanceErrorBody{Error: body})
	c.Abort()
}

// nativeAllowanceMessage builds the English refusal text Desktop can show as is.
// The sentinel phrase stays verbatim for older matchers. Instants use minute
// precision in UTC to avoid locale guessing; a window without a refill inside
// the period names the period end, since a renewal may not follow.
func nativeAllowanceMessage(exhausted *billing.NativeAllowanceExhausted, upgradeURL string) string {
	message := "Your " + exhausted.PlanName + " plan reached its limit: " + apperror.Message(exhausted) + "."
	if exhausted.ResetsAt != nil {
		message += " It resets at " + exhausted.ResetsAt.UTC().Format("2006-01-02 15:04 UTC") + "."
	} else {
		message += " The paid period ends at " + exhausted.PeriodEndsAt.UTC().Format("2006-01-02 15:04 UTC") + "."
	}
	if upgradeURL != "" {
		message += " Manage your plan: " + upgradeURL
	}
	return message
}
