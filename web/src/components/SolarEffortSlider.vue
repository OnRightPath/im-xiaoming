<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { vibrateTap } from '@/utils/touchHaptics'

export interface EffortChoice {
  value: string
  label: string
  title: string
}

const props = defineProps<{
  choices: EffortChoice[]
  modelValue: string
  defaultValue?: string
}>()

const emit = defineEmits<{
  (e: 'select', value: string, opts: { autoClose: boolean }): void
  (e: 'preview', choice: EffortChoice | null): void
}>()

const haloGradId = `celestial-effort-halo-${useId()}`

const stageEl = ref<HTMLElement | null>(null)
const stageW = ref(256)
const stageH = 46
const padX = 16
const horizonY = 37
const arcRise = 24
const RAY_COUNT = 8

const dragging = ref(false)
const previewIdx = ref<number | null>(null)
const isDarkTheme = ref(detectDarkTheme())

function detectDarkTheme(): boolean {
  if (typeof document === 'undefined') return false
  const root = document.documentElement
  return (
    root.getAttribute('data-theme') === 'dark' ||
    root.getAttribute('data-theme-base') === 'dark'
  )
}

const activeIndex = computed(() => {
  const idx = props.choices.findIndex((c) => c.value === props.modelValue)
  return idx >= 0 ? idx : 0
})

const visualIndex = computed(() => (previewIdx.value !== null ? previewIdx.value : activeIndex.value))

function stopRatio(idx: number): number {
  const n = props.choices.length
  if (n <= 1) return 0.5
  return idx / (n - 1)
}

function stopPct(idx: number): number {
  return stopRatio(idx) * 100
}

function arcX(t: number): number {
  const usable = Math.max(20, stageW.value - padX * 2)
  return padX + t * usable
}

function arcY(t: number): number {
  return horizonY - arcRise * Math.sin(t * Math.PI * 0.5)
}

function buildArcPath(tStart: number, tEnd: number): string {
  const s = Math.max(0, Math.min(1, tStart))
  const e = Math.max(0, Math.min(1, tEnd))
  if (e - s <= 0.001) return ''
  const steps = Math.max(8, Math.round((e - s) * 32))
  let d = ''
  for (let i = 0; i <= steps; i++) {
    const t = s + ((e - s) * i) / steps
    const x = arcX(t).toFixed(2)
    const y = arcY(t).toFixed(2)
    d += i === 0 ? `M ${x} ${y}` : ` L ${x} ${y}`
  }
  return d
}

// Geometrically accurate lunar phase path (left lit limb + elliptical terminator).
// litFraction: 0.28 (crescent) -> 0.50 (half) -> 0.76 (waxing gibbous) -> 1.0 (full moon)
function buildMoonPhasePath(r: number, litFraction: number): string {
  const p = Math.max(0.05, Math.min(1, litFraction))
  const rStr = r.toFixed(2)
  const topY = (-r).toFixed(2)
  const outer = `M 0 ${topY} A ${rStr} ${rStr} 0 0 0 0 ${rStr}`
  const k = 2 * p - 1
  if (Math.abs(k) < 0.015) {
    return `${outer} L 0 ${topY} Z`
  }
  const rx = Math.max(0.05, Math.abs(k) * r).toFixed(2)
  const sweep = k > 0 ? 0 : 1
  return `${outer} A ${rx} ${rStr} 0 0 ${sweep} 0 ${topY} Z`
}

function lerpRgb(
  a: [number, number, number],
  b: [number, number, number],
  t: number,
  alpha = 1,
): string {
  const f = Math.max(0, Math.min(1, t))
  const r = Math.round(a[0] + (b[0] - a[0]) * f)
  const g = Math.round(a[1] + (b[1] - a[1]) * f)
  const bl = Math.round(a[2] + (b[2] - a[2]) * f)
  return alpha >= 0.999 ? `rgb(${r}, ${g}, ${bl})` : `rgba(${r}, ${g}, ${bl}, ${alpha.toFixed(3)})`
}

// Smooth transition progress (0..1); completely idle when settled.
const simRatio = ref(stopRatio(activeIndex.value))

const bodyX = computed(() => arcX(simRatio.value))
const bodyY = computed(() => arcY(simRatio.value))

const traversedArcPath = computed(() => buildArcPath(0, simRatio.value))
const remainingArcPath = computed(() => buildArcPath(simRatio.value, 1))

