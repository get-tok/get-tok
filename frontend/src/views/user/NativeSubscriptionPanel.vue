<template>
  <section
    v-if="enabled || purchase || error"
    class="card space-y-4 p-5"
    :aria-busy="loading || submitting"
  >
    <h2 class="text-lg font-semibold">{{ t('title') }}</h2>
    <p v-if="error" class="text-sm text-red-600 dark:text-red-400" role="alert">{{ error }}</p>
    <p v-if="loading" role="status">{{ t('loading') }}</p>
    <template v-if="purchase">
      <div class="flex flex-wrap items-center gap-3"
        ><strong>{{ purchase.currentPlanName || purchase.planName }}</strong
        ><span class="badge badge-gray">{{ stateLabel }}</span></div
      >
      <p v-if="purchase.profile === 'one_time'" class="text-sm">{{ t('manualRenewal') }}</p>
      <p v-if="purchase.paidUntil && purchase.profile === 'one_time'" class="text-sm">
        {{ t('paidUntil', { date: formatDateTime(purchase.paidUntil) }) }}
      </p>
      <p v-if="renewalNote" class="text-sm">{{ renewalNote }}</p>
      <p v-if="purchase.renewal" class="text-sm">{{
        t('nextPeriod', { state: stateText(purchase.renewal.state) })
      }}</p>
      <div v-if="transferInstruction" class="space-y-2 rounded-control border p-3 text-sm">
        <p class="font-semibold">{{ t(transferHeading[transferInstruction.kind]) }}</p>
        <p>{{ transferInstruction.amount }} {{ transferInstruction.asset }}</p>
        <p class="break-all">{{ transferInstruction.address }}</p>
        <p v-if="transferInstruction.kind !== 'synthetic'">{{
          t('transferRule', { minutes: quoteLockMinutes })
        }}</p>
      </div>
      <p v-if="purchase.cancellationEffectiveAt" class="text-sm">{{
        t('ends', { date: formatDateTime(purchase.cancellationEffectiveAt) })
      }}</p>
      <p v-if="statusNote" class="text-sm text-gray-600 dark:text-gray-400">{{ statusNote }}</p>
      <div class="flex flex-wrap gap-3">
        <button
          class="btn btn-secondary"
          type="button"
          :disabled="submitting || loading"
          @click="load"
          >{{ t('refresh') }}</button
        >
        <button
          v-if="canRecoverPurchase"
          class="btn btn-secondary"
          type="button"
          :disabled="submitting || loading"
          @click="recoverPurchase"
          >{{ t('recover') }}</button
        >
        <button
          v-if="
            purchase.profile !== 'one_time' &&
            ['active', 'past_due', 'cancel_scheduled'].includes(purchase.state)
          "
          class="btn btn-secondary"
          type="button"
          :disabled="submitting"
          @click="manage('payment_update')"
          >{{ t('payment') }}</button
        >
        <button
          v-if="purchase.profile !== 'one_time' && ['active', 'past_due'].includes(purchase.state)"
          class="btn btn-secondary"
          type="button"
          :disabled="submitting"
          @click="manage('cancel')"
          >{{ t('cancel') }}</button
        >
      </div>
    </template>
    <NativePlanTable
      v-if="offers.length"
      :offers="offers"
      :current-offer-id="liveOfferId"
      :grant="grant"
      :can-purchase="enabled && canPurchase"
      :only-one-time="renewalOpen"
      :purchase-gate="purchaseGate"
      :renewing="renewsItself"
      :busy="submitting"
      :upgrade-intent="upgradeIntent"
      :scroll="upgradeIntent && !scrolled"
      :plan-changes="planChanges"
      :change-blocked="purchase?.planChangeBlocked"
      :pending="pendingPlan"
      :waiting="planIntent?.offerId"
      :change-result="planResult"
      @purchase="purchaseOffer"
      @change-plan="(offer) => changePlan(offer.id)"
      @retry="retryPlanChange"
      @scrolled="scrolled = true"
    />
    <a
      v-if="checkoutUrl"
      class="btn btn-primary inline-flex"
      :href="checkoutUrl"
      target="_blank"
      rel="noopener noreferrer"
      >{{ t('continue') }}</a
    >
    <p class="text-sm text-gray-600 dark:text-gray-400">{{ t('authority') }}</p>
  </section>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useNow } from '@vueuse/core'
