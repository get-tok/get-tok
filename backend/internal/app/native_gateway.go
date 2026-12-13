package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/TokenFlux/TokenRouter/internal/apikey"
	keyhttp "github.com/TokenFlux/TokenRouter/internal/apikey/httpapi"
	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/config"
	gatewayhttp "github.com/TokenFlux/TokenRouter/internal/gateway/httpapi"
	"github.com/TokenFlux/TokenRouter/internal/gateway/requeststate"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	"github.com/TokenFlux/TokenRouter/internal/protocol/wirejson"
	"github.com/TokenFlux/TokenRouter/internal/usage"
	usagepostgres "github.com/TokenFlux/TokenRouter/internal/usage/postgres"
)

// native_gateway.go composes native application authority with existing gateway
// authentication and funding. Managed keys require a current primary-database
// grant even when their generic authentication snapshot was cached. The bounded
// first profile admits OpenAI Chat Completions text requests, with exact models,
// enforced input and output limits, one answer and no provider-billed auxiliary
// tools. Other protocols need their own demonstrated cost bound before enablement.
//
// A paid successor may update a dormant recipient before ordinary funding checks.
// Final admission then retains the accepted period after key capacity succeeds,
// and before execution. A slot survives disconnect and uncertain completion;
// durable settlement releases it. This composition does not replace ordinary
// identity, ACL, group, request-rate or provider execution checks. Disabled native
// configuration rejects managed credentials instead of treating them as ordinary.

// nativeUpgradePath is the authenticated cabinet page of the payer's native
// plan, linked from exhausted-allowance refusals.
const nativeUpgradePath = "/subscriptions?intent=upgrade"

// errNativeTariffUnpinned marks a live model whose price no longer comes from
// the local tariff, as opposed to a price above the purchased ceiling.
var errNativeTariffUnpinned = fmt.Errorf("%w: the model price is not the pinned local tariff", billing.ErrNativeAdmissionInvalid)

// nativeGatewayPolicy retains assembled authority and bounded billing owners.
type nativeGatewayPolicy struct {
	client   *nativeClientRuntime             // current uncached grant authority
	funds    *billingpostgres.SettlementStore // durable admission and settlement owner
	keys     *apikey.APIKeyService            // existing credential cache invalidation owner
	prices   *billing.PriceResolver           // existing configured model price owner
	epoch    string                           // external restore authority generation
	calendar timezone.Calendar                // accounting calendar of daily windows
	// pinnedTariff makes admission and dispatch refuse a model whose price is no
	// longer the local tariff live plans were sold on; see PinsLocalTariff.
	pinnedTariff bool
	// upgradeURL is the absolute cabinet link published in exhausted-allowance
	// refusals. It is empty when native authority is disabled, because such a
	// deployment has no canonical public origin and refuses managed keys anyway.
	upgradeURL string
}

// provideNativeGatewayPolicy assembles native checks without starting resources.
// The native client owns authority and lifecycle; the billing store owns accepted
// financial custody. A disabled client still installs the fail-closed key guard.
func provideNativeGatewayPolicy(client *nativeClientRuntime, funds *billingpostgres.SettlementStore, keys *apikey.APIKeyService, prices *billing.PriceResolver, cfg *config.Config, logs *usagepostgres.Store, aggregation *usage.DashboardAggregationService, manager *lifecycle.Manager, calendar timezone.Calendar) *nativeGatewayPolicy {
	policy := &nativeGatewayPolicy{client: client, funds: funds, keys: keys, prices: prices, epoch: cfg.NativeClient.AuthorityEpoch, calendar: calendar, pinnedTariff: cfg.NativePayments.PinsLocalTariff()}
	if cfg.NativeClient.Enabled {
		registerNativeUsageRecovery(manager, funds, keys, logs, aggregation)
		policy.upgradeURL = cfg.NativeClient.Origin + nativeUpgradePath
		// The refusal carries this link, so an origin port such as 5000 makes
		// OpenCode retry it. Public origins have no port; local and test
		// deployments may, so this warns instead of refusing to start.
		if gatewayhttp.TriggersClientRetry(cfg.NativeClient.Origin) {
			slog.Warn("native client origin matches a client retry phrase; exhausted-allowance refusals will be retried", "origin", cfg.NativeClient.Origin)
		}
	}
	return policy
}

