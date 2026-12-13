import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import NativeAuthorizeView from '../NativeAuthorizeView.vue'
import NativeSubscriptionPanel from '../NativeSubscriptionPanel.vue'

// nativeSurfaces.spec.ts exercises the mounted approval and recurring-purchase
// surfaces with real Vue localization and browser storage. Controlled API
// responses isolate account replacement, unknown external outcomes and explicit
// recovery without asserting that a redirect or a UI action completed payment.
// The joined browser journey separately exercises real server authentication.
//
// Each test starts with an independent account and operation record. Delayed
// responses remain observable after the UI cancels their request, allowing the
// tests to verify that old-account content never replaces current state. Stable
// payable identities are checked across failure and remount; no test substitutes
// a successful payment or grants native inference authority from browser state.
//
// Plan change tests drive the plan table through its confirm dialog, rendered
// in place instead of teleported. They pin rank-based directions, the actions
// each server block reason refuses and the request key a retried change keeps.
// One test calls the real API function against a stubbed HTTP client to check
// the exact request body.

// Controlled network outcomes remain separate from the reactive signed-in owner.
const controls = vi.hoisted(() => ({
  auth: undefined as { user: { id: number; email: string } } | undefined, // Current visible owner.
  review: vi.fn(), // Explicit approval request lookup.
  decide: vi.fn(), // Browser consent mutation.
  offers: vi.fn(), // Native configured offers.
  current: vi.fn(), // Retained purchase observation.
  purchase: vi.fn(), // Stable payable intent dispatch.
  manage: vi.fn(), // Stable collection-management dispatch.
  changePlan: vi.fn(), // Plan change dispatch.
  post: vi.fn(), // HTTP client POST behind the real API module.
}))
vi.mock('@/stores/auth', async () => {
  const { reactive } = await import('vue')
  controls.auth = reactive({ user: { id: 7, email: 'seven@example.invalid' } })
  return { useAuthStore: () => controls.auth }
})
vi.mock('vue-router', () => ({
  useRoute: () => ({ query: { request: 'synthetic_authorization_request' } }),
}))
vi.mock('@/api/nativeClient', () => ({
  reviewNativeClient: controls.review,
  decideNativeClient: controls.decide,
}))
vi.mock('@/api/nativeSubscriptions', () => ({
  nativeOffers: controls.offers,
  currentNativePurchase: controls.current,
  purchaseNativeSubscription: controls.purchase,
  manageNativeSubscription: controls.manage,
  changeNativePlan: controls.changePlan,
}))
vi.mock('@/api/client', () => ({ apiClient: { post: controls.post } }))

let wrapper: ReturnType<typeof mount> | undefined // Only the current mounted surface.

// approval returns an original browser request belonging to one explicit owner.
function approval(account: number) {
  return {
    attemptId: 'synthetic_authorization_request',
    applicationName: 'Agent Teams',
    clientId: 'agent-teams-desktop',
    resource: window.location.origin,
    redirectUri: 'http://127.0.0.1:49152/gettok/callback',
    expiresAt: new Date(Date.now() + 60_000).toISOString(),
    capabilities: ['subscription:read'],
    accountId: String(account),
  }
}

// render preserves production component behavior while replacing only its layout.
// The purchase panel gets an open purchase gate, as after an empty allowance list.
async function render(component: typeof NativeAuthorizeView | typeof NativeSubscriptionPanel) {
  wrapper = mount(component, {
    props: component === NativeSubscriptionPanel ? { purchaseGate: 'open' } : {},
    global: {
      plugins: [createI18n({ legacy: false, locale: 'en', messages: { en: {} } })],
      stubs: { AppLayout: { template: '<div><slot /></div>' } },
    },
  })
  await flushPromises()
  return wrapper
}

// click selects the actual visible action and lets the component publish its result.
async function click(label: string) {
  const button = wrapper?.findAll('button').find((item) => item.text() === label)
  expect(button).toBeDefined()
  await button?.trigger('click')
  await flushPromises()
}

beforeEach(() => {
  vi.resetAllMocks()
  localStorage.clear()
  if (controls.auth) controls.auth.user = { id: 7, email: 'seven@example.invalid' }
  controls.review.mockResolvedValue(approval(7))
  controls.offers.mockResolvedValue({
    enabled: true,
    offers: [
      {
        id: 'synthetic',
        name: 'Synthetic plan',
        currency: 'USD',
        amountMinor: '1000',
        allowanceUsd: 10,
      },
    ],
  })
  controls.current.mockResolvedValue(null)
})
afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
})

