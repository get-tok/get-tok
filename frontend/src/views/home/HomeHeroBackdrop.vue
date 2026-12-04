<template>
  <div
    class="home-hero-backdrop pointer-events-none absolute inset-0 z-0 select-none overflow-hidden"
    aria-hidden="true"
    data-testid="home-hero-backdrop"
    :data-palette="isDark ? 'dark' : 'light'"
  >
    <LightTunnel
      :cable-color="isDark ? '#22d3ee' : '#0891b2'"
      :pulse-color="isDark ? '#67e8f9' : '#0e7490'"
      :tunnel-color="isDark ? '#164e63' : '#cffafe'"
      :light-mode="!isDark"
      :opacity="isDark ? 0.8 : 0.55"
      :cable-count="36"
      :speed="0.15"
      :size="1.3"
      :fade-near="0.35"
      :bend="0.32"
      :sway="0.35"
      :dpr="1"
      :click-surge="false"
      :intro="false"
    />
  </div>
</template>

<script setup lang="ts">
import { useTheme } from '@/composables/useTheme'
import LightTunnel from './vendor/LightTunnel.vue'

// HomeHeroBackdrop.vue adapts the pinned Vue Bits Light Tunnel to GetTok's
// hero. Its decorative layer preserves content contrast and pointer access,
// limits canvas pixel density, and keeps a subtle CSS fallback when WebGL2
// is unavailable. The upstream component owns its animation and cleanup.

// Read the shared reactive theme so the shader's light and dark palettes
// update without recreating the hero or relying on a separate theme observer.
const { isDark } = useTheme()
</script>

<style scoped>
/* Fade the effect at the edges and behind the central hero copy. The radial
   background also remains visible when the browser cannot initialize WebGL2. */
.home-hero-backdrop {
  background: radial-gradient(
    ellipse at center,
    transparent 20%,
    rgb(8 145 178 / 5%) 55%,
    transparent 90%
  );
  mask-image: radial-gradient(
    ellipse at center,
    transparent 7%,
    black 40%,
    black 66%,
    transparent 100%
  );
}

.home-hero-backdrop[data-palette='dark'] {
  background: radial-gradient(
    ellipse at center,
    transparent 20%,
    rgb(34 211 238 / 8%) 55%,
    transparent 90%
  );
}
</style>