import { useAuthStore } from '@/stores/auth'
import { formatDateTime } from '@/utils/format'
import {
  changeNativePlan,
  currentNativePurchase,
  manageNativeSubscription,
  nativeOffers,
  purchaseNativeSubscription,
  type NativeOffer,
  type NativePlanChangeView,
  type NativePurchaseGate,
  type NativePurchaseView,
} from '@/api/nativeSubscriptions'
import type { UserSubscription } from '@/api/subscriptions.types'
import NativePlanTable from './NativePlanTable.vue'

// NativeSubscriptionPanel.vue adds recurring native purchases and management to
// the existing subscriptions portal. It displays observed payment states and
// links to owner-validated checkout; navigation never asserts payment success or
// replenishes the subscription quota shown by the surrounding native plan view.
//
// Each explicit purchase or management intent persists one account-scoped
// request key before dispatch. Failed or uncertain responses retain that key for
// recovery. Account switches invalidate pending reads and mutations, preventing
// an earlier account's checkout result from appearing in the new session.
// Local messages keep payment lifecycle labels distinct from allowance status.
// Accepted native observations notify the surrounding page to reread allowance
// independently; neither the event nor checkout navigation creates a grant.
//
// A plan change confirmed in the plan table gets one request key per intent,
// held in memory with its target offer. Pending, unknown and failed answers
// keep that key, and the only change offered until a final answer, or until
// the server stops waiting for it, is a retry of the same one; after a reload
// the server's retained planChange supplies the key again. An accepted upgrade grows the allowance only from Paddle's
// payment evidence, so the panel rereads the purchase and asks the page for a
// fresh allowance list instead of applying the answer itself.

// The parent supplies the active native grant from its allowance list, the
// purchase gate derived from that list and the upgrade intent of the
// exhausted-allowance link. Only an open gate offers a new purchase.
const props = defineProps<{
  grant?: UserSubscription | null // Active externally paid grant, if any.
  purchaseGate: NativePurchaseGate // Whether the allowance list allows a purchase.
  upgradeIntent?: boolean // Opened through the gateway upgrade link.
}>()

// Accepted observations belong to the current request controller. The parent
// refreshes its allowance list from the server when this signal is emitted.
const emit = defineEmits<{
  observed: [] // Accepted server observation.
}>()

