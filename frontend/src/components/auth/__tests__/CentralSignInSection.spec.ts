import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createI18n } from 'vue-i18n'
import CentralSignInSection from '@/components/auth/CentralSignInSection.vue'
import english from '@/i18n/locales/en/common'
import googleSignInMark from '@/assets/google-sign-in-g.png'

// CentralSignInSection.spec.ts checks advertised central login choices and the
// parent-owned action gate. A configuration fixture replaces only the public
// capability request; the real component and English messages render the action,
// while emitted aliases keep navigation and authentication with the parent form.

// The capability fixture controls which providers this deployment advertises to
// the component. Each case starts with an independent response and call history.
const configuration = vi.hoisted(() => vi.fn()) // Public capability response fixture.
vi.mock('@/api/centralAuth', () => ({ centralAuthAPI: { configuration } }))

// Dispose every mounted component after its case so pending component state and
// rendered controls cannot become observations for a later provider configuration.
enableAutoUnmount(afterEach)
beforeEach(() => configuration.mockReset())

describe('central provider choices', () => {
  // Both account intents advertise the same Google broker beside GitHub.
  // The visible continuation action must emit only its configured alias and
  // remain disabled whenever the parent blocks authentication.
  it.each(['login', 'register'] as const)('preserves Google selection for %s', async (intent) => {
    configuration.mockResolvedValue({
      enabled: true,
      provider_name: 'Agent Teams',
      providers: [
        { id: 'github', label: 'GitHub' },
        { id: 'google', label: 'Google' },
      ],
      legacy_binding_enabled: false,
    })
    const wrapper = mount(CentralSignInSection, {
      props: { intent },
      global: { plugins: [createI18n({ legacy: false, locale: 'en', messages: { en: english } })] },
    })
    await flushPromises()

    const buttons = wrapper.findAll('button')
    expect(buttons.map((button) => button.text())).toEqual([
      intent === 'register' ? 'Create an account with GitHub' : 'Sign in with GitHub',
      'Continue with Google',
    ])
    const google = buttons[1]!
    expect(google.get('img').attributes('src')).toBe(googleSignInMark)
    expect(google.get('img').attributes('alt')).toBe('')
    await google.trigger('click')
    expect(wrapper.emitted('start')).toEqual([['google']])

    await wrapper.setProps({ disabled: true })
    expect(google.attributes('disabled')).toBeDefined()
    await google.trigger('click')
    expect(wrapper.emitted('start')).toEqual([['google']])
  })

  // An explicit deployment override omits Google, and disabled central login
  // hides every configured provider. Neither case may synthesize a Google entry
  // from the product's default provider list.
  it.each([true, false])('respects a GitLab override when enabled is %s', async (enabled) => {
    configuration.mockResolvedValue({
      enabled,
      provider_name: 'Agent Teams',
      providers: [{ id: 'gitlab', label: 'GitLab' }],
      legacy_binding_enabled: false,
    })
    const wrapper = mount(CentralSignInSection, {
      global: { plugins: [createI18n({ legacy: false, locale: 'en', messages: { en: english } })] },
    })
    await flushPromises()

    expect(wrapper.findAll('button').map((button) => button.text())).toEqual(
      enabled ? ['Sign in with GitLab'] : [],
    )
    expect(wrapper.find('img').exists()).toBe(false)
    expect(wrapper.emitted('start')).toBeUndefined()
  })
})
