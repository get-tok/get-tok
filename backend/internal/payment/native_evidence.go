package payment

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// native_evidence.go validates public payment facts consumed by native subscriptions.
// The SDK publishes canonical evidence bytes with a detached digest, so the
// receiver hashes those bytes without another cross-language canonicalization
// algorithm. Transport authentication and a configured merchant namespace precede
// this validation. A complete envelope alone cannot issue allowance: the receiver
// requires exact purchased terms, paid line boundaries and verified provenance.
//
// Unsupported or adverse observations remain durable held work. Native custody
// commits a receipt with its grant or held disposition before acknowledging the
// matching delivery. Native cycle identity excludes SDK storage namespace and
// configuration aliases, preventing a second benefit when a payment host is
// restored or credentials change. These value checks perform no external calls
// and leave transaction ownership with the native payment store.

const (
	// nativeSimulatedCollectionProfile prefixes the SDK receipt profiles whose paid value the
	// NOWPayments sandbox only simulated: the payment finished without receiving any crypto.
	nativeSimulatedCollectionProfile = "nowpayments-direct-sandbox-simulated"
	// nativeOverpaidCollectionProfile and nativeToleratedCollectionProfile prefix SDK receipts
	// that paid the full quote with a surplus or with a shortfall inside the configured tolerance.
	nativeOverpaidCollectionProfile  = "nowpayments-direct-quoted-overpaid"
	nativeToleratedCollectionProfile = "nowpayments-direct-quoted-underpaid-tolerated"
	// nativeMaxPlanRank is the largest plan rank the Payments SDK accepts, its largest safe integer.
	nativeMaxPlanRank = 1<<53 - 1
)

var (
	// These errors distinguish malformed delivery identity from retained evidence
	// that needs financial reconciliation before it can authorize an allowance.
	ErrNativeEvidenceInvalid = errors.New("invalid native payment evidence")
	ErrNativeEvidenceHeld    = errors.New("native payment evidence requires reconciliation")
	// ErrNativeEvidenceSplitMissing holds a paid line whose decoder reports each line's tax
	// split but left it out, for example because Paddle's totals were unreadable. Its price
	// was never checked, and the hold is permanent because the retained completion never
	// changes, so an operator compares the line's totals in Paddle and settles it by hand.
	ErrNativeEvidenceSplitMissing = fmt.Errorf("%w: paid line has no tax split", ErrNativeEvidenceHeld)
	nativeMoneyPattern            = regexp.MustCompile(`^(0|[1-9][0-9]{0,17})$`)
	nativeDigestPattern           = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// nativeSplitlessPaddleDecoders are the Paddle decoders from before the SDK reported each
	// line's tax split. Their evidence keeps the exact total rule for good: the SDK never
	// changes a retained completion, so every later revision of such a transaction, from the
	// outbox, API recovery, renewals or periodic scans, still names the old decoder and no
	// split. Every other decoder must report the split.
	nativeSplitlessPaddleDecoders = map[string]bool{
		"paddle-supported-profile/1": true,
		"paddle-supported-profile/2": true,
		"paddle-supported-profile/3": true,
	}
)

// NativePaymentScope identifies the canonical merchant and environment namespace.
type NativePaymentScope struct {
	ApplicationID    string `json:"applicationId"`    // owning payment application
	Provider         string `json:"provider"`         // selected provider adapter
	PaymentAccountID string `json:"paymentAccountId"` // canonical merchant identity
	Environment      string `json:"environment"`      // sandbox or production
}

// NativeOfferLine retains a quantity-one immutable external price binding.
type NativeOfferLine struct {
	ProviderPriceRef string `json:"providerPriceRef"` // immutable provider price
	BenefitSlotID    string `json:"benefitSlotId"`    // native allowance slot
	Quantity         int    `json:"quantity"`         // supported quantity one
}

// NativeFixedQuote identifies one locally purchased allowance without inventing a provider price line.
// The exact USD amount belongs to the server catalog, and the SDK independently verifies collection.
type NativeFixedQuote struct {
	QuoteID       string      `json:"quoteId"`       // Immutable local quote identity.
	BenefitSlotID string      `json:"benefitSlotId"` // Purchased allowance slot.
	Amount        NativeMoney `json:"amount"`        // Exact positive USD price.
}