const { t } = useI18n({
  useScope: 'local',
  messages: {
    en: {
      title: 'Agent Teams subscription',
      loading: 'Loading subscription…',
      ends: 'Cancellation takes effect on {date}.',
      pending:
        'Waiting for payment confirmation. Your allowance updates when payment is confirmed.',
      refresh: 'Refresh status',
      recover: 'Recover purchase',
      payment: 'Update payment method',
      cancel: 'Cancel renewal at period end',
      manualRenewal: 'Manual renewal — one paid period',
      paidUntil: 'Paid until {date}',
      renewNow:
        'You can pay for the next period now. It starts on {date}, when the current one ends.',
      renewFrom: 'You can pay for the next period from {date}.',
      nextPeriod: 'Payment for the next period: {state}',
      syntheticWarning: 'Synthetic test only — do not send funds.',
      sandboxWarning: 'Sandbox test only — do not send real funds.',
      productionTransfer:
        'Pay with USDT on the TRON network (TRC20) only. Other tokens or networks are not credited automatically.',
      transferRule:
        'Pay right away: send exactly this amount in one transfer, within about {minutes} minutes of starting the purchase. Once the quote expires, start a new purchase. A second transfer is not added to this payment.',
      expired: 'Expired',
      continue: 'Continue to secure payment',
      authority:
        'GetTok manages your subscription, paid periods and shared allowance. Returning from checkout does not confirm payment.',
      failed: 'The operation could not be confirmed. Retry the same action to recover its status.',
      unknown: 'The result is still unknown. Retry this action without starting another purchase.',
      active: 'Active',
      cancel_scheduled: 'Cancellation scheduled',
      past_due: 'Payment overdue',
      canceled: 'Canceled',
      held: 'Needs review',
      heldNote:
        'This payment needs a manual review before anything else happens, for example because a partial amount arrived or the provider reported a problem. Do not send more funds to the old payment address; contact support.',
      closedRequestNote:
        'This payment request is closed. Funds sent to it now are not credited automatically. You can start a new purchase; if you already sent funds, contact support.',
      pendingState: 'Pending payment',
      unknownState: 'Unknown',
      rejected: 'Not completed',
    },
    zh: {
      title: 'Agent Teams 订阅',
      loading: '正在加载订阅…',
      ends: '取消将于 {date} 生效。',
      pending: '正在等待付款确认。确认后将更新你的额度。',
      refresh: '刷新状态',
      recover: '恢复购买',
      payment: '更新付款方式',
      cancel: '在本付费周期结束时取消续订',
      manualRenewal: '手动续订 — 单个付费周期',
      paidUntil: '已付费至 {date}',
      renewNow: '现在即可支付下一个周期。它将于 {date} 当前周期结束时开始。',
      renewFrom: '你可以从 {date} 起支付下一个周期。',
      nextPeriod: '下一个周期的付款：{state}',
      syntheticWarning: '仅供模拟测试，请勿转账。',
      sandboxWarning: '仅供沙盒测试，请勿转入真实资金。',
      productionTransfer: '仅支持 TRON 网络（TRC20）上的 USDT。其他代币或网络的转账不会自动入账。',
      transferRule:
        '请立即付款：在发起购买后约 {minutes} 分钟内一次性转入上述准确金额。报价过期后需要重新购买。再次转账不会计入本次付款。',
      expired: '已过期',
      continue: '继续安全付款',
      authority: 'GetTok 管理订阅、付费周期和共享额度。返回此页面不代表付款成功。',
      failed: '无法确认操作结果。请重试同一操作以恢复状态。',
      unknown: '结果仍未知，请重试此操作，不要发起另一笔购买。',
      active: '生效中',
      cancel_scheduled: '已计划取消',
      past_due: '付款逾期',
      canceled: '已取消',
      held: '需要审核',
      heldNote:
        '该付款需要人工审核后才能继续处理，例如收到的金额不足或支付服务商报告了问题。请勿再向原付款地址转账，请联系客服。',
      closedRequestNote:
        '该付款请求已关闭，现在向它转账不会自动入账。你可以重新购买；如果你已经转账，请联系客服。',
      pendingState: '等待付款',
      unknownState: '未知',
      rejected: '未完成',
    },
  },
})
// Visible data and cancellation belong to the currently authenticated account.
const auth = useAuthStore()
const offers = ref<NativeOffer[]>([])
const purchase = ref<NativePurchaseView | null>(null)
const enabled = ref(false)
const loading = ref(false)
const submitting = ref(false)
const error = ref('')
const managementUrl = ref('')
// planChanges mirrors the server's plan change switch from the latest offers read.
const planChanges = ref(false)
// planIntent is the latest confirmed plan change of the signed-in account
// without a final answer: its target offer and the request key every retry
// repeats. It is set before dispatch, survives refreshes and failed requests,
// and is cleared by a final answer for its key, by the server no longer
// waiting for it, or by an account switch.
const planIntent = ref<{ offerId: string; requestKey: string } | null>(null)
// planResult is the latest server answer to a change, which the plan table
// explains; a refresh clears it.
const planResult = ref<{ offerId: string; view: NativePlanChangeView } | null>(null)
let controller: AbortController | undefined
let disposed = false
// The upgrade link scrolls to the plan table once per page visit, not on every refresh.
const scrolled = ref(false)
// now is the browser clock, resampled every 30 seconds, so an open panel offers the renewal
// once its window starts without a reload. The interval stops when the component unmounts.
const now = useNow({ interval: 30_000 })
// renewalOpen allows paying for the next one-time period in advance; the server starts it
// where the running period ends, so paying early never shortens the current one.
const renewalOpen = computed(() => {
  const retained = purchase.value
  const opens = retained?.renewalOpensAt ? Date.parse(retained.renewalOpensAt) : Number.NaN
  return (
    retained?.profile === 'one_time' && retained.state === 'active' && opens <= now.value.getTime()
  )
})
// payable is the purchase whose payment the panel follows: the latest unpaid advance renewal of
// the running period, or the purchase itself.
const payable = computed(() => purchase.value?.renewal ?? purchase.value)
// liveRenewal is an advance renewal that can still be paid or waits for review; it occupies the payer.
const liveRenewal = computed(() => {
  const renewal = purchase.value?.renewal
  return !!renewal && ['pending', 'unknown', 'held'].includes(renewal.state)
})
// canPurchase allows a new purchase only through an open purchase gate, with no
// visible paid grant and no live purchase. The one exception is the advance
// renewal the server reports for a running one-time period: that period's grant
// keeps running until the paid next period starts where it ends.
const canPurchase = computed(
  () =>
    renewalOpen.value ||
    (props.purchaseGate === 'open' &&
      !props.grant &&
      (!purchase.value ||
        (['canceled', 'rejected', 'expired'].includes(purchase.value.state) &&
          !liveRenewal.value))),
)
// purchasableOffers limits an advance renewal to one-time offers, the only kind it can follow.
const purchasableOffers = computed(() =>
  renewalOpen.value ? offers.value.filter((offer) => offer.profile === 'one_time') : offers.value,
)
// liveOfferId is the paid plan the payer holds. Unpaid and ended purchases hold
// none. A canceled purchase still holds its plan while its paid grant runs: the
// server admits no other purchase until that grant expires, so it is the same one.
// After an upgrade the plan paid for now differs from the original offer, so the
// server's currentOfferId wins when it reports one.
const liveOfferId = computed(() => {
  const state = purchase.value?.state ?? ''
  const live =
    ['active', 'past_due', 'cancel_scheduled'].includes(state) ||
    (state === 'canceled' && !!props.grant)
  return live ? purchase.value?.currentOfferId || purchase.value?.offerId : undefined
})
// pendingPlan is the confirmed scheduled downgrade of the live purchase that the
// plan table shows on the current row; it is null while none is scheduled.
const pendingPlan = computed(() => {
  const retained = purchase.value
  if (!liveOfferId.value || !retained?.pendingOfferId) return null
  return {
    offerId: retained.pendingOfferId,
    planName: retained.pendingPlanName || retained.pendingOfferId,
    effectiveAt: retained.pendingEffectiveAt,
  }
})
// renewsItself is true while the live recurring purchase will bill the next period.
const renewsItself = computed(
  () =>
    purchase.value?.profile !== 'one_time' &&
    ['active', 'past_due'].includes(purchase.value?.state ?? ''),
)
// renewalNote tells the payer of a running one-time period when the next one can be paid.
const renewalNote = computed(() => {
  const retained = purchase.value
  if (retained?.profile !== 'one_time' || retained.state !== 'active') return ''
  if (renewalOpen.value && retained.paidUntil)
    return t('renewNow', { date: formatDateTime(retained.paidUntil) })
  if (retained.renewalOpensAt && !renewalOpen.value)
    return t('renewFrom', { date: formatDateTime(retained.renewalOpensAt) })
  return ''
})
// canRecoverPurchase is true while the followed purchase awaits payment and the
// server returned a request key that recovery can repeat.
const canRecoverPurchase = computed(() => {
  const retained = payable.value
  return (
    !!retained &&
    ['pending', 'unknown'].includes(retained.state) &&
    retainedKey(retained.requestKey)
  )
})
// retainedKey reports whether a request key returned by the server has the
// length the server accepts, so a malformed one is never repeated.
function retainedKey(key: unknown): key is string {
  return typeof key === 'string' && key.length >= 16 && key.length <= 128
}
// statusNote explains an unsettled purchase; a held one-time payment must not read as still payable.
// An unpaid one-time request reaches expired when the provider expired it with nothing received or when
// an operator released it, possibly after a refund, so its note claims neither and points to support.
const statusNote = computed(() => {
  const retained = payable.value
  if (retained?.profile === 'one_time' && retained.state === 'expired' && !retained.paidUntil)
    return t('closedRequestNote')
  if (!retained || !['pending', 'unknown', 'held'].includes(retained.state)) return ''
  return t(retained.state === 'held' && retained.profile === 'one_time' ? 'heldNote' : 'pending')
})
// stateText names a purchase state without reusing the separate allowance labels.
function stateText(state: string): string {
  return t(state === 'pending' ? 'pendingState' : state === 'unknown' ? 'unknownState' : state)
}
const stateLabel = computed(() => stateText(purchase.value?.state ?? 'unknown'))
// quoteLockMinutes is the fixed-rate window NOWPayments documents. The payment's real
// lifetime is set by the provider (sandbox payments expired after about 20 minutes, and
// production is not verified), so the panel calls it approximate and asks the payer to pay
// at once. A later deposit to the same address is a separate re-deposit, so the payer is told
// to send the whole amount in one transfer and to start a new purchase after the quote expires.
const quoteLockMinutes = 10
// transferHeading maps each transfer kind to the line above its amount: a synthetic fixture and a
// sandbox address warn that no real funds belong there, a production address names the only accepted asset.
const transferHeading = {
  synthetic: 'syntheticWarning',
  sandbox: 'sandboxWarning',
  production: 'productionTransfer',
} as const
// transferInstruction shows a retained direct-transfer request. The server admits a
// synthetic fixture destination, or a checksum-verified TRON address for the NOWPayments
// sandbox evaluation or production profile. Only a purchase the server reports as issued
// in production drops the sandbox warning; a missing environment keeps it, so a sandbox
// address is never shown as payable with real funds.
const transferInstruction = computed(() => {
  const retained = payable.value
  const transfer = retained?.checkoutTransfer
  if (
    retained?.profile !== 'one_time' ||
    !['pending', 'unknown'].includes(retained.state) ||
    !transfer ||
    transfer.asset !== 'usdttrc20' ||
    !/^(0|[1-9][0-9]{0,17})(\.[0-9]{1,18})?$/.test(transfer.amount) ||
    !/[1-9]/.test(transfer.amount)
  )
    return null
  const synthetic = /^synthetic[A-Za-z0-9]{1,247}$/.test(transfer.address)
  if (!synthetic && !/^T[1-9A-HJ-NP-Za-km-z]{33}$/.test(transfer.address)) return null
  const kind: keyof typeof transferHeading = synthetic
    ? 'synthetic'
    : retained.environment === 'production'
      ? 'production'
      : 'sandbox'
  return { ...transfer, kind }
})
const checkoutUrl = computed(() => {
  if (purchase.value?.profile === 'one_time') return ''
  // A retained checkout link only applies while that purchase still awaits payment.
  const payable = ['pending', 'unknown'].includes(purchase.value?.state ?? '')
  const value = managementUrl.value || (payable ? purchase.value?.checkoutUrl : '')
  if (!value) return ''
  try {
    const url = new URL(value)
    if (url.username || url.password) return ''
    if (
      url.protocol === 'https:' ||
      (url.origin === window.location.origin && url.hostname === '127.0.0.1')
    )
      return url.href
  } catch {
    /* Invalid destinations remain unavailable navigation. */
  }
  return ''
})

