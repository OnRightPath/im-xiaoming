<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  OUTPOST_CHIMNEY_PUFFS,
  createAzimuthScanPulse,
  createDistantFlock,
  createDomeDustDrift,
  createRidgeMoonMist,
  createRidgeSunSweep,
  createSnowFlurry,
  nextLoginSurpriseDelayMs,
  pickNextDaySurprise,
  pickNextNightSurprise,
  type ActiveAzimuthScan,
  type ActiveDistantFlock,
  type ActiveDomeDust,
  type ActiveNightMist,
  type ActiveRidgeSweep,
  type ActiveSnowFlurry,
  type DayLoginSurpriseKind,
  type NightLoginSurpriseKind,
} from './loginDirector'

const props = withDefaults(
  defineProps<{
    isDark?: boolean
    readiness?: number
    impulseTick?: number
    exiting?: boolean
  }>(),
  {
    isDark: false,
    readiness: 0,
    impulseTick: 0,
    exiting: false,
  },
)

interface ShootingStar {
  id: number
  x: number
  y: number
  angle: number
  len: number
}

const backSvgEl = ref<SVGSVGElement | null>(null)
const frontSvgEl = ref<SVGSVGElement | null>(null)

function setParallax(nx: number, ny: number) {
  if (props.exiting || reducedMotion.value) return
  if (backSvgEl.value) {
    backSvgEl.value.style.transform = `translate3d(${(nx * -8).toFixed(1)}px, ${(ny * -3).toFixed(1)}px, 0)`
  }
  if (frontSvgEl.value) {
    frontSvgEl.value.style.transform = `translate3d(${(nx * -16).toFixed(1)}px, ${(ny * -5).toFixed(1)}px, 0)`
  }
}

defineExpose({ setParallax })

const chimneyPuffs = OUTPOST_CHIMNEY_PUFFS
const reducedMotion = ref(false)
const pageHidden = ref(typeof document !== 'undefined' ? document.visibilityState === 'hidden' : false)
const activeStars = ref<ShootingStar[]>([])
const boatRippleKey = ref(0)
const boatRippleActive = ref(false)

// Login-exclusive periodic gentle vignettes (distinct from AmbientBackdrop running state)
const activeSnowFlurry = ref<ActiveSnowFlurry | null>(null)
const activeDistantFlock = ref<ActiveDistantFlock | null>(null)
const activeRidgeSweep = ref<ActiveRidgeSweep | null>(null)
const activeAzimuthScan = ref<ActiveAzimuthScan | null>(null)
const activeDomeDust = ref<ActiveDomeDust | null>(null)
const activeNightMist = ref<ActiveNightMist | null>(null)

let uid = 1
const nextUid = () => uid++
let lastDayKind: DayLoginSurpriseKind | null = null
let lastNightKind: NightLoginSurpriseKind | null = null
let surpriseTimer: number | null = null
let rippleTimer: number | null = null
const cleanupTimers = new Set<number>()
let motionMedia: MediaQueryList | null = null

function scheduleCleanup(fn: () => void, ms: number) {
  if (typeof window === 'undefined') return
  const id = window.setTimeout(() => {
    cleanupTimers.delete(id)
    fn()
  }, ms)
  cleanupTimers.add(id)
}

function clearSurpriseLoop() {
  if (surpriseTimer !== null) {
    window.clearTimeout(surpriseTimer)
    surpriseTimer = null
  }
}

function runNextSurprise() {
  clearSurpriseLoop()
  if (pageHidden.value || reducedMotion.value || props.exiting || typeof window === 'undefined') return

  if (props.isDark) {
    const kind = pickNextNightSurprise(lastNightKind)
    lastNightKind = kind
    if (kind === 'azimuth-scan') {
      const scan = createAzimuthScanPulse(nextUid)
      activeAzimuthScan.value = scan
      scheduleCleanup(() => {
        if (activeAzimuthScan.value?.uid === scan.uid) activeAzimuthScan.value = null
      }, scan.durationMs + 250)
    } else if (kind === 'dome-dust') {
      const dust = createDomeDustDrift(nextUid)
      activeDomeDust.value = dust
      scheduleCleanup(() => {
        if (activeDomeDust.value?.uid === dust.uid) activeDomeDust.value = null
      }, dust.totalMs + 250)
    } else {
      const mist = createRidgeMoonMist(nextUid)
      activeNightMist.value = mist
      scheduleCleanup(() => {
        if (activeNightMist.value?.uid === mist.uid) activeNightMist.value = null
      }, mist.durationMs + 250)
    }
  } else {
    const kind = pickNextDaySurprise(lastDayKind)
    lastDayKind = kind
    if (kind === 'snow-flurry') {
      const flurry = createSnowFlurry(nextUid)
      activeSnowFlurry.value = flurry
      scheduleCleanup(() => {
        if (activeSnowFlurry.value?.uid === flurry.uid) activeSnowFlurry.value = null
      }, flurry.totalMs + 250)
    } else if (kind === 'distant-flock') {
      const flock = createDistantFlock(nextUid)
      activeDistantFlock.value = flock
      scheduleCleanup(() => {
        if (activeDistantFlock.value?.uid === flock.uid) activeDistantFlock.value = null
      }, flock.durationMs + 250)
    } else {
      const sweep = createRidgeSunSweep(nextUid)
      activeRidgeSweep.value = sweep
      scheduleCleanup(() => {
        if (activeRidgeSweep.value?.uid === sweep.uid) activeRidgeSweep.value = null
      }, sweep.durationMs + 250)
    }
  }

  surpriseTimer = window.setTimeout(runNextSurprise, nextLoginSurpriseDelayMs())
}

function restartDirector(initialDelayMs = 1700) {
  clearSurpriseLoop()
  if (pageHidden.value || reducedMotion.value || props.exiting || typeof window === 'undefined') return
  surpriseTimer = window.setTimeout(runNextSurprise, initialDelayMs)
}

watch(
  () => props.isDark,
  () => {
    restartDirector(1400)
  },
)

watch(
  () => props.exiting,
  (isExiting) => {
    if (isExiting) {
      clearSurpriseLoop()
      if (backSvgEl.value) backSvgEl.value.style.transform = ''
      if (frontSvgEl.value) frontSvgEl.value.style.transform = ''
    } else {
      restartDirector(1600)
    }
  },
)

watch(
  () => props.impulseTick,
  (tick) => {
    if (!tick || reducedMotion.value || props.exiting) return
    boatRippleKey.value++
    boatRippleActive.value = true
    if (rippleTimer !== null) window.clearTimeout(rippleTimer)
    rippleTimer = window.setTimeout(() => {
      boatRippleActive.value = false
      rippleTimer = null
    }, 1500)

    const id = nextUid()
    const star: ShootingStar = {
      id,
      x: 240 + Math.round(Math.random() * 440),
      y: 78 + Math.round(Math.random() * 140),
      angle: 19 + Math.round(Math.random() * 12),
      len: 105 + Math.round(Math.random() * 45),
    }
    activeStars.value = [...activeStars.value, star]
    scheduleCleanup(() => {
      activeStars.value = activeStars.value.filter((s) => s.id !== id)
    }, 1250)
  },
)

function onReducedMotionChange(e: MediaQueryListEvent) {
  reducedMotion.value = e.matches
  if (e.matches) {
    clearSurpriseLoop()
    activeSnowFlurry.value = null
    activeDistantFlock.value = null
    activeRidgeSweep.value = null
    activeAzimuthScan.value = null
    activeDomeDust.value = null
    activeNightMist.value = null
  } else {
    restartDirector(1400)
  }
}