// NativeOffer retains the public offer purchased by this native order.
type NativeOffer struct {
	ApplicationID  string            `json:"applicationId"`        // owning payment application
	OfferID        string            `json:"offerId"`              // immutable catalog offer
	Version        string            `json:"version"`              // purchased offer revision
	PolicyVersion  string            `json:"policyVersion"`        // purchased policy revision
	Profile        string            `json:"profile"`              // supported monthly or one-time profile
	Currency       string            `json:"currency"`             // exact checkout currency
	AllowZeroTotal bool              `json:"allowZeroTotal"`       // explicit zero-payment policy
	Lines          []NativeOfferLine `json:"lines"`                // purchased commercial lines
	FixedQuote     *NativeFixedQuote `json:"fixedQuote,omitempty"` // local one-time quote; absent for recurring
	// PlanRank orders plans for the SDK's plan change rule; a higher rank costs more. It is nil
	// on snapshots saved before ranks existed. The payment host's offer must carry the same
	// value, because a fresh purchase compares the complete snapshot with the host catalog.
	PlanRank *int64 `json:"planRank,omitempty"`
}

// NativeMoney preserves exact minor units until validation and SQL conversion.
type NativeMoney struct {
	Currency   string `json:"currency"`   // exact checkout currency
	MinorUnits string `json:"minorUnits"` // unsigned decimal minor units
}

// NativePaidInterval retains the original inclusive start and exclusive end.
type NativePaidInterval struct {
	StartsAt string `json:"startsAt"` // inclusive RFC3339 instant
	EndsAt   string `json:"endsAt"`   // exclusive RFC3339 instant
}

// NativeLineBreakdown is the provider's split of one paid line, in the line currency.
// Paddle's subtotal is before discount and tax; for a tax-inclusive price it already
// excludes the included tax, so the plan price is the subtotal plus that tax.
type NativeLineBreakdown struct {
	Subtotal NativeMoney `json:"subtotal"` // line amount before discount and tax
	Discount NativeMoney `json:"discount"` // discount applied to the line
	Tax      NativeMoney `json:"tax"`      // tax added on top of or contained in the price
}

// NativeCompletionLine identifies the allowance line and its exact paid period.
type NativeCompletionLine struct {
	ProviderLineRef string               `json:"providerLineRef"`     // original transaction line
	BenefitSlotID   string               `json:"benefitSlotId"`       // purchased allowance slot
	Amount          NativeMoney          `json:"amount"`              // exact paid line amount
	Breakdown       *NativeLineBreakdown `json:"breakdown,omitempty"` // provider tax split; absent when unreported
	Quantity        int                  `json:"quantity"`            // supported quantity one
	Period          *NativePaidInterval  `json:"period"`              // required paid interval
}

// NativeEvidenceSource identifies the SDK's verified provider observation provenance.
type NativeEvidenceSource struct {
	Kind                 string `json:"kind"`                 // verified_webhook or authenticated_api
	ReceiptID            string `json:"receiptId"`            // retained SDK observation
	RepresentationDigest string `json:"representationDigest"` // observed representation identity
	DecoderVersion       string `json:"decoderVersion"`       // qualified decoder revision
	APIProfile           string `json:"apiProfile"`           // qualified provider profile
}

// NativeCompletion carries the public facts required for native fulfillment.
type NativeCompletion struct {
	FactID                  string                 `json:"factId"`                  // immutable completion identity
	Scope                   NativePaymentScope     `json:"scope"`                   // canonical payment namespace
	TransactionRef          string                 `json:"transactionRef"`          // external paid transaction
	IntentID                string                 `json:"intentId"`                // original SDK purchase
	BuyerID                 string                 `json:"buyerId"`                 // authorized native payer
	SubscriptionBasisID     string                 `json:"subscriptionBasisId"`     // stable SDK recurring binding; empty for one-time purchases
	ProviderSubscriptionRef string                 `json:"providerSubscriptionRef"` // selected external subscription; empty for one-time purchases
	Classification          string                 `json:"classification"`          // initial, renewal, one_time or plan_change
	Offer                   NativeOffer            `json:"offer"`                   // immutable purchased offer
	Total                   NativeMoney            `json:"total"`                   // exact collected total
	Lines                   []NativeCompletionLine `json:"lines"`                   // paid commercial lines
	Source                  NativeEvidenceSource   `json:"source"`                  // verified observation provenance
	// PlanChange is set only on a plan_change completion, the prorated charge of an
	// immediate upgrade. Offer is then the target plan and Lines[0] its prorated charge.
	PlanChange *NativePlanChangeFact `json:"planChange,omitempty"`
}

