<template>
  <div
    ref="root"
    class="space-y-3 rounded-control"
    :class="upgradeIntent ? 'ring-2 ring-primary-500 ring-offset-2 dark:ring-offset-dark-800' : ''"
    data-testid="native-plans"
  >
    <p
      v-if="exhausted"
      class="rounded-control bg-amber-50 px-3 py-2 text-sm text-amber-800 dark:bg-amber-500/10 dark:text-amber-300"
      role="status"
      >{{ exhausted }}</p
    >
    <dl v-if="grant" class="grid gap-3 text-sm sm:grid-cols-3">
      <div>
        <dt class="text-xs text-gray-500 dark:text-dark-400">{{ t('currentPlan') }}</dt>
        <dd class="mt-1 font-medium">{{
          currentOffer ? `${currentOffer.name} · ${price(currentOffer)}` : grant.plan?.name
        }}</dd>
      </div>
      <div v-if="remaining">
        <dt class="text-xs text-gray-500 dark:text-dark-400">{{ t('left') }}</dt>
        <dd class="mt-1 font-medium tabular-nums">{{ remaining }}</dd>
      </div>
      <div>
        <dt class="text-xs text-gray-500 dark:text-dark-400">{{ t('renews') }}</dt>
        <dd class="mt-1 font-medium tabular-nums">{{
          formatDateTimeToMinute(grant.expires_at)
        }}</dd>
      </div>
    </dl>
    <div class="overflow-x-auto">
      <table class="w-full text-left text-sm">
        <thead class="text-xs text-gray-500 dark:text-dark-400">
          <tr>
            <th scope="col" class="py-2 pr-3 font-medium">{{ t('plan') }}</th>
            <th scope="col" class="py-2 pr-3 font-medium">{{ t('price') }}</th>
            <th scope="col" class="py-2 pr-3 font-medium">{{ t('allowance') }}</th>
            <th scope="col" class="py-2 pr-3 font-medium">{{ t('limits') }}</th>
            <th scope="col" class="py-2 font-medium"
              ><span class="sr-only">{{ t('action') }}</span></th
            >
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="offer in sorted"
            :key="offer.id"
            class="border-t border-gray-100 dark:border-dark-700"
            :aria-current="offer.id === currentOffer?.id ? 'true' : undefined"
          >
            <th scope="row" class="py-3 pr-3 font-medium">
              {{ offer.name }}
              <span v-if="offer.profile === 'one_time'" class="block text-xs font-normal">{{
                t('manualRenewal')
              }}</span>
              <span
                v-if="offer.id === currentOffer?.id && scheduledNote"
                class="block text-xs font-normal"
                >{{ scheduledNote }}</span
              >
            </th>
            <td class="py-3 pr-3 tabular-nums">{{ price(offer) }}</td>
            <td class="py-3 pr-3 tabular-nums">{{ usd(offer.allowanceUsd) }}</td>
            <td class="py-3 pr-3 tabular-nums">{{ limits(offer) }}</td>
            <td class="space-x-2 py-3 text-right">
              <span v-if="offer.id === currentOffer?.id" class="badge badge-success">{{
                t('current')
              }}</span>
              <button
                v-if="purchasable(offer)"
                class="btn btn-primary btn-sm"
                type="button"
                :disabled="busy"
                @click="emit('purchase', offer)"
                >{{ t(purchaseLabel(offer)) }}</button
              >
              <button
                v-else-if="offer.id === currentOffer?.id && pending"
                class="btn btn-secondary btn-sm"
                type="button"
                :disabled="!keepable"
                aria-describedby="native-plan-change-note"
                @click="ask(offer)"
                >{{ t('keep', { plan: offer.name }) }}</button
              >
              <span
                v-else-if="offer.id === pending?.offerId && holdsPlan"
                class="badge badge-gray"
                >{{ t('scheduled') }}</span
              >
              <button
                v-else-if="offer.id !== currentOffer?.id && holdsPlan"
                class="btn btn-secondary btn-sm"
                type="button"
                :disabled="!available(offer)"
                aria-describedby="native-plan-change-note"
                @click="ask(offer)"
                >{{ t(direction(offer)) }}</button
              >
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <p
      v-if="changeNote"
      id="native-plan-change-note"
      class="text-xs text-gray-600 dark:text-gray-400"
      >{{ changeNote }}</p
    >
    <button
      v-if="planChanges && waiting"
      class="btn btn-secondary btn-sm"
      type="button"
      :disabled="busy"
      @click="emit('retry')"
      >{{ t('retry') }}</button
    >
    <p v-if="resultNote" class="text-sm" role="status">{{ resultNote }}</p>
    <ConfirmDialog
      :show="!!confirming"
      :title="dialog.title"
      :message="dialog.message"
      :confirm-text="dialog.confirm"
      @confirm="confirmChange"
      @cancel="confirming = null"
    >
      <p v-if="confirming?.estimate" class="text-sm text-gray-600 dark:text-gray-400">{{
        confirming.estimate
      }}</p>
    </ConfirmDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import ConfirmDialog from '@/components/common/ConfirmDialog.vue'
