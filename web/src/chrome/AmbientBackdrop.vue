<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import SkyLight from './ambient/SkyLight.vue'
import DayScene from './ambient/DayScene.vue'
import NightScene from './ambient/NightScene.vue'
import type { SceneMotion } from './ambient/scene'
import {
  THREAD_SCENE_VARIANT_COUNT,
  buildConstellations,
  computeSwitchWaveTimings,
  createDayRiverVisitor,
  createDaySkySeagulls,
  createMeteorBurst,
  createNightSatellite,
  deriveThreadScenePose,
  rampPlaybackRate,
  type ActiveDayVisitor,
  type ActiveMeteor,
  type ActiveNightSatellite,
  type DayRiverVisitorKind,
  type SwitchWaveTimings,
  type ThreadSwitchDirection,
  type ThreadSwitchOrigin,
} from './ambientDirector'

const props = defineProps<{
  running?: boolean
  hideDaySun?: boolean
  arrivalTick?: number
  threadKey?: string
  switchDirection?: ThreadSwitchDirection
  switchOrigin?: ThreadSwitchOrigin | null
}>()

const threadVariants = Array.from({ length: THREAD_SCENE_VARIANT_COUNT }, (_, i) => i)

const constellations = buildConstellations(285)

// Reactive animation director state
const isDarkTheme = ref(false)
const reducedMotion = ref(false)
const pageHidden = ref(typeof document !== 'undefined' ? document.visibilityState === 'hidden' : false)
const typingPaused = ref(false)
const motionActive = ref(Boolean(props.running))
const ignitionKey = ref(0)
const ignitionActive = ref(false)
const finishKey = ref(0)
const finishActive = ref(false)
const switchKey = ref(0)
const switchActive = ref(false)
const activeWave = ref<SwitchWaveTimings | null>(null)

const activeConstellationIndex = ref(0)
const constellationCycleKey = ref(0)
const constellationActive = ref(false)

const activeMeteors = ref<ActiveMeteor[]>([])
const activeNightSatellite = ref<ActiveNightSatellite | null>(null)
const activeDaySkyVisitors = ref<ActiveDayVisitor[]>([])
const activeDayRiverVisitors = ref<ActiveDayVisitor[]>([])

const day = ref<InstanceType<typeof DayScene> | null>(null)
const night = ref<InstanceType<typeof NightScene> | null>(null)

let uidCounter = 1
const nextUid = () => uidCounter++
let lastMeteorPreset = -1
let lastDayRiverKind: DayRiverVisitorKind | null = null
let nightEventCount = 0

let meteorTimer: number | null = null
let constellationTimer: number | null = null
let daySkyTimer: number | null = null
let dayRiverTimer: number | null = null
let ignitionTimer: number | null = null
let finishTimer: number | null = null
let switchTimer: number | null = null
let settleTimer: number | null = null
let typingTimer: number | null = null
const TYPING_PAUSE_MS = 1000
const cleanupTimers = new Set<number>()
let cancelRamp: (() => void) | null = null
let themeObserver: MutationObserver | null = null
let motionMedia: MediaQueryList | null = null

const isRunning = computed(() => Boolean(props.running))
const normalizedThreadKey = computed(() => (props.threadKey || '').trim())
const hasThreadContext = computed(() => Boolean(normalizedThreadKey.value))
const threadPose = computed(() => deriveThreadScenePose(normalizedThreadKey.value))

const sceneMotion = computed<SceneMotion>(() => ({
  threadPose: threadPose.value,
  activeWave: activeWave.value,
  switchActive: switchActive.value,
  switchKey: switchKey.value,
  ignitionActive: ignitionActive.value,
  ignitionKey: ignitionKey.value,
  finishActive: finishActive.value,
  finishKey: finishKey.value,
}))

// Cap backing texture of radial wave at 512x512 (~1MB instead of ~45MB) and scale on GPU
const BASE_WAVE_DIAMETER = 512