const stopPoints = computed(() =>
  props.choices.map((c, idx) => {
    const r = stopRatio(idx)
    return {
      value: c.value,
      x: arcX(r),
      y: arcY(r),
      active: idx <= visualIndex.value,
      current: idx === visualIndex.value,
    }
  }),
)

const DAY_LOW: [number, number, number] = [214, 126, 70]
const DAY_MAX: [number, number, number] = [238, 166, 32]
const NIGHT_LOW: [number, number, number] = [156, 176, 204]
const NIGHT_MAX: [number, number, number] = [234, 242, 255]

const palette = computed(() => {
  const t = simRatio.value
  const boost = dragging.value ? 0.08 : 0
  if (isDarkTheme.value) {
    return {
      body: lerpRgb(NIGHT_LOW, NIGHT_MAX, t),
      arc: lerpRgb(NIGHT_LOW, NIGHT_MAX, t, 0.36 + t * 0.34),
      stopActive: lerpRgb(NIGHT_LOW, NIGHT_MAX, t, 0.65 + t * 0.28),
      haloInner: lerpRgb([196, 218, 250], [226, 238, 255], t, 0.09 + t * 0.19 + boost),
      haloOuter: 'rgba(210, 228, 255, 0)',
    }
  }
  return {
    body: lerpRgb(DAY_LOW, DAY_MAX, t),
    arc: lerpRgb(DAY_LOW, DAY_MAX, t, 0.56 + t * 0.22),
    stopActive: lerpRgb(DAY_LOW, DAY_MAX, t, 0.78 + t * 0.16),
    haloInner: lerpRgb(DAY_LOW, DAY_MAX, t, 0.10 + t * 0.16 + boost),
    haloOuter: 'rgba(238, 166, 32, 0)',
  }
})

const bodyRadius = computed(() => {
  if (isDarkTheme.value) return dragging.value ? 6.3 : 5.6
  return dragging.value ? 6.1 : 5.4
})

const haloRadius = computed(() => {
  const t = simRatio.value
  return dragging.value ? 16.5 : 12.5 + t * 3.8
})

// Day sun rays (8 minimal ticks growing smoothly with intensity)
const sunRays = computed(() => {
  if (isDarkTheme.value) return []
  const len = simRatio.value * 3.5
  if (len <= 0.25) return []
  const start = bodyRadius.value + 2.0
  const end = start + len
  const rotOffset = simRatio.value * (Math.PI / 8)
  const rays: { x1: number; y1: number; x2: number; y2: number }[] = []
  for (let i = 0; i < RAY_COUNT; i++) {
    const a = (i * Math.PI * 2) / RAY_COUNT + rotOffset
    const cos = Math.cos(a)
    const sin = Math.sin(a)
    rays.push({
      x1: cos * start,
      y1: sin * start,
      x2: cos * end,
      y2: sin * end,
    })
  }
  return rays
})

// Night moon phase (waxes cleanly from crescent at low to full moon at max)
const moonPhasePath = computed(() => {
  if (!isDarkTheme.value) return ''
  const litFraction = 0.28 + simRatio.value * 0.72
  return buildMoonPhasePath(bodyRadius.value, litFraction)
})

const moonEarthshineOpacity = computed(() => Math.max(0, 1 - simRatio.value * 1.15))

// ── Pointer Scrubbing ──
let pointerId: number | null = null
let lastDetent = -1
let dragRect: DOMRect | null = null

function ratioFromClientX(clientX: number, cachedRect?: DOMRect | null): { ratio: number; detent: number } {
  const el = stageEl.value
  const n = Math.max(1, props.choices.length)
  if (!el || n <= 1) return { ratio: stopRatio(0), detent: 0 }
  const rect = cachedRect || el.getBoundingClientRect()
  const usable = Math.max(1, rect.width - padX * 2)
  const ratio = Math.max(0, Math.min(1, (clientX - rect.left - padX) / usable))
  const detent = Math.round(ratio * (n - 1))
  return { ratio, detent }
}

function onPointerDown(e: PointerEvent) {
  if (e.button !== 0 && e.pointerType === 'mouse') return
  const el = stageEl.value
  if (!el || props.choices.length === 0) return
  stopTransition()
  pointerId = e.pointerId
  lastDetent = activeIndex.value
  dragRect = el.getBoundingClientRect()
  try {
    el.setPointerCapture(e.pointerId)
  } catch {
    // Ignore synthetic events.
  }
  const { ratio, detent } = ratioFromClientX(e.clientX, dragRect)
  simRatio.value = ratio
  dragging.value = true
  previewIdx.value = detent
  emit('preview', props.choices[detent] || null)
  if (detent !== lastDetent) {
    lastDetent = detent
    vibrateTap(6)
  }
}