// requestKey persists one account-scoped operation before any dispatch.
function requestKey(kind: string, scope: string): string {
  const storage = `native-subscription:${auth.user?.id}:${kind}:${scope}`
  const previous = localStorage.getItem(storage)
  if (previous) return previous
  const value = crypto.randomUUID()
  localStorage.setItem(storage, value)
  return value
}

// load refreshes catalog and purchase observations for the authenticated account.
// A new controller aborts the previous observation and clears obsolete navigation
// before issuing both reads, so one account cannot inherit another account's
// checkout. Only a live current request may publish its result and signal an
// independent allowance refresh. Missing optional routes leave ordinary
// subscriptions available; other current failures remain visible to the user.
// The unresolved plan change stays across a refresh and is reconciled with the
// server's retained one after the reads.
async function load() {
  controller?.abort()
  const current = new AbortController()
  controller = current
  offers.value = []
  purchase.value = null
  enabled.value = false
  planChanges.value = false
  planResult.value = null
  managementUrl.value = ''
  error.value = ''
  loading.value = true
  submitting.value = false
  try {
    const [catalog, retained] = await Promise.all([
      nativeOffers(current.signal),
      currentNativePurchase(current.signal),
    ])
    if (disposed || current.signal.aborted) return
    offers.value = catalog.offers
    enabled.value = catalog.enabled
    planChanges.value = catalog.planChanges === true
    purchase.value = retained
    followPlanChange(retained)
    emit('observed')
  } catch (cause) {
    // Disabled installations may omit this optional route while their ordinary
    // subscription portal remains usable without native payment configuration.
    const status =
      cause && typeof cause === 'object' && 'status' in cause ? cause.status : undefined
    if (!disposed && !current.signal.aborted && status !== 404) error.value = t('failed')
  } finally {
    if (controller === current) loading.value = false
  }
}

