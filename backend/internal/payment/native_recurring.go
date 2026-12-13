package payment

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/billing"
)

// native_recurring.go coordinates the bounded native subscription purchase and
// management flow. GetTok snapshots a permitted offer before the Payments SDK
// owns any provider mutation. A repeated request keeps that original identity
// and quote; an uncertain response remains recoverable without creating another
// checkout or falling back to a different payment writer.
//
// The repository serializes payer purchases and keeps native orders alongside
// their immutable grant terms. Payment completion arrives independently through
// the durable evidence receiver, so returning from checkout cannot issue quota.
// Browser management requests remain scoped to the payer's recorded recurring
// binding. The native paid grant and accepted usage survive cancellation of
// future collection; this coordinator never adjusts balances or grant periods.

const (
	// NativeTaxModeInternal is the Paddle price tax mode "internal" ("Includes tax"):
	// the buyer pays exactly the listed price in every country and Paddle carves the
	// tax out of it.
	NativeTaxModeInternal = "internal"
	// NativeTaxModeLocation is the Paddle price tax mode "location" ("Automatic based
	// on location"): Paddle includes tax in the price or adds it on top, depending on
	// the buyer's country. The evidence check compares the plan price before tax, so
	// both outcomes match the same catalog amount and grant the same allowance.
	NativeTaxModeLocation = "location"
	// NativeManualRenewalWindow is how long before a running one-time period ends its payer may
	// pay for the next one. The next period starts where the running one ends, so paying early
	// neither shortens it nor leaves a gap. Seven days matches the first expiry reminder.
	NativeManualRenewalWindow = 7 * 24 * time.Hour
)

var (
	// Native purchase errors preserve unavailable configuration, conflicting payer
	// ownership and an existing recurring commitment as distinct application refusals.
	ErrNativePaymentsDisabled = errors.New("native subscription checkout is unavailable")
	ErrNativePurchaseConflict = errors.New("native subscription purchase conflicts with retained terms")
	ErrNativePurchaseExists   = errors.New("a recurring purchase already exists for this payer")
	ErrNativePurchaseNotFound = errors.New("native subscription purchase not found")
)

// NativeCatalogOffer combines immutable checkout terms and native allowance policy.
type NativeCatalogOffer struct {
	PlanID             int64                   `json:"planId"`                   // existing native plan
	Offer              NativeOffer             `json:"offer"`                    // immutable SDK offer
	Terms              billing.NativePaidTerms `json:"terms"`                    // purchased inference profile
	ExpectedMinorUnits string                  `json:"expectedMinorUnits"`       // exact plan price before tax on top
	AllowanceUSD       float64                 `json:"allowanceUsd"`             // purchased period usage allowance
	DailyLimitUSD      *float64                `json:"dailyLimitUsd,omitempty"`  // optional simultaneous daily cap
	WeeklyLimitUSD     *float64                `json:"weeklyLimitUsd,omitempty"` // optional simultaneous weekly cap
	// TaxMode states how the provider price treats sales tax and must match the
	// tax mode set on the Paddle price itself. Empty means NativeTaxModeInternal,
	// so catalogs written before this field keep their meaning. The catalog
	// accepts NativeTaxModeInternal and NativeTaxModeLocation; any other value is
	// refused when it loads. Paddle's "external" (tax always on top) is not offered,
	// and "account_setting" follows an account default that can change without a
	// new price. The field only declares the Paddle setting and cannot see it, so
	// the operator checks each price before opening checkout. Renewals never read
	// it again, so a price whose tax mode changes needs a new offer version.
	TaxMode string `json:"taxMode,omitempty"`
}

// NativeTransfer is an exact direct-transfer checkout instruction, not a paid fact.
// The owning scope's NativeTransferPolicy decides which destinations are admitted.
type NativeTransfer struct {
	Address string `json:"address"`
	Asset   string `json:"asset"`
	Amount  string `json:"amount"`
}