function onVisibilityChange() {
  if (typeof document === 'undefined') return
  const hidden = document.visibilityState === 'hidden'
  pageHidden.value = hidden
  if (hidden) {
    clearSurpriseLoop()
  } else {
    restartDirector(1400)
  }
}

onMounted(() => {
  pageHidden.value = typeof document !== 'undefined' ? document.visibilityState === 'hidden' : false
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibilityChange)
  }
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    motionMedia = window.matchMedia('(prefers-reduced-motion: reduce)')
    reducedMotion.value = motionMedia.matches
    motionMedia.addEventListener?.('change', onReducedMotionChange)
  }
  restartDirector(1700)
})

onBeforeUnmount(() => {
  if (typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', onVisibilityChange)
  }
  clearSurpriseLoop()
  if (rippleTimer !== null) window.clearTimeout(rippleTimer)
  for (const id of cleanupTimers) window.clearTimeout(id)
  cleanupTimers.clear()
  motionMedia?.removeEventListener?.('change', onReducedMotionChange)
})

const azimuthTicks = Array.from({ length: 37 }, (_, i) => {
  const x = 140 + i * 32
  const major = i % 6 === 0
  const mid = i % 3 === 0
  return {
    key: i,
    x,
    h: major ? 10 : mid ? 6 : 3.5,
    major,
  }
})

// Keep animated river glints on the left-center water (out from beneath the right card's blur kernel!)
const riverGlints = [
  { key: 1, x: 520, y: 760, w: 32, delay: '0s', dur: '5.4s' },
  { key: 2, x: 660, y: 734, w: 40, delay: '1.4s', dur: '6.2s' },
  { key: 3, x: 790, y: 718, w: 34, delay: '2.6s', dur: '5.8s' },
  { key: 4, x: 608, y: 794, w: 28, delay: '3.2s', dur: '5.0s' },
]

const domeStars = [
  { key: 1, x: 182, y: 164, r: 1.4, delay: '0.2s' },
  { key: 2, x: 268, y: 118, r: 1.1, delay: '1.6s' },
  { key: 3, x: 388, y: 192, r: 1.5, delay: '0.9s' },
  { key: 4, x: 512, y: 132, r: 1.2, delay: '2.4s' },
  { key: 5, x: 644, y: 174, r: 1.4, delay: '1.2s' },
  { key: 6, x: 742, y: 108, r: 1.1, delay: '2.9s' },
]
</script>