// purchaseOffer dispatches one payable request under its retained account-scoped
// identity. It captures the current controller before calling the owner and keeps
// that controller as the publication boundary when the result returns. A failed
// or uncertain request retains the original key for recovery, including after a
// browser restart. Accepted current results update the purchase and notify the
// allowance view to read its own server state; stale account results publish
// neither. Only a terminal earlier purchase permits a later distinct scope.
async function purchaseOffer(offer: NativeOffer) {
  const current = controller
  if (!current || current.signal.aborted || submitting.value || !canPurchase.value) return
  if (!purchasableOffers.value.some((item) => item.id === offer.id)) return
  submitting.value = true
  error.value = ''
  try {
    // A renewal attempt after an abandoned one is scoped by that renewal, so it gets a new key.
    const renewing = renewalOpen.value ? purchase.value : null
    const key = requestKey('purchase', `${payable.value?.purchaseId ?? 'first'}:${offer.id}`)
    const result = await purchaseNativeSubscription(offer.id, key, current.signal)
    if (!disposed && !current.signal.aborted) {
      purchase.value = renewing ? { ...renewing, renewalOpensAt: null, renewal: result } : result
      emit('observed')
    }
  } catch {
    if (!disposed && !current.signal.aborted) error.value = t('failed')
  } finally {
    if (controller === current) submitting.value = false
  }
}