const radialWaveBoxStyle = computed(() => {
  const w = activeWave.value
  if (!w) return undefined
  const scale = (w.maxRadiusPx * 2) / BASE_WAVE_DIAMETER
  return {
    left: `${w.originPxX}px`,
    top: `${w.originPxY}px`,
    width: `${BASE_WAVE_DIAMETER}px`,
    height: `${BASE_WAVE_DIAMETER}px`,
    marginLeft: `${-BASE_WAVE_DIAMETER / 2}px`,
    marginTop: `${-BASE_WAVE_DIAMETER / 2}px`,
    transform: `scale(${scale.toFixed(4)})`,
  }
})

const radialOriginBloomStyle = computed(() => {
  const w = activeWave.value
  if (!w) return undefined
  return {
    left: `${w.originPxX}px`,
    top: `${w.originPxY}px`,
  }
})

function detectDarkTheme(): boolean {
  if (typeof document === 'undefined') return false
  const root = document.documentElement
  return root.getAttribute('data-theme') === 'dark' || root.getAttribute('data-theme-base') === 'dark'
}

function scheduleCleanup(fn: () => void, ms: number) {
  if (typeof window === 'undefined') return
  const id = window.setTimeout(() => {
    cleanupTimers.delete(id)
    fn()
  }, ms)
  cleanupTimers.add(id)
}

function clearSchedulerLoops() {
  if (meteorTimer !== null) {
    window.clearTimeout(meteorTimer)
    meteorTimer = null
  }
  if (constellationTimer !== null) {
    window.clearTimeout(constellationTimer)
    constellationTimer = null
  }
  if (daySkyTimer !== null) {
    window.clearTimeout(daySkyTimer)
    daySkyTimer = null
  }
  if (dayRiverTimer !== null) {
    window.clearTimeout(dayRiverTimer)
    dayRiverTimer = null
  }
}

function applyPlaybackSpeed(runningNow: boolean, immediate = false) {
  if (cancelRamp) {
    cancelRamp()
    cancelRamp = null
  }
  if (pageHidden.value) return
  const targetRate = runningNow ? 1 : 0.38
  const durationMs = immediate ? 0 : runningNow ? 520 : 880
  const scene = isDarkTheme.value ? night.value : day.value
  cancelRamp = rampPlaybackRate(scene?.playbackTargets() ?? [], targetRate, durationMs, reducedMotion.value)
}

function spawnNightSurprise() {
  if (pageHidden.value || !isRunning.value || !isDarkTheme.value || reducedMotion.value) return
  nightEventCount++

  if (nightEventCount >= 3 && !activeNightSatellite.value && Math.random() < 0.24) {
    const sat = createNightSatellite(nextUid)
    activeNightSatellite.value = sat
    scheduleCleanup(() => {
      if (activeNightSatellite.value?.uid === sat.uid) {
        activeNightSatellite.value = null
      }
    }, sat.durationMs + 350)
  } else {
    const { meteors, presetIndex } = createMeteorBurst(nextUid, lastMeteorPreset)
    lastMeteorPreset = presetIndex
    activeMeteors.value = [...activeMeteors.value, ...meteors]
    for (const m of meteors) {
      scheduleCleanup(
        () => {
          activeMeteors.value = activeMeteors.value.filter((item) => item.uid !== m.uid)
        },
        m.durationMs + m.delayMs + 280,
      )
    }
  }

  const nextDelay = 4200 + Math.round(Math.random() * 3600)
  meteorTimer = window.setTimeout(spawnNightSurprise, nextDelay)
}

function runConstellationCycle() {
  if (pageHidden.value || !isRunning.value || !isDarkTheme.value || reducedMotion.value) return
  constellationActive.value = true
  constellationCycleKey.value++

  constellationTimer = window.setTimeout(() => {
    if (pageHidden.value || !isRunning.value || !isDarkTheme.value) {
      constellationActive.value = false
      return
    }
    activeConstellationIndex.value = (activeConstellationIndex.value + 1) % constellations.length
    runConstellationCycle()
  }, 8200)
}

function spawnDaySkySeagulls() {
  if (pageHidden.value || !isRunning.value || isDarkTheme.value || reducedMotion.value) return
  const gulls = createDaySkySeagulls(nextUid)
  activeDaySkyVisitors.value = [...activeDaySkyVisitors.value, gulls]
  scheduleCleanup(() => {
    activeDaySkyVisitors.value = activeDaySkyVisitors.value.filter((item) => item.uid !== gulls.uid)
  }, gulls.durationMs + 400)

  const nextDelay = 7200 + Math.round(Math.random() * 3400)
  daySkyTimer = window.setTimeout(spawnDaySkySeagulls, nextDelay)
}