function onPointerMove(e: PointerEvent) {
  if (pointerId === null || e.pointerId !== pointerId) return
  const { ratio, detent } = ratioFromClientX(e.clientX, dragRect)
  simRatio.value = ratio
  previewIdx.value = detent
  emit('preview', props.choices[detent] || null)
  if (detent !== lastDetent) {
    lastDetent = detent
    vibrateTap(6)
  }
}

function finishPointer(e: PointerEvent, commit: boolean) {
  if (pointerId === null || e.pointerId !== pointerId) return
  const el = stageEl.value
  try {
    if (el?.hasPointerCapture(e.pointerId)) {
      el.releasePointerCapture(e.pointerId)
    }
  } catch {
    // Ignore.
  }
  const { detent } = ratioFromClientX(e.clientX, dragRect)
  dragRect = null
  pointerId = null
  dragging.value = false
  previewIdx.value = null
  emit('preview', null)

  const choice = commit ? props.choices[detent] : null
  if (choice) {
    emit('select', choice.value, { autoClose: false })
  }

  if (reducedMotion) {
    simRatio.value = stopRatio(choice ? detent : activeIndex.value)
  } else {
    scheduleTransition()
  }
}

function selectByIndex(idx: number) {
  const c = props.choices[idx]
  if (!c) return
  emit('select', c.value, { autoClose: false })
  if (reducedMotion) {
    simRatio.value = stopRatio(idx)
  } else {
    scheduleTransition()
  }
}

// ── Transition-Only Animation Loop (~240ms settle, zero idle CPU) ──
let rafId: number | null = null
let lastFrame = 0
let ro: ResizeObserver | null = null
let themeObserver: MutationObserver | null = null
let motionMedia: MediaQueryList | null = null
let reducedMotion = false

function stopTransition() {
  if (rafId !== null) {
    cancelAnimationFrame(rafId)
    rafId = null
  }
}

function scheduleTransition() {
  if (dragging.value) return
  const target = stopRatio(activeIndex.value)
  if (reducedMotion || (typeof document !== 'undefined' && document.hidden)) {
    stopTransition()
    simRatio.value = target
    return
  }
  if (Math.abs(target - simRatio.value) <= 0.001) {
    stopTransition()
    simRatio.value = target
    return
  }
  if (rafId !== null) return
  lastFrame = 0
  rafId = requestAnimationFrame(tick)
}

function tick(now: number) {
  rafId = null
  if (dragging.value) return
  if (typeof document !== 'undefined' && document.hidden) {
    simRatio.value = stopRatio(activeIndex.value)
    return
  }
  if (lastFrame === 0) lastFrame = now
  const dt = Math.min(0.05, Math.max(0.001, (now - lastFrame) / 1000))
  lastFrame = now

  const target = stopRatio(activeIndex.value)
  const diff = target - simRatio.value
  if (Math.abs(diff) <= 0.001) {
    simRatio.value = target
    return
  }
  simRatio.value += diff * Math.min(1, dt * 18)
  rafId = requestAnimationFrame(tick)
}

watch(() => stopRatio(activeIndex.value), (ratio) => {
  if (dragging.value) return
  if (reducedMotion) {
    stopTransition()
    simRatio.value = ratio
  } else {
    scheduleTransition()
  }
})

watch(() => props.choices, () => {
  // A live model/agent update invalidates any pointer preview from the old list.
  if (pointerId !== null) {
    try { stageEl.value?.releasePointerCapture(pointerId) } catch { /* Synthetic pointer. */ }
  }
  pointerId = null
  dragRect = null
  dragging.value = false
  previewIdx.value = null
  emit('preview', null)
  scheduleTransition()
})

function onReducedMotionChange(e: MediaQueryListEvent) {
  reducedMotion = e.matches
  if (reducedMotion && !dragging.value) {
    stopTransition()
    simRatio.value = stopRatio(activeIndex.value)
  }
}