// recoverPurchase repeats the original request identity returned by the purchase
// owner. The action requires a retained recoverable purchase and a live
// controller; browser storage loss cannot create a replacement intent. A result
// updates the view only while the same purchase object still belongs to that
// controller, keeping late recovery from replacing a newer observation. Accepted
// results request an independent allowance read, while failures leave the
// original purchase available for another explicit recovery.
async function recoverPurchase() {
  const current = controller
  const outer = purchase.value
  const retained = payable.value
  if (
    !current ||
    !retained ||
    !retained.requestKey ||
    !canRecoverPurchase.value ||
    current.signal.aborted ||
    submitting.value
  )
    return
  submitting.value = true
  error.value = ''
  try {
    const result = await purchaseNativeSubscription(
      retained.offerId,
      retained.requestKey,
      current.signal,
    )
    if (!disposed && !current.signal.aborted && purchase.value === outer) {
      // A recovered renewal stays attached to the running period until it is paid.
      purchase.value =
        outer && outer !== retained && result.state !== 'active'
          ? { ...outer, renewal: result }
          : result
      emit('observed')
    }
  } catch {
    if (!disposed && !current.signal.aborted) error.value = t('failed')
  } finally {
    if (controller === current) submitting.value = false
  }
}

// manage dispatches cancellation or payment-update work under its retained
// operation key. Unknown or failed outcomes keep that key so the next explicit
// action recovers the same external operation. The captured purchase and
// controller must still match before a response may publish a navigation URL;
// a successful payment-update result permits a later distinct user intent. A
// final current purchase read updates the lifecycle display and signals the
// independent allowance view, with stale responses discarded.
async function manage(action: 'cancel' | 'payment_update') {
  const current = controller
  const retained = purchase.value
  if (
    !current ||
    !retained ||
    retained.profile === 'one_time' ||
    current.signal.aborted ||
    submitting.value
  )
    return
  submitting.value = true
  error.value = ''
  try {
    const key = requestKey(action, retained.purchaseId)
    const result = await manageNativeSubscription(action, key, current.signal)
    if (disposed || current.signal.aborted || purchase.value !== retained) return
    if (result.state === 'unknown' || result.state === 'pending') error.value = t('unknown')
    managementUrl.value = result.checkoutUrl ?? ''
    if (result.state === 'succeeded' && action === 'payment_update')
      localStorage.removeItem(
        `native-subscription:${auth.user?.id}:${action}:${retained.purchaseId}`,
      )
    const latest = await currentNativePurchase(current.signal)
    if (!disposed && !current.signal.aborted) {
      purchase.value = latest
      emit('observed')
    }
  } catch {
    if (!disposed && !current.signal.aborted) error.value = t('failed')
  } finally {
    if (controller === current) submitting.value = false
  }
}