import { formatDateTimeToMinute } from '@/utils/format'
import type {
  NativeOffer,
  NativePlanChangeBlock,
  NativePlanChangeView,
  NativePurchaseGate,
} from '@/api/nativeSubscriptions'
import type { UserSubscription } from '@/api/subscriptions.types'

// NativePlanTable.vue lists every native plan from the server catalog, the one
// source of plan names, prices and allowances, so the cabinet never repeats
// commercial values in code. Rows are ordered by exact price. The current paid
// plan is marked and summarized with the allowance left in its period.
//
// New buyers subscribe from the table, and a running one-paid-period purchase
// can pay its next period in advance from the one-paid-period rows once the
// server opens its renewal window. A payer with a live purchase or an
// unexpired paid period sees which plans are upgrades or downgrades. A note
// also explains a purchase blocked by a paid period that has not started or is
// on hold, or by a failed subscription list read. The exhausted-allowance link
// from the gateway opens this table with upgradeIntent, which highlights it;
// the parent asks for one scroll to it.
//
// Plan changes inside a paid period open only when the server enables them and
// the live recurring purchase renews by itself. Catalog plan ranks decide the
// direction: a higher rank than the plan paid for now is an upgrade, the same
// or a lower rank a downgrade, and prices stay display only because the server
// derives billing from the same ranks. A plan without a rank, a closed server
// switch or any other purchase keeps the actions disabled with the note that
// says how to switch today. Each change passes a confirm dialog that states
// when it takes effect and what is charged; the parent sends it and reports
// the server result back through changeResult.

const props = defineProps<{
  offers: NativeOffer[] // Server catalog offers.
  currentOfferId?: string // Offer the payer's live purchase is paid for now.
  grant?: UserSubscription | null // Active native paid grant, if any.
  canPurchase: boolean // A new purchase is allowed for this payer.
  onlyOneTime?: boolean // Advance renewal: only one-paid-period offers can be bought now.
  purchaseGate: NativePurchaseGate // What the allowance list says about a purchase.
  renewing?: boolean // The live purchase renews by itself at the period end.
  busy: boolean // Another native operation is running.
  upgradeIntent?: boolean // Opened from the exhausted-allowance upgrade link.
  scroll?: boolean // Scroll to the table when it mounts.
  planChanges?: boolean // The server accepts plan changes.
  changeBlocked?: NativePlanChangeBlock | null // Server reason refusing changes now.
  // pending is the confirmed scheduled downgrade of the live purchase. Its row
  // is marked instead of offered, and the current row offers to keep the plan
  // paid for now, which cancels the downgrade.
  pending?: { offerId: string; planName: string; effectiveAt?: string | null } | null
  // waiting is the target offer of a change without a final result. Every
  // change action stays disabled until the parent's retry resolves it.
  waiting?: string
  changeResult?: { offerId: string; view: NativePlanChangeView } | null // Latest server answer.
}>()

