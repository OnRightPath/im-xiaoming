<script setup lang="ts">
/**
 * Kyant LiquidToggle Port (`LiquidToggle.kt` from Kyant0/AndroidLiquidGlass)
 *
 * At rest: crisp luminous white pill capsule thumb on an interpolated capsule track.
 * On press/drag: thumb morphs into a magnifying transparent liquid-glass droplet
 * (1.36x scale + velocity-coupled jelly squash-and-stretch + white coat fade +
 * Kyant SDF lens refraction with chromatic dispersion + Ambient rim + InnerShadow).
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { vibrateTap } from '@/utils/touchHaptics'

const props = defineProps<{
  modelValue: boolean
  disabled?: boolean
  label?: string
}>()

const emit = defineEmits<{
  'update:modelValue': [value: boolean]
}>()

const TRACK_W = 48
const THUMB_W = 26
const BORDER = 1
const PAD = 2
const TRAVEL = TRACK_W - BORDER * 2 - PAD * 2 - THUMB_W // 16px exact inner travel

const pressing = ref(false)
const dragging = ref(false)
const fraction = ref(props.modelValue ? 1 : 0)
const stretchX = ref(1)
const stretchY = ref(1)

let activePointerId: number | null = null
let startX = 0
let startFraction = 0
let lastX = 0
let lastTime = 0
let handledByPointer = false
let pointerResetTimer: ReturnType<typeof setTimeout> | null = null

watch(
  () => props.modelValue,
  (val) => {
    if (!dragging.value) {
      fraction.value = val ? 1 : 0
    }
  },
)

const thumbStyle = computed(() => {
  const tx = fraction.value * TRAVEL
  const baseScale = pressing.value ? 1.34 : 1
  const sx = (baseScale * stretchX.value).toFixed(3)
  const sy = (baseScale * stretchY.value).toFixed(3)
  return {
    transform: `translate3d(${tx.toFixed(2)}px, 0, 0) scale(${sx}, ${sy})`,
  }
})

const trackStyle = computed(() => ({
  '--toggle-fraction': fraction.value.toFixed(3),
}))

function onPointerDown(e: PointerEvent) {
  if (props.disabled) return
  if (e.button !== 0 && e.pointerType === 'mouse') return
  const el = e.currentTarget as HTMLElement | null
  activePointerId = e.pointerId
  startX = e.clientX
  lastX = e.clientX
  lastTime = performance.now()
  startFraction = props.modelValue ? 1 : 0
  fraction.value = startFraction
  pressing.value = true
  dragging.value = false
  stretchX.value = 1
  stretchY.value = 1
  try {
    el?.setPointerCapture(e.pointerId)
  } catch {
    // Ignore in synthetic test environments.
  }
}

function onPointerMove(e: PointerEvent) {
  if (activePointerId === null || e.pointerId !== activePointerId) return
  const dx = e.clientX - startX
  if (!dragging.value && Math.abs(dx) > 3) {
    dragging.value = true
  }
  if (!dragging.value) return

  const nextFraction = Math.max(0, Math.min(1, startFraction + dx / TRAVEL))
  fraction.value = nextFraction

  // Kyant LiquidToggle.kt lines 315-317: velocity-coupled jelly squash-and-stretch
  const now = performance.now()
  const dt = Math.max(8, now - lastTime)
  const vel = ((e.clientX - lastX) / dt) * 1.4
  const vx = Math.max(-0.18, Math.min(0.18, vel * 0.75))
  const vy = Math.max(-0.18, Math.min(0.18, vel * 0.25))
  stretchX.value = 1 / (1 - Math.abs(vx))
  stretchY.value = 1 - Math.abs(vy)
  lastX = e.clientX
  lastTime = now
}

function finishPointer(commit: boolean) {
  if (activePointerId === null) return
  const wasDragging = dragging.value
  activePointerId = null
  pressing.value = false
  dragging.value = false
  stretchX.value = 1
  stretchY.value = 1

  if (!commit) {
    fraction.value = props.modelValue ? 1 : 0
    return
  }

  const nextVal = wasDragging ? fraction.value >= 0.5 : !props.modelValue
  fraction.value = nextVal ? 1 : 0
  handledByPointer = true
  if (pointerResetTimer) clearTimeout(pointerResetTimer)
  pointerResetTimer = setTimeout(() => {
    handledByPointer = false
    pointerResetTimer = null
  }, 40)
  vibrateTap(8)
  if (nextVal !== props.modelValue) {
    emit('update:modelValue', nextVal)
  }
}

function onClick() {
  if (props.disabled) return
  if (handledByPointer) {
    handledByPointer = false
    return
  }
  const nextVal = !props.modelValue
  fraction.value = nextVal ? 1 : 0
  vibrateTap(8)
  emit('update:modelValue', nextVal)
}

onBeforeUnmount(() => {
  if (pointerResetTimer) clearTimeout(pointerResetTimer)
})
</script>

<template>
  <button
    type="button"
    role="switch"
    class="glass-switch"
    :class="{ checked: fraction >= 0.5, pressing, dragging }"
    :style="trackStyle"
    :aria-checked="modelValue"
    :aria-label="label"
    :disabled="disabled"
    @pointerdown="onPointerDown"
    @pointermove="onPointerMove"
    @pointerup="finishPointer(true)"
    @pointercancel="finishPointer(false)"
    @click="onClick"
  >
    <span class="glass-switch-track-fill" aria-hidden="true" />
    <span
      class="glass-switch-thumb"
      :class="{ 'is-liquid': pressing }"
      :data-kyant-glass="pressing ? 'thumb' : undefined"
      :style="thumbStyle"
    />
  </button>
</template>

<style scoped>
.glass-switch {
  position: relative;
  display: inline-flex;
  align-items: center;
  width: 48px;
  height: 24px;
  padding: 2px;
  border-radius: 999px;
  background: var(--mon-track-bg);
  border: 1px solid var(--mon-card-border);
  box-shadow: inset 0 1px 2px rgba(15, 23, 42, 0.14);
  cursor: pointer;
  flex-shrink: 0;
  touch-action: none;
  overflow: visible;
  transition:
    border-color 200ms var(--ease-out),
    box-shadow 200ms var(--ease-out);
}

.glass-switch-track-fill {
  position: absolute;
  inset: -1px;
  border-radius: inherit;
  pointer-events: none;
  opacity: var(--toggle-fraction, 0);
  background: linear-gradient(
    180deg,
    color-mix(in srgb, var(--accent-solid) 86%, #ffffff) 0%,
    var(--accent-solid) 100%
  );
  box-shadow:
    inset 0 1px 0 rgba(255, 255, 255, 0.36),
    0 2px 10px -2px color-mix(in srgb, var(--accent-solid) 48%, transparent);
  transition: opacity 210ms var(--ease-liquid);
}

.glass-switch.dragging .glass-switch-track-fill {
  transition: none;
}

.glass-switch:focus-visible {
  outline: none;
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent-color) 26%, transparent);
}

/* Kyant LiquidToggle elongated pill capsule thumb */
.glass-switch-thumb {
  position: relative;
  z-index: 2;
  width: 26px;
  height: 18px;
  border-radius: 999px;
  background: linear-gradient(180deg, rgba(255, 255, 255, 0.99) 0%, rgba(244, 248, 254, 0.96) 100%);
  box-shadow:
    0 1px 2.5px rgba(15, 23, 42, 0.22),
    0 3px 8px -1px rgba(15, 23, 42, 0.14);
  transition:
    transform 240ms cubic-bezier(0.22, 1.24, 0.36, 1),
    background 180ms var(--ease-out),
    box-shadow 180ms var(--ease-out);
}