// followPlanChange reconciles the unresolved plan change with the latest one
// the server retains. A pending or unknown one becomes the intent to retry
// with its original key, which also resumes it after a reload, but only while
// the server still waits for it (change_pending); one with a malformed key is
// ignored rather than repeated. Once the server stops waiting, its retries no
// longer reach the payment host and it no longer blocks a new change, so like
// a final one it clears the intent with the same key. An intent the server
// does not report, such as one whose request failed in transit, stays for its
// retry.
function followPlanChange(view: NativePurchaseView | null) {
  const latest = view?.planChange
  if (!latest) return
  const open = latest.state === 'pending' || latest.state === 'unknown'
  if (open && view?.planChangeBlocked === 'change_pending') {
    if (retainedKey(latest.requestKey) && latest.offerId)
      planIntent.value = { offerId: latest.offerId, requestKey: latest.requestKey }
  } else if (planIntent.value?.requestKey === latest.requestKey) {
    planIntent.value = null
  }
}

// changePlan sends one confirmed plan change of the live purchase under the
// request key of its intent. While an earlier change has no final answer, only
// that change can be sent again, with its key; any other target starts a new
// intent with a new key. Billing is never sent: the server derives it from
// the plan ranks.
//
// The intent is stored before dispatch, so a lost response, a failure or a
// refresh keeps its key for the retry, and only a succeeded or rejected answer
// clears it. Answers publish only through the controller and purchase captured
// at dispatch. The purchase is then reread and the page asked to reread its
// allowance list, because an upgrade's allowance arrives with Paddle's payment
// evidence, not with this answer. A failed reread after an answer leaves the
// answer on screen rather than asking for a retry of a finished change.
async function changePlan(offerId: string) {
  const current = controller
  const retained = purchase.value
  const waiting = planIntent.value
  if (
    !current ||
    current.signal.aborted ||
    !retained ||
    !planChanges.value ||
    submitting.value ||
    (waiting && waiting.offerId !== offerId)
  )
    return
  const intent = waiting ?? { offerId, requestKey: crypto.randomUUID() }
  // The key is kept before dispatch, so a lost answer or failure leaves it for the retry.
  planIntent.value = intent
  planResult.value = null
  submitting.value = true
  error.value = ''
  let answered = false
  try {
    const view = await changeNativePlan(offerId, intent.requestKey, current.signal)
    if (disposed || current.signal.aborted || purchase.value !== retained) return
    answered = true
    if ((view.state === 'succeeded' || view.state === 'rejected') && planIntent.value === intent)
      planIntent.value = null
    planResult.value = { offerId, view }
    const latest = await currentNativePurchase(current.signal)
    if (!disposed && !current.signal.aborted) {
      purchase.value = latest
      followPlanChange(latest)
      emit('observed')
    }
  } catch {
    // Once answered, only the reread failed: the answer stays and no retry is suggested.
    if (!answered && !disposed && !current.signal.aborted) error.value = t('failed')
  } finally {
    if (controller === current) submitting.value = false
  }
}

// retryPlanChange repeats the unresolved plan change under its original key.
function retryPlanChange() {
  const waiting = planIntent.value
  if (waiting) void changePlan(waiting.offerId)
}

// Identity replacement invalidates every pending response from the old account
// and forgets its unresolved plan change; the new account's own retained change
// arrives with its current read.
watch(
  () => auth.user?.id,
  () => {
    planIntent.value = null
    void load()
  },
  { immediate: true },
)
// Disposal prevents delayed mutations from publishing checkout navigation.
onBeforeUnmount(() => {
  disposed = true
  controller?.abort()
})
</script>
