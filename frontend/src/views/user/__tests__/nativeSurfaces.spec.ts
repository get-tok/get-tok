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

// Controlled network outcomes remain separate from the reactive signed-in owner.
const controls = vi.hoisted(() => ({
  auth: undefined as { user: { id: number; email: string } } | undefined, // Current visible owner.
  review: vi.fn(), // Explicit approval request lookup.
  decide: vi.fn(), // Browser consent mutation.
  offers: vi.fn(), // Native configured offers.
  current: vi.fn(), // Retained purchase observation.
  purchase: vi.fn(), // Stable payable intent dispatch.
  manage: vi.fn(), // Stable collection-management dispatch.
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
}))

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
    // The payer learns the fixed-rate quote window and that a second transfer is not added.
    expect(wrapper?.text()).toContain('in one transfer within 10 minutes of starting the purchase')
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