const emit = defineEmits<{
  purchase: [offer: NativeOffer] // Explicit new purchase of one offer.
  changePlan: [offer: NativeOffer] // Confirmed change of the live purchase to one offer.
  retry: [] // Repeat the unresolved change under its original request key.
  scrolled: [] // The requested scroll ran; later remounts should not repeat it.
}>()

const { t } = useI18n({
  useScope: 'local',
  messages: {
    en: {
      currentPlan: 'Current plan',
      left: 'Left this period',
      renews: 'Period ends',
      plan: 'Plan',
      price: 'Price',
      allowance: 'Allowance per period',
      limits: 'Daily / weekly limit',
      action: 'Action',
      current: 'Current plan',
      purchase: 'Subscribe',
      cryptoPurchase: 'Crypto (test)',
      cryptoPay: 'Pay with crypto',
      manualRenewal: 'Manual renewal, one paid period',
      upgrade: 'Upgrade',
      downgrade: 'Downgrade',
      change: 'Change plan',
      perMonth: '{price} / month',
      none: 'None',
      of: '{left} of {total}',
      exhaustedMonthly:
        'Your {plan} plan has used its allowance for this period. The period ends on {date}.',
      exhaustedDaily:
        'Your {plan} plan reached its daily limit. The plan usage below shows when it resets.',
      exhaustedWeekly:
        'Your {plan} plan reached its weekly limit. The plan usage below shows when it resets.',
      exhaustedDailyWeekly:
        'Your {plan} plan reached its daily and weekly limits. The plan usage below shows when they reset.',
      changeRenewing:
        'Changing plans during a paid period is not available yet. To switch, cancel the renewal; you can choose another plan after the period ends on {date}.',
      changeAfterPeriod: 'You can choose another plan after the current period ends on {date}.',
      changeSoon: 'Changing plans is not available yet.',
      changeHeld:
        'You have a paid period that has not started yet or is on hold. You can choose another plan after it ends.',
      listUnknown:
        'Your subscriptions could not be loaded, so plans cannot be bought right now. Reload the page to try again.',
      keep: 'Keep {plan}',
      scheduled: 'Scheduled',
      scheduledOn: 'Changes to {plan} at the renewal on {date}',
      scheduledNext: 'Changes to {plan} at the next renewal',
      retry: 'Retry plan change',
      changeOpen:
        'An upgrade starts now and charges the prorated price difference. A downgrade starts at the next renewal and charges nothing now.',
      changeUnresolved:
        'The change to {plan} has no final result yet. Retry it to get the result; the retry repeats the same request, so it is not charged twice. Other plan changes wait until then.',
      blockedRenewal:
        'Plans cannot be changed in the 30 minutes before the renewal. Try again after the plan renews.',
      blockedPastDue:
        'The renewal payment is overdue. Update the payment method before changing plans.',
      blockedChange:
        'Paddle has not confirmed your last plan change yet. Other plan changes wait until it does, which usually takes a few minutes.',
      blockedDowngrade:
        'Upgrades are unavailable while a downgrade is scheduled. Keep your current plan to cancel the downgrade first.',
      blockedOther: 'Plan changes are unavailable right now.',
      upgradeTitle: 'Upgrade to {plan}?',
      upgradeMessage:
        "{plan} replaces {current} now. Paddle charges the prorated price difference for the rest of this period now, and this period's allowance grows by the same share of the allowance difference. The billing date stays the same.",
      upgradeEstimate:
        "Estimate from GetTok's own prices: about {amount} before tax now and about {allowance} more allowance this period. Paddle calculates the exact amount.",
      upgradeConfirm: 'Upgrade now',
      downgradeTitle: 'Downgrade to {plan}?',
      downgradeMessage:
        '{plan} starts at the next renewal, which bills its lower price. Nothing is charged now, and {current} keeps its allowance until then.',
      downgradeConfirm: 'Downgrade at renewal',
      keepTitle: 'Keep {plan}?',
      keepMessage:
        'This cancels the scheduled change to {pending}. {plan} renews at its current price, and nothing is charged now.',
      keepConfirm: 'Cancel the downgrade',
      upgraded:
        "Paddle accepted the upgrade to {plan} and charges the prorated difference now. The plan and this period's allowance update once Paddle confirms that payment.",
      downgraded:
        'Paddle accepted the change to {plan}. It starts at the next renewal, and nothing is charged now.',
      kept: 'Paddle accepted keeping {plan}. The scheduled downgrade disappears here once Paddle confirms it.',
      accepted: 'Paddle accepted the change to {plan}.',
      changeRejected: 'The change to {plan} was not made. {reason}',
      keepRejected: 'The scheduled downgrade stays. {reason}',
      rejectedSame: 'That plan is already the current one.',
      rejectedCatalog: 'That plan is not available as a change right now.',
      rejectedConflict: 'It conflicts with another plan change. Refresh the status and try again.',
      rejectedUnavailable: 'Plan changes are unavailable right now. Try again later.',
      rejectedOther: 'Try again later or contact support.',
    },
    zh: {
      currentPlan: '当前套餐',
      left: '本周期剩余',
      renews: '周期结束',
      plan: '套餐',
      price: '价格',
      allowance: '每个周期额度',
      limits: '每日 / 每周限制',
      action: '操作',
      current: '当前套餐',
      purchase: '订阅',
      cryptoPurchase: '加密货币（测试）',
      cryptoPay: '使用加密货币支付',
      manualRenewal: '手动续订，单个付费周期',
      upgrade: '升级',
      downgrade: '降级',
      change: '更换套餐',
      perMonth: '{price} / 月',
      none: '无',
      of: '{left} / {total}',
      exhaustedMonthly: '你的 {plan} 套餐本周期额度已用完，本周期于 {date} 结束。',
      exhaustedDaily: '你的 {plan} 套餐已达到每日限制。下方的套餐用量显示重置时间。',
      exhaustedWeekly: '你的 {plan} 套餐已达到每周限制。下方的套餐用量显示重置时间。',
      exhaustedDailyWeekly: '你的 {plan} 套餐已达到每日和每周限制。下方的套餐用量显示重置时间。',
      changeRenewing:
        '暂不支持在付费周期内更换套餐。如需更换，请取消续订；本周期于 {date} 结束后即可选择其他套餐。',
      changeAfterPeriod: '当前周期于 {date} 结束后即可选择其他套餐。',
      changeSoon: '暂不支持更换套餐。',
      changeHeld: '你有一个尚未开始或已暂停的付费周期，该周期结束后即可选择其他套餐。',
      listUnknown: '无法加载你的订阅，暂时无法购买套餐。请刷新页面重试。',
      keep: '保留 {plan}',
      scheduled: '已计划',
      scheduledOn: '将于 {date} 续订时更换为 {plan}',
      scheduledNext: '将于下次续订时更换为 {plan}',
      retry: '重试更换套餐',
      changeOpen: '升级立即生效，并按比例收取差价。降级在下次续订时生效，现在不收费。',
      changeUnresolved:
        '更换为 {plan} 的请求尚无最终结果。请重试以获取结果；重试会重复同一请求，不会重复收费。在此之前无法进行其他套餐更换。',
      blockedRenewal: '续订前 30 分钟内无法更换套餐。请在套餐续订后重试。',
      blockedPastDue: '续订付款已逾期。请先更新付款方式，再更换套餐。',
      blockedChange:
        'Paddle 尚未确认你上一次的套餐更换。确认前无法进行其他套餐更换，通常只需几分钟。',
      blockedDowngrade: '已计划降级时无法升级。请先保留当前套餐以取消降级。',
      blockedOther: '暂时无法更换套餐。',
      upgradeTitle: '升级到 {plan}？',
      upgradeMessage:
        '{plan} 将立即替换 {current}。Paddle 现在按本周期剩余时间比例收取差价，本周期额度也按相同比例增加额度差。账单日期不变。',
      upgradeEstimate:
        '根据 GetTok 自身价格估算：现在约收取 {amount}（不含税），本周期约增加 {allowance} 额度。实际金额由 Paddle 计算。',
      upgradeConfirm: '立即升级',
      downgradeTitle: '降级到 {plan}？',
      downgradeMessage:
        '{plan} 将在下次续订时生效，并按其较低价格续订。现在不收费，在此之前 {current} 保留其额度。',
      downgradeConfirm: '续订时降级',
      keepTitle: '保留 {plan}？',
      keepMessage: '这将取消已计划的降级（{pending}）。{plan} 按当前价格续订，现在不收费。',
      keepConfirm: '取消降级',
      upgraded:
        'Paddle 已接受升级到 {plan}，现在收取按比例计算的差价。Paddle 确认该付款后，套餐和本周期额度才会更新。',
      downgraded: 'Paddle 已接受更换为 {plan}。它将在下次续订时生效，现在不收费。',
      kept: 'Paddle 已接受保留 {plan}。Paddle 确认后，已计划的降级将从此处消失。',
      accepted: 'Paddle 已接受更换为 {plan}。',
      changeRejected: '未能更换为 {plan}。{reason}',
      keepRejected: '已计划的降级保持不变。{reason}',
      rejectedSame: '该套餐已是当前套餐。',
      rejectedCatalog: '该套餐目前无法作为更换目标。',
      rejectedConflict: '该请求与另一个套餐更换冲突。请刷新状态后重试。',
      rejectedUnavailable: '暂时无法更换套餐，请稍后重试。',
      rejectedOther: '请稍后重试或联系客服。',
    },
  },
})