function spawnDayRiverTraveler() {
  if (pageHidden.value || !isRunning.value || isDarkTheme.value || reducedMotion.value) return
  const traveler = createDayRiverVisitor(nextUid, lastDayRiverKind ?? 'ice-floe')
  lastDayRiverKind = traveler.kind as DayRiverVisitorKind
  activeDayRiverVisitors.value = [...activeDayRiverVisitors.value, traveler]
  scheduleCleanup(() => {
    activeDayRiverVisitors.value = activeDayRiverVisitors.value.filter((item) => item.uid !== traveler.uid)
  }, traveler.durationMs + 400)

  const nextDelay = 7800 + Math.round(Math.random() * 3200)
  dayRiverTimer = window.setTimeout(spawnDayRiverTraveler, nextDelay)
}

function startActiveThemeLoops() {
  clearSchedulerLoops()
  if (pageHidden.value || !isRunning.value || reducedMotion.value || typeof window === 'undefined') return

  if (isDarkTheme.value) {
    meteorTimer = window.setTimeout(spawnNightSurprise, 1000)
    constellationTimer = window.setTimeout(() => {
      runConstellationCycle()
    }, 400)
  } else {
    // Launch sky seagulls and river paper-boat/ice-floe independently right away
    daySkyTimer = window.setTimeout(spawnDaySkySeagulls, 600)
    dayRiverTimer = window.setTimeout(spawnDayRiverTraveler, 1050)
  }
}

function triggerIgnitionCeremony() {
  if (pageHidden.value || reducedMotion.value || typeof window === 'undefined') return
  if (ignitionTimer !== null) window.clearTimeout(ignitionTimer)
  ignitionKey.value++
  ignitionActive.value = true
  ignitionTimer = window.setTimeout(() => {
    ignitionActive.value = false
    ignitionTimer = null
  }, 1300)
}

function triggerFinishCeremony() {
  if (pageHidden.value || reducedMotion.value || typeof window === 'undefined') return
  if (finishTimer !== null) window.clearTimeout(finishTimer)
  finishKey.value++
  finishActive.value = true
  finishTimer = window.setTimeout(() => {
    finishActive.value = false
    finishTimer = null
  }, 1450)
}

function triggerThreadSwitchCeremony() {
  if (pageHidden.value || reducedMotion.value || typeof window === 'undefined') return
  if (switchTimer !== null) {
    window.clearTimeout(switchTimer)
    switchTimer = null
  }
  const rawOrigin = props.switchOrigin
  const freshOrigin = rawOrigin && (!rawOrigin.at || Date.now() - rawOrigin.at < 3000) ? rawOrigin : null
  const vw = window.innerWidth || 1440
  const vh = window.innerHeight || 900
  const wave = computeSwitchWaveTimings(freshOrigin, vw, vh)
  activeWave.value = wave
  switchKey.value++
  switchActive.value = true
  switchTimer = window.setTimeout(() => {
    switchActive.value = false
    switchTimer = null
  }, wave.totalDurationMs)
}

function handleRunningStateChange(
  nowRunning: boolean,
  prevRunning: boolean,
  opts: { suppressCeremony?: boolean } = {},
) {
  if (settleTimer !== null) {
    window.clearTimeout(settleTimer)
    settleTimer = null
  }

  if (nowRunning) {
    motionActive.value = true
    applyPlaybackSpeed(true)
    if (!prevRunning && !opts.suppressCeremony) {
      triggerIgnitionCeremony()
    }
    startActiveThemeLoops()
  } else {
    clearSchedulerLoops()
    applyPlaybackSpeed(false)
    if (prevRunning && !opts.suppressCeremony) {
      triggerFinishCeremony()
    }
    settleTimer = window.setTimeout(() => {
      if (!props.running) {
        motionActive.value = false
      }
      settleTimer = null
    }, 950)
  }
}