// refuseExhausted writes the 402 refusal for an exhausted native grant.
// Ordinary funding checks call it with the record their failed check observed;
// an err without a daily, weekly or monthly sentinel gets the generic body.
func (p *nativeGatewayPolicy) refuseExhausted(c *gin.Context, sub *billing.UserSubscription, err error) {
	if refusal := billing.NewNativeAllowanceExhausted(sub, err, p.calendar); refusal != nil {
		err = refusal
	}
	gatewayhttp.AbortNativePaidQuotaError(c, err, p.upgradeURL)
}

// refuseAdmission answers a failed locked admission. A confirmed exhausted
// window is terminal and links the plan page; any other failure, such as full
// accepted-request capacity, stays a retryable 429 without plan details.
func (p *nativeGatewayPolicy) refuseAdmission(c *gin.Context, err error) {
	if billing.IsSubscriptionQuotaExceeded(err) {
		gatewayhttp.AbortNativePaidQuotaError(c, err, p.upgradeURL)
		return
	}
	gatewayhttp.AbortOpenAIAdmissionError(c, http.StatusTooManyRequests, "rate_limit_error", "NATIVE_ALLOWANCE_UNAVAILABLE", "The paid allowance or accepted-request capacity is unavailable.")
}

// prepare checks current native authority before resolving ordinary pinned funding.
// Non-consuming model and usage reads still require a valid application grant.
// Consuming requests can select only a paid successor in the original purchase,
// and the effective key view retains subscription funding throughout that handoff.
//
// Current primary authority is required even when ordinary authentication used a
// cached key. The paid successor is selected before ordinary funding validation,
// and cache invalidation accompanies an effective pointer change. A disabled or
// unsupported native profile refuses the credential instead of falling through
// to an ordinary wallet-funded request.
func (p *nativeGatewayPolicy) prepare(c *gin.Context, key *apikey.APIKey) bool {
	if key == nil {
		return true
	}
	if !strings.HasPrefix(key.Key, identity.NativeKeyPrefix) {
		if key.PreferredSubscriptionID != nil {
			native, err := p.funds.IsNativeGrant(c.Request.Context(), key.UserID, *key.PreferredSubscriptionID)
			if native || err != nil {
				keyhttp.AbortWithError(c, http.StatusForbidden, "NATIVE_CONNECTION_REQUIRED", "Use the approved application connection for this paid profile.")
				return false
			}
		}
		return true
	}
	if p.client == nil || p.client.Store == nil || p.client.Store.CheckKey(c.Request.Context(), key.ID, key.Key) != nil {
		keyhttp.AbortWithError(c, http.StatusUnauthorized, "NATIVE_GRANT_UNAVAILABLE", "The application connection is unavailable; reconnect in GetTok.")
		return false
	}
	if c.Request.Method == http.MethodGet && (c.Request.URL.Path == "/v1/usage" || c.Request.URL.Path == "/v1/models") {
		return true
	}
	if c.Request.Method != http.MethodPost || c.Request.URL.Path != "/v1/chat/completions" || key.GroupID == nil || key.TeamID != nil || key.IsComposite {
		keyhttp.AbortWithError(c, http.StatusForbidden, "NATIVE_PROFILE_UNSUPPORTED", "This endpoint is unavailable for the purchased request profile.")
		return false
	}
	grant, err := p.funds.PrepareNativeGrant(c.Request.Context(), key.UserID, key.ID, *key.GroupID, p.epoch, key.Key)
	if err != nil {
		keyhttp.AbortWithError(c, http.StatusForbidden, "NATIVE_PERIOD_UNAVAILABLE", "An active paid period is required.")
		return false
	}
	if key.PreferredSubscriptionID == nil || *key.PreferredSubscriptionID != grant.ID {
		p.keys.InvalidateAuthCacheByKey(c.Request.Context(), key.Key)
	}
	key.PreferredSubscriptionID = &grant.ID
	key.BillingMode = apikey.APIKeyBillingModeSubscription
	c.Set("native_prepared_grant", grant)
	return true
}