// NativePurchase retains the native order and original external operation identities.
type NativePurchase struct {
	ID                      string             `json:"id"`                                // native recurring purchase
	UserID                  int64              `json:"-"`                                 // authenticated paying user
	OrderID                 int64              `json:"orderId"`                           // existing native order
	RequestKey              string             `json:"-"`                                 // retained payable request identity
	Scope                   NativePaymentScope `json:"-"`                                 // fixed financial connection
	Catalog                 NativeCatalogOffer `json:"catalog"`                           // immutable purchased terms
	SDKIntentID             string             `json:"-"`                                 // original SDK intent
	SDKOperationID          string             `json:"-"`                                 // original SDK operation
	SDKBindingID            string             `json:"-"`                                 // stable recurring SDK binding
	ProviderSubscriptionRef string             `json:"-"`                                 // original provider recurring stream
	CheckoutTransactionRef  string             `json:"-"`                                 // provider transaction named at checkout
	State                   string             `json:"state"`                             // authoritative native lifecycle state
	CheckoutURL             string             `json:"checkoutUrl,omitempty"`             // verified checkout destination
	CheckoutTransfer        *NativeTransfer    `json:"checkoutTransfer,omitempty"`        // exact direct-transfer instruction
	PaidUntil               *time.Time         `json:"paidUntil,omitempty"`               // retained paid interval end
	RenewalOpensAt          *time.Time         `json:"renewalOpensAt,omitempty"`          // earliest advance payment of the next one-time period
	Renewal                 *NativePurchase    `json:"renewal,omitempty"`                 // latest unpaid advance purchase of the next period
	CancellationEffectiveAt *time.Time         `json:"cancellationEffectiveAt,omitempty"` // scheduled collection end
	SubscriptionRevision    int64              `json:"-"`                                 // last applied lifecycle revision
	SubscriptionVersion     string             `json:"-"`                                 // original provider lifecycle version
	SubscriptionStatus      string             `json:"-"`                                 // last observed recurring state
	// PlanCatalog is the plan paid for now when a granted upgrade or a renewal at the
	// pending plan replaced the original Catalog; nil means Catalog is still paid
	// for. Read it through PaidPlan.
	PlanCatalog *NativeCatalogOffer `json:"-"`
	// PendingCatalog, PendingEffectiveAt and PendingRequestKey describe a downgrade
	// that subscription evidence confirmed and that starts with the renewal at
	// PendingEffectiveAt, the end of the current paid period. The change_plan request
	// named by PendingRequestKey sets all three together, a confirmed change back to
	// the plan paid for now clears them, and the renewal that grants the pending plan
	// moves it into PlanCatalog.
	PendingCatalog     *NativeCatalogOffer `json:"-"` // plan of the next renewal
	PendingEffectiveAt *time.Time          `json:"-"` // paid period end when scheduled
	PendingRequestKey  string              `json:"-"` // stored management key
	// PlanChange is the latest change_plan request of the purchase, so the payer can
	// retry an uncertain one with its key. Only Current loads it; other reads leave nil.
	PlanChange *NativePlanChangeRequest `json:"-"`
	// PlanChangeAwaitingAt is when the latest change_plan request that was not
	// refused and that no evidence has confirmed yet was last answered, or nil when
	// there is none. Only Current loads it; nativePlanChangeBlocked turns it into
	// change_pending.
	PlanChangeAwaitingAt *time.Time `json:"-"`
	// PlanChangeBlocked names why the service refuses a new plan change right now:
	// past_due, unavailable (not active or without a paid period),
	// renewal_too_close, change_pending or downgrade_pending (upgrades only). The
	// service sets it in Current while plan changes are open; it stays empty
	// otherwise.
	PlanChangeBlocked string `json:"-"`
}

// NativeCheckout preserves a provider operation result without asserting payment.
type NativeCheckout struct {
	State          string          // succeeded, pending, rejected or unknown
	IntentID       string          // original SDK purchase intent
	OperationID    string          // durable SDK operation identity
	BindingID      string          // stable SDK recurring owner
	TransactionRef string          // provider transaction named by the checkout
	CheckoutURL    string          // trusted provider checkout URL
	Transfer       *NativeTransfer // exact direct-transfer instruction
	EffectiveAt    *time.Time      // observed cancellation effective time
}