<template>
  <div
    class="narrative-scene"
    :class="[`level-${Math.min(3, Math.max(0, readiness))}`, { 'is-exiting': exiting, 'page-hidden': pageHidden }]"
    aria-hidden="true"
  >
    <!-- ====================================================================
         DAYTIME FOREGROUND STORYBOOK (2 Independent GPU-Composited Layers)
         Only active theme is rendered via v-if to cut SVG DOM & GPU cost in half!
         ==================================================================== -->
    <div v-if="!isDark" class="n-layer n-day">
      <div class="day-dawn-wash" />

      <!-- GPU Layer 1 (Back/Mid): Mountains + Valley Mist + River (rasterized once, scaled on GPU!) -->
      <svg ref="backSvgEl" class="n-svg gpu-layer layer-back" viewBox="0 0 1440 900" preserveAspectRatio="xMidYMax slice">
        <defs>
          <radialGradient id="ln-day-sun-bloom" cx="22%" cy="38%" r="48%">
            <stop offset="0%" stop-color="rgba(255, 236, 184, 0.34)" />
            <stop offset="42%" stop-color="rgba(255, 242, 206, 0.14)" />
            <stop offset="100%" stop-color="rgba(255, 242, 206, 0)" />
          </radialGradient>
          <linearGradient id="ln-day-beam" x1="0%" y1="0%" x2="100%" y2="100%">
            <stop offset="0%" stop-color="rgba(255, 240, 198, 0)" />
            <stop offset="22%" stop-color="rgba(255, 240, 198, 0.24)" />
            <stop offset="56%" stop-color="rgba(255, 244, 212, 0.09)" />
            <stop offset="100%" stop-color="rgba(255, 244, 212, 0)" />
          </linearGradient>
          <linearGradient id="ln-day-far-peak" x1="30%" y1="0%" x2="70%" y2="100%">
            <stop offset="0%" stop-color="rgba(154, 178, 216, 0.40)" />
            <stop offset="68%" stop-color="rgba(194, 212, 236, 0.20)" />
            <stop offset="100%" stop-color="rgba(218, 228, 242, 0)" />
          </linearGradient>
          <linearGradient id="ln-day-mid-shade" x1="20%" y1="0%" x2="80%" y2="100%">
            <stop offset="0%" stop-color="rgba(120, 150, 192, 0.60)" />
            <stop offset="58%" stop-color="rgba(156, 182, 216, 0.42)" />
            <stop offset="100%" stop-color="rgba(206, 222, 240, 0.14)" />
          </linearGradient>
          <linearGradient id="ln-day-mid-sun" x1="82%" y1="0%" x2="12%" y2="100%">
            <stop offset="0%" stop-color="rgba(255, 252, 242, 0.94)" />
            <stop offset="56%" stop-color="rgba(244, 248, 255, 0.72)" />
            <stop offset="100%" stop-color="rgba(214, 230, 246, 0.22)" />
          </linearGradient>
          <linearGradient id="ln-day-ridge-sweep" x1="0%" y1="0%" x2="100%" y2="0%">
            <stop offset="0%" stop-color="rgba(255, 244, 202, 0)" />
            <stop offset="50%" stop-color="rgba(255, 246, 212, 0.54)" />
            <stop offset="100%" stop-color="rgba(255, 244, 202, 0)" />
          </linearGradient>
          <linearGradient id="ln-day-valley-mist" x1="50%" y1="0%" x2="50%" y2="100%">
            <stop offset="0%" stop-color="rgba(240, 244, 252, 0)" />
            <stop offset="48%" stop-color="rgba(238, 243, 252, 0.76)" />
            <stop offset="100%" stop-color="rgba(222, 234, 248, 0.22)" />
          </linearGradient>
          <linearGradient id="ln-day-river" x1="86%" y1="8%" x2="12%" y2="92%">
            <stop offset="0%" stop-color="#64a9d6" stop-opacity="0.76" />
            <stop offset="42%" stop-color="#7ebce2" stop-opacity="0.78" />
            <stop offset="76%" stop-color="#9ecde8" stop-opacity="0.70" />
            <stop offset="100%" stop-color="#c2dff0" stop-opacity="0.56" />
          </linearGradient>
          <linearGradient id="ln-day-river-gold" x1="90%" y1="0%" x2="25%" y2="100%">
            <stop offset="0%" stop-color="rgba(255, 242, 198, 0.62)" />
            <stop offset="52%" stop-color="rgba(246, 250, 255, 0.28)" />
            <stop offset="100%" stop-color="rgba(246, 250, 255, 0)" />
          </linearGradient>
          <clipPath id="ln-day-mid-peaks-clip">
            <path d="M 432 706 C 522 604, 612 518, 698 456 Q 712 446, 726 458 C 806 524, 888 610, 972 706 Z M 858 720 C 954 616, 1052 534, 1148 480 Q 1162 472, 1176 482 C 1264 538, 1364 606, 1500 678 L 1500 736 L 858 736 Z" />
          </clipPath>
        </defs>

        <rect x="0" y="0" width="1440" height="780" fill="url(#ln-day-sun-bloom)" />
        <path d="M 140 280 Q 480 420, 920 740 L 660 760 Q 340 480, 140 280 Z" fill="url(#ln-day-beam)" />

        <path
          d="M -60 720 L 90 562 C 148 504, 198 466, 242 446 C 284 468, 344 514, 412 574 C 472 532, 524 488, 578 456 C 632 484, 692 536, 766 584 C 844 526, 916 470, 984 436 C 1044 470, 1118 534, 1194 576 C 1266 526, 1344 478, 1500 456 L 1500 750 L -60 750 Z"
          fill="url(#ln-day-far-peak)"
        />

        <!-- Surprise Vignette: Distant Mountain Songbirds -->
        <g
          v-if="activeDistantFlock"
          :key="`flock-${activeDistantFlock.uid}`"
          :transform="`translate(${activeDistantFlock.startX}, ${activeDistantFlock.startY})`"
        >
          <g class="distant-flock-flight" :style="{ animationDuration: `${activeDistantFlock.durationMs}ms` }">
            <g
              v-for="b in activeDistantFlock.birds"
              :key="b.id"
              :transform="`translate(${b.dx}, ${b.dy}) scale(${b.scale})`"
            >
              <g class="tiny-bird-bob" :style="{ animationDelay: `${b.wingDelayMs}ms` }">
                <path
                  d="M -7 1 Q -3.5 -3.4, 0 0.5 Q 3.5 -3.4, 7 1"
                  fill="none"
                  stroke="#526e94"
                  stroke-width="1.35"
                  stroke-linecap="round"
                  opacity="0.72"
                />
              </g>
            </g>
          </g>
        </g>

        <!-- Midground Snow Mountains -->
        <path
          d="M 432 706 C 522 604, 612 518, 698 456 Q 712 446, 726 458 C 806 524, 888 610, 972 706 Z"
          fill="url(#ln-day-mid-shade)"
        />
        <path
          d="M 712 450 Q 720 454, 726 458 C 806 524, 888 610, 964 706 L 698 706 C 710 632, 700 568, 710 512 C 706 488, 709 466, 712 450 Z"
          fill="url(#ln-day-mid-sun)"
        />
        <path
          d="M 730 524 C 758 554, 794 592, 818 634 C 782 616, 756 590, 728 564 Z"
          fill="rgba(148, 174, 208, 0.22)"
        />

        <path
          d="M 858 720 C 954 616, 1052 534, 1148 480 Q 1162 472, 1176 482 C 1264 538, 1364 606, 1500 678 L 1500 736 L 858 736 Z"
          fill="url(#ln-day-mid-shade)"
          opacity="0.80"
        />
        <path
          d="M 1162 476 Q 1170 479, 1176 482 C 1264 538, 1364 606, 1500 678 L 1500 730 L 1144 730 C 1154 648, 1148 562, 1162 476 Z"
          fill="url(#ln-day-mid-sun)"
          opacity="0.76"
        />

        <!-- Surprise Vignette: Warm Sunlight Sweep Across Ridge -->
        <g v-if="activeRidgeSweep" :key="`sweep-${activeRidgeSweep.uid}`" clip-path="url(#ln-day-mid-peaks-clip)">
          <rect
            x="280"
            y="420"
            width="280"
            height="330"
            fill="url(#ln-day-ridge-sweep)"
            class="ridge-sun-glide"
            :style="{ animationDuration: `${activeRidgeSweep.durationMs}ms` }"
          />
        </g>

        <!-- Serene Static Valley Mist Veil (zero full-width repaint behind blur card!) -->
        <path
          d="M -60 618 C 210 598, 460 634, 730 620 C 990 606, 1220 636, 1520 618 L 1520 742 L -60 742 Z"
          fill="url(#ln-day-valley-mist)"
        />

        <!-- Continuous Glacier River -->
        <path
          d="M -60 924 L -60 756 C 180 734, 430 732, 704 686 C 958 640, 1214 636, 1520 662 L 1520 924 Z"
          fill="#d6e4f2"
        />
        <path
          d="M -60 924 L -60 756 C 180 734, 430 732, 704 686 C 958 640, 1214 636, 1520 662 L 1520 924 Z"
          fill="url(#ln-day-river)"
        />
        <path
          d="M 410 792 C 584 734, 796 688, 1038 666 C 1196 652, 1344 658, 1520 676 C 1300 688, 1118 710, 916 750 C 724 788, 560 820, 410 792 Z"
          fill="url(#ln-day-river-gold)"
        />

        <g>
          <line
            v-for="g in riverGlints"
            :key="g.key"
            :x1="g.x"
            :y1="g.y"
            :x2="g.x + g.w"
            :y2="g.y - 2"
            stroke="rgba(255, 255, 255, 0.76)"
            stroke-width="1.4"
            stroke-linecap="round"
            class="river-glint"
            :style="{ animationDelay: g.delay, animationDuration: g.dur }"
          />
        </g>
      </svg>

      <!-- GPU Layer 2 (Hero/Foreground): Snow Headland + Outpost Cabin + Pier + Foreground Shore -->
      <svg ref="frontSvgEl" class="n-svg gpu-layer layer-front" viewBox="0 0 1440 900" preserveAspectRatio="xMidYMax slice">
        <defs>
          <linearGradient id="ln-day-headland" x1="76%" y1="0%" x2="18%" y2="100%">
            <stop offset="0%" stop-color="#f8fbff" />
            <stop offset="48%" stop-color="#e5eef8" />
            <stop offset="100%" stop-color="#c6d7ec" />
          </linearGradient>
          <linearGradient id="ln-day-headland-shade" x1="15%" y1="0%" x2="85%" y2="100%">
            <stop offset="0%" stop-color="rgba(146, 172, 208, 0.42)" />
            <stop offset="100%" stop-color="rgba(182, 204, 230, 0.16)" />
          </linearGradient>
          <linearGradient id="ln-day-fg-bank" x1="50%" y1="0%" x2="50%" y2="100%">
            <stop offset="0%" stop-color="#eef4fc" />
            <stop offset="100%" stop-color="#cad9ed" />
          </linearGradient>
          <radialGradient id="ln-day-lamp-halo" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stop-color="rgba(255, 214, 118, 0.82)" />
            <stop offset="40%" stop-color="rgba(252, 194, 96, 0.34)" />
            <stop offset="100%" stop-color="rgba(252, 194, 96, 0)" />
          </radialGradient>
          <linearGradient id="ln-day-window-pane" x1="50%" y1="0%" x2="50%" y2="100%">
            <stop offset="0%" stop-color="#fff9e2" />
            <stop offset="58%" stop-color="#f8c866" />
            <stop offset="100%" stop-color="#de9436" />
          </linearGradient>
          <linearGradient id="ln-day-water-lamp" x1="50%" y1="0%" x2="50%" y2="100%">
            <stop offset="0%" stop-color="rgba(252, 208, 110, 0.58)" />
            <stop offset="56%" stop-color="rgba(252, 208, 110, 0.20)" />
            <stop offset="100%" stop-color="rgba(252, 208, 110, 0)" />
          </linearGradient>
          <radialGradient id="ln-day-puff-grad" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stop-color="rgba(255, 255, 255, 0.64)" />
            <stop offset="58%" stop-color="rgba(244, 249, 255, 0.26)" />
            <stop offset="100%" stop-color="rgba(244, 249, 255, 0)" />
          </radialGradient>
        </defs>

        <!-- Warm Window Reflection on Glacier Water -->
        <g class="water-lamp-shimmer">
          <path
            d="M 326 758 C 344 758, 360 762, 368 778 C 378 798, 362 826, 342 842 C 324 826, 314 796, 326 758 Z"
            fill="url(#ln-day-water-lamp)"
          />
          <line x1="330" y1="776" x2="360" y2="776" stroke="rgba(255, 240, 192, 0.62)" stroke-width="1.5" stroke-linecap="round" class="ripple-bar-a" />
          <line x1="336" y1="792" x2="358" y2="792" stroke="rgba(255, 236, 178, 0.44)" stroke-width="1.25" stroke-linecap="round" class="ripple-bar-b" />
          <line x1="340" y1="808" x2="354" y2="808" stroke="rgba(255, 236, 178, 0.30)" stroke-width="1.05" stroke-linecap="round" class="ripple-bar-a" />
        </g>

        <!-- Solid Snowy Headland -->
        <path
          d="M -60 676 C 110 662, 236 664, 356 686 C 436 700, 496 724, 536 752 C 470 762, 370 770, 252 786 C 138 802, 42 826, -60 856 Z"
          fill="url(#ln-day-headland)"
        />
        <path
          d="M 284 714 C 362 724, 444 736, 530 752 C 464 762, 368 770, 252 786 C 264 758, 274 734, 284 714 Z"
          fill="url(#ln-day-headland-shade)"
        />
        <path
          d="M 88 674 C 194 669, 294 678, 392 697"
          fill="none"
          stroke="rgba(255, 255, 255, 0.92)"
          stroke-width="1.6"
          stroke-linecap="round"
        />

        <!-- Sculpted Layered Alpine Spruces -->
        <g>
          <g transform="translate(114, 686)">
            <ellipse cx="0" cy="4" rx="18" ry="3.5" fill="rgba(130, 156, 192, 0.22)" />
            <path d="M 0 -64 C 4 -54, 9 -46, 13 -40 L 7 -41 C 12 -32, 16 -24, 20 -17 L 11 -18 C 15 -10, 19 -3, 22 3 L -22 3 C -19 -3, -15 -10, -11 -18 L -20 -17 C -16 -24, -12 -32, -7 -41 L -13 -40 C -9 -46, -4 -54, 0 -64 Z" fill="#708aad" opacity="0.72" />
            <path d="M 0 -64 C 4 -54, 9 -46, 13 -40 L 5 -41 C 9 -32, 13 -24, 17 -17 L 7 -18 C 10 -10, 14 -3, 17 3 L 0 3 Z" fill="#8aa3c4" opacity="0.58" />
            <path d="M 0 -64 C 3 -56, 6 -50, 9 -45 C 5 -46, 2 -47, 0 -49 Z" fill="rgba(255, 255, 255, 0.72)" />
          </g>
          <g transform="translate(152, 690) scale(0.76)">
            <ellipse cx="0" cy="4" rx="17" ry="3" fill="rgba(130, 156, 192, 0.18)" />
            <path d="M 0 -64 C 4 -54, 9 -46, 13 -40 L 7 -41 C 12 -32, 16 -24, 20 -17 L 11 -18 C 15 -10, 19 -3, 22 3 L -22 3 C -19 -3, -15 -10, -11 -18 L -20 -17 C -16 -24, -12 -32, -7 -41 L -13 -40 C -9 -46, -4 -54, 0 -64 Z" fill="#7e97b8" opacity="0.64" />
            <path d="M 0 -64 C 3 -56, 6 -50, 9 -45 C 5 -46, 2 -47, 0 -49 Z" fill="rgba(255, 255, 255, 0.65)" />
          </g>
          <g transform="translate(80, 692) scale(0.68)">
            <path d="M 0 -64 C 4 -54, 9 -46, 13 -40 L 7 -41 C 12 -32, 16 -24, 20 -17 L 11 -18 C 15 -10, 19 -3, 22 3 L -22 3 C -19 -3, -15 -10, -11 -18 L -20 -17 C -16 -24, -12 -32, -7 -41 L -13 -40 C -9 -46, -4 -54, 0 -64 Z" fill="#8ca4c4" opacity="0.52" />
          </g>
          <g transform="translate(198, 686) scale(0.56)">
            <path d="M 0 -64 C 4 -54, 9 -46, 13 -40 L 7 -41 C 12 -32, 16 -24, 20 -17 L 11 -18 C 15 -10, 19 -3, 22 3 L -22 3 C -19 -3, -15 -10, -11 -18 L -20 -17 C -16 -24, -12 -32, -7 -41 L -13 -40 C -9 -46, -4 -54, 0 -64 Z" fill="#8aa2c2" opacity="0.48" />
          </g>
        </g>

        <!-- Outpost Cabin -->
        <g class="outpost-cabin">
          <ellipse cx="298" cy="698" rx="64" ry="8" fill="rgba(104, 132, 168, 0.24)" />
          <ellipse cx="332" cy="704" rx="82" ry="24" fill="url(#ln-day-lamp-halo)" class="warm-lamp-halo hearth-breathe" />

          <g transform="translate(278, 610)">
            <g
              v-for="puff in chimneyPuffs"
              :key="puff.key"
              class="chimney-puff"
              :style="{ animationDelay: `${puff.delaySec}s`, animationDuration: `${puff.durationSec}s` }"
            >
              <circle cx="0" cy="0" :r="puff.radius" fill="url(#ln-day-puff-grad)" />
            </g>
          </g>

          <rect x="273" y="612" width="9" height="24" rx="1.5" fill="#5e7698" />
          <polygon points="244,650 284,622 284,696 244,692" fill="#5b7496" />
          <polygon points="284,622 356,634 356,700 284,696" fill="#738db0" />
          <polygon points="284,638 356,648 356,655 284,645" fill="rgba(46, 66, 96, 0.30)" />
          <polygon points="233,654 284,615 365,630 356,644 284,630 241,659" fill="#496082" />
          <path d="M 235 652 L 284 614 L 365 629 L 361 636 L 284 622 L 239 656 Z" fill="#f8fbff" />

          <g class="outpost-windows">
            <rect x="296" y="654" width="16" height="28" rx="1.5" fill="url(#ln-day-window-pane)" />
            <rect x="318" y="657" width="16" height="27" rx="1.5" fill="url(#ln-day-window-pane)" />
            <rect x="340" y="660" width="9" height="24" rx="1.2" fill="url(#ln-day-window-pane)" opacity="0.90" />
            <line x1="304" y1="654" x2="304" y2="682" stroke="#576f90" stroke-width="1" />
            <line x1="296" y1="668" x2="312" y2="668" stroke="#576f90" stroke-width="1" />
            <line x1="326" y1="657" x2="326" y2="684" stroke="#576f90" stroke-width="1" />
            <line x1="318" y1="670" x2="334" y2="670" stroke="#576f90" stroke-width="1" />
          </g>
          <rect x="258" y="656" width="11" height="14" rx="1.2" fill="#fae2a2" class="loft-window" />
        </g>

        <!-- Pier + Lantern + Paper Boat -->
        <g>
          <line x1="422" y1="734" x2="422" y2="758" stroke="#627b9d" stroke-width="2.5" stroke-linecap="round" />
          <line x1="464" y1="740" x2="464" y2="764" stroke="#5b7496" stroke-width="2.5" stroke-linecap="round" />
          <line x1="504" y1="746" x2="504" y2="770" stroke="#566f90" stroke-width="2.5" stroke-linecap="round" />
          <polygon points="392,728 518,744 514,751 388,736" fill="#718bad" />
          <polygon points="392,728 518,744 516,746 390,731" fill="rgba(255, 255, 255, 0.62)" />
          <line x1="506" y1="718" x2="506" y2="746" stroke="#536b8c" stroke-width="2" stroke-linecap="round" />
          <circle cx="506" cy="716" r="16" fill="url(#ln-day-lamp-halo)" class="warm-lamp-halo hearth-breathe" />
          <circle cx="506" cy="716" r="2.7" fill="#fff7da" />

          <g transform="translate(556, 766)">
            <g v-if="boatRippleActive" :key="boatRippleKey">
              <ellipse cx="0" cy="8.5" rx="22" ry="5" fill="none" stroke="rgba(255, 255, 255, 0.85)" stroke-width="1.4" class="click-ripple" />
              <ellipse cx="0" cy="8.5" rx="22" ry="5" fill="none" stroke="rgba(255, 244, 210, 0.7)" stroke-width="1.1" class="click-ripple click-ripple-2" />
            </g>
            <g class="moored-boat" :class="{ 'boat-nudge': boatRippleActive }">
              <ellipse cx="0" cy="8.5" rx="22" ry="4.5" fill="none" stroke="rgba(255, 255, 255, 0.58)" stroke-width="1" />
              <polygon points="-17,0 17,0 11,7 -11,7" fill="#d8e6f6" />
              <polygon points="0,0 17,0 11,7 -1,7" fill="#ffffff" />
              <polygon points="-17,0 -2,0 -5,7 -11,7" fill="#b4cae4" />
              <polygon points="-8,0 0,-15 0,0" fill="#d2e2f4" />
              <polygon points="0,-15 8,0 0,0" fill="#ffffff" />
              <line x1="0" y1="-15" x2="0" y2="7" stroke="rgba(104, 134, 174, 0.34)" stroke-width="0.7" />
            </g>
          </g>
        </g>

        <!-- Foreground Snowy Shoreline -->
        <path
          d="M -60 842 C 138 820, 294 848, 456 866 C 632 886, 860 882, 1110 858 C 1258 844, 1368 842, 1520 850 L 1520 932 L -60 932 Z"
          fill="url(#ln-day-fg-bank)"
        />
        <path
          d="M -60 842 C 138 820, 294 848, 456 866 C 632 886, 860 882, 1110 858 C 1258 844, 1368 842, 1520 850"
          fill="none"
          stroke="rgba(255, 255, 255, 0.84)"
          stroke-width="1.5"
        />

        <!-- Surprise Vignette: Delicate Wind-Borne Glacial Snow Flurry -->
        <g v-if="activeSnowFlurry" :key="`flurry-${activeSnowFlurry.uid}`">
          <g v-for="p in activeSnowFlurry.particles" :key="p.id" :transform="`translate(${p.startX}, ${p.startY})`">
            <circle
              cx="0"
              cy="0"
              :r="p.r"
              :fill="p.gold ? 'rgba(255, 238, 178, 0.90)' : 'rgba(255, 255, 255, 0.86)'"
              class="snow-flurry-flake"
              :style="{ animationDelay: `${p.delayMs}ms`, animationDuration: `${p.durationMs}ms` }"
            />
          </g>
        </g>
      </svg>
    </div>

    <!-- ====================================================================
         NIGHTTIME FOREGROUND STORYBOOK (2 Independent GPU-Composited Layers)
         ==================================================================== -->
    <div v-else class="n-layer n-night">
      <div class="night-aurora-wash" />

      <!-- GPU Layer 1 (Back/Mid): Dome Frame + Stars + Far Ridge + Mirror Lake -->
      <svg ref="backSvgEl" class="n-svg gpu-layer layer-back" viewBox="0 0 1440 900" preserveAspectRatio="xMidYMax slice">
        <defs>
          <linearGradient id="ln-night-far-ridge" x1="50%" y1="0%" x2="50%" y2="100%">
            <stop offset="0%" stop-color="rgba(36, 48, 74, 0.66)" />
            <stop offset="100%" stop-color="rgba(16, 20, 30, 0.94)" />
          </linearGradient>
          <linearGradient id="ln-night-moon-mist" x1="0%" y1="0%" x2="100%" y2="0%">
            <stop offset="0%" stop-color="rgba(176, 198, 252, 0)" />
            <stop offset="48%" stop-color="rgba(192, 214, 255, 0.24)" />
            <stop offset="100%" stop-color="rgba(176, 198, 252, 0)" />
          </linearGradient>
          <linearGradient id="ln-night-lake" x1="15%" y1="0%" x2="90%" y2="100%">
            <stop offset="0%" stop-color="#131926" />
            <stop offset="52%" stop-color="#19243b" />
            <stop offset="100%" stop-color="#0f131d" />
          </linearGradient>
          <radialGradient id="ln-night-aurora-reflect" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stop-color="rgba(122, 180, 252, 0.28)" />
            <stop offset="40%" stop-color="rgba(154, 138, 250, 0.16)" />
            <stop offset="72%" stop-color="rgba(86, 206, 214, 0.06)" />
            <stop offset="100%" stop-color="rgba(86, 206, 214, 0)" />
          </radialGradient>
          <linearGradient id="ln-night-sightline" x1="0%" y1="100%" x2="100%" y2="0%">
            <stop offset="0%" stop-color="rgba(251, 208, 118, 0.22)" />
            <stop offset="48%" stop-color="rgba(150, 166, 245, 0.12)" />
            <stop offset="100%" stop-color="rgba(150, 166, 245, 0)" />
          </linearGradient>
          <linearGradient id="ln-night-rim" x1="0%" y1="0%" x2="100%" y2="0%">
            <stop offset="0%" stop-color="rgba(150, 166, 245, 0.04)" />
            <stop offset="48%" stop-color="rgba(182, 204, 252, 0.30)" />
            <stop offset="100%" stop-color="rgba(150, 166, 245, 0.06)" />
          </linearGradient>
          <linearGradient id="ln-night-star-trail" x1="0%" y1="0%" x2="100%" y2="0%">
            <stop offset="0%" stop-color="rgba(150, 166, 245, 0)" />
            <stop offset="62%" stop-color="rgba(210, 224, 255, 0.72)" />
            <stop offset="100%" stop-color="#fff8e0" />
          </linearGradient>
        </defs>

        <circle
          v-for="s in domeStars"
          :key="s.key"
          :cx="s.x"
          :cy="s.y"
          :r="s.r"
          fill="#dce8ff"
          class="night-star"
          :style="{ animationDelay: s.delay }"
        />

        <g class="dome-frame" fill="none">
          <path d="M 48 900 L 48 250 C 48 96, 178 36, 420 36 L 1392 36" stroke="rgba(186, 206, 244, 0.085)" stroke-width="1" />
          <path d="M -60 520 A 840 840 0 0 1 880 -120" stroke="rgba(164, 186, 240, 0.11)" stroke-width="1" stroke-dasharray="4 8" />
          <path d="M 78 72 H 104 M 78 72 V 98" stroke="rgba(196, 214, 248, 0.18)" stroke-width="1.1" />
        </g>

        <g v-for="st in activeStars" :key="st.id" :transform="`translate(${st.x}, ${st.y}) rotate(${st.angle})`">
          <g class="wish-star-flight">
            <polygon :points="`${-st.len},0 0,-1.3 0,1.3`" fill="url(#ln-night-star-trail)" />
            <circle cx="0" cy="0" r="2.1" fill="#fffaf0" />
          </g>
        </g>

        <!-- Soft Breathing Observatory Sightline Beam (terminates cleanly before right glass card; opacity-only for locked 60fps!) -->
        <polygon points="334,638 352,646 820,310 730,268" fill="url(#ln-night-sightline)" class="obs-sightline obs-sightline-breathe" />

        <path
          d="M -60 720 L 128 602 C 194 556, 258 526, 326 510 C 398 534, 474 590, 562 634 C 646 580, 732 528, 818 500 C 912 534, 1006 592, 1116 628 C 1222 578, 1326 536, 1500 512 L 1500 770 L -60 770 Z"
          fill="url(#ln-night-far-ridge)"
        />
        <path
          d="M 128 602 C 194 556, 258 526, 326 510 C 398 534, 474 590, 562 634 C 646 580, 732 528, 818 500 C 912 534, 1006 592, 1116 628 C 1222 578, 1326 536, 1500 512"
          fill="none"
          stroke="url(#ln-night-rim)"
          stroke-width="1.2"
        />

        <!-- Surprise Vignette: Cold Lunar Mist Along Ridge -->
        <g v-if="activeNightMist" :key="`nmist-${activeNightMist.uid}`">
          <path
            d="M 80 612 C 260 568, 430 622, 620 594 C 790 568, 920 618, 1080 598 C 920 638, 720 644, 510 642 C 320 640, 180 634, 80 612 Z"
            fill="url(#ln-night-moon-mist)"
            class="night-ridge-mist"
            :style="{ animationDuration: `${activeNightMist.durationMs}ms` }"
          />
        </g>

        <path
          d="M -60 924 L -60 760 C 260 756, 560 742, 846 704 C 1076 674, 1282 674, 1520 692 L 1520 924 Z"
          fill="url(#ln-night-lake)"
        />
        <ellipse cx="1080" cy="788" rx="440" ry="96" fill="url(#ln-night-aurora-reflect)" class="night-lake-aurora" />
      </svg>

      <!-- GPU Layer 2 (Hero/Foreground): Polar Ridge + Observatory + Azimuth Scale -->
      <svg ref="frontSvgEl" class="n-svg gpu-layer layer-front" viewBox="0 0 1440 900" preserveAspectRatio="xMidYMax slice">
        <defs>
          <linearGradient id="ln-night-near-ridge" x1="20%" y1="0%" x2="80%" y2="100%">
            <stop offset="0%" stop-color="#192132" />
            <stop offset="100%" stop-color="#0d1017" />
          </linearGradient>
          <radialGradient id="ln-night-obs-halo" cx="50%" cy="50%" r="50%">
            <stop offset="0%" stop-color="rgba(251, 194, 96, 0.54)" />
            <stop offset="44%" stop-color="rgba(245, 162, 58, 0.18)" />
            <stop offset="100%" stop-color="rgba(245, 162, 58, 0)" />
          </radialGradient>
          <linearGradient id="ln-night-dome-body" x1="18%" y1="12%" x2="88%" y2="90%">
            <stop offset="0%" stop-color="#1d2638" />
            <stop offset="58%" stop-color="#273550" />
            <stop offset="100%" stop-color="#37496b" />
          </linearGradient>
          <linearGradient id="ln-night-window-warm" x1="50%" y1="0%" x2="50%" y2="100%">
            <stop offset="0%" stop-color="#fff1cb" />
            <stop offset="52%" stop-color="#eab052" />
            <stop offset="100%" stop-color="#ba7a2a" />
          </linearGradient>
          <radialGradient id="ln-night-lake-amber" cx="50%" cy="22%" r="65%">
            <stop offset="0%" stop-color="rgba(251, 196, 94, 0.36)" />
            <stop offset="52%" stop-color="rgba(251, 196, 94, 0.12)" />
            <stop offset="100%" stop-color="rgba(251, 196, 94, 0)" />
          </radialGradient>
          <linearGradient id="ln-night-scan-grad" x1="0%" y1="0%" x2="100%" y2="0%">
            <stop offset="0%" stop-color="rgba(126, 178, 252, 0)" />
            <stop offset="52%" stop-color="rgba(150, 196, 255, 0.76)" />
            <stop offset="100%" stop-color="rgba(255, 232, 168, 0)" />
          </linearGradient>
        </defs>

        <g class="water-lamp-shimmer">
          <ellipse cx="342" cy="806" rx="44" ry="54" fill="url(#ln-night-lake-amber)" />
          <line x1="326" y1="782" x2="360" y2="782" stroke="rgba(251, 206, 112, 0.38)" stroke-width="1.2" stroke-linecap="round" class="ripple-bar-a" />
          <line x1="332" y1="798" x2="354" y2="798" stroke="rgba(251, 206, 112, 0.24)" stroke-width="1.05" stroke-linecap="round" class="ripple-bar-b" />
          <line x1="336" y1="814" x2="350" y2="814" stroke="rgba(251, 206, 112, 0.16)" stroke-width="0.95" stroke-linecap="round" class="ripple-bar-a" />
        </g>

        <path
          d="M -60 682 C 126 668, 258 674, 386 696 C 464 710, 524 734, 566 764 C 468 776, 332 788, 174 808 C 92 818, 24 832, -60 852 Z"
          fill="url(#ln-night-near-ridge)"
        />
        <path
          d="M 90 676 C 198 674, 304 682, 408 702"
          fill="none"
          stroke="rgba(176, 198, 246, 0.24)"
          stroke-width="1.2"
          stroke-linecap="round"
        />

        <g class="polar-observatory">
          <ellipse cx="322" cy="698" rx="102" ry="32" fill="url(#ln-night-obs-halo)" class="warm-lamp-halo hearth-breathe" />

          <line x1="252" y1="640" x2="252" y2="664" stroke="rgba(166, 188, 236, 0.32)" stroke-width="1.1" />
          <circle cx="252" cy="639" r="5.5" fill="rgba(130, 182, 255, 0.32)" class="mast-beacon-pulse" />
          <circle cx="252" cy="639" r="1.5" fill="#d8eaff" class="mast-beacon-pulse" />

          <path d="M 236 694 L 243 662 L 384 666 L 390 698 Z" fill="#171e2c" stroke="rgba(164, 186, 236, 0.22)" stroke-width="0.95" />
          <path d="M 232 694 L 394 699 L 392 703 L 234 698 Z" fill="rgba(7, 10, 16, 0.76)" />

          <path d="M 284 664 A 46 42 0 0 1 376 666 Z" fill="url(#ln-night-dome-body)" stroke="rgba(182, 204, 248, 0.28)" stroke-width="1" />
          <path d="M 334 624 A 45 41 0 0 1 374 664" fill="none" stroke="rgba(208, 224, 255, 0.34)" stroke-width="1.4" stroke-linecap="round" />
          <path d="M 328 623 C 338 627, 348 639, 353 656 L 343 656 C 339 640, 332 630, 323 625 Z" fill="rgba(251, 200, 102, 0.40)" class="dome-slit" />
          <circle cx="330" cy="620" r="2.1" fill="#fbbf24" class="obs-beacon" />

          <rect x="258" y="672" width="108" height="11" rx="2" fill="url(#ln-night-window-warm)" class="obs-gallery-win" />
          <line x1="280" y1="672" x2="280" y2="683" stroke="#171e2c" stroke-width="1.5" />
          <line x1="304" y1="672" x2="304" y2="683" stroke="#171e2c" stroke-width="1.5" />
          <line x1="328" y1="672" x2="328" y2="683" stroke="#171e2c" stroke-width="1.5" />
          <line x1="348" y1="672" x2="348" y2="683" stroke="#171e2c" stroke-width="1.5" />
        </g>

        <!-- Surprise Vignette: Observatory Floating Dust Motes -->
        <g v-if="activeDomeDust" :key="`dust-${activeDomeDust.uid}`">
          <g v-for="m in activeDomeDust.motes" :key="m.id" :transform="`translate(${m.x}, ${m.y})`">
            <circle
              cx="0"
              cy="0"
              :r="m.r"
              :fill="m.warm ? 'rgba(255, 224, 148, 0.78)' : 'rgba(186, 208, 255, 0.72)'"
              class="dome-dust-mote"
              :style="{ animationDelay: `${m.delayMs}ms`, animationDuration: `${m.durationMs}ms` }"
            />
          </g>
        </g>

        <!-- Precision Azimuth Scale + Vernier Scan Pulse -->
        <g opacity="0.54">
          <line x1="120" y1="864" x2="1320" y2="864" stroke="rgba(182, 202, 242, 0.14)" stroke-width="1" />
          <line
            v-for="tk in azimuthTicks"
            :key="tk.key"
            :x1="tk.x"
            :y1="864"
            :x2="tk.x"
            :y2="864 - tk.h"
            :stroke="tk.major ? 'rgba(202, 218, 250, 0.26)' : 'rgba(182, 202, 242, 0.13)'"
            stroke-width="1"
          />
        </g>

        <g v-if="activeAzimuthScan" :key="`scan-${activeAzimuthScan.uid}`" :transform="`translate(${activeAzimuthScan.startX}, 856)`">
          <g class="azimuth-scan-glide" :style="{ animationDuration: `${activeAzimuthScan.durationMs}ms` }">
            <rect x="0" y="6" :width="activeAzimuthScan.width" height="2.4" rx="1.2" fill="url(#ln-night-scan-grad)" />
            <line :x1="activeAzimuthScan.width * 0.52" y1="-4" :x2="activeAzimuthScan.width * 0.52" y2="9" stroke="rgba(196, 222, 255, 0.72)" stroke-width="1.2" />
          </g>
        </g>
      </svg>
    </div>
  </div>
