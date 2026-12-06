package payment

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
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
	ExpectedMinorUnits string                  `json:"expectedMinorUnits"`       // exact inclusive checkout total
	AllowanceUSD       float64                 `json:"allowanceUsd"`             // purchased period usage allowance
	DailyLimitUSD      *float64                `json:"dailyLimitUsd,omitempty"`  // optional simultaneous daily cap
	WeeklyLimitUSD     *float64                `json:"weeklyLimitUsd,omitempty"` // optional simultaneous weekly cap
}

// NativeTransfer is an exact synthetic checkout instruction, not a paid fact.
// This profile deliberately accepts only non-payable fixture destinations.
type NativeTransfer struct {
	Address string `json:"address"`
	Asset   string `json:"asset"`
	Amount  string `json:"amount"`
}

var syntheticTransferAddress = regexp.MustCompile(`^synthetic[A-Za-z0-9]{1,247}package payment

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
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
	ExpectedMinorUnits string                  `json:"expectedMinorUnits"`       // exact inclusive checkout total
	AllowanceUSD       float64                 `json:"allowanceUsd"`             // purchased period usage allowance
	DailyLimitUSD      *float64                `json:"dailyLimitUsd,omitempty"`  // optional simultaneous daily cap
	WeeklyLimitUSD     *float64                `json:"weeklyLimitUsd,omitempty"` // optional simultaneous weekly cap
}

)
var syntheticTransferAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,17})(\.[0-9]{1,18})?package payment

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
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
	ExpectedMinorUnits string                  `json:"expectedMinorUnits"`       // exact inclusive checkout total
	AllowanceUSD       float64                 `json:"allowanceUsd"`             // purchased period usage allowance
	DailyLimitUSD      *float64                `json:"dailyLimitUsd,omitempty"`  // optional simultaneous daily cap
	WeeklyLimitUSD     *float64                `json:"weeklyLimitUsd,omitempty"` // optional simultaneous weekly cap
}

)

// Valid checks the bounded synthetic instruction without converting asset units to floating point.
func (t NativeTransfer) Valid() bool {
	return syntheticTransferAddress.MatchString(t.Address) && t.Asset == "usdttrc20" &&
		syntheticTransferAmount.MatchString(t.Amount) && strings.Trim(t.Amount, "0.") != ""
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
	State                   string             `json:"state"`                             // authoritative native lifecycle state
	CheckoutURL             string             `json:"checkoutUrl,omitempty"`             // verified checkout destination
	CheckoutTransfer        *NativeTransfer    `json:"checkoutTransfer,omitempty"`        // exact synthetic instruction
	PaidUntil               *time.Time         `json:"paidUntil,omitempty"`               // retained paid interval end
	CancellationEffectiveAt *time.Time         `json:"cancellationEffectiveAt,omitempty"` // scheduled collection end
	SubscriptionRevision    int64              `json:"-"`                                 // last applied lifecycle revision
	SubscriptionVersion     string             `json:"-"`                                 // original provider lifecycle version
	SubscriptionStatus      string             `json:"-"`                                 // last observed recurring state
}

// NativeCheckout preserves a provider operation result without asserting payment.
type NativeCheckout struct {
	State       string          // succeeded, pending, rejected or unknown
	IntentID    string          // original SDK purchase intent
	OperationID string          // durable SDK operation identity
	BindingID   string          // stable SDK recurring owner
	CheckoutURL string          // trusted provider checkout URL
	Transfer    *NativeTransfer // exact synthetic transfer instruction
	EffectiveAt *time.Time      // observed cancellation effective time
}

// NativePaymentHost owns external mutation dispatch for the bounded native profile.
type NativePaymentHost interface {
	// Start uses the retained purchase key and exact original offer. A transport
	// failure is uncertain and never authorizes replacing that payable identity.
	Start(context.Context, NativePurchase) (NativeCheckout, error)
	// Manage uses the original buyer and recurring binding for one supported
	// operation. Cancellation is period-end only; payment updates grant no allowance.
	Manage(context.Context, NativePurchase, string, string) (NativeCheckout, error)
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
}

// NativePaymentConnection binds one trusted catalog to its existing scoped SDK host and receipt store.
type NativePaymentConnection struct {
	Store   NativePurchaseRepository
	Host    NativePaymentHost
	Scope   NativePaymentScope
	Offers  []NativeCatalogOffer
	Enabled bool
}

// NativeRecurring remains the single native purchase coordinator. Each configured
// scope uses the same financial repository implementation and payer lock.
type NativeRecurring struct {
	store   NativePurchaseRepository
	routes  map[NativePaymentScope]NativePaymentConnection
	catalog map[string]NativeCatalogOffer
	offers  map[string]NativePaymentScope
}

// ValidNativePaymentScope reports whether the configured financial connection is admitted.
// The existing production profile remains Paddle-only; additional providers can be qualified in sandbox without changing production admission.
func ValidNativePaymentScope(scope NativePaymentScope) bool {
	return scope.ApplicationID != "" && scope.Provider != "" && scope.PaymentAccountID != "" &&
		(scope.Environment == "sandbox" || (scope.Environment == "production" && scope.Provider == "paddle"))
}

// ValidNativeOfferScope enforces the synthetic-only one-time quote boundary for both service and custody.
func ValidNativeOfferScope(scope NativePaymentScope, offer NativeCatalogOffer) bool {
	if !ValidNativePaymentScope(scope) || offer.Offer.ApplicationID != scope.ApplicationID || !sameNativeOffer(offer.Offer, offer.Offer) {
		return false
	}
	return offer.Offer.Profile != "one_time" || (scope.Environment == "sandbox" &&
		offer.Offer.FixedQuote.Amount.MinorUnits == offer.ExpectedMinorUnits)
}

// NewNativeRecurring validates and copies the selected bounded catalog.
// Disabled checkout still permits authoritative reads and completion recovery.
// The composition owner retains host and repository resource lifetime.
func NewNativeRecurring(store NativePurchaseRepository, host NativePaymentHost, scope NativePaymentScope, offers []NativeCatalogOffer, enabled bool, additional ...NativePaymentConnection) (*NativeRecurring, error) {
	connections := append([]NativePaymentConnection{{Store: store, Host: host, Scope: scope, Offers: offers, Enabled: enabled}}, additional...)
	service := &NativeRecurring{store: store, routes: make(map[NativePaymentScope]NativePaymentConnection), catalog: make(map[string]NativeCatalogOffer), offers: make(map[string]NativePaymentScope)}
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
			offer.Terms.PolicyVersion != offer.Offer.PolicyVersion {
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
	connection.Offers = nil
	s.routes[scope] = connection
	return nil
}

// Purchase reuses an existing request before consulting today's catalog.
// A native order is durable before the host can dispatch. Failed or missing
// responses are saved as unknown and recovery repeats only the original key;
// a provider success response still creates no paid allowance here.
func (s *NativeRecurring) Purchase(ctx context.Context, userID int64, offerID, requestKey string) (*NativePurchase, error) {
	_, enabled := s.Offers()
	if !enabled {
		return nil, ErrNativePaymentsDisabled
	}
	if userID <= 0 || len(requestKey) < 16 || len(requestKey) > 128 || strings.ContainsFunc(requestKey, func(r rune) bool { return r <= 32 || r == 127 }) {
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
// failure does not fabricate an empty or paid subscription.
func (s *NativeRecurring) Current(ctx context.Context, userID int64) (*NativePurchase, error) {
	return s.store.Current(ctx, userID)
}

// Manage dispatches one supported action against the payer's retained binding.
// The action identity is saved before the call. Unknown results remain unknown,
// and neither cancellation nor payment-method updates issue or replenish quota.
func (s *NativeRecurring) Manage(ctx context.Context, userID int64, action, requestKey string) (NativeCheckout, error) {
	if (action != "cancel" && action != "payment_update") || len(requestKey) < 16 || len(requestKey) > 128 || strings.ContainsFunc(requestKey, func(r rune) bool { return r <= 32 || r == 127 }) {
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

// Offers returns independent catalog snapshots for authorized native plan browsing.
// The enabled flag controls new checkout only; retained purchases and payment
// recovery remain readable while the operator disables new collection.
func (s *NativeRecurring) Offers() ([]NativeCatalogOffer, bool) {
	offers := make([]NativeCatalogOffer, 0, len(s.catalog))
	enabled := false
	for _, route := range s.routes {
		enabled = enabled || route.Enabled
	}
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

// Order returns one payer-owned native order without accepting client ownership claims.
func (s *NativeRecurring) Order(ctx context.Context, userID, orderID int64) (*NativePurchase, error) {
	return s.store.FindOrder(ctx, userID, orderID)
}

// nativeOptionalLimit reports whether a configured simultaneous cap is positive and finite.
func nativeOptionalLimit(value *float64) bool {
	return value == nil || (*value > 0 && !math.IsNaN(*value) && !math.IsInf(*value, 0))
}