onMounted(() => {
  isDarkTheme.value = detectDarkTheme()

  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    motionMedia = window.matchMedia('(prefers-reduced-motion: reduce)')
    reducedMotion = motionMedia.matches
    motionMedia.addEventListener?.('change', onReducedMotionChange)
  }

  if (typeof MutationObserver !== 'undefined' && typeof document !== 'undefined') {
    themeObserver = new MutationObserver(() => {
      isDarkTheme.value = detectDarkTheme()
    })
    themeObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme', 'data-theme-base'],
    })
  }

  if (stageEl.value) {
    stageW.value = Math.max(180, stageEl.value.clientWidth || 256)
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver((entries) => {
        const w = entries[0]?.contentRect?.width
        if (w && w > 80) stageW.value = w
      })
      ro.observe(stageEl.value)
    }
  }

  simRatio.value = stopRatio(activeIndex.value)
})

onBeforeUnmount(() => {
  stopTransition()
  motionMedia?.removeEventListener?.('change', onReducedMotionChange)
  motionMedia = null
  themeObserver?.disconnect()
  themeObserver = null
  ro?.disconnect()
  ro = null
})
</script>

<template>
  <div
    class="solar-slider"
    :class="{ dragging }"
    :data-celestial-mode="isDarkTheme ? 'moon' : 'sun'"
    role="slider"
    :aria-label="tr('思考强度')"
    :aria-valuemin="0"
    :aria-valuemax="Math.max(0, choices.length - 1)"
    :aria-valuenow="visualIndex"
    :aria-valuetext="choices[visualIndex]?.label || ''"
    tabindex="0"
    @keydown.left.prevent="activeIndex > 0 && selectByIndex(activeIndex - 1)"
    @keydown.right.prevent="activeIndex < choices.length - 1 && selectByIndex(activeIndex + 1)"
    @keydown.home.prevent="choices.length > 0 && selectByIndex(0)"
    @keydown.end.prevent="choices.length > 0 && selectByIndex(choices.length - 1)"
  >
    <div
      ref="stageEl"
      class="solar-stage"
      @pointerdown="onPointerDown"
      @pointermove="onPointerMove"
      @pointerup="finishPointer($event, true)"
      @pointercancel="finishPointer($event, false)"
    >
      <svg
        class="solar-svg"
        :viewBox="`0 0 ${stageW} ${stageH}`"
        :width="stageW"
        :height="stageH"
        preserveAspectRatio="none"
      >
        <defs>
          <radialGradient :id="haloGradId" cx="50%" cy="50%" r="50%">
            <stop offset="0%" :stop-color="palette.haloInner" />
            <stop offset="100%" :stop-color="palette.haloOuter" />
          </radialGradient>
        </defs>

        <!-- Horizon hairline -->
        <line
          :x1="padX - 8"
          :y1="horizonY"
          :x2="stageW - padX + 8"
          :y2="horizonY"
          class="celestial-horizon"
        />

        <!-- Remaining ascent trajectory (dotted) -->
        <path
          v-if="remainingArcPath"
          :d="remainingArcPath"
          class="celestial-arc-rest"
        />

        <!-- Traversed ascent trajectory (solid) -->
        <path
          v-if="traversedArcPath"
          :d="traversedArcPath"
          class="celestial-arc-active"
          :stroke="palette.arc"
        />

        <!-- Detent dots along arc -->
        <circle
          v-for="pt in stopPoints"
          :key="`stop-${pt.value}`"
          :cx="pt.x"
          :cy="pt.y"
          :r="pt.current ? 2.1 : 1.55"
          :fill="pt.active ? palette.stopActive : 'var(--effort-dot-idle)'"
        />

        <!-- Celestial Knob: Sunrise (Day) / Waxing Moonrise (Night) -->
        <g :transform="`translate(${bodyX.toFixed(2)}, ${bodyY.toFixed(2)})`" class="celestial-knob">
          <circle
            cx="0"
            cy="0"
            :r="haloRadius"
            :fill="`url(#${haloGradId})`"
            class="celestial-halo"
          />

          <template v-if="isDarkTheme">
            <!-- Faint earthshine contour keeps crescent grounded as a tactile knob -->
            <circle
              v-if="moonEarthshineOpacity > 0.02"
              cx="0"
              cy="0"
              :r="bodyRadius"
              class="moon-earthshine"
              :opacity="moonEarthshineOpacity"
            />
            <!-- Waxing lunar phase (crescent -> half -> gibbous -> full moon) -->
            <path
              :d="moonPhasePath"
              :fill="palette.body"
              transform="rotate(-22)"
              class="moon-phase"
            />
          </template>

          <template v-else>
            <!-- Minimal sun rays (grow cleanly with effort, absent at low) -->
            <g
              v-if="sunRays.length"
              class="sun-rays"
              :stroke="palette.body"
              :stroke-opacity="0.45 + simRatio * 0.45"
            >
              <line
                v-for="(ray, idx) in sunRays"
                :key="idx"
                :x1="ray.x1.toFixed(2)"
                :y1="ray.y1.toFixed(2)"
                :x2="ray.x2.toFixed(2)"
                :y2="ray.y2.toFixed(2)"
              />
            </g>
            <!-- Crisp sun disc -->
            <circle
              cx="0"
              cy="0"
              :r="bodyRadius"
              :fill="palette.body"
              class="sun-disc"
            />
          </template>
        </g>
      </svg>
    </div>

    <!-- Crisp Stop Labels Under Detents -->
    <div class="solar-ticks" :style="{ margin: `0 ${padX}px` }">
      <button
        v-for="(c, idx) in choices"
        :key="c.value"
        type="button"
        class="solar-tick"
        :class="{
          active: idx === visualIndex,
          'is-default': Boolean(defaultValue) && c.value === defaultValue,
          first: idx === 0,
          last: idx === choices.length - 1,
        }"
        :style="{ left: `${stopPct(idx)}%` }"
        :title="c.title"
        @pointerdown.stop
        @click.stop="selectByIndex(idx)"
      >
        <span>{{ c.label }}</span>
        <svg
          v-if="Boolean(defaultValue) && c.value === defaultValue"
          class="solar-tick-star"
          viewBox="0 0 24 24"
          width="9"
          height="9"
          aria-hidden="true"
        >
          <path
            d="M12 2.4l2.92 5.92 6.53.95-4.72 4.6 1.11 6.5L12 17.3l-5.84 3.07 1.11-6.5-4.72-4.6 6.53-.95L12 2.4z"
            fill="currentColor"
          />
        </svg>
      </button>
    </div>
  </div>