// NativePaymentHost owns external mutation dispatch for the bounded native profile.
type NativePaymentHost interface {
	// Start uses the retained purchase key and exact original offer. A transport
	// failure is uncertain and never authorizes replacing that payable identity.
	Start(context.Context, NativePurchase) (NativeCheckout, error)
	// Manage uses the original buyer and recurring binding for one supported
	// operation. Cancellation is period-end only; payment updates grant no allowance.
	Manage(context.Context, NativePurchase, string, string) (NativeCheckout, error)
	// ChangePlan asks the host to move the purchase's recurring binding to the
	// target offer under the stored management key; the host picks the billing. A
	// repeated key returns the original outcome. A transport failure is uncertain,
	// never a refusal, and grants nothing: an upgrade pays only through evidence.
	ChangePlan(ctx context.Context, purchase NativePurchase, requestKey, offerID string) (NativePlanChange, error)
	// Refresh asks the host for authenticated provider reads of the purchase's own
	// transactions. It recovers a lost notification; any resulting quota still
	// arrives only through the independently validated evidence callback.
	Refresh(context.Context, NativePurchase) error
}

// NativePurchaseRepository owns native order snapshots and payer serialization.
type NativePurchaseRepository interface {
	// Prepare atomically retains an order and immutable terms or returns the same
	// payer-owned request. Conflicting repeats and another live recurring purchase fail.
	Prepare(context.Context, int64, string, NativePaymentScope, NativeCatalogOffer) (*NativePurchase, error)
	// FindRequest reads an earlier request without replacing its purchased terms.
	// Another payer sees the same not-found result as an absent request.
	FindRequest(context.Context, int64, string) (*NativePurchase, error)
	// Current returns the payer's latest recurring purchase and retained state.
	// A missing purchase is reported explicitly and is never inferred from email.
	Current(context.Context, int64) (*NativePurchase, error)
	// FindOrder returns the exact payer-owned order for its original paid cycle.
	// Renewal orders retain their own identities without creating another recurring purchase.
	FindOrder(context.Context, int64, int64) (*NativePurchase, error)
	// SaveCheckout retains dispatch progress without downgrading a concurrently
	// applied paid receipt. Conflicting SDK intent identities remain errors.
	SaveCheckout(context.Context, NativePurchase, NativeCheckout) error
	// SaveManagement retains one stable action identity before provider dispatch.
	// A repeated action returns that same identity and cannot create another mutation.
	SaveManagement(context.Context, NativePurchase, string, string) (string, error)
	// SaveManagementResult retains a management outcome without changing purchased
	// allowance or accepted usage. Unknown outcomes preserve their original request key.
	SaveManagementResult(context.Context, NativePurchase, string, string, NativeCheckout) error
	// FindPlanChange returns the purchase's change_plan request stored under the
	// management key, or ErrNativePurchaseNotFound when that key was never used.
	FindPlanChange(ctx context.Context, purchase NativePurchase, requestKey string) (*NativePlanChangeRequest, error)
	// SavePlanChange stores a new change_plan request with its target snapshot before
	// dispatch and returns the stored request. A key already used by another action
	// or for another target returns ErrNativePurchaseConflict.
	SavePlanChange(ctx context.Context, purchase NativePurchase, requestKey string, target NativeCatalogOffer) (*NativePlanChangeRequest, error)
	// DispatchPlanChange counts one host call for the change_plan request stored
	// under the management key and reports whether the call may go out: only while
	// the request is still pending or unknown, has had fewer than limit calls and
	// was stored less than lifetime ago. Counting changes nothing else on the request.
	DispatchPlanChange(ctx context.Context, purchase NativePurchase, requestKey string, limit int, lifetime time.Duration) (bool, error)
	// SavePlanChangeResult records the host outcome of a stored change_plan request
	// and returns the outcome stored for it. A final state, which evidence may have
	// set first, is never replaced and is returned instead. It changes neither a
	// grant nor the pending plan; only payment evidence does.
	SavePlanChangeResult(ctx context.Context, purchase NativePurchase, requestKey string, outcome NativePlanChange) (NativePlanChange, error)
	// PendingCollection lists this scope's recent one-time purchases that still wait
	// for provider evidence and already have an SDK intent to read, ordered by ID
	// after the given ID. An empty ID starts from the beginning. It is bounded.
	PendingCollection(ctx context.Context, afterID string, limit int) ([]NativePurchase, error)
}