// blockedNotes and rejectedNotes name the message for each server reason. A
// reason this cabinet does not know falls back to blockedOther or
// rejectedOther instead of rendering a missing message key.
const blockedNotes: Partial<Record<string, string>> = {
  renewal_too_close: 'blockedRenewal',
  past_due: 'blockedPastDue',
  change_pending: 'blockedChange',
  downgrade_pending: 'blockedDowngrade',
}
const rejectedNotes: Partial<Record<string, string>> = {
  ...blockedNotes,
  same_plan: 'rejectedSame',
  catalog_mismatch: 'rejectedCatalog',
  conflict: 'rejectedConflict',
  unavailable: 'rejectedUnavailable',
}

// PlanConfirm is the change waiting in the confirm dialog. The upgrade
// estimate is computed once when the dialog opens.
interface PlanConfirm {
  offer: NativeOffer // Target offer of the change.
  kind: 'upgrade' | 'downgrade' | 'keep' // Direction stated in the dialog.
  estimate: string // Upgrade charge and allowance estimate; empty otherwise.
}

const root = ref<HTMLElement | null>(null)
// confirming is the change shown in the confirm dialog; null keeps the dialog closed.
const confirming = ref<PlanConfirm | null>(null)

// minor parses exact USD minor units; malformed values sort last and show the currency only.
function minor(offer: NativeOffer): bigint | null {
  return offer.currency === 'USD' && /^[0-9]{1,18}$/.test(offer.amountMinor)
    ? BigInt(offer.amountMinor)
    : null
}