// NativeEvidenceEnvelope retains the SDK message without changing digest meaning.
type NativeEvidenceEnvelope struct {
	EnvelopeVersion   int                `json:"envelopeVersion"`   // supported envelope revision
	SchemaVersion     int                `json:"schemaVersion"`     // supported evidence revision
	ProducerNamespace string             `json:"producerNamespace"` // stable SDK storage namespace
	Scope             NativePaymentScope `json:"scope"`             // canonical financial namespace
	Aggregate         struct {
		Type string `json:"type"` // transaction or subscription
		ID   string `json:"id"`   // provider aggregate identity
	} `json:"aggregate"` // SDK publication identity
	Revision    int64             `json:"revision"`    // published aggregate revision
	MessageID   string            `json:"messageId"`   // immutable SDK delivery identity
	Kind        string            `json:"kind"`        // complete, subscription_complete or held
	Completion  *NativeCompletion `json:"completion"`  // optional qualifying paid fact
	Adjustments []json.RawMessage `json:"adjustments"` // retained adverse provider observations
	Flags       []string          `json:"flags"`       // retained evidence restrictions
	Binding     json.RawMessage   `json:"binding"`     // public SDK recurring binding
	Observation json.RawMessage   `json:"observation"` // public subscription lifecycle observation
	Reason      string            `json:"reason"`      // SDK held-work explanation
}

// NativePaymentExpectation binds a receipt to immutable native purchase terms.
type NativePaymentExpectation struct {
	UserID                  int64       // authorized paying user
	Offer                   NativeOffer // purchased exact offer
	ExpectedMinorUnits      string      // exact plan price, before any tax added on top
	SDKIntentID             string      // retained initial SDK intent
	SDKBindingID            string      // retained recurring owner binding
	ProviderSubscriptionRef string      // pinned external recurring stream
	SimulatedCollection     bool        // explicit NOWPayments sandbox evaluation admits simulated collection
	// ProrationCredits admits a fact whose every adjustment is an approved proration
	// credit of its own transaction (NativeProrationCredits). Native storage sets it
	// only after tying the credited total to a granted upgrade whose old plan that
	// transaction paid for; such a credit refunds nothing of the period.
	ProrationCredits bool
}

// NativeValidatedCycle describes the financial effect requested from native storage.
type NativeValidatedCycle struct {
	CycleID                 string    // canonical scoped period identity
	TransactionRef          string    // unique external paid transaction
	SDKIntentID             string    // retained originating purchase
	BindingID               string    // stable SDK recurring binding
	ProviderSubscriptionRef string    // pinned external recurring stream
	StartsAt                time.Time // inclusive paid interval
	EndsAt                  time.Time // exclusive paid interval
	MinorUnits              string    // exact collected total
}

// NativeEvidenceReceipt confirms the original message identity after native SQL commit.
type NativeEvidenceReceipt struct {
	MessageID   string `json:"messageId"`  // original immutable SDK delivery
	BodyDigest  string `json:"bodyDigest"` // original canonical body digest
	Disposition string `json:"-"`          // committed effect or held custody
	UserID      int64  `json:"-"`          // payer for cache invalidation
}

// NativeEvidenceReceiver accepts authenticated bytes without taking provider mutation authority.
type NativeEvidenceReceiver interface {
	// Receive commits original bytes with a native effect or durable held work.
	// A returned error prevents ACK, including any conflicting retained message identity.
	Receive(context.Context, []byte, string, string) (NativeEvidenceReceipt, error)
}

