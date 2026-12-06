<template>
  <AppLayout>
    <section class="card mx-auto max-w-2xl space-y-5 p-6" :aria-busy="loading || submitting">
      <h2 class="text-xl font-semibold">{{ t('title') }}</h2>
      <p v-if="loading" role="status">{{ t('loading') }}</p>
      <p v-if="error" class="text-sm text-red-600 dark:text-red-400" role="alert">{{ error }}</p>
      <template v-if="review">
        <p>{{ t('intro') }}</p>
        <dl class="space-y-3">
          <div
            ><dt class="text-sm text-gray-500 dark:text-gray-400">{{ t('account') }}</dt
            ><dd class="break-all font-medium">{{ auth.user?.email }}</dd></div
          >
          <div
            ><dt class="text-sm text-gray-500 dark:text-gray-400">{{ t('application') }}</dt
            ><dd>{{ review.applicationName }}</dd></div
          >
          <div
            ><dt class="text-sm text-gray-500 dark:text-gray-400">{{ t('server') }}</dt
            ><dd class="break-all">{{ review.resource }}</dd></div
          >
        </dl>
        <ul class="list-disc space-y-2 pl-5">
          <li>{{ t('subscription') }}</li
          ><li>{{ t('models') }}</li
          ><li>{{ t('usage') }}</li
          ><li>{{ t('credentials') }}</li>
        </ul>
        <p class="text-sm text-gray-600 dark:text-gray-400">{{ t('billing') }}</p>
        <p v-if="expired" class="text-sm text-amber-700 dark:text-amber-400" role="alert">{{
          t('expired')
        }}</p>
        <div class="flex justify-end gap-3">
          <button
            class="btn btn-secondary"
            type="button"
            :disabled="submitting || expired"
            @click="decide(false)"
            >{{ t('deny') }}</button
          >
          <button
            class="btn btn-primary"
            type="button"
            :disabled="submitting || expired"
            @click="decide(true)"
            >{{ submitting ? t('processing') : t('approve') }}</button
          >
        </div>
      </template>
    </section>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import { useAuthStore } from '@/stores/auth'
import {
  decideNativeClient,
  reviewNativeClient,
  type NativeBrowserReview,
} from '@/api/nativeClient'

// NativeAuthorizeView.vue presents explicit native application approval using
// the authenticated GetTok account. The browser receives a short-lived code
// after approval and never receives a long-lived application or inference secret.
// Fixed capabilities explain access to subscription state, permitted models,
// retained usage and separate managed credentials for Desktop participants.
//
// Account and request changes invalidate pending reads and decisions. The view
// checks response ownership before navigation, then verifies the original
// loopback callback and canonical issuer. Its timer only disables expired
// decisions; the server owns deadlines, account continuity and authorization.
// Local messages describe only this first-party consent screen.
const { t } = useI18n({
  useScope: 'local',
  messages: {
    en: {
      title: 'Connect Agent Teams',
      loading: 'Loading authorization request…',
      account: 'GetTok account',
      application: 'Application',
      server: 'GetTok service',
      intro: 'Allow Agent Teams on this device to use your GetTok subscription?',
      subscription: 'Read your subscription and its available allowance.',
      models: 'Read models permitted by your subscription.',
      usage: 'Read usage for credentials created by this application.',
      credentials: 'Create and retire separate managed credentials for your lead and teammates.',
      billing:
        'Inference uses your native subscription allowance. Manage purchases and renewal in GetTok.',
      expired: 'This request expired. Start the connection again in Agent Teams.',
      deny: 'Cancel',
      approve: 'Allow connection',
      processing: 'Saving decision…',
      failed: 'The authorization request could not be completed. Start again in Agent Teams.',
    },
    zh: {
      title: '连接 Agent Teams',
      loading: '正在加载授权请求…',
      account: 'GetTok 账户',
      application: '应用',
      server: 'GetTok 服务',
      intro: '允许此设备上的 Agent Teams 使用你的 GetTok 订阅？',
      subscription: '读取你的订阅及可用额度。',
      models: '读取订阅允许使用的模型。',
      usage: '读取此应用所创建凭据的用量。',
      credentials: '为负责人和队友创建并撤销独立的托管凭据。',
      billing: '推理使用原生订阅额度。请在 GetTok 管理购买与续订。',
      expired: '请求已过期，请在 Agent Teams 重新发起连接。',
      deny: '取消',
      approve: '允许连接',
      processing: '正在保存…',
      failed: '无法完成授权，请在 Agent Teams 重新发起连接。',
    },
  },
})
// Reactive state belongs to the current mounted account and request only.
const route = useRoute()
const auth = useAuthStore()
const review = ref<NativeBrowserReview | null>(null)
const loading = ref(false)
const submitting = ref(false)
const error = ref('')
const now = ref(Date.now())
let controller: AbortController | undefined
let disposed = false
const timer = setInterval(() => {
  now.value = Date.now()
}, 1000)
const expired = computed(() => !!review.value && Date.parse(review.value.expiresAt) <= now.value)

// load invalidates earlier account or attempt work before claiming a review.
// A stale response cannot replace the current screen or retain approval rights.
// The server independently claims the attempt for the authenticated session;
// this browser check protects visible navigation during local account changes.
async function load() {
  controller?.abort()
  const current = new AbortController()
  controller = current
  review.value = null
  error.value = ''
  loading.value = true
  const attempt = route.query.request
  try {
    if (typeof attempt !== 'string' || !/^[A-Za-z0-9_-]{16,128}$/.test(attempt))
      throw new Error('invalid request')
    const result = await reviewNativeClient(attempt, current.signal)
    if (disposed || current.signal.aborted) return
    if (
      result.accountId !== String(auth.user?.id) ||
      result.clientId !== 'agent-teams-desktop' ||
      result.resource !== window.location.origin
    )
      throw new Error('invalid review')
    review.value = result
  } catch {
    if (!disposed && !current.signal.aborted) error.value = t('failed')
  } finally {
    if (controller === current) loading.value = false
  }
}

// decide retains the exact review and account while the server commits consent.
// Cancellation prevents local publication even if a remote decision completed.
// Navigation requires the reviewed callback and issuer, and carries no token
// beyond the one-use code bound to the initiating Desktop proof key.
async function decide(allow: boolean) {
  const current = review.value
  const pending = controller
  const account = auth.user?.id
  if (!current || !pending || expired.value || submitting.value) return
  submitting.value = true
  error.value = ''
  try {
    const target = await decideNativeClient(current.attemptId, allow, pending.signal)
    if (disposed || pending.signal.aborted || review.value !== current || auth.user?.id !== account)
      return
    const callback = new URL(target)
    const expected = new URL(current.redirectUri)
    if (
      callback.origin !== expected.origin ||
      callback.pathname !== expected.pathname ||
      callback.username ||
      callback.password ||
      callback.hash ||
      callback.searchParams.get('iss') !== current.resource
    )
      throw new Error('invalid callback')
    window.location.assign(callback.href)
  } catch {
    if (!disposed && !pending.signal.aborted && review.value === current) error.value = t('failed')
  } finally {
    submitting.value = false
  }
}

// Changed identity invalidates pending work even when the same attempt remains visible.
watch(
  [() => route.query.request, () => auth.user?.id],
  () => {
    void load()
  },
  { immediate: true },
)
// Disposal releases timers and prevents delayed approval navigation after leaving.
onBeforeUnmount(() => {
  disposed = true
  controller?.abort()
  clearInterval(timer)
})
</script>