const sorted = computed(() =>
  [...props.offers].sort((a, b) => {
    const left = minor(a)
    const right = minor(b)
    if (left === null || right === null)
      return Number(left === null) - Number(right === null) || a.name.localeCompare(b.name)
    return left === right ? a.name.localeCompare(b.name) : left < right ? -1 : 1
  }),
)
const currentOffer = computed(() =>
  props.currentOfferId
    ? props.offers.find((offer) => offer.id === props.currentOfferId)
    : undefined,
)
// purchaseLabel names an offer's purchase button; only a production one-time offer drops the test label.
function purchaseLabel(offer: NativeOffer): string {
  if (offer.profile !== 'one_time') return 'purchase'
  return offer.environment === 'production' ? 'cryptoPay' : 'cryptoPurchase'
}

// holdsPlan is true while the payer has a paid plan that a new purchase cannot replace.
const holdsPlan = computed(() => !!currentOffer.value || !!props.grant)
// changesOpen is true when the server accepts plan changes, the live recurring
// purchase renews by itself and the plan paid for now has a rank to compare
// with. Otherwise the change actions keep today's disabled state and copy.
const changesOpen = computed(
  () => !!props.planChanges && !!props.renewing && rank(currentOffer.value) !== undefined,
)
// keepable is true when the payer can cancel the scheduled downgrade now; the
// same block reasons apply as to a downgrade.
const keepable = computed(
  () => changesOpen.value && !props.busy && !props.waiting && !blocks('keep'),
)
// remaining reports the period allowance left on the paid grant, never below
// zero; it is empty when the grant has no period allowance to report.
const remaining = computed(() => {
  const grant = props.grant
  if (!grant?.monthly_limit_usd) return ''
  const left = Math.max(grant.monthly_limit_usd - (grant.monthly_usage_usd || 0), 0)
  return t('of', { left: usd(left), total: usd(grant.monthly_limit_usd) })
})
// exhausted states which windows of the grant are full. A full paid period
// blocks until the period ends. Full daily and weekly windows are only named:
// the plan usage card on this page shows when each resets, and the gateway
// refusal alone decides which of them refills last.
const exhausted = computed(() => {
  const grant = props.grant
  if (!grant) return ''
  const plan = currentOffer.value?.name ?? grant.plan?.name ?? ''
  const full = (limit: number | null, used: number) => !!limit && limit > 0 && used >= limit
  if (full(grant.monthly_limit_usd, grant.monthly_usage_usd))
    return t('exhaustedMonthly', { plan, date: formatDateTimeToMinute(grant.expires_at) })
  const daily = full(grant.daily_limit_usd, grant.daily_usage_usd)
  const weekly = full(grant.weekly_limit_usd, grant.weekly_usage_usd)
  if (daily && weekly) return t('exhaustedDailyWeekly', { plan })
  if (daily) return t('exhaustedDaily', { plan })
  if (weekly) return t('exhaustedWeekly', { plan })
  return ''
})
// scheduledNote tells the payer on the current row which plan starts at the
// renewal; it is empty while no downgrade is scheduled.
const scheduledNote = computed(() => {
  const pending = props.pending
  if (!pending) return ''
  return pending.effectiveAt
    ? t('scheduledOn', {
        plan: pending.planName,
        date: formatDateTimeToMinute(pending.effectiveAt),
      })
    : t('scheduledNext', { plan: pending.planName })
})
// purchasable is true for an offer the payer can buy now. During an advance
// renewal only one-paid-period offers can follow the running period.
function purchasable(offer: NativeOffer): boolean {
  return props.canPurchase && (!props.onlyOneTime || offer.profile === 'one_time')
}