// NativePaymentConnection binds one trusted catalog to its existing scoped SDK host and receipt store.
type NativePaymentConnection struct {
	Store   NativePurchaseRepository
	Host    NativePaymentHost
	Scope   NativePaymentScope
	Offers  []NativeCatalogOffer
	Enabled bool
	// PlanChanges lets payers of this scope's monthly purchases change plans. The
	// service admits a change only while Enabled also admits new collection,
	// because an upgrade charges the payer at once.
	PlanChanges bool
}

// NativeRecurring remains the single native purchase coordinator. Each configured
// scope uses the same financial repository implementation and payer lock.
type NativeRecurring struct {
	store   NativePurchaseRepository
	routes  map[NativePaymentScope]NativePaymentConnection
	catalog map[string]NativeCatalogOffer
	offers  map[string]NativePaymentScope
	refresh nativeRefreshSchedule // Recovery cursor and backoff shared by refresh passes.
}

// ValidNativePaymentScope reports whether the configured financial connection is admitted.
// Any provider can be qualified in sandbox. Production admits only the providers listed by
// nativeProductionProfile, each for one collection profile.
func ValidNativePaymentScope(scope NativePaymentScope) bool {
	return scope.ApplicationID != "" && scope.Provider != "" && scope.PaymentAccountID != "" &&
		(scope.Environment == "sandbox" || (scope.Environment == "production" && nativeProductionProfile(scope.Provider) != ""))
}

// ValidNativeOfferScope enforces the offer profile each scope may sell, for both service and custody.
// A sandbox scope sells either profile. A production scope sells only its provider's profile:
// Paddle recurring offers, or NOWPayments one-time quotes. A one-time quote must equal the exact
// checkout total in every environment.
func ValidNativeOfferScope(scope NativePaymentScope, offer NativeCatalogOffer) bool {
	if !ValidNativePaymentScope(scope) || offer.Offer.ApplicationID != scope.ApplicationID || !sameNativeOffer(offer.Offer, offer.Offer) {
		return false
	}
	if scope.Environment == "production" && offer.Offer.Profile != nativeProductionProfile(scope.Provider) {
		return false
	}
	return offer.Offer.Profile != "one_time" || offer.Offer.FixedQuote.Amount.MinorUnits == offer.ExpectedMinorUnits
}

// NewNativeRecurring validates and copies the selected bounded catalogs. The
// primary connection's store also serves payer reads across every scope.
// Disabled checkout still permits authoritative reads and completion recovery.
// The composition owner retains host and repository resource lifetime.
func NewNativeRecurring(primary NativePaymentConnection, additional ...NativePaymentConnection) (*NativeRecurring, error) {
	connections := append([]NativePaymentConnection{primary}, additional...)
	service := &NativeRecurring{store: primary.Store, routes: make(map[NativePaymentScope]NativePaymentConnection), catalog: make(map[string]NativeCatalogOffer), offers: make(map[string]NativePaymentScope)}
	for _, connection := range connections {
		if err := service.addConnection(connection); err != nil {
			return nil, err
		}
	}
	return service, nil
}

// addConnection validates every offer before the immutable service is exposed.
func (s *NativeRecurring) addConnection(connection NativePaymentConnection) error {
	scope := connection.Scope
	if connection.Store == nil || !ValidNativePaymentScope(scope) {
		return ErrNativePurchaseConflict
	}
	if _, exists := s.routes[scope]; exists {
		return ErrNativePurchaseConflict
	}
	for _, offer := range connection.Offers {
		if offer.PlanID <= 0 || !ValidNativeOfferScope(scope, offer) ||
			offer.Terms.Validate() != nil || !nativeMoneyPattern.MatchString(offer.ExpectedMinorUnits) || offer.ExpectedMinorUnits == "0" ||
			offer.AllowanceUSD <= 0 || math.IsNaN(offer.AllowanceUSD) || math.IsInf(offer.AllowanceUSD, 0) ||
			!nativeOptionalLimit(offer.DailyLimitUSD) || !nativeOptionalLimit(offer.WeeklyLimitUSD) ||
			offer.Terms.OfferID != offer.Offer.OfferID || offer.Terms.OfferVersion != offer.Offer.Version ||
			offer.Terms.PolicyVersion != offer.Offer.PolicyVersion ||
			(offer.TaxMode != "" && offer.TaxMode != NativeTaxModeInternal && offer.TaxMode != NativeTaxModeLocation) {
			return ErrNativePurchaseConflict
		}
		if _, exists := s.catalog[offer.Offer.OfferID]; exists {
			return ErrNativePurchaseConflict
		}
		encoded, err := json.Marshal(offer)
		if err != nil {
			return ErrNativePurchaseConflict
		}
		var copied NativeCatalogOffer
		if err := json.Unmarshal(encoded, &copied); err != nil {
			return ErrNativePurchaseConflict
		}
		s.catalog[offer.Offer.OfferID] = copied
		s.offers[offer.Offer.OfferID] = scope
	}
	if connection.Enabled && (connection.Host == nil || len(connection.Offers) == 0) {
		return ErrNativePaymentsDisabled
	}
	// Only monthly Paddle offers have a recurring binding to change; a one-time
	// scope with the flag would offer plan changes no purchase there can make.
	for _, offer := range connection.Offers {
		if connection.PlanChanges && offer.Offer.Profile != "monthly" {
			return ErrNativePurchaseConflict
		}
	}
	connection.Offers = nil
	s.routes[scope] = connection
	return nil
}