watch(
  [() => Boolean(props.running), normalizedThreadKey],
  ([nowRunning, nowThread], [prevRunning, prevThread]) => {
    const threadChanged = Boolean(prevThread && nowThread && nowThread !== prevThread)
    if (threadChanged) {
      triggerThreadSwitchCeremony()
    }
    if (nowRunning !== prevRunning) {
      handleRunningStateChange(nowRunning, prevRunning, { suppressCeremony: threadChanged })
    }
  },
)

watch(
  () => props.arrivalTick,
  (tick) => {
    if (tick && tick > 0) {
      triggerIgnitionCeremony()
    }
  },
)

// Optional enhancements reuse the product's original SVG visitors and event clock.
let idleTimer: number | undefined
let lastTouchAt = -Infinity
let pass = 0
const touchPoint = ref<{ x: number; y: number; n: number; water: boolean } | null>(null)
const litKey = ref(0)
const preferredChart = computed(() => {
  const key = normalizedThreadKey.value
  return Array.from(key).reduce((a, ch) => a + ch.charCodeAt(0), 2) % constellations.length
})
function canPlay() {
  return !pageHidden.value && !reducedMotion.value
}
function stopIdle() {
  if (idleTimer !== undefined) window.clearTimeout(idleTimer)
  idleTimer = undefined
}
function showBirds() {
  if (activeDaySkyVisitors.value.length) return
  const visitor = createDaySkySeagulls(nextUid)
  activeDaySkyVisitors.value = [visitor]
  scheduleCleanup(() => {
    activeDaySkyVisitors.value = activeDaySkyVisitors.value.filter((v) => v.uid !== visitor.uid)
  }, visitor.durationMs + 250)
}
function floatBoat() {
  if (activeDayRiverVisitors.value.some((v) => v.kind === 'paper-boat')) return
  const boat = createDayRiverVisitor(nextUid, 'ice-floe')
  lastDayRiverKind = 'paper-boat'
  activeDayRiverVisitors.value = [boat]
  scheduleCleanup(() => {
    activeDayRiverVisitors.value = activeDayRiverVisitors.value.filter((v) => v.uid !== boat.uid)
  }, boat.durationMs + 220)
}
function tracePattern(advance = false) {
  if (advance) activeConstellationIndex.value = (activeConstellationIndex.value + 1) % constellations.length
  constellationCycleKey.value++
  const stamp = constellationCycleKey.value
  constellationActive.value = true
  scheduleCleanup(() => {
    if (constellationCycleKey.value === stamp && !isRunning.value) constellationActive.value = false
  }, 7660)
}
function streak() {
  if (activeMeteors.value.length) return
  const { meteors, presetIndex } = createMeteorBurst(nextUid, lastMeteorPreset)
  lastMeteorPreset = presetIndex
  const meteor = meteors[0]
  activeMeteors.value = [meteor]
  scheduleCleanup(
    () => {
      activeMeteors.value = activeMeteors.value.filter((m) => m.uid !== meteor.uid)
    },
    meteor.delayMs + meteor.durationMs + 50,
  )
}
function restEvent(wait: number) {
  stopIdle()
  if (!canPlay() || isRunning.value) return
  idleTimer = window.setTimeout(() => {
    if (!canPlay() || isRunning.value) return
    if (typingPaused.value) {
      restEvent(2400)
      return
    }
    if (isDarkTheme.value) {
      if (pass % 2 === 0) tracePattern(pass > 0)
      else streak()
    } else {
      if (pass % 2 === 0) showBirds()
      else floatBoat()
    }
    pass++
    restEvent(pass === 1 ? 5600 : 12300 + Math.round(Math.random() * 6700))
  }, wait)
}
function clearGuests() {
  activeMeteors.value = []
  activeDayRiverVisitors.value = []
  activeDaySkyVisitors.value = []
  activeNightSatellite.value = null
  touchPoint.value = null
  constellationActive.value = false
}
function lightUp(event: MouseEvent) {
  if (
    !canPlay() ||
    event.defaultPrevented ||
    event.button !== 0 ||
    event.ctrlKey ||
    event.metaKey ||
    event.shiftKey ||
    event.altKey
  )
    return
  const where = event.target as HTMLElement
  if (!where?.closest('.dialogue-pane:not(.companion) .timeline-scroll')) return
  if (
    where.closest(
      'button,input,textarea,a,[role=button],.user-bubble,.actor-badge,.act-btn,.turn-process-rail,.perm-card,.ask-card,.question-card,pre,code,table,img,video,[contenteditable],.code-card,.thread-state-stage,.welcome-stage',
    ) ||
    window.getSelection()?.toString()
  )
    return
  const record = where.closest('.prose')
  if (record) {
    const range = document.createRange()
    range.selectNodeContents(record)
    const hits = Array.from(range.getClientRects()).some(
      (r) =>
        r.width < record.clientWidth - 1 &&
        event.clientX > r.left - 5 &&
        event.clientX < r.right + 5 &&
        event.clientY >= r.top - 2 &&
        event.clientY <= r.bottom + 2,
    )
    if (hits || event.clientX < record.getBoundingClientRect().left + Math.min(record.clientWidth, 350)) return
  }
  const frame = document.querySelector('.ambient-backdrop')?.getBoundingClientRect()
  if (!frame) return
  const now = performance.now()
  if (now - lastTouchAt < 550) return
  lastTouchAt = now
  const tag = ++litKey.value
  const water = event.clientY - frame.top > frame.height * 0.56
  touchPoint.value = { x: event.clientX - frame.left, y: event.clientY - frame.top, n: tag, water }
  scheduleCleanup(() => {
    if (litKey.value === tag) touchPoint.value = null
  }, isDarkTheme.value ? 2350 : 1100)
  if (isDarkTheme.value) tracePattern(true)
  else {
    if (water) floatBoat()
    else showBirds()
  }
  restEvent(16600)
}
function resetTheme() {
  clearSchedulerLoops()
  stopIdle()
  clearGuests()
  pass = 0
  activeConstellationIndex.value = preferredChart.value
  lastDayRiverKind = null
  if (pageHidden.value || reducedMotion.value) return
  applyPlaybackSpeed(isRunning.value, true)
  if (isRunning.value) startActiveThemeLoops()
  else restEvent(670)
}
watch([isDarkTheme, pageHidden, reducedMotion], resetTheme, { flush: 'post' })
watch(
  isRunning,
  (now) => {
    stopIdle()
    if (now) {
      clearGuests()
      activeConstellationIndex.value = preferredChart.value
      lastDayRiverKind = null
    } else {
      const stamp = constellationCycleKey.value
      scheduleCleanup(() => {
        if (constellationCycleKey.value === stamp && !isRunning.value) constellationActive.value = false
      }, 7700)
      restEvent(14200)
    }
  },
  { flush: 'post' },
)
watch(normalizedThreadKey, () => {
  if (!canPlay()) return
  activeConstellationIndex.value = preferredChart.value
  constellationActive.value = false
  pass = 0
  restEvent(850)
})