.glass-switch.pressing .glass-switch-thumb,
.glass-switch.dragging .glass-switch-thumb {
  will-change: transform;
}

.glass-switch.dragging .glass-switch-thumb {
  transition:
    background 140ms var(--ease-out),
    box-shadow 140ms var(--ease-out);
}

.glass-switch-thumb:not(.is-liquid) {
  backdrop-filter: none !important;
  -webkit-backdrop-filter: none !important;
}

/* Kyant LiquidToggle press-to-crystal-droplet morph (`LiquidToggle.kt:282-322`) */
.glass-switch-thumb.is-liquid {
  background: rgba(255, 255, 255, 0.14);
  backdrop-filter: blur(0.6px) saturate(165%);
  -webkit-backdrop-filter: blur(0.6px) saturate(165%);
  box-shadow:
    inset 0 4px 7px -2px rgba(0, 0, 0, 0.20),
    inset 0 -2px 4px rgba(255, 255, 255, 0.45),
    0 4px 12px rgba(15, 23, 42, 0.18);
}

/* Kyant AmbientHighlight dual-tone rim on pressed liquid droplet */
.glass-switch-thumb::before {
  content: '';
  position: absolute;
  inset: 0;
  border-radius: inherit;
  padding: 1px;
  pointer-events: none;
  opacity: 0;
  background: var(--kyant-rim-ambient);
  -webkit-mask: linear-gradient(#000 0 0) content-box, linear-gradient(#000 0 0);
  -webkit-mask-composite: xor;
  mask: linear-gradient(#000 0 0) content-box, linear-gradient(#000 0 0);
  mask-composite: exclude;
  transition: opacity 160ms var(--ease-out);
}

.glass-switch-thumb.is-liquid::before {
  opacity: 1;
}
</style>
