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
                >{{ t(offer.profile === 'one_time' ? 'cryptoPurchase' : 'purchase') }}</button
              >
              <button
                v-else-if="offer.id !== currentOffer?.id && holdsPlan"
                class="btn btn-secondary btn-sm"
                type="button"
                disabled
                aria-describedby="native-plan-change-note"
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
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatDateTimeToMinute } from '@/utils/format'
import type { NativeOffer, NativePurchaseGate } from '@/api/nativeSubscriptions'
import type { UserSubscription } from '@/api/subscriptions.types'

// NativePlanTable.vue lists every native plan from the server catalog, the one
// source of plan names, prices and allowances, so the cabinet never repeats
// commercial values in code. Rows are ordered by exact price. The current paid
// plan is marked and summarized with the allowance left in its period.
//
// New buyers subscribe from the table, and a running one-paid-period purchase
// can pay its next period in advance from the one-paid-period rows once the
// server opens its renewal window. A payer with a live purchase or an
// unexpired paid period sees which plans are upgrades or downgrades; changing
// plans inside a paid period is not available yet, so those actions stay
// disabled and a note says how to switch. A note also explains a purchase
// blocked by a paid period that has not started or is on hold, or by a failed
// subscription list read. The exhausted-allowance link from the
// gateway opens this table with upgradeIntent, which highlights it; the parent
// asks for one scroll to it.

const props = defineProps<{
  offers: NativeOffer[] // Server catalog offers.
  currentOfferId?: string // Offer of the payer's live purchase.
  grant?: UserSubscription | null // Active native paid grant, if any.
  canPurchase: boolean // A new purchase is allowed for this payer.
  onlyOneTime?: boolean // Advance renewal: only one-paid-period offers can be bought now.
  purchaseGate: NativePurchaseGate // What the allowance list says about a purchase.
  renewing?: boolean // The live purchase renews by itself at the period end.
  busy: boolean // Another native operation is running.
  upgradeIntent?: boolean // Opened from the exhausted-allowance upgrade link.
  scroll?: boolean // Scroll to the table when it mounts.
}>()

const emit = defineEmits<{
  purchase: [offer: NativeOffer] // Explicit new purchase of one offer.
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
    },
  },
})

const root = ref<HTMLElement | null>(null)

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
// holdsPlan is true while the payer has a paid plan that a new purchase cannot replace.
const holdsPlan = computed(() => !!currentOffer.value || !!props.grant)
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
// purchasable is true for an offer the payer can buy now. During an advance
// renewal only one-paid-period offers can follow the running period.
function purchasable(offer: NativeOffer): boolean {
  return props.canPurchase && (!props.onlyOneTime || offer.profile === 'one_time')
}

// changeNote says why no purchase is offered and how a payer can move to another
// plan today: a renewing purchase must be canceled first, any other paid period
// simply runs out. It stays empty while every plan can be bought or the list loads.
const changeNote = computed(() => {
  if (props.canPurchase && !props.onlyOneTime) return ''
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

// usd formats a display allowance in whole cents.
function usd(value: number): string {
  return `${value.toFixed(2)} USD`
}

// price formats exact USD minor units without floating-point conversion.
function price(offer: NativeOffer): string {
  const amount = minor(offer)
  if (amount === null) return offer.currency
  const text = `${amount / 100n}.${String(amount % 100n).padStart(2, '0')} USD`
  return offer.profile === 'one_time' ? text : t('perMonth', { price: text })
}

// limits shows the optional daily and weekly ceilings of an offer.
function limits(offer: NativeOffer): string {
  if (!offer.dailyLimitUsd && !offer.weeklyLimitUsd) return t('none')
  const daily = offer.dailyLimitUsd ? usd(offer.dailyLimitUsd) : '-'
  const weekly = offer.weeklyLimitUsd ? usd(offer.weeklyLimitUsd) : '-'
  return `${daily} / ${weekly}`
}

// direction compares exact prices with the current plan of the same profile;
// a monthly plan and a one-paid-period offer are not comparable by price.
function direction(offer: NativeOffer): 'upgrade' | 'downgrade' | 'change' {
  const plan = currentOffer.value
  const current = plan && plan.profile === offer.profile ? minor(plan) : null
  const target = minor(offer)
  if (current === null || target === null || current === target) return 'change'
  return target > current ? 'upgrade' : 'downgrade'
}

// The upgrade link lands on this table, which mounts only after the catalog
// loads. A refresh remounts it, so the parent asks for the scroll only once.
onMounted(() => {
  if (!props.scroll) return
  root.value?.scrollIntoView?.({ block: 'start', behavior: 'smooth' })
  emit('scrolled')
})
</script>