</template>

<style scoped>
.solar-slider {
  outline: none;
  user-select: none;
  -webkit-user-select: none;
}
.solar-slider:focus-visible .solar-stage {
  box-shadow: 0 0 0 1.5px color-mix(in srgb, var(--accent-color) 42%, transparent);
}

.solar-stage {
  position: relative;
  width: 100%;
  height: 46px;
  border-radius: 11px;
  background: var(--solar-stage-bg, transparent);
  touch-action: none;
  cursor: grab;
  overflow: visible;
}
.solar-slider.dragging .solar-stage {
  cursor: grabbing;
}
.solar-stage:hover .celestial-halo {
  transform: scale(1.1);
}

.solar-svg {
  display: block;
  width: 100%;
  height: 100%;
  overflow: visible;
}

.celestial-horizon {
  stroke: var(--effort-rail-bg);
  stroke-width: 1;
  stroke-linecap: round;
}

.celestial-arc-rest {
  fill: none;
  stroke: var(--effort-dot-idle);
  stroke-width: 1.1;
  stroke-dasharray: 1.4 3.2;
  stroke-linecap: round;
  opacity: 0.72;
}

.celestial-arc-active {
  fill: none;
  stroke-width: 1.5;
  stroke-linecap: round;
}

.celestial-halo {
  transform-box: fill-box;
  transform-origin: center;
  transition: transform 180ms var(--ease-spring), r 160ms var(--ease-spring);
}

.sun-rays {
  stroke-width: 1.2;
  stroke-linecap: round;
}

.sun-disc {
  transition: r 140ms var(--ease-spring);
}

.moon-earthshine {
  fill: rgba(182, 204, 232, 0.11);
  stroke: rgba(198, 218, 244, 0.24);
  stroke-width: 0.65;
  transition: r 140ms var(--ease-spring);
}

.solar-ticks {
  position: relative;
  height: calc(24px * var(--ui-scale));
  margin-top: 3px;
}

.solar-tick {
  position: absolute;
  top: 1px;
  transform: translateX(-50%);
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 2px 4px;
  border-radius: 6px;
  font-size: var(--ui-font-meta);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  background: transparent;
  transition: color 160ms var(--ease-out);
}
.solar-tick-star {
  color: var(--default-star-color, #d98a18);
  flex-shrink: 0;
}
.solar-tick.first {
  transform: translateX(0);
}
.solar-tick.last {
  transform: translateX(-100%);
}
.solar-tick:hover:not(.active) {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.solar-tick.active {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-weight: 650;
}

@media (max-width: 680px) {
  .solar-stage {
    height: 50px;
  }
  .solar-ticks {
    height: calc(26px * var(--ui-scale));
  }
  .solar-tick {
    font-size: var(--ui-font-sub);
  }
}
</style>