// changeNote says why no purchase is offered and how a payer can move to another
// plan. With plan changes open it names an unresolved change first, then the
// server block reason, then what an upgrade and a downgrade charge. Otherwise a
// renewing purchase must be canceled first and any other paid period simply
// runs out. It stays empty while every plan can be bought or the list loads.
const changeNote = computed(() => {
  if (props.canPurchase && !props.onlyOneTime) return ''
  if (props.planChanges && props.waiting)
    return t('changeUnresolved', { plan: planName(props.waiting) })
  if (changesOpen.value) {
    const reason = props.changeBlocked
    return reason ? t(blockedNotes[reason] ?? 'blockedOther') : t('changeOpen')
  }
  const grant = props.grant
  if (grant) {
    const date = formatDateTimeToMinute(grant.expires_at)
    return t(props.renewing ? 'changeRenewing' : 'changeAfterPeriod', { date })
  }
  if (holdsPlan.value) return t('changeSoon')
  if (props.purchaseGate === 'held') return t('changeHeld')
  if (props.purchaseGate === 'unknown') return t('listUnknown')
  return ''
})

// resultNote reports the latest final server answer to a change. An accepted
// upgrade says the allowance follows Paddle's payment confirmation, because
// GetTok grants it from that payment evidence rather than from the answer.
// Pending and unknown answers stay with changeNote and the retry action.
const resultNote = computed(() => {
  const result = props.changeResult
  if (!result) return ''
  const { offerId, view } = result
  const plan = planName(offerId)
  if (view.state === 'rejected') {
    const reason = t(rejectedNotes[view.reason ?? ''] ?? 'rejectedOther')
    // A refused change back to the plan paid for now leaves the downgrade scheduled.
    return offerId === currentOffer.value?.id
      ? t('keepRejected', { reason })
      : t('changeRejected', { plan, reason })
  }
  if (view.state !== 'succeeded') return ''
  if (view.billing === 'prorated_now') return t('upgraded', { plan })
  if (view.billing !== 'next_renewal') return t('accepted', { plan })
  return t(offerId === currentOffer.value?.id ? 'kept' : 'downgraded', { plan })
})

