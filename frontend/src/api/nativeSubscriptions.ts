import { apiClient } from './client'

// nativeSubscriptions.ts presents the native recurring purchase owner through
// the existing authenticated portal client. Purchases and management retain
// caller-supplied request identities; network failure never replaces them with
// a new payable intent. The portal only displays committed or unknown state.
//
// Checkout navigation cannot issue allowance. Native payment evidence owns
// grant creation, and the current read remains usable after collection stops.
// Browser code receives no provider API keys or application inference secrets.
// All account selection comes from the authenticated browser session.
//
// A plan change sends only the target offer and a browser request key. The
// server derives Paddle billing from catalog plan ranks, so the browser never
// chooses whether a change is charged now or at the renewal. Plan change fields
// are optional on every view because an older server omits them.

// NativeOffer is the immutable public offer snapshot selected for a purchase.
export interface NativeOffer {
  id: string // Native catalog offer identity.
  profile?: 'monthly' | 'one_time' // Collection semantics; omitted by legacy catalogs.
  environment?: 'sandbox' | 'production' // Selling scope's environment; omitted by older servers.
  name: string // Purchased plan display name.
  currency: string // Quoted payment currency.
  amountMinor: string // Exact payment minor units.
  allowanceUsd: number // Native USD allowance display value.
  dailyLimitUsd?: number // Optional simultaneous daily restriction.
  weeklyLimitUsd?: number // Optional simultaneous weekly restriction.
  // planRank orders plans for a plan change: a higher rank is an upgrade, the
  // same or a lower rank is a downgrade. Catalogs and servers without ranks omit
  // it, and the server refuses a change when either plan has none.
  planRank?: number
}

// NativeOffers is the offer catalog read with the plan change switch.
export interface NativeOffers {
  enabled: boolean // New native purchases are accepted.
  offers: NativeOffer[] // Server catalog offers.
  planChanges?: boolean // Plan changes are open; omitted by servers without them.
}

// NativePlanChangeState is the server outcome of one plan change request:
// succeeded and rejected are final, while pending and unknown are retried with
// the same request key until they become final.
export type NativePlanChangeState = 'succeeded' | 'pending' | 'rejected' | 'unknown'

// NativePlanChangeBilling is how Paddle bills an accepted change: prorated_now
// charges the prorated difference at once, next_renewal bills the new price at
// the next renewal and nothing now.
export type NativePlanChangeBilling = 'prorated_now' | 'next_renewal'

// NativePlanChangeBlock is why the server refuses plan changes right now:
// renewal_too_close in the last 30 minutes before a renewal, past_due until the
// payment method is updated, unavailable once the subscription no longer renews
// or has no paid period, change_pending until Paddle confirms the previous
// change (at most three days), and downgrade_pending, which refuses only
// upgrades, while a downgrade is scheduled.
export type NativePlanChangeBlock =
  'renewal_too_close' | 'past_due' | 'unavailable' | 'change_pending' | 'downgrade_pending'

// NativePlanChangeRequest is the latest plan change request the server retains
// for the purchase, so an unknown result can be retried after a reload.
export interface NativePlanChangeRequest {
  requestKey: string // Browser request key of the change.
  offerId: string // Target catalog offer.
  state: NativePlanChangeState // Retained outcome.
  billing?: NativePlanChangeBilling // Billing of an accepted change.
}

// NativePlanChangeReason is why the server rejected a change. The block reasons
// repeat NativePlanChangeBlock; same_plan targets the plan already paid for,
// catalog_mismatch a plan that cannot follow the current one, conflict reuses a
// request key for another change and unavailable means the service cannot take
// changes now.
export type NativePlanChangeReason =
  NativePlanChangeBlock | 'same_plan' | 'catalog_mismatch' | 'conflict' | 'unavailable'

// NativePlanChangeView is the server answer to one plan change request.
export interface NativePlanChangeView {
  state: NativePlanChangeState // Final or retryable outcome.
  billing?: NativePlanChangeBilling // Billing of an accepted change.
  reason?: NativePlanChangeReason // Refusal reason of a rejected change.
}