function onReducedMotionChange(e: MediaQueryListEvent) {
  reducedMotion.value = e.matches
  if (e.matches) {
    clearSchedulerLoops()
    if (switchTimer !== null) {
      window.clearTimeout(switchTimer)
      switchTimer = null
    }
    switchActive.value = false
    constellationActive.value = false
  }
}

function isEditableTypingTarget(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false
  const tag = target.tagName
  if (tag === 'TEXTAREA') return true
  if (tag === 'INPUT') {
    const type = (target as HTMLInputElement).type
    return type !== 'checkbox' && type !== 'radio' && type !== 'range' && type !== 'button' && type !== 'submit' && type !== 'file'
  }
  return (target as HTMLElement).isContentEditable === true
}

function pauseForTyping() {
  if (typeof window === 'undefined' || pageHidden.value || reducedMotion.value) return
  if (!typingPaused.value) typingPaused.value = true
  if (typingTimer !== null) window.clearTimeout(typingTimer)
  typingTimer = window.setTimeout(() => {
    typingTimer = null
    typingPaused.value = false
  }, TYPING_PAUSE_MS)
}

function onEditableKeydown(e: KeyboardEvent) {
  if (e.key === 'Shift' || e.key === 'Control' || e.key === 'Alt' || e.key === 'Meta') return
  if (isEditableTypingTarget(e.target)) pauseForTyping()
}