// dialog holds the confirm dialog texts for the change waiting in it; the
// texts are empty while the dialog is closed.
const dialog = computed(() => {
  const change = confirming.value
  if (!change) return { title: '', message: '', confirm: '' }
  const values = {
    plan: change.offer.name,
    current: currentOffer.value?.name ?? '',
    pending: props.pending?.planName ?? '',
  }
  return {
    title: t(`${change.kind}Title`, values),
    message: t(`${change.kind}Message`, values),
    confirm: t(`${change.kind}Confirm`, values),
  }
})

// usd formats a display allowance in whole cents.
function usd(value: number): string {
  return `${value.toFixed(2)} USD`
}

// usdMinor formats exact USD minor units without floating-point conversion.
function usdMinor(amount: bigint): string {
  return `${amount / 100n}.${String(amount % 100n).padStart(2, '0')} USD`
}

// price formats an offer's exact USD price, monthly offers per month.
function price(offer: NativeOffer): string {
  const amount = minor(offer)
  if (amount === null) return offer.currency
  const text = usdMinor(amount)
  return offer.profile === 'one_time' ? text : t('perMonth', { price: text })
}

// limits shows the optional daily and weekly ceilings of an offer.
function limits(offer: NativeOffer): string {
  if (!offer.dailyLimitUsd && !offer.weeklyLimitUsd) return t('none')
  const daily = offer.dailyLimitUsd ? usd(offer.dailyLimitUsd) : '-'
  const weekly = offer.weeklyLimitUsd ? usd(offer.weeklyLimitUsd) : '-'
  return `${daily} / ${weekly}`
}

// planName names a catalog offer, or shows its identity when the catalog no
// longer lists it.
function planName(offerId: string): string {
  return props.offers.find((offer) => offer.id === offerId)?.name ?? offerId
}

// rank reads an offer's plan rank. Only a non-negative safe integer counts,
// the range the payment SDK accepts; anything else is treated as no rank.
function rank(offer: NativeOffer | undefined): number | undefined {
  const value = offer?.planRank
  return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0 ? value : undefined
}

// rankDirection compares an offer's rank with the plan paid for now: higher is
// an upgrade, the same or lower a downgrade, the rule the server bills by. It
// is undefined when either plan has no rank.
function rankDirection(offer: NativeOffer): 'upgrade' | 'downgrade' | undefined {
  const paid = rank(currentOffer.value)
  const target = rank(offer)
  if (paid === undefined || target === undefined) return undefined
  return target > paid ? 'upgrade' : 'downgrade'
}