// Purchase reuses an existing request before consulting today's catalog.
// A native order is durable before the host can dispatch. Failed or missing
// responses are saved as unknown and recovery repeats only the original key;
// a provider success response still creates no paid allowance here.
func (s *NativeRecurring) Purchase(ctx context.Context, userID int64, offerID, requestKey string) (*NativePurchase, error) {
	if !s.checkoutEnabled() {
		return nil, ErrNativePaymentsDisabled
	}
	if userID <= 0 || !nativeRequestKey(requestKey) {
		return nil, ErrNativePurchaseConflict
	}
	key := "native:" + strconv.FormatInt(userID, 10) + ":" + requestKey
	purchase, err := s.store.FindRequest(ctx, userID, key)
	if errors.Is(err, ErrNativePurchaseNotFound) {
		offer, ok := s.catalog[offerID]
		if !ok {
			return nil, ErrNativePurchaseConflict
		}
		route := s.routes[s.offers[offerID]]
		if !route.Enabled || route.Host == nil {
			return nil, ErrNativePaymentsDisabled
		}
		purchase, err = route.Store.Prepare(ctx, userID, key, route.Scope, offer)
	}
	if err != nil {
		return nil, err
	}
	route, configured := s.routes[purchase.Scope]
	if !configured || purchase.Catalog.Offer.OfferID != offerID {
		return nil, ErrNativePurchaseConflict
	}
	if !route.Enabled || route.Host == nil {
		return nil, ErrNativePaymentsDisabled
	}
	if purchase.State != "pending" && purchase.State != "unknown" {
		return purchase, nil
	}
	// Unknown is committed before the external boundary. A crash at any following
	// point therefore leaves the original order visible for idempotent recovery.
	if err := route.Store.SaveCheckout(ctx, *purchase, NativeCheckout{State: "unknown"}); err != nil {
		return nil, err
	}
	outcome, callErr := route.Host.Start(ctx, *purchase)
	if callErr != nil {
		outcome = NativeCheckout{State: "unknown"}
	}
	if err := route.Store.SaveCheckout(ctx, *purchase, outcome); err != nil {
		return nil, err
	}
	return s.store.FindRequest(ctx, userID, key)
}

// Current reads the authenticated payer's retained recurring subscription state.
// Status remains available while new checkout is disabled, expired or pending;
// failure does not fabricate an empty or paid subscription. While plan changes
// are open for the purchase's scope it also says why a new one is refused now.
func (s *NativeRecurring) Current(ctx context.Context, userID int64) (*NativePurchase, error) {
	purchase, err := s.store.Current(ctx, userID)
	if err != nil {
		return nil, err
	}
	if s.planChangesOpen(purchase.Scope) {
		purchase.PlanChangeBlocked = nativePlanChangeBlocked(purchase, time.Now())
	}
	return purchase, nil
}