function onEditableInput(e: Event) {
  if (isEditableTypingTarget(e.target)) pauseForTyping()
}

function onEditableFocusOut(e: FocusEvent) {
  if (!typingPaused.value || !isEditableTypingTarget(e.target)) return
  if (isEditableTypingTarget(e.relatedTarget)) return
  if (typingTimer !== null) {
    window.clearTimeout(typingTimer)
    typingTimer = null
  }
  typingPaused.value = false
}

function onVisibilityChange() {
  if (typeof document === 'undefined') return
  const hidden = document.visibilityState === 'hidden'
  pageHidden.value = hidden
  if (hidden) {
    if (typingTimer !== null) {
      window.clearTimeout(typingTimer)
      typingTimer = null
    }
    typingPaused.value = false
    clearSchedulerLoops()
    if (cancelRamp) {
      cancelRamp()
      cancelRamp = null
    }
  }
}

onMounted(() => {
  isDarkTheme.value = detectDarkTheme()
  pageHidden.value = typeof document !== 'undefined' ? document.visibilityState === 'hidden' : false
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibilityChange)
    document.addEventListener('click', lightUp)
    document.addEventListener('keydown', onEditableKeydown, { capture: true, passive: true })
    document.addEventListener('input', onEditableInput, { capture: true, passive: true })
    document.addEventListener('compositionstart', onEditableInput, { capture: true, passive: true })
    document.addEventListener('compositionupdate', onEditableInput, { capture: true, passive: true })
    document.addEventListener('focusout', onEditableFocusOut, { capture: true, passive: true })
  }
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    motionMedia = window.matchMedia('(prefers-reduced-motion: reduce)')
    reducedMotion.value = motionMedia.matches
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
  resetTheme()
})

onBeforeUnmount(() => {
  stopIdle()
  document.removeEventListener('click', lightUp)
  if (typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', onVisibilityChange)
    document.removeEventListener('keydown', onEditableKeydown, true)
    document.removeEventListener('input', onEditableInput, true)
    document.removeEventListener('compositionstart', onEditableInput, true)
    document.removeEventListener('compositionupdate', onEditableInput, true)
    document.removeEventListener('focusout', onEditableFocusOut, true)
  }
  clearSchedulerLoops()
  if (ignitionTimer !== null) window.clearTimeout(ignitionTimer)
  if (finishTimer !== null) window.clearTimeout(finishTimer)
  if (switchTimer !== null) window.clearTimeout(switchTimer)
  if (settleTimer !== null) window.clearTimeout(settleTimer)
  if (typingTimer !== null) window.clearTimeout(typingTimer)
  for (const id of cleanupTimers) window.clearTimeout(id)
  cleanupTimers.clear()
  if (cancelRamp) cancelRamp()
  themeObserver?.disconnect()
  motionMedia?.removeEventListener?.('change', onReducedMotionChange)
})
</script>