// DecodeNativeEvidence verifies a detached digest and parses its outer identity.
// The HTTP owner supplies bounded bytes after service authentication. Unsupported
// schema revisions remain retainable as held receipts when their identity is valid.
func DecodeNativeEvidence(raw []byte, digest string, scope NativePaymentScope, producer string) (*NativeEvidenceEnvelope, error) {
	sum := sha256.Sum256(raw)
	if len(raw) == 0 || len(raw) > 2*1024*1024 || !nativeDigestPattern.MatchString(digest) || hex.EncodeToString(sum[:]) != digest {
		return nil, ErrNativeEvidenceInvalid
	}
	var message NativeEvidenceEnvelope
	if err := json.Unmarshal(raw, &message); err != nil {
		return nil, ErrNativeEvidenceInvalid
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(raw, &envelope) != nil {
		return nil, ErrNativeEvidenceInvalid
	}
	if _, present := envelope["bodyDigest"]; present {
		return nil, ErrNativeEvidenceInvalid
	}
	if message.Scope != scope || message.ProducerNamespace != producer || !nativeDigestPattern.MatchString(message.MessageID) ||
		message.Revision < 1 || message.Revision > 9007199254740991 || message.Aggregate.ID == "" || len(message.Aggregate.ID) > 256 ||
		(message.Aggregate.Type != "transaction" && message.Aggregate.Type != "subscription") {
		return nil, ErrNativeEvidenceInvalid
	}
	return &message, nil
}

// NativeSimulatedCollection reports whether a receipt proves only a sandbox-simulated collection.
// Such a receipt pays nothing, so it may grant only where the deployment explicitly opted in.
func NativeSimulatedCollection(source NativeEvidenceSource) bool {
	return strings.HasPrefix(source.APIProfile, nativeSimulatedCollectionProfile)
}

// NativeCollectionReview names why a granted receipt still needs an operator's look:
// "overpaid" when the buyer sent more than the quote, "underpaid_tolerated" when the
// shortfall stayed inside the configured tolerance, and "" for an exact collection.
// Neither case changes the granted quote; the surplus or shortfall is settled outside GetTok.
func NativeCollectionReview(source NativeEvidenceSource) string {
	switch {
	case strings.HasPrefix(source.APIProfile, nativeOverpaidCollectionProfile):
		return "overpaid"
	case strings.HasPrefix(source.APIProfile, nativeToleratedCollectionProfile):
		return "underpaid_tolerated"
	default:
		return ""
	}
}

// NativeCollectionMarker is the durable receipt reason of a granted collection an operator
// should look at: "collection_simulated", "collection_overpaid", "collection_underpaid_tolerated",
// or "" for an exact collection.
func NativeCollectionMarker(source NativeEvidenceSource) string {
	if NativeSimulatedCollection(source) {
		return "collection_simulated"
	}
	if review := NativeCollectionReview(source); review != "" {
		return "collection_" + review
	}
	return ""
}

// NativeUnfundedExpiry reports adverse evidence whose every retained fact says the provider
// collected nothing for the transaction, such as a crypto payment that expired unpaid. It may
// release an order that can no longer be paid; it never grants, clears or refunds anything.
func NativeUnfundedExpiry(message *NativeEvidenceEnvelope) bool {
	return message != nil && message.Completion == nil && len(message.Adjustments) == 0 &&
		slices.Contains(message.Flags, "pending_adverse") && slices.Contains(message.Flags, "unfunded_terminal")
}

// nativeCompletionFor applies the checks every paid profile shares: one version-one
// transaction completion without flags or adjustments, for this payer, intent and
// immutable offer, from an identified provider receipt. Profile rules stay with
// each validator; this only removes the duplicated envelope and identity checks.
// Approved proration credits are the only adjustments it admits, and only when the
// expectation asks for them.
func nativeCompletionFor(message *NativeEvidenceEnvelope, expected NativePaymentExpectation) (*NativeCompletion, bool) {
	if message == nil || message.EnvelopeVersion != 1 || message.SchemaVersion != 1 || message.Kind != "complete" ||
		message.Aggregate.Type != "transaction" || message.Completion == nil || message.Flags == nil || len(message.Flags) != 0 ||
		message.Adjustments == nil || (len(message.Adjustments) != 0 && (!expected.ProrationCredits || !NativeProrationCredits(message))) {
		return nil, false
	}
	fact := message.Completion
	if fact.Scope != message.Scope || fact.TransactionRef != message.Aggregate.ID || fact.FactID == "" ||
		fact.BuyerID != strconv.FormatInt(expected.UserID, 10) || fact.IntentID == "" ||
		(expected.SDKIntentID != "" && fact.IntentID != expected.SDKIntentID) || !sameNativeOffer(fact.Offer, expected.Offer) ||
		fact.Source.ReceiptID == "" || !nativeDigestPattern.MatchString(fact.Source.RepresentationDigest) ||
		fact.Source.DecoderVersion == "" || fact.Source.APIProfile == "" {
		return nil, false
	}
	// The payment host's simulation flag alone must never grant: GetTok keeps its own
	// explicit opt-in, valid only for the NOWPayments sandbox evaluation.
	if NativeSimulatedCollection(fact.Source) && (!expected.SimulatedCollection ||
		message.Scope.Environment != "sandbox" || message.Scope.Provider != "nowpayments") {
		return nil, false
	}
	return fact, true
}

// ValidateNativeCycle admits one recurring payment for the retained purchase terms.
// Missing, conflicting or adverse evidence remains held. A current subscription
// interval or floating-point tolerance cannot replace the paid commercial line.
//
// This first profile has one USD line without discounts, trials or proration.
// The line must buy exactly the plan price before tax (nativeLinePaysPrice), so a
// price with tax on top and a tax-inclusive price both qualify, while the cycle
// keeps the exact collected total. Webhook and recovered API evidence share this check.
// A line without a tax split is held as ErrNativeEvidenceSplitMissing unless its
// decoder predates the split (nativeSplitlessPaddleDecoders).
func ValidateNativeCycle(message *NativeEvidenceEnvelope, expected NativePaymentExpectation) (*NativeValidatedCycle, error) {
	fact, ok := nativeCompletionFor(message, expected)
	if !ok || expected.Offer.Profile != "monthly" {
		return nil, ErrNativeEvidenceHeld
	}
	if fact.SubscriptionBasisID == "" || (expected.SDKBindingID != "" && fact.SubscriptionBasisID != expected.SDKBindingID) ||
		fact.ProviderSubscriptionRef == "" || (expected.ProviderSubscriptionRef != "" && fact.ProviderSubscriptionRef != expected.ProviderSubscriptionRef) ||
		(fact.Classification != "initial" && fact.Classification != "renewal") ||
		(fact.Classification == "renewal" && expected.ProviderSubscriptionRef == "") {
		return nil, ErrNativeEvidenceHeld
	}
	if len(fact.Lines) != 1 || !nativeMoneyPattern.MatchString(expected.ExpectedMinorUnits) || expected.ExpectedMinorUnits == "0" ||
		fact.Total.Currency != "USD" || !nativeMoneyPattern.MatchString(fact.Total.MinorUnits) {
		return nil, ErrNativeEvidenceHeld
	}
	line := fact.Lines[0]
	if line.ProviderLineRef == "" || line.Quantity != 1 || line.BenefitSlotID != expected.Offer.Lines[0].BenefitSlotID ||
		line.Amount != fact.Total || line.Period == nil ||
		(fact.Source.Kind != "verified_webhook" && fact.Source.Kind != "authenticated_api") {
		return nil, ErrNativeEvidenceHeld
	}
	if line.Breakdown == nil && !nativeSplitlessPaddleDecoders[fact.Source.DecoderVersion] {
		return nil, ErrNativeEvidenceSplitMissing
	}
	if !nativeLinePaysPrice(line, expected.ExpectedMinorUnits, fact.Source.DecoderVersion) {
		return nil, ErrNativeEvidenceHeld
	}
	start, err := time.Parse(time.RFC3339Nano, line.Period.StartsAt)
	if err != nil {
		return nil, ErrNativeEvidenceHeld
	}
	end, err := time.Parse(time.RFC3339Nano, line.Period.EndsAt)
	if err != nil || end.Sub(start) < 27*24*time.Hour || end.Sub(start) > 32*24*time.Hour ||
		start.Nanosecond()%1000 != 0 || end.Nanosecond()%1000 != 0 {
		return nil, ErrNativeEvidenceHeld
	}
	// Excluding SDK namespace and aliases keeps one financial cycle identity when
	// credentials rotate or recovery republishes evidence through another configured host.
	identity, err := json.Marshal([]any{NativeFinancialScope(message.Scope), fact.ProviderSubscriptionRef, start.UTC().Format(time.RFC3339Nano), end.UTC().Format(time.RFC3339Nano)})
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(identity)
	return &NativeValidatedCycle{
		CycleID: hex.EncodeToString(hash[:]), TransactionRef: fact.TransactionRef, SDKIntentID: fact.IntentID,
		BindingID: fact.SubscriptionBasisID, ProviderSubscriptionRef: fact.ProviderSubscriptionRef, StartsAt: start.UTC(), EndsAt: end.UTC(), MinorUnits: fact.Total.MinorUnits,
	}, nil
}

// nativeLinePaysPrice reports whether one paid line bought exactly the plan price before tax.
// Paddle's subtotal is before discount and tax. With tax on top the subtotal is the price and
// the buyer pays it plus tax; with tax included the price is the paid total, subtotal plus tax.
// With a split, any discount, parts that do not add up to the paid total, or a line whose
// subtotal and total both miss the price fails. Amounts cannot tell a tax-inclusive plan price
// from a lower price with the same tax on top, which the exact total rule accepted too, so the
// pinned price must charge the plan price in USD with no USD override. Tax never adds
// allowance: a cycle grants the plan's fixed terms. A line without a split passes only from a
// decoder that predates it (nativeSplitlessPaddleDecoders) and keeps the exact total rule;
// ValidateNativeCycle reports the other splitless lines first, and this check fails closed.
func nativeLinePaysPrice(line NativeCompletionLine, price, decoder string) bool {
	split := line.Breakdown
	if split == nil {
		return nativeSplitlessPaddleDecoders[decoder] && line.Amount.MinorUnits == price
	}
	var units [2]uint64
	for i, part := range []NativeMoney{split.Subtotal, split.Tax} {
		if part.Currency != line.Amount.Currency || !nativeMoneyPattern.MatchString(part.MinorUnits) {
			return false
		}
		value, err := strconv.ParseUint(part.MinorUnits, 10, 64)
		if err != nil {
			return false
		}
		units[i] = value
	}
	// Both operands have at most 18 digits, so their sum cannot overflow.
	if split.Discount != (NativeMoney{Currency: line.Amount.Currency, MinorUnits: "0"}) ||
		strconv.FormatUint(units[0]+units[1], 10) != line.Amount.MinorUnits {
		return false
	}
	return split.Subtotal.MinorUnits == price || line.Amount.MinorUnits == price
}

// ValidateNativeOneTimeCycle checks an authenticated one-time completion against its retained native purchase.
// The one-time profile, admitted in sandbox and for production NOWPayments only, has no recurring stream,
// external price line or provider-reported paid period; a sandbox-simulated collection still never
// passes in production. The caller supplies the first committed qualifying receipt's time, or the
// already retained cycle start, and the start of the first period in the unbroken chain of advance
// renewals that ends there; a zero anchor means the period starts its own chain. A repeated receipt
// cannot move the interval: its identity belongs to the original local purchase and slot.
func ValidateNativeOneTimeCycle(message *NativeEvidenceEnvelope, expected NativePaymentExpectation, purchaseID string, acceptedAt, anchor time.Time) (*NativeValidatedCycle, error) {
	fact, ok := nativeCompletionFor(message, expected)
	if !ok || !nativeOneTimeScope(message.Scope) || expected.Offer.Profile != "one_time" || purchaseID == "" || acceptedAt.IsZero() {
		return nil, ErrNativeEvidenceHeld
	}
	if expected.SDKBindingID != "" || expected.ProviderSubscriptionRef != "" || fact.SubscriptionBasisID != "" || fact.ProviderSubscriptionRef != "" ||
		fact.Classification != "one_time" || fact.Lines == nil || len(fact.Lines) != 0 {
		return nil, ErrNativeEvidenceHeld
	}
	if expected.Offer.FixedQuote == nil || fact.Total != expected.Offer.FixedQuote.Amount || fact.Total.MinorUnits != expected.ExpectedMinorUnits ||
		fact.Source.Kind != "authenticated_api" {
		return nil, ErrNativeEvidenceHeld
	}
	start := acceptedAt.UTC().Truncate(time.Microsecond)
	end := nativePaidMonthAfter(anchor.UTC().Truncate(time.Microsecond), start)
	// Unlike a recurring provider stream, the native purchase and benefit slot are the only grant identity.
	identity, err := json.Marshal([]string{"one_time", NativeFinancialScope(message.Scope), purchaseID, expected.Offer.FixedQuote.BenefitSlotID})
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(identity)
	return &NativeValidatedCycle{
		CycleID: hex.EncodeToString(hash[:]), TransactionRef: fact.TransactionRef, SDKIntentID: fact.IntentID,
		StartsAt: start, EndsAt: end, MinorUnits: fact.Total.MinorUnits,
	}, nil
}

// nativePaidMonthAfter ends a one-time period one calendar month after start, keeping the UTC
// time of day and clamping to the last day of a shorter month. A period that continues a chain of
// advance renewals ends on the chain anchor's day when that falls later in the same month, so a
// chain that starts on January 31 runs to February 28, then March 31, instead of drifting to the
// 28th with every renewal. The anchor never shortens a period, and a zero anchor is ignored. An
// anchor whose monthly schedule does not land exactly on start is ignored too, because following
// it could stretch the period by almost a month: an anchor on January 31 and a start on March 1
// would end the period on April 30. The manual profile grants calendar months, not an elapsed
// thirty-day reset.
func nativePaidMonthAfter(anchor, start time.Time) time.Time {
	end := nativeAddPaidMonths(start, 1)
	if anchor.IsZero() || !anchor.Before(start) {
		return end
	}
	months := (end.Year()-anchor.Year())*12 + int(end.Month()) - int(anchor.Month())
	if !nativeAddPaidMonths(anchor, months-1).Equal(start) {
		return end
	}
	if aligned := nativeAddPaidMonths(anchor, months); aligned.After(end) {
		return aligned
	}
	return end
}

// nativeAddPaidMonths moves anchor by whole calendar months, keeping its UTC time of day and
// clamping its day to the target month's last day.
func nativeAddPaidMonths(anchor time.Time, months int) time.Time {
	month := anchor.Month() + time.Month(months)
	lastDay := time.Date(anchor.Year(), month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	return time.Date(anchor.Year(), month, min(anchor.Day(), lastDay), anchor.Hour(), anchor.Minute(), anchor.Second(), anchor.Nanosecond(), time.UTC)
}

// NativeFinancialScope identifies money independently from application aliases and SDK storage.
// Credential rotation cannot turn an existing provider transaction into another
// payable cycle. Merchant identity and environment remain separate financial owners.
func NativeFinancialScope(scope NativePaymentScope) string {
	encoded, _ := json.Marshal([]string{scope.Provider, scope.PaymentAccountID, scope.Environment})
	return string(encoded)
}

// sameNativeOffer compares the retained complete offer without consulting current catalog prices.
// Recurring orders require one external quantity-one line; manual orders require an exact local quote.
// The two profiles cannot substitute for one another, even if their displayed prices match.
// The plan rank is part of the snapshot: both sides lack it, or both carry the same valid rank.
func sameNativeOffer(actual, expected NativeOffer) bool {
	if actual.ApplicationID != expected.ApplicationID || actual.OfferID != expected.OfferID || actual.Version != expected.Version ||
		actual.PolicyVersion != expected.PolicyVersion || actual.Profile != expected.Profile || actual.Currency != "USD" ||
		actual.Currency != expected.Currency || actual.AllowZeroTotal || expected.AllowZeroTotal ||
		!sameNativePlanRank(actual.PlanRank, expected.PlanRank) {
		return false
	}
	if actual.Profile == "one_time" {
		return actual.FixedQuote != nil && expected.FixedQuote != nil && actual.Lines != nil && expected.Lines != nil &&
			len(actual.Lines) == 0 && len(expected.Lines) == 0 && *actual.FixedQuote == *expected.FixedQuote &&
			actual.FixedQuote.QuoteID != "" && actual.FixedQuote.BenefitSlotID != "" &&
			actual.FixedQuote.Amount.Currency == "USD" && nativeMoneyPattern.MatchString(actual.FixedQuote.Amount.MinorUnits) &&
			actual.FixedQuote.Amount.MinorUnits != "0"
	}
	return actual.Profile == "monthly" && actual.FixedQuote == nil && expected.FixedQuote == nil &&
		len(actual.Lines) == 1 && len(expected.Lines) == 1 && actual.Lines[0].Quantity == 1 &&
		actual.Lines[0].ProviderPriceRef != "" && actual.Lines[0].BenefitSlotID != "" && actual.Lines[0] == expected.Lines[0]
}

// sameNativePlanRank reports whether two offer snapshots agree on their optional plan rank. A rank
// outside the SDK's non-negative safe integer range never matches, so ValidNativeOfferScope, which
// compares an offer with itself, refuses such a catalog entry at startup.
func sameNativePlanRank(actual, expected *int64) bool {
	if actual == nil || expected == nil {
		return actual == nil && expected == nil
	}
	return *actual == *expected && *actual >= 0 && *actual <= nativeMaxPlanRank
}
