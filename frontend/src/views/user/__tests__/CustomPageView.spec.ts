import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { ref } from 'vue'
import { replaceAuthentication } from '@/api/authenticationContext'
import CustomPageView from '../CustomPageView.vue'
import type { PageMarkdownResponse } from '@/api/pages'

// CustomPageView.spec.ts checks which asynchronous Markdown request may publish
// article content or errors. The actual component renders controlled response bodies
// while locale and authentication changes reproduce older requests completing after
// a newer article, independently of server availability or application shell behavior.

// The test locale drives the component's real watcher, while each mounted view owns
// its current request generation and is disposed before the next fixture begins.
const locale = ref('en')
let wrapper: VueWrapper | undefined

vi.mock('vue-router', () => ({ useRoute: () => ({ params: { id: 'fixture-page' } }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ locale, t: (key: string) => key }) }))
vi.mock('@/stores', () => ({
  useAppStore: () => ({
    publicSettingsLoaded: true,
    cachedPublicSettings: {
      custom_menu_items: [{ id: 'fixture-page', label: 'Fixture', page_slug: 'fixture', url: '' }],
    },
  }),
}))
vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ isAdmin: false, user: null, token: null }),
}))
vi.mock('@/stores/adminSettings', () => ({
  useAdminSettingsStore: () => ({ customMenuItems: [] }),
}))
vi.mock('@/api/client', () => ({ buildApiUrl: (path: string) => `/api/v1${path}` }))
const pages = vi.hoisted(() => ({ fetch: vi.fn() }))
vi.mock('@/api/pages', () => ({ fetchPageMarkdown: pages.fetch }))
vi.mock('@/components/layout/AppLayout.vue', () => ({
  default: { template: '<main><slot /></main>' },
}))
vi.mock('@/components/common/MotionTransition.vue', () => ({
  default: { template: '<div><slot /></div>' },
}))

beforeEach(() => {
  locale.value = 'en'
  pages.fetch.mockReset()
  replaceAuthentication()
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  replaceAuthentication()
  vi.unstubAllGlobals()
})

// pendingMarkdown holds the page API at its asynchronous document boundary.
// Tests resolve or reject the response after dispatch, so the component observes
// authentication and request ownership changes through its canonical API call.
function pendingMarkdown() {
  let resolve!: (value: string) => void
  let reject!: (reason: Error) => void
  const response = new Promise<PageMarkdownResponse>((resolvePage, rejectPage) => {
    resolve = (text) => resolvePage({ ok: true, status: 200, text, contentLanguage: '' })
    reject = rejectPage
  })
  return { response, resolve, reject }
}

describe('Markdown request ownership', () => {
  // An older body completes after a new locale has already rendered replacement content.
  // Both an epoch rejection and a failed old body must preserve that newer article.
  it.each(['replaced-session', 'failed-body'])(
    'retains the newer article after %s from an older request',
    async (outcome) => {
      const old = pendingMarkdown()
      const fetch = pages.fetch.mockReturnValueOnce(old.response).mockResolvedValueOnce({
        ok: true,
        status: 200,
        text: '# New article',
        contentLanguage: '',
      })
      wrapper = mount(CustomPageView)
      await flushPromises()
      expect(fetch).toHaveBeenCalledTimes(1)

      if (outcome === 'replaced-session') replaceAuthentication()
      locale.value = 'ru'
      await flushPromises()
      expect(fetch).toHaveBeenCalledTimes(2)
      expect(wrapper.find('.markdown-page-content').text()).toContain('New article')

      if (outcome === 'replaced-session') old.resolve('# Old article')
      else old.reject(new Error('Old body failed'))
      await flushPromises()
      expect(wrapper.find('.markdown-page-content').text()).toContain('New article')
      expect(wrapper.text()).not.toContain('customPage.markdownLoadFailed')
    },
  )

  // A body fails without a newer locale request, while authentication either stays or changes.
  // Only the same session may publish the current request's translated load error.
  it.each([false, true])(
    'publishes a current failure only for replacement=%s',
    async (replaced) => {
      const pending = pendingMarkdown()
      pages.fetch.mockReturnValueOnce(pending.response)
      wrapper = mount(CustomPageView)
      await flushPromises()
      expect(pages.fetch).toHaveBeenCalledTimes(1)
      if (replaced) replaceAuthentication()
      pending.reject(new Error('Body failed'))
      await flushPromises()
      expect(wrapper.text().includes('customPage.markdownLoadFailed')).toBe(!replaced)
    },
  )
})
