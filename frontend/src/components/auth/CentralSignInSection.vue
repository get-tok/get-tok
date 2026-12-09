<template>
  <div v-if="configuration?.enabled || failed" class="space-y-3">
    <template v-if="configuration?.enabled">
      <button
        v-for="provider in entries"
        :key="provider.id"
        type="button"
        class="btn w-full"
        :class="provider.id === 'google' ? 'central-google-button' : 'btn-secondary'"
        :disabled="disabled"
        @click="emit('start', provider.id || undefined)"
      >
        <template v-if="provider.id === 'google'">
          <img
            :src="googleSignInMark"
            alt=""
            width="200"
            height="204"
            class="h-5 w-auto shrink-0"
          />
          <span>{{ t('auth.emailOAuth.signIn', { providerName: provider.label }) }}</span>
        </template>
        <template v-else>
          {{
            t(intent === 'register' ? 'auth.central.register' : 'auth.central.signIn', {
              provider: provider.label,
            })
          }}
        </template>
      </button>
    </template>
    <div v-else role="status" class="space-y-2 text-sm text-gray-500 dark:text-dark-400">
      <p>{{ t('auth.central.unavailable') }}</p>
      <button type="button" class="btn btn-secondary w-full" :disabled="loading" @click="load">
        {{ t('auth.central.retry') }}
      </button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { centralAuthAPI, type CentralConfiguration } from '@/api/centralAuth'
import googleSignInMark from '@/assets/google-sign-in-g.png'

// CentralSignInSection.vue presents the providers advertised by the central login
// backend and emits the user's selection to the parent form. The parent owns consent,
// captcha, registration intent, and navigation. Configuration failure offers a retry
// without inventing a provider or silently selecting a different authentication method.
// Google's entry uses the unchanged official gradient mark and the existing localized
// continuation label for both intents; the emitted alias remains the backend's value.

// Props keep the form's busy and consent state authoritative for every provider.
// The intent changes only presentation; the parent supplies the actual start request.
withDefaults(
  defineProps<{
    disabled?: boolean // Parent authentication action gate.
    intent?: 'login' | 'register' // Parent account operation intent.
  }>(),
  { intent: 'login' },
)
const emit = defineEmits<{
  start: [provider: string | undefined] // Advertised provider selection event.
}>()

// Configuration and transient loading state belong to this mounted entry section.
// Authentication state remains entirely in the session store and backend cookie.
const { t } = useI18n() // Authentication message translation resolver.
const configuration = ref<CentralConfiguration | null>(null) // Advertised central login settings.
const loading = ref(false) // Configuration request progress flag.
const failed = ref(false) // Retriable configuration failure flag.
const entries = computed(() =>
  configuration.value?.providers.length
    ? configuration.value.providers
    : [{ id: '', label: configuration.value?.provider_name || t('auth.central.defaultProvider') }],
)

// load reads current central login configuration and publishes only advertised entries.
// A missing endpoint represents an older or disabled deployment. Other failures retain
// a visible retry action, and concurrent clicks share the existing loading boundary.
async function load(): Promise<void> {
  if (loading.value) return
  loading.value = true
  failed.value = false
  try {
    configuration.value = await centralAuthAPI.configuration()
  } catch (error) {
    configuration.value = null
    failed.value = (error as { status?: number }).status !== 404
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>

<style scoped>
/* Google supplies this light surface, spacing, and font fallback in its HTML
   button configurator. Keep the imported gradient mark unchanged and preserve
   its intrinsic aspect ratio; other provider buttons retain the product theme.
   https://developers.google.com/identity/branding-guidelines */
.central-google-button {
  background-color: #fff; /* check-ui-allow: Google's approved light button requires a white fill, independent of the application's neutral surface palette. */
  border: 1px solid #747775;
  color: #1f1f1f;
  font-family: Roboto, Arial, sans-serif;
  font-size: 14px;
  font-weight: 500;
  line-height: 20px;
  min-height: 40px;
  padding: 8px 12px;
  gap: 10px; /* check-ui-allow: Google's official button spacing separates its mark from the action text. */
}
</style>