// priceDirection compares exact prices with the current plan of the same
// profile; a monthly plan and a one-paid-period offer are not comparable by
// price. It only labels actions that stay disabled while plan changes are closed.
function priceDirection(offer: NativeOffer): 'upgrade' | 'downgrade' | 'change' {
  const plan = currentOffer.value
  const current = plan && plan.profile === offer.profile ? minor(plan) : null
  const target = minor(offer)
  if (current === null || target === null || current === target) return 'change'
  return target > current ? 'upgrade' : 'downgrade'
}

// direction labels a change action: by rank while plan changes are open, and
// by price otherwise so closed actions keep their existing labels.
function direction(offer: NativeOffer): 'upgrade' | 'downgrade' | 'change' {
  return (changesOpen.value && rankDirection(offer)) || priceDirection(offer)
}

// blocks reports whether the server's block reason refuses a change in this
// direction. A scheduled downgrade refuses only upgrades; any other reason,
// including one this cabinet does not know, refuses every change.
function blocks(kind: 'upgrade' | 'downgrade' | 'keep'): boolean {
  const reason = props.changeBlocked
  if (!reason) return false
  return reason !== 'downgrade_pending' || kind === 'upgrade'
}

// available returns the direction of a change the payer can ask for now, or
// undefined while it is unavailable. The target must be another ranked monthly
// plan that is not already scheduled, no other native operation may run or
// wait for a result, and the server block reason must allow the direction.
function available(offer: NativeOffer): 'upgrade' | 'downgrade' | undefined {
  const kind = rankDirection(offer)
  if (!kind || !changesOpen.value || props.busy || props.waiting) return undefined
  if (offer.profile === 'one_time' || offer.id === props.pending?.offerId) return undefined
  return blocks(kind) ? undefined : kind
}

// ask opens the confirm dialog for a change the payer can ask for now. The
// current row's action keeps the plan paid for now while a downgrade is
// scheduled. An upgrade gets its estimate when the dialog opens.
function ask(offer: NativeOffer) {
  const kind = offer.id === currentOffer.value?.id ? 'keep' : available(offer)
  if (!kind || (kind === 'keep' && !keepable.value)) return
  confirming.value = { offer, kind, estimate: kind === 'upgrade' ? estimate(offer) : '' }
}

// confirmChange closes the dialog and hands the confirmed change to the parent,
// which owns its request key and dispatch.
function confirmChange() {
  const change = confirming.value
  confirming.value = null
  if (change) emit('changePlan', change.offer)
}

// estimate approximates an upgrade from GetTok's own catalog: the price and
// allowance differences scaled by the share of the grant period still ahead.
// Paddle prorates to the minute against the price it holds and may add tax, so
// the dialog labels the result as an estimate; the transaction Paddle reports
// decides the charge and the allowance added. It is empty without a grant
// period, exact USD prices or a higher target price.
function estimate(offer: NativeOffer): string {
  const paid = currentOffer.value
  const grant = props.grant
  const from = paid ? minor(paid) : null
  const to = minor(offer)
  if (!paid || !grant || from === null || to === null || to <= from) return ''
  const start = Date.parse(grant.starts_at)
  const end = Date.parse(grant.expires_at)
  const ahead = end - Date.now()
  if (!(end > start) || !(ahead > 0)) return ''
  // A period that has not started yet counts as wholly ahead.
  const share = Math.min(ahead / (end - start), 1)
  // The prorated charge is rounded to whole cents, as a payment provider charges.
  const charge = BigInt(Math.round(Number(to - from) * share))
  const allowance = Math.max(offer.allowanceUsd - paid.allowanceUsd, 0) * share
  return t('upgradeEstimate', { amount: usdMinor(charge), allowance: usd(allowance) })
}

// The upgrade link lands on this table, which mounts only after the catalog
// loads. A refresh remounts it, so the parent asks for the scroll only once.
onMounted(() => {
  if (!props.scroll) return
  root.value?.scrollIntoView?.({ block: 'start', behavior: 'smooth' })
  emit('scrolled')
})
</script>