</template>

<style scoped>
.narrative-scene {
  position: fixed;
  inset: 0;
  z-index: 1;
  pointer-events: none;
  overflow: hidden;
  contain: strict;
}

.n-layer {
  position: absolute;
  inset: 0;
}

.day-dawn-wash {
  position: absolute;
  inset: 0;
  background:
    radial-gradient(ellipse 48% 44% at 22% 36%, rgba(255, 234, 182, 0.34) 0%, rgba(252, 220, 162, 0.12) 48%, transparent 100%),
    radial-gradient(ellipse 46% 36% at 58% 68%, rgba(255, 240, 206, 0.14) 0%, transparent 100%);
  transition: opacity 420ms var(--ease-tactile);
}
.night-aurora-wash {
  position: absolute;
  inset: 0;
  background:
    radial-gradient(ellipse 56% 42% at 74% 68%, rgba(92, 134, 236, 0.14) 0%, rgba(126, 108, 236, 0.06) 52%, transparent 100%),
    radial-gradient(ellipse 40% 34% at 22% 58%, rgba(72, 176, 198, 0.08) 0%, transparent 100%);
  transition: opacity 420ms var(--ease-tactile);
}

.n-svg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  display: block;
}

/* Hardware-composited independent SVG layers (direct GPU transform, zero CSS-var cascade!) */
.gpu-layer {
  transform-origin: 50% 62%;
  will-change: transform, opacity;
  backface-visibility: hidden;
  transition: transform 280ms cubic-bezier(0.22, 1, 0.36, 1);
}

