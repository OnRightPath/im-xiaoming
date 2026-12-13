<script setup lang="ts">
import { ref } from 'vue'
import {
  ORBIT_CX,
  ORBIT_CY,
  ORBIT_INNER_R,
  ORBIT_OUTER_R,
  ORBIT_TICK_R,
  buildAstrolabeTicks,
  buildOrbitArcPath,
  polarPoint,
  type ActiveMeteor,
  type ActiveNightSatellite,
  type ConstellationPattern,
} from '../ambientDirector'
import type { SceneMotion } from './scene'

defineProps<SceneMotion & {
  activeMeteors: ActiveMeteor[]
  activeNightSatellite: ActiveNightSatellite | null
  constellations: ConstellationPattern[]
  activeConstellationIndex: number
  constellationCycleKey: number
  constellationActive: boolean
}>()

const astrolabeTicks = buildAstrolabeTicks(ORBIT_CX, ORBIT_CY, ORBIT_TICK_R, 36)

// Night astrolabe orbital paths
const innerHead = polarPoint(ORBIT_CX, ORBIT_CY, ORBIT_INNER_R, 140)
const innerTailStart = polarPoint(ORBIT_CX, ORBIT_CY, ORBIT_INNER_R, 74)
const innerCometArc = buildOrbitArcPath(ORBIT_CX, ORBIT_CY, ORBIT_INNER_R, 74, 140)
const innerMediumArc = buildOrbitArcPath(ORBIT_CX, ORBIT_CY, ORBIT_INNER_R, 94, 140)
const innerShortArc = buildOrbitArcPath(ORBIT_CX, ORBIT_CY, ORBIT_INNER_R, 108, 140)
const innerMoonlet = polarPoint(ORBIT_CX, ORBIT_CY, ORBIT_INNER_R - 15, 134)

const vernierInnerArc = buildOrbitArcPath(ORBIT_CX, ORBIT_CY, ORBIT_TICK_R - 9, 126, 148)
const vernierOuterArc = buildOrbitArcPath(ORBIT_CX, ORBIT_CY, ORBIT_TICK_R + 15, 126, 148)
const outerBeaconPt = polarPoint(ORBIT_CX, ORBIT_CY, ORBIT_OUTER_R, 136)

// 5 nested nocturnal ice-shelf topographic contour curves in localized bottom-left SVG (940 x 520)
const nightContours = Array.from({ length: 5 }, (_, i) => {
  const y0 = 180 + i * 56
  const d = `M -20 ${y0} C 168 ${y0 - 38 + i * 8}, 332 ${y0 + 62 - i * 10}, 524 ${y0 + 138} S 736 ${y0 + 266}, 864 548`
  return {
    key: i,
    d,
    stroke: i === 0 ? 'rgba(150, 166, 245, 0.23)' : `rgba(196, 214, 244, ${(0.165 - i * 0.022).toFixed(3)})`,
    width: i === 0 ? 1.35 : 1,
  }
})

const nightInnerRotorEl = ref<SVGGElement | null>(null)
const nightDialRotorEl = ref<SVGGElement | null>(null)
const nightOuterRotorEl = ref<SVGGElement | null>(null)
const nightAuroraAEl = ref<SVGGElement | null>(null)
const nightAuroraBEl = ref<SVGGElement | null>(null)

defineExpose({
  playbackTargets: () => [
    nightInnerRotorEl.value, nightDialRotorEl.value, nightOuterRotorEl.value,
    nightAuroraAEl.value, nightAuroraBEl.value,
  ],
})
</script>

