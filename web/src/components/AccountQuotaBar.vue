<script setup lang="ts">
import { t as tr } from '@/i18n'
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'

export interface QuotaWindow {
  label: string
  shortLabel?: string
  remaining: number | null
  resetAt?: string
}

const props = defineProps<{
  label: string
  groupLabel?: string
  unavailableLabel: string
  windows: QuotaWindow[]
}>()

function isAvailable(value: number | null): value is number {
  return value != null && Number.isFinite(value)
}

function clamp(value: number): number {
  return Math.max(0, Math.min(100, value))
}

function levelClass(value: number | null): string {
  if (!isAvailable(value)) return 'is-unavailable'
  if (value <= 15) return 'is-critical'
  if (value <= 35) return 'is-warn'
  return 'is-ok'
}

function windowTitle(window: QuotaWindow): string {
  const value = isAvailable(window.remaining) ? `${Math.round(clamp(window.remaining))}%` : props.unavailableLabel
  const reset = window.resetAt ? new Date(window.resetAt) : null
  const resetStr = reset && Number.isFinite(reset.getTime()) && reset.getUTCFullYear() > 1971
    ? tr(" · 重置于 {0}", [reset.toLocaleString()])
    : ''
  return `${props.label} · ${window.label} ${value}${resetStr}`
}

// Event-driven sheen: pulse once on mount / quota change and on hover, staying 0fps at idle
const shimmering = ref(false)
let shimmerTimer: number | null = null

function triggerShimmer() {
  if (typeof window === 'undefined') return
  if (!props.windows.some((w) => isAvailable(w.remaining))) return
  if (shimmerTimer !== null) {
    window.clearTimeout(shimmerTimer)
    shimmerTimer = null
  }
  shimmering.value = true
  shimmerTimer = window.setTimeout(() => {
    shimmering.value = false
    shimmerTimer = null
  }, 960)
}

watch(
  () => props.windows.map((w) => w.remaining).join(','),
  () => triggerShimmer(),
)

onMounted(() => {
  triggerShimmer()
})

onBeforeUnmount(() => {
  if (shimmerTimer !== null) {
    window.clearTimeout(shimmerTimer)
    shimmerTimer = null
  }
})
</script>

<template>
  <span class="quota-group" :class="{ shimmering }" :aria-label="label" data-account-quota>
    <span v-if="groupLabel" class="quota-group-name">{{ groupLabel }}</span>
    <template v-for="(window, idx) in windows" :key="window.label">
      <span v-if="idx > 0" class="quota-sep" aria-hidden="true" />
      <span
        class="quota-metric"
        :class="levelClass(window.remaining)"
        :title="windowTitle(window)"
      >
        <span class="quota-tag">{{ window.shortLabel || window.label }}</span>
        <span
          class="quota-track"
          role="progressbar"
          :aria-label="window.label"
          :aria-valuenow="isAvailable(window.remaining) ? Math.round(clamp(window.remaining)) : undefined"
          aria-valuemin="0"
          aria-valuemax="100"
          :aria-valuetext="isAvailable(window.remaining) ? `${Math.round(clamp(window.remaining))}%` : unavailableLabel"
        >
          <span
            v-if="isAvailable(window.remaining)"
            class="quota-fill"
            :style="{ width: `${clamp(window.remaining)}%` }"
          />
        </span>
        <span class="quota-val">
          {{ isAvailable(window.remaining) ? `${Math.round(clamp(window.remaining))}%` : '—' }}
        </span>
      </span>
    </template>
  </span>
</template>

<style scoped>
/* Original im 小明 Frosted Glass Quota Pill — strictly aligned to 28px composer row */
.quota-group {
  display: inline-flex;
  align-items: center;
  height: 28px;
  gap: 7px;
  white-space: nowrap;
  line-height: 1;
}
.quota-group-name {
  max-width: 64px;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: 11px;
  font-weight: 500;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.quota-sep {
  width: 1px;
  height: 11px;
  background: var(--glass-border-strong);
  flex-shrink: 0;
}
.quota-metric {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 28px;
}
.quota-tag {
  font-family: var(--font-mono);
  font-size: 10.5px;
  font-weight: 600;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.quota-track {
  position: relative;
  display: inline-block;
  width: 40px;
  height: 5px;
  border-radius: var(--radius-pill);
  background: var(--quota-track-bg);
  box-shadow: var(--quota-track-shadow);
  overflow: hidden;
  flex-shrink: 0;
}
.quota-fill {
  position: relative;
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--quota-fill-ok);
  overflow: hidden;
  transition: width 320ms var(--ease-out), background 240ms var(--ease-out);
}
.quota-fill::after {
  content: '';
  position: absolute;
  inset: 0;
  background: var(--quota-shimmer);
  transform: translate3d(-110%, 0, 0);
  opacity: 0;
  pointer-events: none;
}
.quota-group.shimmering .quota-fill::after,
.quota-group:hover .quota-fill::after {
  opacity: 1;
  animation: quota-shimmer 920ms ease-out 1 forwards;
}
@keyframes quota-shimmer {
  0% { transform: translate3d(-110%, 0, 0); }
  100% { transform: translate3d(130%, 0, 0); }
}
.quota-val {
  font-family: var(--font-mono);
  font-size: 11px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.quota-metric.is-warn .quota-fill {
  background: var(--quota-fill-warn);
  background-size: 200% 100%;
}
.quota-metric.is-warn .quota-val {
  color: var(--warn);
}
.quota-metric.is-critical .quota-fill {
  background: var(--quota-fill-crit);
  background-size: 200% 100%;
}
.quota-metric.is-critical .quota-val {
  color: var(--danger);
}
.quota-metric.is-unavailable .quota-val {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

@media (max-width: 680px) {
  .quota-group {
    height: 32px;
    gap: 5px;
  }
  .quota-metric {
    height: 32px;
    gap: 3px;
  }
  .quota-tag {
    font-size: 10px;
  }
  .quota-val {
    font-size: 10.5px;
  }
  .quota-track {
    display: none;
  }
}
@media (max-width: 360px) {
  .quota-sep,
  .quota-metric:nth-of-type(n + 2) {
    display: none;
  }
}
@media (prefers-reduced-motion: reduce) {
  .quota-fill {
    transition: none;
    animation: none;
  }
  .quota-fill::after {
    animation: none;
    display: none;
  }
}
</style>