// admit validates and bounds the actual payload before retaining paid-period custody.
// The original body is replaced by the validated bounded representation consumed
// by the normal handler. Refused or malformed input never reaches upstream work;
// an accepted record remains occupied until the existing completion owner settles.
//
// After validating the current price, the database atomically records original
// funding custody. Only that accepted result installs the shared transport fence
// and bounded execution context. Queued work checks prices once more immediately
// before its possible dispatch, so routing delay cannot reuse an obsolete quote
// without another qualification check. The same boundary checks the final provider
// request so later transformations cannot discard its qualified resource limits.
func (p *nativeGatewayPolicy) admit(c *gin.Context, key *apikey.APIKey) bool {
	if key == nil || !strings.HasPrefix(key.Key, identity.NativeKeyPrefix) {
		return true
	}
	if c.Request.Method == http.MethodGet {
		return true
	}
	value, ok := c.Get("native_prepared_grant")
	grant, valid := value.(*billingpostgres.NativePreparedGrant)
	if !ok || !valid || grant == nil || key.GroupID == nil {
		return nativeRequestRefusal(c)
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, int64(grant.Terms.MaxInputBytes)+1))
	if err != nil || len(raw) > grant.Terms.MaxInputBytes || wirejson.ValidateRequestObject(raw) != nil {
		return nativeRequestRefusal(c)
	}
	_ = c.Request.Body.Close()
	bounded, model, tokens, err := boundNativeChat(raw, grant.Terms.MaxOutputTokens)
	if err != nil || len(bounded) > grant.Terms.MaxInputBytes {
		return nativeRequestRefusal(c)
	}
	if p.client.Store.CheckKey(c.Request.Context(), key.ID, key.Key) != nil {
		return nativeRequestRefusal(c)
	}
	if p.checkPrice(c.Request.Context(), grant.Terms, *key.GroupID, model) != nil {
		return nativeRequestRefusal(c)
	}
	attribution, err := p.funds.AdmitNativeUsage(c.Request.Context(), billing.NativeAdmissionRequest{UserID: key.UserID, KeyID: key.ID, KeyCredential: key.Key, GrantID: grant.ID, GroupID: *key.GroupID, Model: model, InputBytes: len(bounded), OutputTokens: tokens, AuthorityEpoch: p.epoch, CurrentAccountVersion: nativeAccountVersion}, p.client.checkCentralAuthority)
	if err != nil {
		p.refuseAdmission(c, err)
		return false
	}
	key.NativeUsage = attribution
	boundedContext, cancel := context.WithTimeout(c.Request.Context(), 120*time.Second)
	c.Set("native_request_cancel", cancel)
	ctx := requeststate.WithNativeDispatch(boundedContext, func(request *http.Request) error {
		if err := validateNativeDispatch(request, grant.Terms.MaxInputBytes, tokens, model); err != nil {
			return err
		}
		dispatch := request.Context()
		if err := p.checkPrice(dispatch, grant.Terms, *key.GroupID, model); err != nil {
			return err
		}
		return p.funds.MarkNativeDispatched(dispatch, attribution.AdmissionID)
	})
	c.Request = c.Request.WithContext(ctx)
	c.Request.Body = io.NopCloser(bytes.NewReader(bounded))
	c.Request.ContentLength = int64(len(bounded))
	return true
}