<template>
  <svg class="scene-svg night-scene-svg" viewBox="0 0 1440 900" preserveAspectRatio="xMidYMid slice">
    <defs>
      <linearGradient id="cb-night-rib-idle" x1="0%" y1="0%" x2="100%" y2="100%">
        <stop offset="0%" stop-color="rgba(220, 232, 255, 0)" />
        <stop offset="48%" stop-color="rgba(220, 232, 255, 0.16)" />
        <stop offset="80%" stop-color="rgba(150, 166, 245, 0.08)" />
        <stop offset="100%" stop-color="rgba(150, 166, 245, 0)" />
      </linearGradient>
      <linearGradient id="cb-night-rib-run" x1="0%" y1="0%" x2="100%" y2="100%">
        <stop offset="0%" stop-color="rgba(251, 212, 138, 0)" />
        <stop offset="50%" stop-color="rgba(251, 212, 138, 0.20)" />
        <stop offset="82%" stop-color="rgba(182, 148, 252, 0.10)" />
        <stop offset="100%" stop-color="rgba(182, 148, 252, 0)" />
      </linearGradient>
    </defs>

    <path d="M 808 -20 C 1000 198, 1218 312, 1495 366" fill="none" stroke="url(#cb-night-rib-idle)" stroke-width="1.2" class="idle-layer" />
    <path d="M 808 -20 C 1000 198, 1218 312, 1495 366" fill="none" stroke="url(#cb-night-rib-run)" stroke-width="1.35" class="run-layer" />

    <path d="M 308 60 H 340 M 308 60 V 92" fill="none" stroke="rgba(206, 220, 245, 0.16)" stroke-width="1.2" />
    <path d="M 1392 840 H 1360 M 1392 840 V 808" fill="none" stroke="rgba(206, 220, 245, 0.18)" stroke-width="1.2" />
    <path d="M 1308 840 H 1340" fill="none" stroke="rgba(206, 220, 245, 0.14)" stroke-width="1.1" stroke-dasharray="3 5" />

    <g v-if="switchActive && activeWave" :key="`reticle-sw-${switchKey}`" transform="translate(1378, 826)">
      <g
        class="switch-reticle-lock"
        :style="{ animationDelay: `${activeWave.reticleDelayMs}ms` }"
      >
        <circle r="15" fill="none" stroke="rgba(126, 212, 246, 0.72)" stroke-width="1.35" />
        <rect x="-5.5" y="-5.5" width="11" height="11" rx="1.5" fill="none" stroke="rgba(182, 198, 255, 0.88)" stroke-width="1.1" transform="rotate(45)" />
        <circle r="2.2" fill="rgba(186, 236, 255, 0.96)" />
      </g>
    </g>

    <g v-if="finishActive" :key="`reticle-fin-${finishKey}`" transform="translate(1378, 826)">
      <g class="finish-glint">
        <circle r="14" fill="none" stroke="rgba(74, 222, 180, 0.56)" stroke-width="1.3" />
        <path d="M 0 -7 L 2 -2 L 7 0 L 2 2 L 0 7 L -2 2 L -7 0 L -2 -2 Z" fill="rgba(167, 243, 208, 0.94)" />
      </g>
    </g>
  </svg>

  <svg class="night-aurora-svg" viewBox="0 0 940 520" preserveAspectRatio="xMinYMax meet">
    <defs>
      <linearGradient id="cb-night-aurora-idle" x1="0%" y1="100%" x2="80%" y2="0%">
        <stop offset="0%" stop-color="rgba(98, 196, 214, 0.15)" />
        <stop offset="48%" stop-color="rgba(150, 166, 245, 0.21)" />
        <stop offset="100%" stop-color="rgba(150, 166, 245, 0)" />
      </linearGradient>
      <linearGradient id="cb-night-aurora-run-a" x1="0%" y1="100%" x2="80%" y2="0%">
        <stop offset="0%" stop-color="rgba(86, 214, 212, 0.18)" />
        <stop offset="44%" stop-color="rgba(168, 134, 248, 0.22)" />
        <stop offset="78%" stop-color="rgba(245, 178, 64, 0.16)" />
        <stop offset="100%" stop-color="rgba(245, 178, 64, 0)" />
      </linearGradient>
      <linearGradient id="cb-night-aurora-run-b" x1="0%" y1="100%" x2="72%" y2="0%">
        <stop offset="0%" stop-color="rgba(168, 134, 248, 0.16)" />
        <stop offset="54%" stop-color="rgba(245, 178, 64, 0.19)" />
        <stop offset="100%" stop-color="rgba(245, 178, 64, 0)" />
      </linearGradient>
      <linearGradient id="cb-aurora-pillar-cyan" x1="0%" y1="100%" x2="0%" y2="0%">
        <stop offset="0%" stop-color="rgba(86, 214, 212, 0)" />
        <stop offset="35%" stop-color="rgba(120, 212, 232, 0.18)" />
        <stop offset="75%" stop-color="rgba(164, 150, 250, 0.10)" />
        <stop offset="100%" stop-color="rgba(164, 150, 250, 0)" />
      </linearGradient>
      <linearGradient id="cb-aurora-pillar-amber" x1="0%" y1="100%" x2="0%" y2="0%">
        <stop offset="0%" stop-color="rgba(245, 178, 64, 0)" />
        <stop offset="38%" stop-color="rgba(245, 184, 82, 0.16)" />
        <stop offset="78%" stop-color="rgba(168, 134, 248, 0.08)" />
        <stop offset="100%" stop-color="rgba(168, 134, 248, 0)" />
      </linearGradient>
      <linearGradient id="cb-aurora-switch-glow" x1="0%" y1="100%" x2="80%" y2="0%">
        <stop offset="0%" stop-color="rgba(96, 218, 238, 0.30)" />
        <stop offset="50%" stop-color="rgba(154, 172, 250, 0.26)" />
        <stop offset="100%" stop-color="rgba(154, 172, 250, 0)" />
      </linearGradient>
    </defs>

    <g
      class="scene-pose"
      :style="{
        transform: `translate(${threadPose.nightAuroraX}px, ${threadPose.nightAuroraY}px)`,
        transitionDelay: switchActive && activeWave ? `${activeWave.auroraDelayMs}ms` : '0ms',
      }"
    >
      <g ref="nightAuroraAEl" class="night-aurora-wave-a">
        <path
          d="M -40 535 L -40 120 C 144 30, 324 165, 516 245 C 664 305, 792 405, 936 535 Z"
          fill="url(#cb-night-aurora-idle)"
          class="idle-layer"
        />
        <path
          d="M -40 535 L -40 112 C 144 22, 324 158, 516 240 C 664 302, 792 402, 936 535 Z"
          fill="url(#cb-night-aurora-run-a)"
          class="run-layer"
        />
      </g>

      <g ref="nightAuroraBEl" class="night-aurora-wave-b">
        <path
          d="M -20 156 C 168 68, 348 192, 544 276 C 688 338, 800 430, 920 535"
          fill="none"
          stroke="rgba(162, 188, 252, 0.20)"
          stroke-width="34"
          opacity="0.45"
          class="idle-layer"
        />
        <path
          d="M -20 156 C 168 68, 348 192, 544 276 C 688 338, 800 430, 920 535"
          fill="none"
          stroke="url(#cb-night-aurora-run-b)"
          stroke-width="44"
          opacity="0.88"
          class="run-layer"
        />
      </g>

      <g
        v-if="switchActive && activeWave"
        :key="`night-au-sw-${switchKey}`"
        class="switch-aurora-breath"
        :style="{ animationDelay: `${activeWave.auroraDelayMs}ms` }"
      >
        <path
          d="M -40 535 L -40 114 C 146 28, 328 160, 520 242 C 668 304, 794 404, 936 535 Z"
          fill="url(#cb-aurora-switch-glow)"
        />
      </g>
    </g>

    <g class="run-only-motion">
      <rect x="210" y="96" width="38" height="260" rx="19" fill="url(#cb-aurora-pillar-cyan)" class="aurora-pillar pillar-1" />
      <rect x="332" y="138" width="46" height="250" rx="23" fill="url(#cb-aurora-pillar-amber)" class="aurora-pillar pillar-2" />
      <rect x="468" y="196" width="34" height="230" rx="17" fill="url(#cb-aurora-pillar-cyan)" class="aurora-pillar pillar-3" />
      <rect x="598" y="256" width="40" height="210" rx="20" fill="url(#cb-aurora-pillar-amber)" class="aurora-pillar pillar-4" />
    </g>

    <path
      v-for="c in nightContours"
      :key="c.key"
      :d="c.d"
      fill="none"
      :stroke="c.stroke"
      :stroke-width="c.width"
    />
  </svg>

  <svg class="orbit-svg" viewBox="0 0 640 640" preserveAspectRatio="xMaxYMin meet">
    <defs>
      <radialGradient id="cb-node-halo-idle" cx="50%" cy="50%" r="50%">
        <stop offset="0%" stop-color="rgba(150, 166, 245, 0.42)" />
        <stop offset="55%" stop-color="rgba(150, 166, 245, 0.13)" />
        <stop offset="100%" stop-color="rgba(150, 166, 245, 0)" />
      </radialGradient>
      <radialGradient id="cb-node-halo-run" cx="50%" cy="50%" r="50%">
        <stop offset="0%" stop-color="rgba(251, 191, 36, 0.56)" />
        <stop offset="55%" stop-color="rgba(245, 158, 11, 0.18)" />
        <stop offset="100%" stop-color="rgba(245, 158, 11, 0)" />
      </radialGradient>
      <linearGradient
        id="cb-comet-gold"
        gradientUnits="userSpaceOnUse"
        :x1="innerTailStart.x"
        :y1="innerTailStart.y"
        :x2="innerHead.x"
        :y2="innerHead.y"
      >
        <stop offset="0%" stop-color="rgba(251, 191, 36, 0)" />
        <stop offset="55%" stop-color="rgba(251, 191, 36, 0.48)" />
        <stop offset="100%" stop-color="rgba(255, 240, 194, 0.92)" />
      </linearGradient>
      <linearGradient
        id="cb-comet-indigo"
        gradientUnits="userSpaceOnUse"
        :x1="innerTailStart.x"
        :y1="innerTailStart.y"
        :x2="innerHead.x"
        :y2="innerHead.y"
      >
        <stop offset="0%" stop-color="rgba(150, 166, 245, 0)" />
        <stop offset="60%" stop-color="rgba(150, 166, 245, 0.42)" />
        <stop offset="100%" stop-color="rgba(220, 232, 255, 0.86)" />
      </linearGradient>
      <linearGradient id="cb-constellation-line" x1="0%" y1="0%" x2="100%" y2="0%">
        <stop offset="0%" stop-color="rgba(150, 166, 245, 0.78)" />
        <stop offset="52%" stop-color="rgba(251, 214, 134, 0.88)" />
        <stop offset="100%" stop-color="rgba(180, 196, 255, 0.76)" />
      </linearGradient>
    </defs>

    <circle :cx="ORBIT_CX" :cy="ORBIT_CY" :r="ORBIT_INNER_R" fill="none" stroke="rgba(210, 224, 248, 0.16)" stroke-width="1" />
    <circle :cx="ORBIT_CX" :cy="ORBIT_CY" :r="ORBIT_OUTER_R" fill="none" stroke="rgba(210, 224, 248, 0.075)" stroke-width="1" />

    <g v-if="ignitionActive" :key="`night-ig-${ignitionKey}`" :transform="`translate(${ORBIT_CX}, ${ORBIT_CY})`">
      <circle r="110" fill="none" stroke="rgba(251, 191, 36, 0.56)" stroke-width="2" class="ignition-ring" />
      <circle r="110" fill="none" stroke="rgba(150, 166, 245, 0.52)" stroke-width="1.4" class="ignition-ring ignition-ring-delay" />
    </g>

    <!-- Night Astrolabe Secondary Resonance (fires when expanding wave from clicked thread reaches the astrolabe!) -->
    <g v-if="switchActive && activeWave" :key="`night-orbit-sw-${switchKey}`" :transform="`translate(${ORBIT_CX}, ${ORBIT_CY})`">
      <circle
        r="118"
        fill="none"
        stroke="rgba(116, 214, 242, 0.62)"
        stroke-width="1.9"
        class="switch-halo-ring"
        :style="{ animationDelay: `${activeWave.astrolabeDelayMs}ms` }"
      />
      <circle
        r="118"
        fill="none"
        stroke="rgba(176, 188, 255, 0.56)"
        stroke-width="1.35"
        class="switch-halo-ring"
        :style="{ animationDelay: `${activeWave.astrolabeDelayMs + 115}ms` }"
      />
    </g>

    <g
      class="scene-pose night-orbit-pose"
      :style="{
        transform: `rotate(${threadPose.nightDialAngleDeg}deg)`,
        transitionDelay: switchActive && activeWave ? `${activeWave.astrolabeDelayMs}ms` : '0ms',
      }"
    >
      <g ref="nightDialRotorEl" class="night-dial-rotor">
        <circle :cx="ORBIT_CX" :cy="ORBIT_CY" :r="ORBIT_TICK_R" fill="none" stroke="rgba(210, 224, 248, 0.12)" stroke-width="1" stroke-dasharray="4 7" />
        <line
          v-for="tk in astrolabeTicks"
          :key="tk.key"
          :x1="tk.x1"
          :y1="tk.y1"
          :x2="tk.x2"
          :y2="tk.y2"
          :stroke="tk.major ? 'rgba(214, 226, 250, 0.22)' : 'rgba(214, 226, 250, 0.13)'"
          stroke-width="0.95"
        />
        <g v-for="deg in [0, 120, 240]" :key="`vern-${deg}`" :transform="`rotate(${deg}, ${ORBIT_CX}, ${ORBIT_CY})`" class="run-layer">
          <path :d="vernierInnerArc" fill="none" stroke="rgba(251, 191, 36, 0.44)" stroke-width="1.35" stroke-linecap="round" />
          <path :d="vernierOuterArc" fill="none" stroke="rgba(150, 166, 245, 0.36)" stroke-width="1.1" stroke-linecap="round" />
        </g>
      </g>
    </g>

    <g
      class="scene-pose night-orbit-pose"
      :style="{
        transform: `rotate(${threadPose.nightInnerAngleDeg}deg)`,
        transitionDelay: switchActive && activeWave ? `${activeWave.astrolabeDelayMs}ms` : '0ms',
      }"
    >
      <g ref="nightInnerRotorEl" class="night-rotor-inner">
        <g>
          <path :d="innerCometArc" fill="none" stroke="url(#cb-comet-gold)" stroke-width="2.1" stroke-linecap="round" class="run-layer" />
          <g :transform="`translate(${innerHead.x}, ${innerHead.y})`">
            <circle r="18" fill="url(#cb-node-halo-idle)" class="idle-layer" />
            <circle r="24" fill="url(#cb-node-halo-run)" class="run-layer" />
            <circle r="3.6" fill="rgba(166, 182, 252, 0.94)" class="idle-layer" />
            <circle r="4.2" fill="rgba(255, 224, 130, 0.98)" class="run-layer" />
            <g v-if="switchActive && activeWave" :key="`core-sw-${switchKey}`">
              <circle
                r="12"
                fill="none"
                stroke="rgba(138, 224, 248, 0.84)"
                stroke-width="1.6"
                class="switch-node-resonance"
                :style="{ animationDelay: `${activeWave.astrolabeDelayMs}ms` }"
              />
              <circle
                r="12"
                fill="none"
                stroke="rgba(216, 228, 255, 0.66)"
                stroke-width="1.15"
                class="switch-node-resonance"
                :style="{ animationDelay: `${activeWave.astrolabeDelayMs + 100}ms` }"
              />
            </g>
            <g v-if="finishActive" :key="`core-fin-${finishKey}`" class="finish-glint">
              <circle r="15" fill="none" stroke="rgba(94, 234, 212, 0.68)" stroke-width="1.4" />
              <path d="M 0 -10 L 2.2 -2.2 L 10 0 L 2.2 2.2 L 0 10 L -2.2 2.2 L -10 0 L -2.2 -2.2 Z" fill="rgba(167, 243, 208, 0.96)" />
            </g>
          </g>
          <circle :cx="innerMoonlet.x" :cy="innerMoonlet.y" r="1.9" fill="rgba(255, 238, 196, 0.86)" class="run-layer" />
        </g>

        <g :transform="`rotate(120, ${ORBIT_CX}, ${ORBIT_CY})`">
          <path :d="innerMediumArc" fill="none" stroke="url(#cb-comet-indigo)" stroke-width="1.5" stroke-linecap="round" class="run-layer" />
          <g :transform="`translate(${innerHead.x}, ${innerHead.y})`">
            <circle r="14" fill="url(#cb-node-halo-idle)" class="run-layer" />
            <circle r="3.0" fill="rgba(214, 226, 255, 0.92)" />
          </g>
        </g>

        <g :transform="`rotate(240, ${ORBIT_CX}, ${ORBIT_CY})`">
          <path :d="innerShortArc" fill="none" stroke="url(#cb-comet-gold)" stroke-width="1.35" stroke-linecap="round" class="run-layer" />
          <g :transform="`translate(${innerHead.x}, ${innerHead.y})`">
            <circle r="12" fill="url(#cb-node-halo-run)" class="run-layer" />
            <circle r="2.6" fill="rgba(251, 208, 112, 0.90)" />
          </g>
        </g>
      </g>
    </g>

    <g
      class="scene-pose night-orbit-pose"
      :style="{
        transform: `rotate(${threadPose.nightOuterAngleDeg}deg)`,
        transitionDelay: switchActive && activeWave ? `${activeWave.astrolabeDelayMs}ms` : '0ms',
      }"
    >
      <g ref="nightOuterRotorEl" class="night-rotor-outer">
        <g v-for="deg in [0, 120, 240]" :key="`outer-${deg}`" :transform="`rotate(${deg}, ${ORBIT_CX}, ${ORBIT_CY})`">
          <g :transform="`translate(${outerBeaconPt.x}, ${outerBeaconPt.y})`">
            <circle r="9" fill="rgba(180, 196, 252, 0.14)" />
            <circle r="2.2" fill="rgba(222, 232, 252, 0.78)" />
          </g>
        </g>
      </g>
    </g>

    <g class="star-chart"><g v-for="(cst, idx) in constellations" :key="cst.id">
      <g v-for="s in cst.stars" :key="`${s.id}-base`" opacity="0.44">
        <circle :cx="s.x" :cy="s.y" :r="s.r * 0.62" fill="#dce6ff" />
        <path
          :d="`M ${s.x - s.r * 2.1} ${s.y} H ${s.x + s.r * 2.1} M ${s.x} ${s.y - s.r * 2.1} V ${s.y + s.r * 2.1}`"
          stroke="rgba(180, 192, 251, 0.36)"
          stroke-width="0.6"
        />
      </g>

      <g
        v-if="constellationActive && activeConstellationIndex === idx"
        :key="`cst-run-${cst.id}-${constellationCycleKey}`"
        class="constellation-cycle"
      >
        <g
          v-for="edge in cst.edges"
          :key="edge.id"
          :transform="`translate(${edge.x1}, ${edge.y1}) rotate(${edge.angleDeg})`"
        >
          <rect
            class="constellation-edge-beam"
            x="0"
            y="-0.7"
            :width="edge.length"
            height="1.4"
            rx="0.7"
            fill="url(#cb-constellation-line)"
            :style="{ animationDelay: `${edge.delayMs}ms` }"
          />
        </g>

        <g v-for="s in cst.stars" :key="`${s.id}-flare`" :transform="`translate(${s.x}, ${s.y})`">
          <g class="constellation-star-flare" :style="{ animationDelay: `${s.delayMs}ms` }">
            <circle :r="s.r * 3.6" fill="rgba(251, 206, 108, 0.22)" />
            <circle :r="s.r * 0.95" fill="#fff6d6" />
            <path
              :d="`M ${-s.r * 3.4} 0 H ${s.r * 3.4} M 0 ${-s.r * 3.4} V ${s.r * 3.4}`"
              stroke="rgba(255, 232, 168, 0.88)"
              stroke-width="0.9"
            />
          </g>
        </g>
      </g>
    </g>
  </g></svg>

  <svg class="night-events-svg" viewBox="0 0 860 560" preserveAspectRatio="xMaxYMin meet">
    <defs>
      <linearGradient id="cb-meteor-gold" x1="0%" y1="0%" x2="100%" y2="0%">
        <stop offset="0%" stop-color="rgba(251, 191, 36, 0)" />
        <stop offset="68%" stop-color="rgba(251, 208, 106, 0.68)" />
        <stop offset="100%" stop-color="#fff8e0" />
      </linearGradient>
      <linearGradient id="cb-meteor-ice" x1="0%" y1="0%" x2="100%" y2="0%">
        <stop offset="0%" stop-color="rgba(126, 212, 246, 0)" />
        <stop offset="68%" stop-color="rgba(182, 224, 255, 0.72)" />
        <stop offset="100%" stop-color="#ffffff" />
      </linearGradient>
      <linearGradient id="cb-meteor-indigo" x1="0%" y1="0%" x2="100%" y2="0%">
        <stop offset="0%" stop-color="rgba(150, 166, 245, 0)" />
        <stop offset="66%" stop-color="rgba(182, 196, 255, 0.74)" />
        <stop offset="100%" stop-color="#eef3ff" />
      </linearGradient>
    </defs>

    <g
      v-for="m in activeMeteors"
      :key="m.uid"
      :transform="`translate(${m.startX}, ${m.startY}) rotate(${m.angleDeg}) scale(${m.scale})`"
    >
      <g
        class="meteor-flight"
        :style="{
          animationDuration: `${m.durationMs}ms`,
          animationDelay: `${m.delayMs}ms`,
        }"
      >
        <polygon
          :points="`${-m.length},0 0,-1.4 0,1.4`"
          :fill="m.tone === 'gold' ? 'url(#cb-meteor-gold)' : m.tone === 'ice' ? 'url(#cb-meteor-ice)' : 'url(#cb-meteor-indigo)'"
        />
        <circle cx="0" cy="0" r="2.2" fill="#ffffff" />
        <path d="M -6 0 H 6 M 0 -6 V 6" stroke="rgba(255, 248, 220, 0.88)" stroke-width="0.85" />
      </g>
    </g>

    <g
      v-if="activeNightSatellite"
      :key="activeNightSatellite.uid"
      :transform="`translate(${activeNightSatellite.startX}, ${activeNightSatellite.startY}) rotate(${activeNightSatellite.angleDeg})`"
    >
      <g
        class="night-satellite-flight"
        :style="{
          animationDuration: `${activeNightSatellite.durationMs}ms`,
        }"
      >
        <line x1="0" y1="-6.5" x2="0" y2="6.5" stroke="rgba(186, 212, 255, 0.76)" stroke-width="1.3" stroke-linecap="round" />
        <rect x="-2" y="-2" width="4" height="4" rx="0.8" fill="#e6f0ff" />
        <circle cx="0" cy="0" r="3.4" fill="rgba(94, 234, 212, 0.85)" class="sat-beacon-blink" />
      </g>
    </g>
  </svg>
</template>

<style scoped src="./night.css"></style>