describe('native browser surfaces', () => {
  // A replaced account must own its new approval observation. A late response
  // from the previous account cannot restore stale identity or consent.
  it('discards an approval read from the replaced account', async () => {
    let complete: ((value: ReturnType<typeof approval>) => void) | undefined
    controls.review.mockReturnValueOnce(
      new Promise((resolve) => {
        complete = resolve
      }),
    )
    await render(NativeAuthorizeView)
    const oldSignal = controls.review.mock.calls[0]?.[1] as AbortSignal
    controls.review.mockResolvedValueOnce(approval(8))
    if (controls.auth) controls.auth.user = { id: 8, email: 'eight@example.invalid' }
    await flushPromises()
    complete?.(approval(7))
    await flushPromises()
    expect(oldSignal.aborted).toBe(true)
    expect(wrapper?.text()).toContain('eight@example.invalid')
    expect(wrapper?.text()).not.toContain('seven@example.invalid')
  })

  // Consent may redirect only to the reviewed callback. An unrelated HTTPS
  // destination remains an error even when the decision request succeeds.
  it('rejects a consent result that leaves the reviewed loopback callback', async () => {
    controls.decide.mockResolvedValue('https://unrelated.example.invalid/callback?code=synthetic')
    await render(NativeAuthorizeView)
    await click('Allow connection')
    expect(wrapper?.find('[role="alert"]').text()).toContain('could not be completed')
  })

  // A lost payment response preserves the original payable intent. Retrying
  // the visible action must recover that identity instead of charging again.
  it('reuses the payable request identity after an unknown response', async () => {
    controls.purchase.mockRejectedValueOnce(new Error('synthetic connection loss'))
    controls.purchase.mockResolvedValueOnce({
      purchaseId: 'purchase-one',
      orderId: '1',
      offerId: 'synthetic',
      planName: 'Synthetic plan',
      state: 'pending',
      checkoutUrl: 'https://checkout.example.invalid/original',
    })
    await render(NativeSubscriptionPanel)
    await click('Subscribe')
    const firstKey = controls.purchase.mock.calls[0]?.[1]
    await click('Subscribe')
    expect(controls.purchase.mock.calls[1]?.[1]).toBe(firstKey)
    expect(wrapper?.find('a').attributes('href')).toBe('https://checkout.example.invalid/original')
  })

  // Browser storage loss must not invent another payable identity. The
  // explicit recovery action uses the original request returned by its owner.
  it('recovers only the original server-owned purchase after browser storage loss', async () => {
    const retained = {
      purchaseId: 'purchase-one',
      orderId: '9007199254740993',
      offerId: 'synthetic',
      requestKey: 'original-synthetic-intent-0001',
      planName: 'Synthetic plan',
      state: 'unknown',
    }
    controls.current.mockResolvedValue(retained)
    controls.purchase.mockResolvedValue({ ...retained, state: 'active' })
    await render(NativeSubscriptionPanel)
    await click('Recover purchase')
    expect(controls.purchase).toHaveBeenCalledWith(
      retained.offerId,
      retained.requestKey,
      expect.any(AbortSignal),
    )
    expect(wrapper?.text()).toContain('Active')
    expect(wrapper?.text()).not.toContain('Subscribe')
    expect(wrapper?.emitted('observed')).toHaveLength(2)
  })

  // A pending checkout belongs to its initiating account. Replacing that
  // account cancels its observation and keeps delayed payment links hidden.
  it('never publishes another account’s delayed checkout', async () => {
    let complete: ((value: unknown) => void) | undefined
    controls.purchase.mockReturnValueOnce(
      new Promise((resolve) => {
        complete = resolve
      }),
    )
    await render(NativeSubscriptionPanel)
    await click('Subscribe')
    const oldSignal = controls.purchase.mock.calls[0]?.[2] as AbortSignal
    if (controls.auth) controls.auth.user = { id: 8, email: 'eight@example.invalid' }
    await flushPromises()
    complete?.({
      purchaseId: 'old',
      orderId: '1',
      offerId: 'synthetic',
      planName: 'Old payer plan',
      state: 'pending',
      checkoutUrl: 'https://checkout.example.invalid/old',
    })
    await flushPromises()
    expect(oldSignal.aborted).toBe(true)
    expect(wrapper?.text()).not.toContain('Old payer plan')
    expect(wrapper?.find('a').exists()).toBe(false)
    expect(wrapper?.emitted('observed')).toHaveLength(2)
  })

  it('displays exact synthetic transfer without a payable link or recurring controls', async () => {
    const retained = {
      purchaseId: 'manual-one',
      orderId: '1',
      offerId: 'manual',
      planName: 'Manual fixture',
      profile: 'one_time',
      state: 'pending',
      checkoutTransfer: {
        address: 'syntheticDepositAddress',
        asset: 'usdttrc20',
        amount: '10.123456',
      },
      checkoutUrl: 'https://checkout.example.invalid/must-not-render',
    }
    controls.current.mockResolvedValue(retained)
    await render(NativeSubscriptionPanel)
    expect(wrapper?.text()).toContain('Synthetic test only — do not send funds.')
    expect(wrapper?.text()).not.toContain('A second transfer is not added')
    expect(wrapper?.text()).toContain('10.123456 usdttrc20')
    expect(wrapper?.text()).toContain('syntheticDepositAddress')
    expect(wrapper?.find('a').exists()).toBe(false)
    controls.current.mockResolvedValue({ ...retained, state: 'active' })
    await click('Refresh status')
    expect(wrapper?.text()).toContain('Manual renewal')
    expect(wrapper?.text()).not.toContain('syntheticDepositAddress')
    expect(wrapper?.text()).not.toContain('Update payment method')
    expect(wrapper?.text()).not.toContain('Cancel renewal at period end')
  })

  it('labels a provider sandbox TRON transfer and hides malformed destinations', async () => {
    const retained = {
      purchaseId: 'manual-sandbox',
      orderId: '2',
      offerId: 'manual',
      planName: 'Manual sandbox',
      profile: 'one_time',
      state: 'pending',
      checkoutTransfer: {
        address: 'TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD6z',
        asset: 'usdttrc20',
        amount: '20.000000',
      },
    }
    controls.current.mockResolvedValue(retained)
    await render(NativeSubscriptionPanel)
    expect(wrapper?.text()).toContain('Sandbox test only — do not send real funds.')
    expect(wrapper?.text()).not.toContain('Synthetic test only')
    expect(wrapper?.text()).toContain('TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD6z')
    // The payer learns the approximate fixed-rate window and that a second transfer is not added.
    expect(wrapper?.text()).toContain(
      'in one transfer, within about 10 minutes of starting the purchase',
    )
    expect(wrapper?.text()).toContain('A second transfer is not added to this payment.')
    controls.current.mockResolvedValue({
      ...retained,
      checkoutTransfer: {
        ...retained.checkoutTransfer,
        address: '0x0000000000000000000000000000000000000001',
      },
    })
    await click('Refresh status')
    expect(wrapper?.text()).not.toContain('0x0000000000000000000000000000000000000001')
    expect(wrapper?.text()).not.toContain('Sandbox test only')
  })

  // Only a purchase the server reports as issued in production drops the sandbox warning.
  // It still names the one accepted asset and keeps the fixed-rate window and one-transfer
  // rule; the matching production offer is labeled as a real crypto payment.
  it('shows a production TRON transfer as a real payment request', async () => {
    controls.offers.mockResolvedValue({
      enabled: true,
      offers: [
        {
          id: 'crypto-month',
          profile: 'one_time',
          environment: 'production',
          name: 'Crypto plan',
          currency: 'USD',
          amountMinor: '1600',
          allowanceUsd: 16,
        },
      ],
    })
    await render(NativeSubscriptionPanel)
    expect(wrapper?.text()).toContain('Pay with crypto')
    expect(wrapper?.text()).not.toContain('Crypto (test)')
    wrapper?.unmount()
    controls.current.mockResolvedValue({
      purchaseId: 'manual-production',
      orderId: '3',
      offerId: 'crypto-month',
      planName: 'Crypto plan',
      profile: 'one_time',
      environment: 'production',
      state: 'pending',
      checkoutTransfer: {
        address: 'TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD6z',
        asset: 'usdttrc20',
        amount: '16.000000',
      },
    })
    await render(NativeSubscriptionPanel)
    expect(wrapper?.text()).toContain('Pay with USDT on the TRON network (TRC20) only.')
    expect(wrapper?.text()).not.toContain('Sandbox test only')
    expect(wrapper?.text()).toContain('16.000000 usdttrc20')
    expect(wrapper?.text()).toContain(
      'in one transfer, within about 10 minutes of starting the purchase',
    )
    expect(wrapper?.text()).toContain('A second transfer is not added to this payment.')
  })

  // The gateway's upgrade link lands here with an exhausted paid grant. The
  // payer must see every catalog plan by price, the current one marked, what
  // is left, and plan changes that cannot be bought by mistake. The paid
  // purchase's old checkout link is no longer offered.
  it('shows the plan table to a payer whose allowance is exhausted', async () => {
    controls.offers.mockResolvedValue({
      enabled: true,
      offers: [
        {
          id: 'standard',
          name: 'Standard',
          currency: 'USD',
          amountMinor: '1600',
          allowanceUsd: 16,
        },
        { id: 'lite', name: 'Lite', currency: 'USD', amountMinor: '600', allowanceUsd: 6 },
      ],
    })
    controls.current.mockResolvedValue({
      purchaseId: 'paid',
      orderId: '3',
      offerId: 'lite',
      planName: 'Lite',
      state: 'active',
      checkoutUrl: 'https://checkout.example.invalid/already-paid',
    })
    wrapper = mount(NativeSubscriptionPanel, {
      props: {
        upgradeIntent: true,
        purchaseGate: 'held',
        grant: {
          id: 1,
          status: 'active',
          starts_at: '2026-12-01T00:00:00Z',
          expires_at: '2027-01-01T00:00:00Z',
          monthly_limit_usd: 6,
          monthly_usage_usd: 6.2,
          daily_limit_usd: null,
          weekly_limit_usd: null,
          daily_usage_usd: 0,
          weekly_usage_usd: 0,
          externally_paid: true,
        } as never,
      },
      global: { plugins: [createI18n({ legacy: false, locale: 'en', messages: { en: {} } })] },
    })
    await flushPromises()
    const rows = wrapper.findAll('tbody tr')
    expect(rows.map((row) => row.find('th').text())).toEqual(['Lite', 'Standard'])
    expect(rows[0].attributes('aria-current')).toBe('true')
    expect(rows[0].text()).toContain('Current plan')
    const upgrade = rows[1].find('button')
    expect(upgrade.text()).toBe('Upgrade')
    expect(upgrade.attributes('disabled')).toBeDefined()
    const plans = wrapper.get('[data-testid="native-plans"]')
    expect(plans.get('[role="status"]').text()).toContain('Your Lite plan has used its allowance')
    expect(plans.get('#native-plan-change-note').text()).toContain('cancel the renewal')
    expect(wrapper.text()).toContain('0.00 USD of 6.00 USD')
    expect(wrapper.text()).toContain('6.00 USD / month')
    expect(wrapper.text()).not.toContain('Subscribe')
    expect(wrapper.find('a').exists()).toBe(false)
    expect(controls.purchase).not.toHaveBeenCalled()
  })

  // A canceled purchase whose paid period is still running cannot buy another
  // plan: the server refuses it, so the table offers no purchase and still marks
  // the plan being used. Full daily and weekly windows are both named without
  // guessing which refills later.
  it('offers no purchase while a canceled paid period still runs', async () => {
    controls.offers.mockResolvedValue({
      enabled: true,
      offers: [
        { id: 'lite', name: 'Lite', currency: 'USD', amountMinor: '600', allowanceUsd: 6 },
        {
          id: 'standard',
          name: 'Standard',
          currency: 'USD',
          amountMinor: '1600',
          allowanceUsd: 16,
        },
      ],
    })
    controls.current.mockResolvedValue({
      purchaseId: 'paid',
      orderId: '4',
      offerId: 'lite',
      planName: 'Lite',
      state: 'canceled',
    })
    wrapper = mount(NativeSubscriptionPanel, {
      props: {
        purchaseGate: 'held',
        grant: {
          id: 2,
          status: 'active',
          starts_at: '2026-12-01T00:00:00Z',
          expires_at: '2027-01-01T00:00:00Z',
          monthly_limit_usd: 6,
          monthly_usage_usd: 3,
          daily_limit_usd: 1,
          weekly_limit_usd: 2,
          daily_usage_usd: 1,
          weekly_usage_usd: 2,
          externally_paid: true,
        } as never,
      },
      global: { plugins: [createI18n({ legacy: false, locale: 'en', messages: { en: {} } })] },
    })
    await flushPromises()
    const plans = wrapper.get('[data-testid="native-plans"]')
    expect(plans.get('[role="status"]').text()).toContain('reached its daily and weekly limits')
    const rows = plans.findAll('tbody tr')
    expect(rows[0].attributes('aria-current')).toBe('true')
    expect(rows[0].text()).toContain('Current plan')
    expect(rows[1].get('button').text()).toBe('Upgrade')
    expect(rows[1].get('button').attributes('disabled')).toBeDefined()
    expect(plans.get('#native-plan-change-note').text()).toContain(
      'You can choose another plan after the current period ends',
    )
    expect(wrapper.text()).not.toContain('Subscribe')
  })

  // Without a visible active grant the parent's purchase gate decides alone: no
  // purchase while the list loads, after a failed read or while another native
  // grant is unexpired, and a note says why in the last two cases.
  it('offers a purchase only through an open gate', async () => {
    wrapper = mount(NativeSubscriptionPanel, {
      props: { purchaseGate: 'loading' },
      global: { plugins: [createI18n({ legacy: false, locale: 'en', messages: { en: {} } })] },
    })
    await flushPromises()
    const plans = () => wrapper!.get('[data-testid="native-plans"]')
    expect(plans().text()).toContain('Synthetic plan')
    expect(wrapper.text()).not.toContain('Subscribe')
    expect(plans().find('#native-plan-change-note').exists()).toBe(false)
    await wrapper.setProps({ purchaseGate: 'held' })
    expect(wrapper.text()).not.toContain('Subscribe')
    expect(plans().get('#native-plan-change-note').text()).toContain(
      'has not started yet or is on hold',
    )
    await wrapper.setProps({ purchaseGate: 'unknown' })
    expect(wrapper.text()).not.toContain('Subscribe')
    expect(plans().get('#native-plan-change-note').text()).toContain('could not be loaded')
    await wrapper.setProps({ purchaseGate: 'open' })
    expect(wrapper.text()).toContain('Subscribe')
    expect(plans().find('#native-plan-change-note').exists()).toBe(false)
  })

  // The running one-time period's own grant holds the purchase gate, yet the
  // server opened its advance renewal. The table offers the next period on the
  // one-time rows, including the current plan, and keeps monthly plans disabled.
  it('offers the advance renewal although the running grant holds the gate', async () => {
    controls.offers.mockResolvedValue({
      enabled: true,
      offers: [
        {
          id: 'manual',
          name: 'Manual sandbox',
          profile: 'one_time',
          currency: 'USD',
          amountMinor: '2000',
          allowanceUsd: 20,
        },
        {
          id: 'synthetic',
          name: 'Synthetic plan',
          profile: 'monthly',
          currency: 'USD',
          amountMinor: '1000',
          allowanceUsd: 10,
        },
      ],
    })
    controls.current.mockResolvedValue({
      purchaseId: 'manual-running',
      orderId: '4',
      offerId: 'manual',
      planName: 'Manual sandbox',
      profile: 'one_time',
      state: 'active',
      paidUntil: new Date(Date.now() + 3 * 86_400_000).toISOString(),
      renewalOpensAt: new Date(Date.now() - 60_000).toISOString(),
    })
    wrapper = mount(NativeSubscriptionPanel, {
      props: {
        purchaseGate: 'held',
        grant: {
          id: 3,
          status: 'active',
          starts_at: new Date(Date.now() - 27 * 86_400_000).toISOString(),
          expires_at: new Date(Date.now() + 3 * 86_400_000).toISOString(),
          monthly_limit_usd: 20,
          monthly_usage_usd: 4,
          daily_limit_usd: null,
          weekly_limit_usd: null,
          daily_usage_usd: 0,
          weekly_usage_usd: 0,
          externally_paid: true,
        } as never,
      },
      global: { plugins: [createI18n({ legacy: false, locale: 'en', messages: { en: {} } })] },
    })
    await flushPromises()
    const rows = wrapper.get('[data-testid="native-plans"]').findAll('tbody tr')
    const manual = rows.find((row) => row.get('th').text().startsWith('Manual sandbox'))!
    const monthly = rows.find((row) => row.get('th').text().startsWith('Synthetic plan'))!
    expect(manual.text()).toContain('Current plan')
    expect(manual.get('button').text()).toBe('Crypto (test)')
    expect(monthly.get('button').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).not.toContain('Subscribe')
  })

  // A running one-time period offers the next period only once its renewal window starts. A
  // panel left open must offer it when the clock reaches the window, and the renewal must use a
  // request key of its own rather than the key that bought the running purchase.
  it('offers an advance one-time renewal only inside the renewal window', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
    const day = 24 * 60 * 60 * 1000
    const running = {
      purchaseId: 'manual-running',
      orderId: '4',
      offerId: 'manual',
      planName: 'Manual sandbox',
      profile: 'one_time',
      state: 'active',
      paidUntil: new Date(Date.now() + 7 * day + 60_000).toISOString(),
      renewalOpensAt: new Date(Date.now() + 60_000).toISOString(),
    }
    // The key that bought the running purchase stays in browser storage after it was paid.
    localStorage.setItem('native-subscription:7:purchase:first:manual', 'running-purchase-key-0001')
    controls.offers.mockResolvedValue({
      enabled: true,
      offers: [
        {
          id: 'manual',
          name: 'Manual sandbox',
          profile: 'one_time',
          currency: 'USD',
          amountMinor: '2000',
          allowanceUsd: 20,
        },
        {
          id: 'synthetic',
          name: 'Synthetic plan',
          profile: 'monthly',
          currency: 'USD',
          amountMinor: '1000',
          allowanceUsd: 10,
        },
      ],
    })
    controls.current.mockResolvedValue(running)
    controls.purchase.mockResolvedValue({ ...running, purchaseId: 'manual-next', state: 'pending' })
    await render(NativeSubscriptionPanel)
    expect(wrapper?.text()).toContain('You can pay for the next period from')
    expect(wrapper?.findAll('button').map((button) => button.text())).not.toContain('Crypto (test)')

    // The window starts while the panel stays open; no new purchase read is needed.
    vi.advanceTimersByTime(90_000)
    await flushPromises()
    expect(controls.current).toHaveBeenCalledTimes(1)
    expect(wrapper?.text()).toContain('You can pay for the next period now')
    const actions = wrapper?.findAll('button').map((button) => button.text())
    expect(actions).toContain('Crypto (test)')
    expect(actions).not.toContain('Subscribe')
    await click('Crypto (test)')
    expect(controls.purchase).toHaveBeenCalledWith(
      'manual',
      expect.any(String),
      expect.any(AbortSignal),
    )
    // Repeating the running purchase's key would return that purchase instead of buying the next period.
    const key = controls.purchase.mock.calls[0]?.[1]
    expect(key).not.toBe('running-purchase-key-0001')
    expect(localStorage.getItem('native-subscription:7:purchase:manual-running:manual')).toBe(key)
  })

  // An unpaid advance renewal is attached to the running period instead of replacing it. The
  // panel keeps showing the paid period with the renewal's transfer request, and recovering the
  // renewal under its own key keeps that period on screen when the renewal is held for review.
  it('keeps the running period visible while its advance renewal waits for payment', async () => {
    const day = 24 * 60 * 60 * 1000
    const renewal = {
      purchaseId: 'manual-next',
      orderId: '5',
      offerId: 'manual',
      planName: 'Manual sandbox',
      profile: 'one_time',
      state: 'pending',
      requestKey: 'renewal-request-key-0001',
      checkoutTransfer: {
        address: 'syntheticTRONaddressRenewal1',
        asset: 'usdttrc20',
        amount: '20.000000',
      },
    }
    controls.current.mockResolvedValue({
      purchaseId: 'manual-running',
      orderId: '4',
      offerId: 'manual',
      planName: 'Manual sandbox',
      profile: 'one_time',
      state: 'active',
      paidUntil: new Date(Date.now() + 5 * day).toISOString(),
      renewalOpensAt: null,
      renewal,
    })
    await render(NativeSubscriptionPanel)
    expect(wrapper?.text()).toContain('Active')
    expect(wrapper?.text()).toContain('Paid until')
    expect(wrapper?.text()).toContain('Payment for the next period: Pending payment')
    expect(wrapper?.text()).toContain('syntheticTRONaddressRenewal1')
    expect(wrapper?.findAll('button').map((button) => button.text())).not.toContain('Crypto (test)')

    controls.purchase.mockResolvedValue({ ...renewal, state: 'held' })
    await click('Recover purchase')
    expect(controls.purchase).toHaveBeenCalledWith(
      'manual',
      renewal.requestKey,
      expect.any(AbortSignal),
    )
    expect(wrapper?.text()).toContain('Active')
    expect(wrapper?.text()).toContain('Payment for the next period: Needs review')
    expect(wrapper?.text()).not.toContain('syntheticTRONaddressRenewal1')
  })

  it('stops showing the transfer request once the payment is held for review', async () => {
    const retained = {
      purchaseId: 'manual-held',
      orderId: '3',
      offerId: 'manual',
      planName: 'Manual sandbox',
      profile: 'one_time',
      state: 'held',
      checkoutTransfer: {
        address: 'TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD6z',
        asset: 'usdttrc20',
        amount: '20.000000',
      },
    }
    controls.current.mockResolvedValue(retained)
    await render(NativeSubscriptionPanel)
    expect(wrapper?.text()).toContain('Needs review')
    expect(wrapper?.text()).toContain(
      'This payment needs a manual review before anything else happens',
    )
    expect(wrapper?.text()).not.toContain('TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD6z')
    expect(wrapper?.text()).not.toContain('Waiting for payment confirmation')
    const actions = wrapper?.findAll('button').map((button) => button.text())
    expect(actions).not.toContain('Crypto (test)')
  })

  it('lets the payer buy again once an unpaid payment request expired', async () => {
    const retained = {
      purchaseId: 'manual-expired',
      orderId: '4',
      offerId: 'manual',
      planName: 'Manual sandbox',
      profile: 'one_time',
      state: 'expired',
      checkoutTransfer: {
        address: 'TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD6z',
        asset: 'usdttrc20',
        amount: '20.000000',
      },
    }
    controls.current.mockResolvedValue(retained)
    await render(NativeSubscriptionPanel)
    expect(wrapper?.text()).toContain(
      'This payment request is closed. Funds sent to it now are not credited automatically.',
    )
    expect(wrapper?.text()).not.toContain('TPunMjVSCg4tGmhJXJby7nYhdYVdhhBD6z')
    expect(wrapper?.text()).not.toContain('manual review')
  })
})