/* ==========================================================================
   PURE-GPU 2-PLANE CEL-CAMERA DOLLY-IN (locked 60/120fps, zero SVG re-raster)
   ========================================================================== */
.narrative-scene.is-exiting .day-dawn-wash,
.narrative-scene.is-exiting .night-aurora-wash {
  opacity: 0;
}

.narrative-scene.is-exiting .layer-back {
  animation: gpuDollyBack 560ms cubic-bezier(0.22, 1, 0.36, 1) 50ms forwards;
}
.narrative-scene.is-exiting .layer-front {
  animation: gpuDollyFront 500ms cubic-bezier(0.22, 1, 0.36, 1) 20ms forwards;
}

@keyframes gpuDollyBack {
  0% { transform: scale(1) translate3d(0, 0, 0); opacity: 1; }
  45% { opacity: 0.90; }
  100% { transform: scale(1.09) translate3d(12px, -8px, 0); opacity: 0; }
}
@keyframes gpuDollyFront {
  0% { transform: scale(1) translate3d(0, 0, 0); opacity: 1; }
  40% { opacity: 0.88; }
  100% { transform: scale(1.24) translate3d(-40px, 28px, 0); opacity: 0; }
}

/* Freeze quiet ambient sub-loops during dolly-in or when tab/WebView is hidden */
.narrative-scene.page-hidden,
.narrative-scene.page-hidden * {
  animation-play-state: paused !important;
}
.narrative-scene.is-exiting .chimney-puff,
.narrative-scene.is-exiting .hearth-breathe,
.narrative-scene.is-exiting .ripple-bar-a,
.narrative-scene.is-exiting .ripple-bar-b,
.narrative-scene.is-exiting .obs-sightline-breathe,
.narrative-scene.is-exiting .mast-beacon-pulse,
.narrative-scene.is-exiting .moored-boat,
.narrative-scene.is-exiting .river-glint {
  animation-play-state: paused !important;
}