// validateNativeDispatch verifies the final request against its original admission.
// Only a JSON Chat request for the priced model may retain the paid slot's
// resource bound. A missing, alternate, increased or malformed completion cap
// fails before the durable dispatch marker, including provider transformations
// that previously removed a bound after admission had already checked it.
//
// Reading is limited by the purchased input ceiling and closes the old body.
// Successful validation restores those exact bytes rather than the normalizer's
// generated representation. No missing control is repaired at this boundary,
// and the caller still owns marking custody before the sole network exchange.
func validateNativeDispatch(request *http.Request, maximumInput, maximumOutput int, model string) error {
	if request == nil || request.URL == nil || request.Body == nil || maximumInput <= 0 || maximumOutput <= 0 || request.Method != http.MethodPost || !strings.HasSuffix(request.URL.Path, "/chat/completions") || len(request.Header.Values("Content-Encoding")) != 0 {
		return billing.ErrNativeAdmissionInvalid
	}
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return billing.ErrNativeAdmissionInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(request.Body, int64(maximumInput)+1))
	closeErr := request.Body.Close()
	request.Body = http.NoBody
	if err != nil || closeErr != nil || len(raw) > maximumInput || wirejson.ValidateRequestObject(raw) != nil {
		return billing.ErrNativeAdmissionInvalid
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		return billing.ErrNativeAdmissionInvalid
	}
	if _, legacy := body["max_tokens"]; legacy {
		return billing.ErrNativeAdmissionInvalid
	}
	if _, present := body["max_completion_tokens"]; !present {
		return billing.ErrNativeAdmissionInvalid
	}
	// Reuse payload qualification only after requiring the actual total cap.
	// Discard generated JSON so a forwarding rewrite is never repaired silently.
	_, finalModel, _, err := boundNativeChat(raw, maximumOutput)
	if err != nil || finalModel != model {
		return billing.ErrNativeAdmissionInvalid
	}
	request.Body = io.NopCloser(bytes.NewReader(raw))
	request.ContentLength = int64(len(raw))
	return nil
}

// checkPrice refuses unqualified tariffs and a changed price exceeding purchased bounds.
// The resolver is shared with ordinary completion billing. A second call at
// dispatch checks queued requests before their single possible paid exchange.
// The returned error is always the bare sentinel, because the dispatch path can
// pass it to the transport; a lost tariff pin is logged here instead.
func (p *nativeGatewayPolicy) checkPrice(ctx context.Context, terms billing.NativePaidTerms, groupID int64, model string) error {
	err := checkNativeTariff(ctx, p.prices, terms, groupID, model, p.pinnedTariff)
	if errors.Is(err, errNativeTariffUnpinned) {
		slog.Error("native request refused: the model price is no longer the pinned local tariff", "model", model, "group_id", groupID)
	}
	if err != nil {
		return billing.ErrNativeAdmissionInvalid
	}
	return nil
}

// checkNativeTariff resolves the ordinary price of one model in one purchased
// group and refuses an unqualified tariff or one above the purchased request
// ceiling. With pinned set it also refuses a price that is not the local tariff,
// so a model catalog refresh cannot change what a live request costs. Admission,
// dispatch and the live startup check share it.
func checkNativeTariff(ctx context.Context, prices *billing.PriceResolver, terms billing.NativePaidTerms, groupID int64, model string, pinned bool) error {
	if prices == nil {
		return billing.ErrNativeAdmissionInvalid
	}
	resolved := prices.Resolve(ctx, billing.PricingInput{Model: model, GroupID: &groupID})
	if pinned && !billing.NativeTariffPinned(resolved) {
		return errNativeTariffUnpinned
	}
	maximum, err := billing.NativeTextCostUpperBound(resolved, terms, groupID)
	if err != nil || maximum > terms.MaxRequestCostUSD {
		return billing.ErrNativeAdmissionInvalid
	}
	return nil
}

// nativeAccountVersion delegates credential continuity to the existing Identity owner.
// The billing adapter supplies fields read under its payer lock. This callback
// avoids copying Identity's fingerprint algorithm into the financial domain.
func nativeAccountVersion(email, passwordHash string) int64 {
	return identity.ResolvedTokenVersion(&identity.User{Email: email, PasswordHash: passwordHash})
}