// monthly builds a monthly USD catalog offer with an optional plan rank.
function monthly(id: string, name: string, cents: number, planRank?: number) {
  return {
    id,
    name,
    profile: 'monthly',
    currency: 'USD',
    amountMinor: String(cents),
    allowanceUsd: cents / 100,
    planRank,
  }
}

// livePurchase returns an active monthly purchase originally bought as Lite and
// paid for offerId now, with optional plan change fields from the server.
function livePurchase(offerId: string, planName: string, extra: Record<string, unknown> = {}) {
  return {
    purchaseId: 'paid',
    orderId: '3',
    offerId: 'lite',
    planName: 'Lite',
    currentOfferId: offerId,
    currentPlanName: planName,
    profile: 'monthly',
    state: 'active',
    ...extra,
  }
}

// DialogStub renders the confirm dialog shell in place so its real footer
// buttons can be clicked without body teleportation.
const DialogStub = {
  props: ['show', 'title'],
  template:
    '<div v-if="show" data-testid="plan-dialog"><h3>{{ title }}</h3><slot /><slot name="footer" /></div>',
}

// mountPlans mounts the panel for a payer who holds a paid plan with ten days
// of its period behind and twenty ahead, with the confirm dialog rendered in
// place.
async function mountPlans() {
  const day = 24 * 60 * 60 * 1000
  wrapper = mount(NativeSubscriptionPanel, {
    props: {
      purchaseGate: 'held',
      grant: {
        id: 5,
        status: 'active',
        starts_at: new Date(Date.now() - 10 * day).toISOString(),
        expires_at: new Date(Date.now() + 20 * day).toISOString(),
        monthly_limit_usd: 6,
        monthly_usage_usd: 1,
        daily_limit_usd: null,
        weekly_limit_usd: null,
        daily_usage_usd: 0,
        weekly_usage_usd: 0,
        externally_paid: true,
      } as never,
    },
    global: {
      plugins: [createI18n({ legacy: false, locale: 'en', messages: { en: {} } })],
      stubs: { BaseDialog: DialogStub },
    },
  })
  await flushPromises()
}