<template>
  <div
    class="ambient-backdrop"
    :class="{
      running: isRunning,
      'motion-active': motionActive,
      'thread-switching': switchActive,
      'sun-deferred': Boolean(hideDaySun),
      'page-hidden': pageHidden,
      'typing-paused': typingPaused,
    }"
    :data-thread-variant="hasThreadContext ? threadPose.variant : undefined"
    :data-switch-origin="
      switchActive && activeWave ? `${activeWave.originX.toFixed(2)},${activeWave.originY.toFixed(2)}` : undefined
    "
    aria-hidden="true"
  >
    <!-- ====================================================================
         SCENE 1 · DAYTIME: Calm Pastel Storybook Four-Corner Alpine Margin
         ==================================================================== -->
    <div class="scene scene-day">
      <div class="wash day-wash-idle" />
      <div class="wash day-wash-run" />
      <div
        v-for="v in threadVariants"
        :key="`day-tv-${v}`"
        class="wash day-thread-wash"
        :class="[`day-variant-${v}`, { active: hasThreadContext && threadPose.variant === v }]"
      />
      <!-- Primary 360° Radial Ripple originating from the clicked conversation item -->
      <template v-if="switchActive && activeWave">
        <div :key="`day-wave-${switchKey}`" class="switch-radial-anchor" :style="radialWaveBoxStyle">
          <div class="switch-radial-wave day-radial-wave" />
          <div class="switch-radial-wave switch-radial-echo day-radial-echo" />
        </div>
      </template>

      <DayScene
        ref="day"
        v-bind="sceneMotion"
        :active-day-sky-visitors="activeDaySkyVisitors"
        :active-day-river-visitors="activeDayRiverVisitors"
      />
    </div>

    <!-- ====================================================================
         SCENE 2 · NIGHTTIME: Polar Deep-Sky Astrolabe Observatory
         ==================================================================== -->
    <div class="scene scene-night">
      <div class="wash night-wash-idle" />
      <div class="wash night-wash-run" />
      <div
        v-for="v in threadVariants"
        :key="`night-tv-${v}`"
        class="wash night-thread-wash"
        :class="[`night-variant-${v}`, { active: hasThreadContext && threadPose.variant === v }]"
      />
      <!-- Primary 360° Polar Starlight Ripple originating from the clicked conversation item -->
      <template v-if="switchActive && activeWave">
        <div :key="`night-wave-${switchKey}`" class="switch-radial-anchor" :style="radialWaveBoxStyle">
          <div class="switch-radial-wave night-radial-wave" />
          <div class="switch-radial-wave switch-radial-echo night-radial-echo" />
        </div>
      </template>

      <SkyLight v-if="isDarkTheme" :current="constellations[activeConstellationIndex]" />
      <NightScene
        ref="night"
        v-bind="sceneMotion"
        :active-meteors="activeMeteors"
        :active-night-satellite="activeNightSatellite"
        :constellations="constellations"
        :active-constellation-index="activeConstellationIndex"
        :constellation-cycle-key="constellationCycleKey"
        :constellation-active="constellationActive"
      />
    </div>

    <!-- Crisp Near-Field Click Epicenter Overlay (renders above LeftRail's frosted blur, below popovers/modals, pointer-events: none) -->
    <div
      v-if="touchPoint"
      :key="'touch-' + touchPoint.n"
      class="sky-touch"
      :class="isDarkTheme ? 'touch-night' : 'touch-day'"
      :style="{ left: touchPoint.x + 'px', top: touchPoint.y + 'px' }"
    >
      <template v-if="isDarkTheme">
        <i class="comet-rest"></i>
        <b></b><span></span>
        <svg width="42" height="42" viewBox="-21 -21 42 42">
          <path d="M0 -19 Q1.6 -2 15.5 0 Q1.6 2 0 19 Q-1.6 2 -15.5 0 Q-1.6 -2 0 -19" fill="currentColor" />
        </svg>
      </template>
      <svg v-else width="100" height="64" viewBox="-50 -32 100 64" aria-hidden="true">
        <ellipse class="sun-kiss" rx="34" ry="16" fill="url(#cb-sun-atmos-run)" />
        <g v-if="touchPoint.water" fill="none" stroke-linecap="round" stroke-width="1.5">
          <path class="water-echo" d="M-42 0a42 10 0 0 0 82 3M36 -5Q12 -15 -24 -8" stroke="#4498bf" />
          <path class="water-echo second" d="M-33 -2a33 8 0 1 0 62 -3M16 -7Q0 -11 -19 -7" stroke="#fff" />
        </g>
        <g v-else class="sun-streak" fill="#fffdf0">
          <path d="M-26 3Q-13 -1 23 -2Q5 3 -26 3M-8 7Q2 4 14 5Q4 8 -8 7" />
        </g>
      </svg>
    </div>

    <Teleport to="body">
      <div
        v-if="switchActive && activeWave"
        :key="`epicenter-${switchKey}`"
        class="cb-switch-epicenter-overlay"
        :class="isDarkTheme ? 'is-dark' : 'is-light'"
        aria-hidden="true"
      >
        <div class="cb-epicenter-point" :style="radialOriginBloomStyle">
          <div class="cb-epicenter-dot" />
          <div class="cb-epicenter-ring" />
          <div class="cb-epicenter-ring cb-epicenter-ring-echo" />
        </div>
      </div>
    </Teleport>
  </div>
</template>

<style scoped src="./ambient/backdrop.css"></style>
<style src="./ambient/epicenter.css"></style>
