package httpapi

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/TokenFlux/TokenRouter/internal/billing"
	"github.com/TokenFlux/TokenRouter/internal/pkg/apperror"
)

// native_allowance_error.go writes the terminal OpenAI-compatible refusal for
// an exhausted native paid allowance. Desktop reads the stable code and the
// additive gettok object to show the plan, reset time and an Upgrade button,
// while ordinary OpenAI clients still classify the insufficient_quota type.
//
// The status is 402 rather than 429 because OpenCode and the AI SDK retry 429
// automatically, and an exhausted paid allowance does not recover by retrying.
// The English message repeats the lowercase "<window> usage limit exceeded"
// phrase and the upgrade URL, because some runtimes surface only the message
// text to Desktop and older Desktop builds match that phrase.

// Native allowance refusal identifiers are stable wire values that clients
// match exactly; the header repeats the code for clients that cannot read bodies.
const (
	NativeAllowanceExhaustedCode   = "native_subscription_allowance_exhausted" // public error code
	nativeAllowanceErrorCodeHeader = "X-GetTok-Error-Code"                     // response header name
)

// nativeAllowanceErrorBody is the OpenAI error envelope with GetTok details.
type nativeAllowanceErrorBody struct {
	Error nativeAllowanceError `json:"error"` // OpenAI-compatible error object
}

// nativeAllowanceError keeps the OpenAI fields and adds the gettok object.
// The type stays insufficient_quota, so OpenAI clients that know nothing about
// GetTok still treat the refusal as a quota problem instead of a server failure.
type nativeAllowanceError struct {
	Message string                      `json:"message"` // English text with reset and upgrade link
	Type    string                      `json:"type"`    // always insufficient_quota
	Param   *string                     `json:"param"`   // always null
	Code    string                      `json:"code"`    // NativeAllowanceExhaustedCode
	GetTok  nativeAllowanceErrorDetails `json:"gettok"`  // machine-readable refusal facts
}

// nativeAllowanceErrorDetails lists the refusal facts Desktop renders. Reason,
// ResetsAt, PeriodEndsAt and Plan are null together when the refusal reached
// this writer without native grant details, which only happens for a caller
// outside the native owner; UpgradeURL is null when no public origin is configured.
type nativeAllowanceErrorDetails struct {
	Reason       *string                   `json:"reason"`         // monthly, daily or weekly
	ResetsAt     *string                   `json:"resets_at"`      // RFC 3339 UTC refill instant
	PeriodEndsAt *string                   `json:"period_ends_at"` // RFC 3339 UTC paid period end
	Plan         *nativeAllowanceErrorPlan `json:"plan"`           // purchased plan identity
	UpgradeURL   *string                   `json:"upgrade_url"`    // absolute cabinet URL
}

// nativeAllowanceErrorPlan identifies the purchased plan of the exhausted grant.
type nativeAllowanceErrorPlan struct {
	ID      string `json:"id"`       // decimal source plan identifier
	Name    string `json:"name"`     // purchased display name
	OfferID string `json:"offer_id"` // purchased catalog offer identity
}

// AbortNativePaidQuotaError writes the terminal 402 response for a confirmed
// native quota refusal and aborts the Gin chain. Both the HTTP precheck and the
// locked billing owner call it with the same error kinds; a transient capacity
// refusal must not call it because clients would then stop retrying.
//
// err should wrap *billing.NativeAllowanceExhausted to publish the plan and
// reset details; a bare daily, weekly or monthly sentinel still produces the
// same code with null details. upgradeURL is the absolute cabinet URL, or empty
// when the deployment has no public origin, in which case the link is omitted.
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
		resets := exhausted.ResetsAt.UTC().Format(time.RFC3339)
		ends := exhausted.PeriodEndsAt.UTC().Format(time.RFC3339)
		body.GetTok.Reason = &exhausted.Window
		body.GetTok.ResetsAt = &resets
		body.GetTok.PeriodEndsAt = &ends
		body.GetTok.Plan = &nativeAllowanceErrorPlan{ID: strconv.FormatInt(exhausted.PlanID, 10), Name: exhausted.PlanName, OfferID: exhausted.OfferID}
		body.Message = nativeAllowanceMessage(exhausted, upgradeURL)
		// Daily and weekly windows refill inside the paid period, so the wait is
		// published for display; clients must still not retry automatically.
		if exhausted.Window != billing.NativeAllowanceWindowMonthly {
			if wait := time.Until(exhausted.ResetsAt); wait > 0 {
				c.Header("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			}
		}
	}
	c.Header(nativeAllowanceErrorCodeHeader, NativeAllowanceExhaustedCode)
	c.JSON(http.StatusPaymentRequired, nativeAllowanceErrorBody{Error: body})
	c.Abort()
}

// nativeAllowanceMessage builds the English refusal text Desktop can show as is.
// The "<window> usage limit exceeded" phrase stays verbatim for older matchers,
// and the reset instant uses minute precision in UTC to avoid locale guessing.
func nativeAllowanceMessage(exhausted *billing.NativeAllowanceExhausted, upgradeURL string) string {
	message := "Your " + exhausted.PlanName + " plan reached its limit: " + exhausted.Window +
		" usage limit exceeded. It resets at " + exhausted.ResetsAt.UTC().Format("2006-01-02 15:04 UTC") + "."
	if upgradeURL != "" {
		message += " Upgrade your plan to keep working now: " + upgradeURL
	}
	return message
}