/* Progressive Readiness Illumination (opacity-only, zero CSS filter cost!) */
.warm-lamp-halo {
  opacity: 0.68;
  transition: opacity 420ms var(--ease-tactile);
}
.level-1 .warm-lamp-halo { opacity: 0.86; }
.level-2 .warm-lamp-halo,
.level-3 .warm-lamp-halo { opacity: 1; }

.outpost-windows,
.obs-gallery-win {
  opacity: 0.84;
  transition: opacity 380ms var(--ease-tactile);
}
.level-1 .outpost-windows,
.level-1 .obs-gallery-win { opacity: 0.94; }
.level-2 .outpost-windows,
.level-2 .obs-gallery-win,
.level-3 .outpost-windows,
.level-3 .obs-gallery-win { opacity: 1; }

.loft-window {
  opacity: 0.58;
  transition: opacity 420ms var(--ease-tactile);
}
.level-1 .loft-window { opacity: 0.84; }
.level-2 .loft-window,
.level-3 .loft-window { opacity: 1; }

.obs-sightline {
  opacity: 0.36;
  transition: opacity 520ms var(--ease-tactile);
}
.level-1 .obs-sightline { opacity: 0.58; }
.level-2 .obs-sightline { opacity: 0.82; }
.level-3 .obs-sightline { opacity: 1; }