// Manage dispatches one supported action against the payer's retained binding.
// The action identity is saved before the call. Unknown results remain unknown,
// and neither cancellation nor payment-method updates issue or replenish quota.
func (s *NativeRecurring) Manage(ctx context.Context, userID int64, action, requestKey string) (NativeCheckout, error) {
	if (action != "cancel" && action != "payment_update") || !nativeRequestKey(requestKey) {
		return NativeCheckout{}, ErrNativePurchaseConflict
	}
	purchase, err := s.store.Current(ctx, userID)
	if err != nil {
		return NativeCheckout{}, err
	}
	route, configured := s.routes[purchase.Scope]
	if !configured || purchase.Catalog.Offer.Profile != "monthly" || purchase.SDKBindingID == "" {
		return NativeCheckout{}, ErrNativePurchaseConflict
	}
	if route.Host == nil {
		return NativeCheckout{}, ErrNativePaymentsDisabled
	}
	key, err := route.Store.SaveManagement(ctx, *purchase, action, requestKey)
	if err != nil {
		return NativeCheckout{}, err
	}
	result, callErr := route.Host.Manage(ctx, *purchase, action, key)
	if callErr != nil {
		result = NativeCheckout{State: "unknown"}
	}
	if err := route.Store.SaveManagementResult(ctx, *purchase, action, key, result); err != nil {
		return NativeCheckout{}, err
	}
	return result, nil
}

func (s *NativeRecurring) checkoutEnabled() bool {
	for _, route := range s.routes {
		if route.Enabled {
			return true
		}
	}
	return false
}

// Offers returns independent catalog snapshots for authorized native plan browsing.
// The enabled flag controls new checkout only; retained purchases and payment
// recovery remain readable while the operator disables new collection.
func (s *NativeRecurring) Offers() ([]NativeCatalogOffer, bool) {
	offers := make([]NativeCatalogOffer, 0, len(s.catalog))
	enabled := s.checkoutEnabled()
	for id, offer := range s.catalog {
		if enabled && !s.routes[s.offers[id]].Enabled {
			continue
		}
		encoded, _ := json.Marshal(offer)
		var copied NativeCatalogOffer
		_ = json.Unmarshal(encoded, &copied)
		offers = append(offers, copied)
	}
	sort.Slice(offers, func(i, j int) bool { return offers[i].Offer.OfferID < offers[j].Offer.OfferID })
	return offers, enabled
}

// OfferEnvironment names the environment of the scope that sells one catalog offer, or "" for
// an offer outside the catalog. The purchase panel uses it to tell real offers from sandbox tests.
func (s *NativeRecurring) OfferEnvironment(offerID string) string {
	return s.offers[offerID].Environment
}

// PlanChangesEnabled reports whether any scope admits plan changes now; the offers
// view publishes it. A scope admits them only with both its plan change and
// checkout flags on, so closing checkout also stops new plan change charges.
func (s *NativeRecurring) PlanChangesEnabled() bool {
	for scope := range s.routes {
		if s.planChangesOpen(scope) {
			return true
		}
	}
	return false
}

// Order returns one payer-owned native order without accepting client ownership claims.
func (s *NativeRecurring) Order(ctx context.Context, userID, orderID int64) (*NativePurchase, error) {
	return s.store.FindOrder(ctx, userID, orderID)
}

// PaidPlan returns the catalog snapshot of the plan paid for now: the target of
// the latest granted upgrade or applied downgrade, or the original Catalog.
func (p NativePurchase) PaidPlan() NativeCatalogOffer {
	if p.PlanCatalog != nil {
		return *p.PlanCatalog
	}
	return p.Catalog
}

// nativeOptionalLimit reports whether a configured simultaneous cap is positive and finite.
func nativeOptionalLimit(value *float64) bool {
	return value == nil || (*value > 0 && !math.IsNaN(*value) && !math.IsInf(*value, 0))
}

// nativeProductionProfile names the one offer profile a provider may sell in production, or ""
// when the provider has no production admission. Paddle collects recurring payments, and
// NOWPayments collects one-time quotes, whose store must also hold NativeTransferProductionTron.
func nativeProductionProfile(provider string) string {
	switch provider {
	case "paddle":
		return "monthly"
	case "nowpayments":
		return "one_time"
	default:
		return ""
	}
}

// nativeOneTimeScope reports whether an admitted scope may collect one-time quotes: every
// sandbox scope, and in production only the provider whose production profile is one-time.
func nativeOneTimeScope(scope NativePaymentScope) bool {
	return ValidNativePaymentScope(scope) && (scope.Environment == "sandbox" || nativeProductionProfile(scope.Provider) == "one_time")
}