// finish releases admissions whose primary record proves dispatch never started.
// The transport fence is shared by every forwarding attempt. Its conditional
// database marker serializes with release, including a lost marker response;
// a missing fence retains custody. Cleanup uses a detached deadline after disconnect.
//
// The dispatch marker commits before provider bytes are sent, and its write
// serializes with conditional release. Therefore a lost marker response cannot
// release an actually dispatched request. Cancellation stops the local execution
// context, while the retained database evidence decides whether its capacity can
// safely become available to another request.
func (p *nativeGatewayPolicy) finish(c *gin.Context, key *apikey.APIKey) {
	if value, ok := c.Get("native_request_cancel"); ok {
		if cancel, valid := value.(context.CancelFunc); valid {
			defer cancel()
		}
	}
	if key == nil || key.NativeUsage == nil {
		return
	}
	fence := requeststate.NativeDispatchFromContext(c.Request.Context())
	if fence == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 3*time.Second)
	defer cancel()
	_ = p.funds.AbortNativeUnsent(ctx, key.NativeUsage.AdmissionID)
}

// nativeRequestRefusal emits the same bounded-profile refusal for invalid payloads.
// It does not echo input, credentials or stored policy. The caller returns before
// creating admission custody or invoking a provider execution handler.
func nativeRequestRefusal(c *gin.Context) bool {
	keyhttp.AbortWithError(c, http.StatusBadRequest, "NATIVE_REQUEST_UNSUPPORTED", "The request exceeds or does not match the purchased text profile.")
	return false
}

// boundNativeChat enforces one finite text answer with ordinary client tools.
// Provider-paid tools, audio and additional modalities are outside this profile.
// An omitted output bound receives the purchased maximum, and an explicit bound
// must fit it without being increased. Every accepted request uses the total
// completion bound, including reasoning tokens when the model reasons by default.
// The ordinary protocol handler retains semantic request validation.
//
// The accepted JSON representation is the one forwarded by the existing handler.
// Conflicting output controls and unknown resource-bearing fields are refused
// before durable admission. Streaming always requests final usage, preserving the
// normal completion owner's opportunity to retain measured costs without treating
// a local stream disconnect as evidence that no work occurred.
func boundNativeChat(raw []byte, maximum int) ([]byte, string, int, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, "", 0, err
	}
	if maximum <= 0 || !nativeChatFields(body) || !nativeTextMessages(body["messages"]) {
		return nil, "", 0, billing.ErrNativeAdmissionInvalid
	}
	var model string
	if json.Unmarshal(body["model"], &model) != nil || model == "" {
		return nil, "", 0, billing.ErrNativeAdmissionInvalid
	}
	if n, ok := body["n"]; ok {
		var count int
		if json.Unmarshal(n, &count) != nil || count != 1 {
			return nil, "", 0, billing.ErrNativeAdmissionInvalid
		}
	}
	if rawTools, ok := body["tools"]; ok {
		var tools []struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(rawTools, &tools) != nil {
			return nil, "", 0, billing.ErrNativeAdmissionInvalid
		}
		for _, tool := range tools {
			if tool.Type != "function" {
				return nil, "", 0, billing.ErrNativeAdmissionInvalid
			}
		}
	}
	bound := maximum
	field := "max_completion_tokens"
	if _, legacy := body["max_tokens"]; legacy {
		if _, present := body[field]; present {
			return nil, "", 0, billing.ErrNativeAdmissionInvalid
		}
		field = "max_tokens"
	}
	if supplied, present := body[field]; present {
		var requested int
		if json.Unmarshal(supplied, &requested) != nil || requested <= 0 || requested > maximum {
			return nil, "", 0, billing.ErrNativeAdmissionInvalid
		}
		bound = requested
	}
	// A legacy cap does not bound every model's hidden reasoning. Preserve its
	// exact value while selecting the total completion control for all requests.
	delete(body, "max_tokens")
	body["max_completion_tokens"], _ = json.Marshal(bound)
	if stream, ok := body["stream"]; ok {
		var enabled bool
		if json.Unmarshal(stream, &enabled) != nil {
			return nil, "", 0, billing.ErrNativeAdmissionInvalid
		}
		if enabled {
			body["stream_options"] = json.RawMessage(`{"include_usage":true}`)
		}
	}
	encoded, err := json.Marshal(body)
	return encoded, model, bound, err
}