.dome-slit {
  opacity: 0.72;
  transition: opacity 420ms var(--ease-tactile);
}
.level-2 .dome-slit,
.level-3 .dome-slit { opacity: 1; }

.night-lake-aurora {
  opacity: 0.78;
  transition: opacity 560ms var(--ease-tactile);
}
.level-1 .night-lake-aurora { opacity: 0.90; }
.level-2 .night-lake-aurora,
.level-3 .night-lake-aurora { opacity: 1; }

/* ==========================================================================
   LOGIN-EXCLUSIVE LIVING AMBIENT MOTIONS (lightweight transform/opacity only)
   ========================================================================== */
.chimney-puff {
  transform-box: fill-box;
  transform-origin: center;
  animation: chimneyPuffRise 6.4s ease-out infinite;
}
@keyframes chimneyPuffRise {
  0% { transform: translate(0, 4px) scale(0.45); opacity: 0; }
  16% { opacity: 0.74; }
  58% { transform: translate(11px, -36px) scale(1.25); opacity: 0.42; }
  100% { transform: translate(24px, -78px) scale(1.9); opacity: 0; }
}

.hearth-breathe {
  animation: hearthGlow 4.8s ease-in-out infinite alternate;
}
@keyframes hearthGlow {
  0% { opacity: 0.68; }
  100% { opacity: 0.94; }
}