// action returns the action button on the plan row whose name starts with plan.
function action(plan: string) {
  const row = wrapper
    ?.get('[data-testid="native-plans"]')
    .findAll('tbody tr')
    .find((item) => item.get('th').text().startsWith(plan))
  expect(row).toBeDefined()
  return row!.get('button')
}

// choose opens the confirm dialog from a plan row and confirms it with label.
async function choose(plan: string, label: string) {
  await action(plan).trigger('click')
  await flushPromises()
  expect(wrapper?.find('[data-testid="plan-dialog"]').exists()).toBe(true)
  await click(label)
}

// note returns the plan table note that explains the change actions.
function note() {
  return wrapper?.get('#native-plan-change-note').text() ?? ''
}

describe('native plan changes', () => {
  // Plan ranks alone decide the direction: a same-rank plan is a downgrade even
  // at a higher price, and a plan without a rank stays unavailable. A closed
  // server switch or an unranked current plan keeps every action disabled with
  // the existing copy, so nothing can be sent.
  it('labels changes by rank and offers them only while the server allows', async () => {
    const offers = [
      monthly('lite', 'Lite', 600, 1),
      monthly('plus', 'Plus', 800, 1),
      monthly('legacy', 'Legacy', 1200),
      monthly('standard', 'Standard', 1600, 2),
    ]
    controls.offers.mockResolvedValue({ enabled: true, planChanges: true, offers })
    controls.current.mockResolvedValue(livePurchase('lite', 'Lite'))
    await mountPlans()
    expect(action('Standard').text()).toBe('Upgrade')
    expect(action('Standard').attributes('disabled')).toBeUndefined()
    expect(action('Plus').text()).toBe('Downgrade')
    expect(action('Plus').attributes('disabled')).toBeUndefined()
    expect(action('Legacy').attributes('disabled')).toBeDefined()
    expect(note()).toContain('An upgrade starts now')

    controls.offers.mockResolvedValue({ enabled: true, planChanges: false, offers })
    await click('Refresh status')
    for (const plan of ['Plus', 'Legacy', 'Standard'])
      expect(action(plan).attributes('disabled')).toBeDefined()
    expect(action('Plus').text()).toBe('Upgrade')
    expect(note()).toContain('cancel the renewal')

    controls.offers.mockResolvedValue({
      enabled: true,
      planChanges: true,
      offers: offers.map((offer) =>
        offer.id === 'lite' ? { ...offer, planRank: undefined } : offer,
      ),
    })
    await click('Refresh status')
    for (const plan of ['Plus', 'Legacy', 'Standard'])
      expect(action(plan).attributes('disabled')).toBeDefined()
    expect(note()).toContain('cancel the renewal')
    expect(controls.changePlan).not.toHaveBeenCalled()
  })

  // Each server block reason keeps the changes it covers unavailable and says
  // why. A scheduled downgrade still allows another downgrade and keeping the
  // plan paid for now, which sends a change back to that plan to cancel it.
  it.each([
    ['renewal_too_close', '30 minutes before the renewal'],
    ['past_due', 'Update the payment method'],
    ['change_pending', 'has not confirmed your last plan change'],
    ['downgrade_pending', 'while a downgrade is scheduled'],
  ])('keeps changes blocked by %s unavailable', async (reason, text) => {
    const scheduled = reason === 'downgrade_pending'
    controls.offers.mockResolvedValue({
      enabled: true,
      planChanges: true,
      offers: [
        monthly('mini', 'Mini', 300, 0),
        monthly('lite', 'Lite', 600, 1),
        monthly('standard', 'Standard', 1600, 2),
        monthly('pro', 'Pro', 4000, 3),
      ],
    })
    controls.current.mockResolvedValue(
      livePurchase('standard', 'Standard', {
        planChangeBlocked: reason,
        ...(scheduled
          ? {
              pendingOfferId: 'lite',
              pendingPlanName: 'Lite',
              pendingEffectiveAt: '2027-01-01T00:00:00Z',
            }
          : {}),
      }),
    )
    controls.changePlan.mockResolvedValue({ state: 'succeeded', billing: 'next_renewal' })
    await mountPlans()
    expect(note()).toContain(text)
    expect(action('Pro').text()).toBe('Upgrade')
    expect(action('Pro').attributes('disabled')).toBeDefined()
    expect(action('Mini').attributes('disabled') === undefined).toBe(scheduled)
    if (!scheduled) {
      expect(action('Lite').attributes('disabled')).toBeDefined()
      expect(wrapper?.text()).not.toContain('Keep Standard')
      return
    }
    expect(wrapper?.text()).toContain('Changes to Lite at the renewal on')
    expect(wrapper?.text()).toContain('Scheduled')
    await choose('Standard', 'Cancel the downgrade')
    expect(controls.changePlan).toHaveBeenCalledWith(
      'standard',
      expect.any(String),
      expect.any(AbortSignal),
    )
    expect(wrapper?.text()).toContain('Paddle accepted keeping Standard')
  })

  // A lost or unknown answer must be retried under the first key, so the
  // server returns the original change instead of charging again, and other
  // changes wait meanwhile. A final answer ends that intent, so the next
  // change gets a key of its own.
  it('retries an unresolved change with its key and gives a new change a new key', async () => {
    controls.offers.mockResolvedValue({
      enabled: true,
      planChanges: true,
      offers: [
        monthly('lite', 'Lite', 600, 1),
        monthly('plus', 'Plus', 800, 1),
        monthly('standard', 'Standard', 1600, 2),
      ],
    })
    controls.current.mockResolvedValue(livePurchase('lite', 'Lite'))
    controls.changePlan
      .mockRejectedValueOnce({ status: 0, message: 'synthetic network error' })
      .mockResolvedValueOnce({ state: 'unknown' })
      .mockResolvedValueOnce({ state: 'succeeded', billing: 'prorated_now' })
      .mockResolvedValueOnce({ state: 'succeeded', billing: 'next_renewal' })
    await mountPlans()
    await action('Standard').trigger('click')
    // Two thirds of the period remain: 10 USD and 10 USD of allowance scaled by 2/3.
    expect(wrapper?.get('[data-testid="plan-dialog"]').text()).toContain(
      'about 6.67 USD before tax now and about 6.67 USD more allowance',
    )
    await click('Upgrade now')
    const key = controls.changePlan.mock.calls[0]?.[1]
    expect(key).toMatch(/^[0-9a-f-]{36}$/)
    expect(wrapper?.text()).toContain('could not be confirmed')
    expect(note()).toContain('The change to Standard has no final result yet')
    expect(action('Plus').attributes('disabled')).toBeDefined()

    await click('Retry plan change')
    expect(controls.changePlan.mock.calls[1]?.[1]).toBe(key)
    expect(note()).toContain('The change to Standard has no final result yet')

    controls.current.mockResolvedValue(livePurchase('standard', 'Standard'))
    await click('Retry plan change')
    expect(controls.changePlan.mock.calls[2]?.[1]).toBe(key)
    expect(wrapper?.text()).toContain('once Paddle confirms that payment')
    expect(wrapper?.get('strong').text()).toBe('Standard')
    expect(wrapper?.findAll('button').map((button) => button.text())).not.toContain(
      'Retry plan change',
    )

    await choose('Plus', 'Downgrade at renewal')
    const next = controls.changePlan.mock.calls[3]?.[1]
    expect(next).toMatch(/^[0-9a-f-]{36}$/)
    expect(next).not.toBe(key)
    expect(controls.changePlan.mock.calls.map((call) => call.length)).toEqual([3, 3, 3, 3])
    expect(wrapper?.emitted('observed')).toHaveLength(4)
  })

  // After a reload only the server remembers an unknown change. While the
  // server still waits for it, the cabinet must retry it under the key the
  // server returned instead of starting a new request, and keep other changes
  // unavailable. Once the server stops waiting, retries no longer reach the
  // payment host, so the cabinet drops that intent and offers a new change
  // with a key of its own instead of a retry that can never finish.
  it('resumes an unknown change only while the server waits for it', async () => {
    const stuck = {
      planChange: {
        requestKey: 'server-retained-change-0001',
        offerId: 'standard',
        state: 'unknown',
      },
    }
    controls.offers.mockResolvedValue({
      enabled: true,
      planChanges: true,
      offers: [monthly('lite', 'Lite', 600, 1), monthly('standard', 'Standard', 1600, 2)],
    })
    controls.current.mockResolvedValue(
      livePurchase('lite', 'Lite', { ...stuck, planChangeBlocked: 'change_pending' }),
    )
    controls.changePlan.mockResolvedValue({ state: 'pending' })
    await mountPlans()
    expect(note()).toContain('The change to Standard has no final result yet')
    expect(action('Standard').attributes('disabled')).toBeDefined()
    await click('Retry plan change')
    expect(controls.changePlan).toHaveBeenCalledWith(
      'standard',
      'server-retained-change-0001',
      expect.any(AbortSignal),
    )

    controls.current.mockResolvedValue(livePurchase('lite', 'Lite', stuck))
    await click('Refresh status')
    expect(note()).toContain('An upgrade starts now')
    expect(wrapper?.findAll('button').map((button) => button.text())).not.toContain(
      'Retry plan change',
    )
    expect(action('Standard').attributes('disabled')).toBeUndefined()
    await choose('Standard', 'Upgrade now')
    const fresh = controls.changePlan.mock.calls[1]?.[1]
    expect(fresh).toMatch(/^[0-9a-f-]{36}$/)
    expect(fresh).not.toBe('server-retained-change-0001')
  })

  // The browser never chooses billing. The request body holds only the target
  // offer and the request key, and the server derives billing from plan ranks.
  it('sends only the offer and request key when changing plans', async () => {
    const api = await vi.importActual<typeof import('@/api/nativeSubscriptions')>(
      '@/api/nativeSubscriptions',
    )
    const signal = new AbortController().signal
    controls.post.mockResolvedValue({ data: { state: 'pending' } })
    await expect(
      api.changeNativePlan('standard', 'browser-change-key-0001', signal),
    ).resolves.toEqual({ state: 'pending' })
    expect(controls.post).toHaveBeenCalledWith(
      '/subscriptions/native/change-plan',
      { offerId: 'standard', requestKey: 'browser-change-key-0001' },
      { signal },
    )
  })
})
