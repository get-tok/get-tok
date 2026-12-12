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

// NativeOffer is the immutable public offer snapshot selected for a purchase.
export interface NativeOffer {
  id: string // Native catalog offer identity.
  profile?: 'monthly' | 'one_time' // Collection semantics; omitted by legacy catalogs.
  name: string // Purchased plan display name.
  currency: string // Quoted payment currency.
  amountMinor: string // Exact payment minor units.
  allowanceUsd: number // Native USD allowance display value.
  dailyLimitUsd?: number // Optional simultaneous daily restriction.
  weeklyLimitUsd?: number // Optional simultaneous weekly restriction.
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
}

// NativeManagementView reports one stable external management operation result.
export interface NativeManagementView {
  state: string // Succeeded, pending, rejected or unknown outcome.
  checkoutUrl?: string // Owner-validated payment update destination.
  effectiveAt?: string // Confirmed cancellation effective time.
}

// nativeOffers reads configured offers without creating an external operation.
export async function nativeOffers(
  signal: AbortSignal,
): Promise<{ enabled: boolean; offers: NativeOffer[] }> {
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