.ripple-bar-a {
  transform-box: fill-box;
  transform-origin: center;
  animation: rippleStretch 4.2s ease-in-out infinite alternate;
}
.ripple-bar-b {
  transform-box: fill-box;
  transform-origin: center;
  animation: rippleStretch 4.8s ease-in-out 1.4s infinite alternate;
}
@keyframes rippleStretch {
  0% { transform: translateX(-2px) scaleX(0.90); opacity: 0.48; }
  100% { transform: translateX(3px) scaleX(1.12); opacity: 0.88; }
}

.obs-sightline-breathe {
  animation: sightlineBreath 6.4s ease-in-out infinite alternate;
}
@keyframes sightlineBreath {
  0% { opacity: 0.34; }
  100% { opacity: 0.72; }
}

.mast-beacon-pulse {
  animation: mastDoubleBlink 4.8s ease-in-out infinite;
}
@keyframes mastDoubleBlink {
  0%, 62%, 100% { opacity: 0.22; }
  68% { opacity: 1; }
  74% { opacity: 0.24; }
  80% { opacity: 0.94; }
  88% { opacity: 0.22; }
}

/* Periodic Surprise Vignettes */
.snow-flurry-flake {
  animation: flurryDrift 5.2s ease-in-out forwards;
  opacity: 0;
}
@keyframes flurryDrift {
  0% { transform: translate(-24px, -18px); opacity: 0; }
  18% { opacity: 0.88; }
  80% { opacity: 0.72; }
  100% { transform: translate(152px, 86px); opacity: 0; }
}

.distant-flock-flight {
  animation: distantFlockGlide 7.8s linear forwards;
  opacity: 0;
}
@keyframes distantFlockGlide {
  0% { transform: translate(0, 14px); opacity: 0; }
  14% { opacity: 0.86; }
  82% { opacity: 0.78; }
  100% { transform: translate(-290px, -68px); opacity: 0; }
}
.tiny-bird-bob {
  animation: tinyBirdBob 1.6s ease-in-out infinite alternate;
}
@keyframes tinyBirdBob {
  0% { transform: translateY(0) scaleY(1); }
  100% { transform: translateY(-2.4px) scaleY(0.76); }
}

.ridge-sun-glide {
  animation: ridgeSunGlide 5.6s ease-in-out forwards;
  opacity: 0;
}
@keyframes ridgeSunGlide {
  0% { transform: translateX(-180px); opacity: 0; }
  24% { opacity: 0.82; }
  76% { opacity: 0.74; }
  100% { transform: translateX(920px); opacity: 0; }
}

.azimuth-scan-glide {
  animation: azimuthScan 4.2s cubic-bezier(0.22, 1, 0.36, 1) forwards;
  opacity: 0;
}
@keyframes azimuthScan {
  0% { transform: translateX(0); opacity: 0; }
  18% { opacity: 0.92; }
  82% { opacity: 0.84; }
  100% { transform: translateX(520px); opacity: 0; }
}

.dome-dust-mote {
  animation: domeDustFloat 5.6s ease-in-out forwards;
  opacity: 0;
}
@keyframes domeDustFloat {
  0% { transform: translate(0, 16px); opacity: 0; }
  25% { opacity: 0.78; }
  76% { opacity: 0.62; }
  100% { transform: translate(22px, -48px); opacity: 0; }
}

.night-ridge-mist {
  animation: nightMistDrift 6.2s ease-in-out forwards;
  opacity: 0;
}
@keyframes nightMistDrift {
  0% { transform: translateX(-80px); opacity: 0; }
  30% { opacity: 0.86; }
  72% { opacity: 0.74; }
  100% { transform: translateX(160px); opacity: 0; }
}

.click-ripple {
  transform-box: fill-box;
  transform-origin: center;
  animation: boatRipple 1.35s cubic-bezier(0.16, 1, 0.3, 1) forwards;
}
.click-ripple-2 {
  animation-delay: 180ms;
}
@keyframes boatRipple {
  0% { transform: scale(0.8); opacity: 0.92; }
  100% { transform: scale(2.9); opacity: 0; }
}

.boat-nudge {
  animation: boatJoy 1.3s ease-in-out !important;
}
@keyframes boatJoy {
  0% { transform: translate(0, 0) rotate(0deg); }
  30% { transform: translate(8px, -4px) rotate(-4deg); }
  65% { transform: translate(12px, -1px) rotate(2.5deg); }
  100% { transform: translate(0, 0) rotate(0deg); }
}

.wish-star-flight {
  animation: wishStar 1.15s cubic-bezier(0.16, 1, 0.3, 1) forwards;
}
@keyframes wishStar {
  0% { transform: translateX(-80px); opacity: 0; }
  18% { opacity: 1; }
  80% { opacity: 0.85; }
  100% { transform: translateX(340px); opacity: 0; }
}

.moored-boat {
  transform-box: fill-box;
  transform-origin: center;
  animation: boatRest 4.6s ease-in-out infinite;
}
@keyframes boatRest {
  0%, 100% { transform: translateY(0) rotate(-1.2deg); }
  50% { transform: translateY(-3px) rotate(1.4deg); }
}

.river-glint {
  animation: glintPulse 5.6s ease-in-out infinite;
}
@keyframes glintPulse {
  0%, 100% { opacity: 0.18; transform: translateX(0); }
  50% { opacity: 0.76; transform: translateX(-10px); }
}

.water-lamp-shimmer {
  animation: lampShimmer 4.8s ease-in-out infinite alternate;
}
@keyframes lampShimmer {
  0% { opacity: 0.72; }
  100% { opacity: 0.96; }
}

.night-star {
  animation: starTwinkle 4.4s ease-in-out infinite alternate;
}
@keyframes starTwinkle {
  0% { opacity: 0.26; }
  100% { opacity: 0.88; }
}

.obs-beacon {
  animation: beaconBreath 3.2s ease-in-out infinite;
}
@keyframes beaconBreath {
  0%, 100% { opacity: 0.52; }
  50% { opacity: 1; }
}

@media (prefers-reduced-motion: reduce) {
  .gpu-layer {
    transform: none !important;
    transition: none !important;
    animation: none !important;
  }
  .chimney-puff,
  .hearth-breathe,
  .ripple-bar-a,
  .ripple-bar-b,
  .obs-sightline-breathe,
  .mast-beacon-pulse,
  .snow-flurry-flake,
  .distant-flock-flight,
  .tiny-bird-bob,
  .ridge-sun-glide,
  .azimuth-scan-glide,
  .dome-dust-mote,
  .night-ridge-mist,
  .moored-boat,
  .river-glint,
  .water-lamp-shimmer,
  .night-star,
  .obs-beacon,
  .click-ripple,
  .wish-star-flight {
    animation: none !important;
  }
}
</style>