// NativePurchaseGate says whether the allowance list lets the payer buy a native
// plan. The server refuses a purchase while any native paid grant is unexpired,
// so the cabinet offers one only after a successful list read shows none:
// open allows it, loading waits for the read, unknown follows a failed read and
// held means an unexpired native grant exists.
export type NativePurchaseGate = 'open' | 'loading' | 'unknown' | 'held'

// NativePurchaseView preserves committed purchase progress without claiming funding.
export interface NativePurchaseView {
  purchaseId: string // Native purchase identity.
  profile?: 'monthly' | 'one_time'
  environment?: 'sandbox' | 'production' // Environment the purchase was issued in; omitted by older servers.
  checkoutTransfer?: { address: string; asset: string; amount: string } | null
  paidUntil?: string | null
  renewalOpensAt?: string | null // Earliest advance payment of the next one-time period.
  renewal?: NativePurchaseView | null // Latest unpaid advance purchase of the next period.
  orderId: string // Existing native order identity.
  offerId: string // Original offer identity.
  requestKey?: string // Original payer-scoped browser intent for explicit recovery.
  planName: string // Original purchased plan display name.
  state: string // Native observed recurring lifecycle state.
  checkoutUrl?: string // Owner-validated checkout destination.
  cancellationEffectiveAt?: string // Confirmed period-end cancellation time.
  // currentOfferId and currentPlanName name the plan paid for now. An upgrade
  // moves them away from offerId and planName, which keep the original
  // purchase; servers without plan changes omit both.
  currentOfferId?: string // Offer paid for now.
  currentPlanName?: string // Display name of the plan paid for now.
  // pendingOfferId, pendingPlanName and pendingEffectiveAt describe a scheduled
  // downgrade once Paddle has confirmed it. They are null or absent when none is
  // scheduled; changing back to currentOfferId cancels the downgrade.
  pendingOfferId?: string | null // Offer that starts at the next renewal.
  pendingPlanName?: string | null // Display name of that offer.
  pendingEffectiveAt?: string | null // Renewal time when it starts.
  planChange?: NativePlanChangeRequest | null // Latest retained plan change request.
  planChangeBlocked?: NativePlanChangeBlock | null // Server reason refusing changes now.
}

// NativeManagementView reports one stable external management operation result.
export interface NativeManagementView {
  state: string // Succeeded, pending, rejected or unknown outcome.
  checkoutUrl?: string // Owner-validated payment update destination.
  effectiveAt?: string // Confirmed cancellation effective time.
}

// nativeOffers reads configured offers without creating an external operation.
export async function nativeOffers(signal: AbortSignal): Promise<NativeOffers> {
  const { data } = await apiClient.get('/subscriptions/native/offers', { signal })
  return data
}

// currentNativePurchase reads the session owner's retained recurring purchase.
export async function currentNativePurchase(
  signal: AbortSignal,
): Promise<NativePurchaseView | null> {
  const { data } = await apiClient.get('/subscriptions/native/current', { signal })
  return data
}

// purchaseNativeSubscription retries only the originally retained request key.
export async function purchaseNativeSubscription(
  offerId: string,
  requestKey: string,
  signal: AbortSignal,
): Promise<NativePurchaseView> {
  const { data } = await apiClient.post(
    '/subscriptions/native/purchase',
    { offerId, requestKey },
    { signal },
  )
  return data
}

// manageNativeSubscription dispatches one retained period-end or payment-update intent.
export async function manageNativeSubscription(
  action: 'cancel' | 'payment_update',
  requestKey: string,
  signal: AbortSignal,
): Promise<NativeManagementView> {
  const { data } = await apiClient.post(
    '/subscriptions/native/manage',
    { action, requestKey },
    { signal },
  )
  return data
}

// changeNativePlan asks the server to move the live purchase to offerId. The
// body carries only the offer and requestKey, never billing. Callers keep the
// same requestKey while the answer is pending, unknown or lost, so a retry
// returns the original change instead of charging again; a new change of mind
// needs a new key.
export async function changeNativePlan(
  offerId: string,
  requestKey: string,
  signal: AbortSignal,
): Promise<NativePlanChangeView> {
  const { data } = await apiClient.post(
    '/subscriptions/native/change-plan',
    { offerId, requestKey },
    { signal },
  )
  return data
}
