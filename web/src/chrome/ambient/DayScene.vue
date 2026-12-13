<script setup lang="ts">
import { ref } from 'vue'
import {
  DAY_BL_MELT_DROPS,
  DAY_BR_CASCADE_DROPS,
  DAY_BR_RIVER_SPARKLES,
  SUN_CX,
  SUN_CY,
  type ActiveDayVisitor,
} from '../ambientDirector'
import type { SceneMotion } from './scene'

defineProps<SceneMotion & {
  activeDayRiverVisitors: ActiveDayVisitor[]
  activeDaySkyVisitors: ActiveDayVisitor[]
}>()

const blMeltDrops = DAY_BL_MELT_DROPS
const brCascadeDrops = DAY_BR_CASCADE_DROPS
const brRiverSparkles = DAY_BR_RIVER_SPARKLES
const brIceCatchLights: ReadonlyArray<readonly [number, number]> = [
  [456, 190],
  [418, 208],
  [382, 250],
  [465, 263],
]

const daySunCoronaEl = ref<SVGGElement | null>(null)
const dayCloudTrAEl = ref<SVGGElement | null>(null)
const dayCloudTrBEl = ref<SVGGElement | null>(null)
const dayCloudTlEl = ref<SVGGElement | null>(null)

defineExpose({
  playbackTargets: () => [daySunCoronaEl.value, dayCloudTrAEl.value, dayCloudTrBEl.value, dayCloudTlEl.value],
})
</script>

<template>
  <!-- TOP-LEFT MARGIN: Quiet Pastel Alpine Cloud Ribbon -->
  <svg class="day-tl-svg" viewBox="0 0 390 250" preserveAspectRatio="xMinYMin meet">
    <defs>
      <linearGradient id="cb-tl-cloud-fade" x1="0%" y1="0%" x2="100%" y2="0%">
        <stop offset="0%" stop-color="rgba(255, 255, 255, 0.56)" />
        <stop offset="56%" stop-color="rgba(246, 251, 255, 0.30)" />
        <stop offset="100%" stop-color="rgba(246, 251, 255, 0)" />
      </linearGradient>
    </defs>

    <g
      class="scene-pose"
      :style="{
        transform: `translate(${threadPose.dayCloudTlX}px, ${threadPose.dayCloudTlY}px)`,
        transitionDelay: switchActive && activeWave ? `${activeWave.cloudTlDelayMs}ms` : '0ms',
      }"
    >
      <g ref="dayCloudTlEl" class="day-cloud-tl">
        <path
          d="M -24 114 C 18 112, 46 96, 88 96 C 118 96, 138 106, 166 106 C 202 106, 228 116, 278 122 C 314 126, 344 128, 376 129 C 320 135, 240 138, 160 136 C 88 134, 24 134, -24 136 Z"
          fill="url(#cb-tl-cloud-fade)"
        />
        <path
          d="M -16 178 C 28 176, 62 164, 108 166 C 148 168, 184 176, 246 182 C 192 188, 112 190, 42 188 C 12 187, -4 186, -16 186 Z"
          fill="url(#cb-tl-cloud-fade)"
          opacity="0.58"
        />
      </g>
    </g>
  </svg>

  <!-- TOP-RIGHT MARGIN: Soft Pastel Anime Sun, Clean Layered Clouds & Gliding Seagulls -->
  <svg class="day-tr-svg" viewBox="0 0 500 410" preserveAspectRatio="xMaxYMin meet">
    <defs>
      <radialGradient id="cb-sun-atmos-idle" cx="50%" cy="50%" r="50%">
        <stop offset="0%" stop-color="rgba(255, 249, 230, 0.62)" />
        <stop offset="24%" stop-color="rgba(255, 240, 198, 0.34)" />
        <stop offset="52%" stop-color="rgba(255, 232, 178, 0.12)" />
        <stop offset="100%" stop-color="rgba(255, 232, 178, 0)" />
      </radialGradient>
      <radialGradient id="cb-sun-atmos-run" cx="50%" cy="50%" r="50%">
        <stop offset="0%" stop-color="rgba(255, 242, 196, 0.80)" />
        <stop offset="28%" stop-color="rgba(252, 214, 122, 0.46)" />
        <stop offset="58%" stop-color="rgba(248, 196, 98, 0.18)" />
        <stop offset="100%" stop-color="rgba(248, 196, 98, 0)" />
      </radialGradient>
      <radialGradient id="cb-sun-core-idle" cx="46%" cy="42%" r="54%">
        <stop offset="0%" stop-color="rgba(255, 253, 246, 0.94)" />
        <stop offset="58%" stop-color="rgba(254, 242, 204, 0.80)" />
        <stop offset="86%" stop-color="rgba(248, 222, 154, 0.36)" />
        <stop offset="100%" stop-color="rgba(248, 222, 154, 0)" />
      </radialGradient>
      <radialGradient id="cb-sun-core-run" cx="46%" cy="42%" r="54%">
        <stop offset="0%" stop-color="#fffef6" />
        <stop offset="56%" stop-color="rgba(254, 228, 152, 0.92)" />
        <stop offset="86%" stop-color="rgba(244, 188, 82, 0.48)" />
        <stop offset="100%" stop-color="rgba(244, 188, 82, 0)" />
      </radialGradient>
      <linearGradient id="cb-crepuscular-idle" x1="50%" y1="0%" x2="50%" y2="100%">
        <stop offset="0%" stop-color="rgba(255, 248, 224, 0.16)" />
        <stop offset="55%" stop-color="rgba(255, 244, 214, 0.05)" />
        <stop offset="100%" stop-color="rgba(255, 244, 214, 0)" />
      </linearGradient>
      <linearGradient id="cb-crepuscular-run" x1="50%" y1="0%" x2="50%" y2="100%">
        <stop offset="0%" stop-color="rgba(248, 196, 86, 0.36)" />
        <stop offset="58%" stop-color="rgba(252, 214, 128, 0.12)" />
        <stop offset="100%" stop-color="rgba(252, 214, 128, 0)" />
      </linearGradient>

      <linearGradient id="cb-anime-cloud-idle" x1="0%" y1="0%" x2="0%" y2="100%">
        <stop offset="0%" stop-color="rgba(255, 255, 255, 0.72)" />
        <stop offset="76%" stop-color="rgba(246, 250, 255, 0.58)" />
        <stop offset="100%" stop-color="rgba(202, 218, 238, 0.42)" />
      </linearGradient>
      <linearGradient id="cb-anime-cloud-run" x1="20%" y1="0%" x2="0%" y2="100%">
        <stop offset="0%" stop-color="rgba(255, 251, 236, 0.80)" />
        <stop offset="72%" stop-color="rgba(248, 251, 255, 0.66)" />
        <stop offset="100%" stop-color="rgba(204, 220, 240, 0.48)" />
      </linearGradient>
    </defs>

    <!-- Pastel Atmospheric Sun (hugging right margin at 412, 106; deferred on login so one rising sun ascends smoothly into workspace) -->
    <g class="day-sun-orbit">
      <g class="day-sun-wrap">
      <g
        class="scene-pose"
        :style="{ transform: `translate(${threadPose.daySunShiftX}px, ${threadPose.daySunShiftY}px)` }"
      >
      <circle :cx="SUN_CX" :cy="SUN_CY" r="162" fill="url(#cb-sun-atmos-idle)" class="idle-layer" />
      <g class="run-layer">
        <g :transform="`translate(${SUN_CX}, ${SUN_CY})`">
          <circle r="176" fill="url(#cb-sun-atmos-run)" class="day-sun-breathe" />
        </g>
      </g>

      <!-- Rotating Sun Corona & Segmented Golden Solar Orbit Ring (clearly alive during running!) -->
      <g ref="daySunCoronaEl" class="day-sun-corona">
        <g v-for="ang in [0, 52, 108, 158, 212, 268, 316]" :key="`ray-${ang}`" :transform="`rotate(${ang}, ${SUN_CX}, ${SUN_CY})`">
          <polygon
            :points="`${SUN_CX - 6},${SUN_CY} ${SUN_CX + 6},${SUN_CY} ${SUN_CX + 26},${SUN_CY + 140} ${SUN_CX - 26},${SUN_CY + 140}`"
            fill="url(#cb-crepuscular-idle)"
            class="idle-layer"
          />
          <polygon
            :points="`${SUN_CX - 7},${SUN_CY} ${SUN_CX + 7},${SUN_CY} ${SUN_CX + 30},${SUN_CY + 158} ${SUN_CX - 30},${SUN_CY + 158}`"
            fill="url(#cb-crepuscular-run)"
            class="run-layer"
          />
        </g>
        <!-- Delicate Rotating Warm Golden Halo Arcs + Orbiting Sun-Bead (calm clockwork motion) -->
        <circle
          :cx="SUN_CX"
          :cy="SUN_CY"
          r="45"
          fill="none"
          stroke="rgba(232, 166, 48, 0.46)"
          stroke-width="1.35"
          stroke-dasharray="16 12"
          stroke-linecap="round"
          class="run-layer"
        />
        <circle
          :cx="SUN_CX + 45"
          :cy="SUN_CY"
          r="2.8"
          fill="rgba(232, 158, 38, 0.78)"
          class="run-layer"
        />
      </g>

      <!-- Whisper-Soft Outer Polar Ice Halo -->
      <circle :cx="SUN_CX" :cy="SUN_CY" r="62" fill="none" stroke="rgba(255, 250, 232, 0.24)" stroke-width="0.9" class="idle-layer" />
      <circle :cx="SUN_CX" :cy="SUN_CY" r="66" fill="none" stroke="rgba(244, 196, 98, 0.42)" stroke-width="1.2" class="run-layer" />

      <!-- Soft Feathered Sun Disc -->
      <circle :cx="SUN_CX" :cy="SUN_CY" r="28" fill="url(#cb-sun-core-idle)" class="idle-layer" />
      <circle :cx="SUN_CX" :cy="SUN_CY" r="31" fill="url(#cb-sun-core-run)" class="run-layer" />

      <!-- Day Ignition Golden Sun Pulses -->
      <g v-if="ignitionActive" :key="`day-ig-${ignitionKey}`" :transform="`translate(${SUN_CX}, ${SUN_CY})`">
        <circle r="32" fill="none" stroke="rgba(234, 164, 42, 0.74)" stroke-width="2.2" class="ignition-ring" />
        <circle r="32" fill="none" stroke="rgba(255, 236, 178, 0.72)" stroke-width="1.4" class="ignition-ring ignition-ring-delay" />
      </g>

      <!-- Day Completion Confirmation Glint -->
      <g v-if="finishActive" :key="`day-fin-${finishKey}`" :transform="`translate(${SUN_CX}, ${SUN_CY})`">
        <g class="finish-glint">
          <circle r="24" fill="none" stroke="rgba(42, 176, 174, 0.62)" stroke-width="1.6" />
          <path d="M 0 -16 L 2.8 -2.8 L 16 0 L 2.8 2.8 L 0 16 L -2.8 2.8 L -16 0 L -2.8 -2.8 Z" fill="rgba(255, 248, 220, 0.96)" />
        </g>
      </g>

      <!-- Day Sun Secondary Resonance (fires at the exact moment the radial wave from clicked thread arrives!) -->
      <g v-if="switchActive && activeWave" :key="`day-sun-sw-${switchKey}`" :transform="`translate(${SUN_CX}, ${SUN_CY})`">
        <circle
          r="54"
          fill="url(#cb-sun-atmos-run)"
          class="switch-sun-core-pulse"
          :style="{ animationDelay: `${activeWave.sunDelayMs}ms` }"
        />
        <circle
          r="30"
          fill="none"
          stroke="rgba(244, 198, 96, 0.72)"
          stroke-width="2.0"
          class="switch-halo-ring"
          :style="{ animationDelay: `${activeWave.sunDelayMs}ms` }"
        />
        <circle
          r="30"
          fill="none"
          stroke="rgba(104, 178, 236, 0.58)"
          stroke-width="1.45"
          class="switch-halo-ring"
          :style="{ animationDelay: `${activeWave.sunDelayMs + 115}ms` }"
        />
      </g>
      </g>
    </g>
    </g>

    <!-- Clean Flat-Pastel Anime Clouds & Independent Gliding Seagulls -->
    <g class="day-tr-clouds">
      <g
        class="scene-pose"
        :style="{
          transform: `translate(${threadPose.dayCloudTrAX}px, ${threadPose.dayCloudTrAY}px)`,
          transitionDelay: switchActive && activeWave ? `${activeWave.cloudTrADelayMs}ms` : '0ms',
        }"
      >
        <g ref="dayCloudTrAEl" class="day-cloud-tr-a">
          <path
            d="M 286 226 C 286 214, 298 204, 312 204 C 318 204, 323 206, 327 209 C 333 190, 352 177, 374 177 C 394 177, 411 188, 419 204 C 426 196, 437 191, 449 191 C 467 191, 482 203, 486 219 C 496 219, 506 224, 514 232 L 514 238 C 456 242, 360 242, 298 238 C 290 237, 286 232, 286 226 Z"
            fill="url(#cb-anime-cloud-idle)"
            class="idle-layer"
          />
          <path
            d="M 286 226 C 286 214, 298 204, 312 204 C 318 204, 323 206, 327 209 C 333 190, 352 177, 374 177 C 394 177, 411 188, 419 204 C 426 196, 437 191, 449 191 C 467 191, 482 203, 486 219 C 496 219, 506 224, 514 232 L 514 238 C 456 242, 360 242, 298 238 C 290 237, 286 232, 286 226 Z"
            fill="url(#cb-anime-cloud-run)"
            class="run-layer"
          />
          <path
            d="M 300 232 C 356 235, 448 235, 508 231 L 508 237 C 454 241, 360 241, 300 237 Z"
            fill="rgba(164, 188, 220, 0.22)"
          />
        </g>
      </g>

      <g
        class="scene-pose"
        :style="{
          transform: `translate(${threadPose.dayCloudTrBX}px, ${threadPose.dayCloudTrBY}px)`,
          transitionDelay: switchActive && activeWave ? `${activeWave.cloudTrBDelayMs}ms` : '0ms',
        }"
      >
        <g ref="dayCloudTrBEl" class="day-cloud-tr-b">
          <path
            d="M 368 284 C 368 276, 376 270, 386 270 C 392 270, 397 272, 400 275 C 406 264, 419 257, 434 257 C 448 257, 460 264, 465 275 C 474 273, 486 276, 494 284 L 494 289 C 456 292, 402 292, 376 289 C 371 289, 368 287, 368 284 Z"
            fill="url(#cb-anime-cloud-idle)"
            opacity="0.74"
          />
        </g>
      </g>

      <!-- Graceful Muted Coastal Seagulls gliding visibly in outer right sky corridor -->
      <g v-for="v in activeDaySkyVisitors" :key="v.uid" :transform="`translate(0, ${v.yOffset})`">
        <g class="day-visitor-seagulls" :style="{ animationDuration: `${v.durationMs}ms` }">
          <g transform="scale(1.32)" opacity="0.82">
            <g class="gull-bob-a">
              <path
                class="gull-wing-l"
                d="M 0 0 C -4 -6.8, -11.5 -8.2, -19 -2.8 C -13.2 -4.8, -7.2 -3.6, 0 2.2 Z"
                fill="#6884ae"
              />
              <path
                class="gull-wing-r"
                d="M 0 0 C 4 -6.8, 11.5 -8.2, 19 -2.8 C 13.2 -4.8, 7.2 -3.6, 0 2.2 Z"
                fill="#58749e"
              />
              <path d="M -3 1.4 Q 0 2.8, 3.4 1.2" fill="none" stroke="#4f6c96" stroke-width="1.25" stroke-linecap="round" />
            </g>
          </g>

          <g transform="translate(46, 24) scale(0.92)" opacity="0.70">
            <g class="gull-bob-b">
              <path
                class="gull-wing-l gull-wing-delayed"
                d="M 0 0 C -4 -6.8, -11.5 -8.2, -19 -2.8 C -13.2 -4.8, -7.2 -3.6, 0 2.2 Z"
                fill="#7490b8"
              />
              <path
                class="gull-wing-r gull-wing-delayed"
                d="M 0 0 C 4 -6.8, 11.5 -8.2, 19 -2.8 C 13.2 -4.8, 7.2 -3.6, 0 2.2 Z"
                fill="#627ea8"
              />
              <path d="M -3 1.4 Q 0 2.8, 3.4 1.2" fill="none" stroke="#58749e" stroke-width="1.25" stroke-linecap="round" />
            </g>
          </g>
        </g>
      </g>
    </g>
  </svg>

  <!-- BOTTOM-LEFT MARGIN: Calm Pastel Storybook Snow Mountains + Visible Flowing Glacier-Blue Meltwater -->
  <svg class="day-bl-svg" viewBox="0 0 540 480" preserveAspectRatio="xMinYMax meet">
    <defs>
      <linearGradient id="cb-bl-far-ridge" x1="20%" y1="0%" x2="80%" y2="100%">
        <stop offset="0%" stop-color="rgba(154, 178, 212, 0.30)" />
        <stop offset="68%" stop-color="rgba(182, 202, 228, 0.16)" />
        <stop offset="100%" stop-color="rgba(206, 222, 240, 0)" />
      </linearGradient>
      <linearGradient id="cb-bl-mtn-shade" x1="25%" y1="0%" x2="75%" y2="100%">
        <stop offset="0%" stop-color="rgba(130, 158, 196, 0.50)" />
        <stop offset="56%" stop-color="rgba(152, 178, 212, 0.38)" />
        <stop offset="100%" stop-color="rgba(192, 212, 234, 0.14)" />
      </linearGradient>
      <linearGradient id="cb-bl-mtn-front" x1="20%" y1="0%" x2="80%" y2="100%">
        <stop offset="0%" stop-color="rgba(122, 150, 188, 0.42)" />
        <stop offset="100%" stop-color="rgba(176, 198, 226, 0.14)" />
      </linearGradient>
      <linearGradient id="cb-bl-snow-sun-idle" x1="80%" y1="0%" x2="15%" y2="100%">
        <stop offset="0%" stop-color="rgba(255, 255, 255, 0.78)" />
        <stop offset="58%" stop-color="rgba(242, 248, 255, 0.62)" />
        <stop offset="100%" stop-color="rgba(214, 228, 244, 0.24)" />
      </linearGradient>
      <linearGradient id="cb-bl-snow-sun-run" x1="84%" y1="0%" x2="14%" y2="100%">
        <stop offset="0%" stop-color="rgba(255, 251, 236, 0.86)" />
        <stop offset="52%" stop-color="rgba(252, 242, 218, 0.68)" />
        <stop offset="100%" stop-color="rgba(220, 234, 248, 0.28)" />
      </linearGradient>
      <linearGradient id="cb-bl-mist" x1="0%" y1="0%" x2="100%" y2="0%">
        <stop offset="0%" stop-color="rgba(226, 236, 248, 0.74)" />
        <stop offset="66%" stop-color="rgba(222, 234, 246, 0.38)" />
        <stop offset="100%" stop-color="rgba(222, 234, 246, 0)" />
      </linearGradient>
      <!-- Clear glacier sky-blue droplet gradient (readable blue-on-white against snow!) -->
      <linearGradient id="cb-bl-melt-blue" x1="0%" y1="0%" x2="100%" y2="0%">
        <stop offset="0%" stop-color="rgba(72, 168, 222, 0)" />
        <stop offset="45%" stop-color="rgba(62, 162, 218, 0.84)" />
        <stop offset="100%" stop-color="rgba(46, 146, 206, 0.94)" />
      </linearGradient>
    </defs>

    <!-- Distant Soft Mountain Silhouette behind LeftRail -->
    <path
      d="M -16 480 L -16 286 C 36 244, 86 200, 128 166 C 148 182, 186 226, 238 296 L 296 480 Z"
      fill="url(#cb-bl-far-ridge)"
    />
    <path
      d="M 340 480 C 374 378, 404 316, 434 274 C 454 306, 478 362, 514 480 Z"
      fill="url(#cb-bl-far-ridge)"
    />

    <!-- Hero Pastel Anime Snow Mountain (resonates when expanding wave sweeps across it) -->
    <g
      class="scene-pose"
      :style="{
        transform: `translate(${threadPose.dayMountainX}px, 0px)`,
        transitionDelay: switchActive && activeWave ? `${activeWave.mountainDelayMs}ms` : '0ms',
      }"
    >
      <path
        d="M 142 480 C 206 364, 274 252, 344 162 Q 354 148, 364 162 C 414 238, 464 344, 506 480 Z"
        fill="url(#cb-bl-mtn-shade)"
      />
      <path
        d="M 354 152 Q 360 156, 364 162 C 414 238, 464 344, 502 480 L 348 480 C 356 410, 346 346, 354 282 C 346 232, 352 188, 354 152 Z"
        fill="url(#cb-bl-snow-sun-idle)"
        class="idle-layer"
      />
      <path
        d="M 354 152 Q 360 156, 364 162 C 414 238, 464 344, 502 480 L 348 480 C 356 410, 346 346, 354 282 C 346 232, 352 188, 354 152 Z"
        fill="url(#cb-bl-snow-sun-run)"
        class="run-layer"
      />
      <path
        v-if="switchActive && activeWave"
        :key="`day-mtn-sw-${switchKey}`"
        d="M 354 152 Q 360 156, 364 162 C 414 238, 464 344, 502 480 L 348 480 C 356 410, 346 346, 354 282 C 346 232, 352 188, 354 152 Z"
        fill="url(#cb-bl-snow-sun-run)"
        class="switch-mtn-sheen"
        :style="{ animationDelay: `${activeWave.mountainDelayMs}ms` }"
      />
      <path
        d="M 354 152 C 342 184, 330 218, 306 254 C 322 252, 336 242, 348 228 C 352 200, 353 176, 354 152 Z"
        fill="rgba(224, 236, 250, 0.56)"
      />
      <path
        d="M 366 238 C 386 266, 408 302, 424 342 C 400 326, 382 302, 362 276 Z"
        fill="rgba(164, 188, 220, 0.22)"
      />

      <!-- Gentle Foreground Snowy Foothill -->
      <path
        d="M 196 480 C 228 416, 256 370, 286 342 C 314 368, 346 416, 378 480 Z"
        fill="url(#cb-bl-mtn-front)"
      />
      <path
        d="M 286 342 C 314 368, 346 416, 372 480 L 304 480 C 300 426, 290 382, 286 342 Z"
        fill="url(#cb-bl-snow-sun-idle)"
        opacity="0.72"
      />

      <!-- Clear Glacier-Blue Snowmelt Stream + Animated Cascading Droplets (readable against white snow!) -->
      <g class="run-layer">
        <path
          d="M 354 206 Q 372 248, 392 292 T 430 392"
          fill="none"
          stroke="rgba(76, 170, 222, 0.56)"
          stroke-width="2.6"
          stroke-linecap="round"
        />
        <path
          d="M 354 206 Q 372 248, 392 292 T 430 392"
          fill="none"
          stroke="rgba(238, 250, 255, 0.78)"
          stroke-width="0.9"
          stroke-linecap="round"
        />
      </g>
      <g class="run-only-motion">
        <g
          v-for="drop in blMeltDrops"
          :key="drop.key"
          :transform="`translate(${drop.startX}, ${drop.startY}) rotate(${drop.angleDeg})`"
        >
          <g
            class="day-melt-drop-bl"
            :style="{
              animationDelay: `${drop.delaySec}s`,
              animationDuration: `${drop.durationSec}s`,
            }"
          >
            <rect x="0" y="-1.4" :width="drop.length" height="2.8" rx="1.4" fill="url(#cb-bl-melt-blue)" />
            <circle :cx="drop.length" cy="0" r="1.4" fill="#ffffff" />
          </g>
        </g>
      </g>
    </g>

    <!-- Soft Alpine Valley Mist -->
    <g class="day-mist-drift">
      <path
        d="M -20 416 C 102 398, 222 426, 344 420 C 412 416, 464 432, 522 444 L 522 482 L -20 482 Z"
        fill="url(#cb-bl-mist)"
      />
      <path
        d="M -20 448 C 120 434, 260 454, 396 450 C 448 448, 488 456, 528 464 L 528 482 L -20 482 Z"
        fill="url(#cb-bl-mist)"
        opacity="0.84"
      />
    </g>
  </svg>

  <!-- BOTTOM-RIGHT MARGIN: Gentle Pastel Snow Hill, Alive Waterfall Cascade, Ripples, Boat & Ice Floe -->
  <svg class="day-br-svg" viewBox="0 0 480 390" preserveAspectRatio="xMaxYMax meet">
    <defs>
      <linearGradient id="cb-br-hill-shade" x1="10%" y1="0%" x2="90%" y2="100%">
        <stop offset="0%" stop-color="rgba(134, 162, 200, 0.46)" />
        <stop offset="68%" stop-color="rgba(158, 184, 216, 0.36)" />
        <stop offset="100%" stop-color="rgba(196, 214, 236, 0.18)" />
      </linearGradient>
      <linearGradient id="cb-br-snowbank" x1="78%" y1="0%" x2="12%" y2="100%">
        <stop offset="0%" stop-color="rgba(255, 255, 255, 0.78)" />
        <stop offset="58%" stop-color="rgba(240, 247, 255, 0.64)" />
        <stop offset="100%" stop-color="rgba(206, 224, 242, 0.42)" />
      </linearGradient>
      <linearGradient id="cb-br-water-idle" x1="90%" y1="0%" x2="10%" y2="100%">
        <stop offset="0%" stop-color="rgba(124, 176, 216, 0.36)" />
        <stop offset="48%" stop-color="rgba(142, 192, 226, 0.42)" />
        <stop offset="100%" stop-color="rgba(164, 208, 236, 0.28)" />
      </linearGradient>
      <linearGradient id="cb-br-water-run" x1="88%" y1="0%" x2="8%" y2="100%">
        <stop offset="0%" stop-color="rgba(86, 162, 212, 0.56)" />
        <stop offset="46%" stop-color="rgba(102, 178, 222, 0.62)" />
        <stop offset="100%" stop-color="rgba(132, 198, 234, 0.42)" />
      </linearGradient>
      <linearGradient id="cb-br-water-sheen" x1="85%" y1="0%" x2="15%" y2="100%">
        <stop offset="0%" stop-color="rgba(255, 250, 228, 0.30)" />
        <stop offset="50%" stop-color="rgba(236, 248, 255, 0.16)" />
        <stop offset="100%" stop-color="rgba(236, 248, 255, 0)" />
      </linearGradient>
      <linearGradient id="cb-br-cascade-veil" x1="50%" y1="0%" x2="50%" y2="100%">
        <stop offset="0%" stop-color="rgba(154, 214, 242, 0.62)" />
        <stop offset="52%" stop-color="rgba(96, 182, 228, 0.66)" />
        <stop offset="100%" stop-color="rgba(216, 244, 255, 0.80)" />
      </linearGradient>
      <linearGradient id="cb-br-drop-cyan" x1="0%" y1="0%" x2="100%" y2="0%">
        <stop offset="0%" stop-color="rgba(255, 255, 255, 0)" />
        <stop offset="52%" stop-color="rgba(255, 255, 255, 0.94)" />
        <stop offset="100%" stop-color="#ffffff" />
      </linearGradient>
      <radialGradient id="cb-br-spray-mist" cx="50%" cy="50%" r="50%">
        <stop offset="0%" stop-color="rgba(255, 255, 255, 0.64)" />
        <stop offset="55%" stop-color="rgba(226, 246, 255, 0.24)" />
        <stop offset="100%" stop-color="rgba(226, 246, 255, 0)" />
      </radialGradient>
    </defs>

    <g>
      <!-- Smooth Pastel Snow-Covered Alpine Hillside -->
      <path
        d="M 334 296 C 360 248, 390 206, 424 174 C 450 150, 472 136, 492 132 L 492 326 L 334 326 Z"
        fill="url(#cb-br-hill-shade)"
      />
      <path
        d="M 392 206 C 412 184, 434 162, 460 146 C 474 138, 484 134, 492 132 L 492 194 C 466 198, 442 196, 418 208 C 406 206, 398 206, 392 206 Z"
        fill="url(#cb-br-snowbank)"
      />
      <path
        d="M 432 234 C 452 222, 472 216, 492 214 L 492 252 C 472 250, 452 246, 436 248 Z"
        fill="url(#cb-br-snowbank)"
        opacity="0.82"
      />

      <!-- Faceted Glacial Ice Crystals & Subtle Catch-Lights -->
      <g class="day-ice-facets" stroke="#ffffff9c" stroke-width="0.7" stroke-linejoin="round">
        <path d="M 337 295 L 376 231 L 393 208 L 382 250 Z" fill="#90c9e866" />
        <path d="M 390 281 L 418 208 L 456 190 L 435 224 Z" fill="#62acd74a" />
        <path d="M 418 208 L 460 146 L 456 190 Z" fill="#e6fbffb0" />
        <path d="M 456 190 L 460 146 L 492 132 L 477 183 Z" fill="#fff9" />
        <path d="M 456 190 L 477 183 L 435 224 Z" fill="#99e0f599" />
        <path d="M 477 183 L 492 132 V 215 L 435 224 Z" fill="#589ac942" />
        <path d="M 412 260 L 436 247 L 481 250 L 465 263 Z" fill="#a0d5ee99" />
        <path d="M 435 224 L 418 208 L 456 190 L 477 183" fill="none" stroke="white" stroke-width="1.6" class="ice-line" />
        <g v-for="([x, y], i) in brIceCatchLights" :key="i" :transform="`translate(${x} ${y})`">
          <path
            d="M 0 -10 L 1 -1 L 7 0 L 1 1 L 0 10 L -1 1 L -7 0 L -1 -1 Z"
            fill="white"
            class="catch-light"
            :style="{ animationDelay: `${-i * 1.4}s` }"
          />
        </g>
      </g>

      <!-- Soft Meltwater Brook cascading into the river plunge pool (anchored toward outer right edge) -->
      <g class="idle-layer" opacity="0.28">
        <path
          d="M 406 208 C 400 224, 392 238, 386 254 C 380 266, 375 278, 372 290 L 384 292 C 388 278, 394 264, 400 250 C 406 236, 410 222, 412 208 Z"
          fill="rgba(164, 212, 238, 0.70)"
        />
      </g>
      <g class="run-layer">
        <path
          d="M 406 206 C 400 222, 392 236, 385 252 C 378 266, 373 278, 368 292 L 388 294 C 392 278, 400 262, 406 248 C 412 234, 415 220, 415 206 Z"
          fill="url(#cb-br-cascade-veil)"
        />
        <path
          d="M 440 240 C 432 252, 422 268, 414 290 L 424 292 C 432 270, 440 254, 446 242 Z"
          fill="url(#cb-br-cascade-veil)"
          opacity="0.72"
        />
        <ellipse cx="378" cy="292" rx="22" ry="7.5" fill="url(#cb-br-spray-mist)" />
        <ellipse cx="418" cy="294" rx="15" ry="5.5" fill="url(#cb-br-spray-mist)" opacity="0.74" />
      </g>

      <!-- Flowing White Foam Streaks sliding cleanly over the cyan cascade -->
      <g class="run-only-motion">
        <g
          v-for="drop in brCascadeDrops"
          :key="drop.key"
          :transform="`translate(${drop.startX}, ${drop.startY}) rotate(${drop.angleDeg})`"
        >
          <g
            class="day-melt-drop-br"
            :style="{
              animationDelay: `${drop.delaySec}s`,
              animationDuration: `${drop.durationSec}s`,
            }"
          >
            <rect x="0" y="-1.1" :width="drop.length" height="2.2" rx="1.1" fill="url(#cb-br-drop-cyan)" />
          </g>
        </g>
      </g>

      <!-- Pale Snowy Shoreline Shelf -->
      <path
        d="M 96 368 C 166 338, 250 310, 336 284 C 392 268, 444 270, 492 282 L 492 396 L 96 396 Z"
        fill="rgba(234, 242, 252, 0.44)"
      />

      <!-- Calm Pastel Glacier River Bend -->
      <path
        d="M 88 380 C 164 348, 256 318, 346 288 C 398 272, 448 276, 492 288 L 492 374 C 436 364, 372 362, 304 374 C 228 388, 156 396, 88 396 Z"
        fill="rgba(164, 212, 236, 0.24)"
      />
      <path
        d="M 94 386 C 170 354, 260 324, 350 294 C 402 278, 450 282, 492 294 L 492 362 C 434 352, 372 352, 302 366 C 228 382, 160 394, 94 394 Z"
        fill="url(#cb-br-water-idle)"
        class="idle-layer"
      />
      <path
        d="M 94 386 C 170 354, 260 324, 350 294 C 402 278, 450 282, 492 294 L 492 362 C 434 352, 372 352, 302 366 C 228 382, 160 394, 94 394 Z"
        fill="url(#cb-br-water-run)"
        class="run-layer"
      />
      <path
        d="M 140 378 C 214 350, 294 324, 376 300 C 416 290, 452 292, 488 304 C 436 310, 384 318, 326 338 C 258 360, 198 378, 140 378 Z"
        fill="url(#cb-br-water-sheen)"
      />

      <!-- Clear Expanding Plunge-Pool Splash Ripples (glacier-blue rim + crisp white highlight) -->
      <g class="run-only-motion" transform="translate(378, 294)">
        <ellipse cx="0" cy="0" rx="18" ry="5.2" fill="none" stroke="rgba(255, 255, 255, 0.88)" stroke-width="1.5" class="pool-ripple ripple-a" />
        <ellipse cx="0" cy="0" rx="18" ry="5.2" fill="none" stroke="rgba(52, 148, 206, 0.56)" stroke-width="1.2" class="pool-ripple ripple-b" />
        <ellipse cx="0" cy="0" rx="18" ry="5.2" fill="none" stroke="rgba(255, 255, 255, 0.78)" stroke-width="1.2" class="pool-ripple ripple-c" />
      </g>
      <g class="run-only-motion" transform="translate(418, 296)">
        <ellipse cx="0" cy="0" rx="13" ry="3.8" fill="none" stroke="rgba(255, 255, 255, 0.82)" stroke-width="1.2" class="pool-ripple ripple-b" />
      </g>

      <!-- Plunge-Pool Secondary Water Ripple (resonates when primary radial wave reaches bottom-right!) -->
      <g v-if="switchActive && activeWave" :key="`day-pool-sw-${switchKey}`" transform="translate(378, 294)">
        <ellipse
          cx="0"
          cy="0"
          rx="20"
          ry="5.8"
          fill="none"
          stroke="rgba(255, 255, 255, 0.92)"
          stroke-width="1.8"
          class="switch-pool-ripple"
          :style="{ animationDelay: `${activeWave.riverPoolDelayMs}ms` }"
        />
        <ellipse
          cx="0"
          cy="0"
          rx="20"
          ry="5.8"
          fill="none"
          stroke="rgba(58, 152, 214, 0.68)"
          stroke-width="1.4"
          class="switch-pool-ripple"
          :style="{ animationDelay: `${activeWave.riverPoolDelayMs + 120}ms` }"
        />
      </g>

      <!-- Flowing Brook Current Wavelets (crisp animated white+blue glints moving visibly downstream!) -->
      <g class="run-only-motion">
        <g v-for="sp in brRiverSparkles" :key="sp.key" :transform="`translate(${sp.x}, ${sp.y})`">
          <g
            class="day-river-sparkle"
            :style="{
              animationDelay: `${sp.delaySec}s`,
              animationDuration: `${sp.durationSec}s`,
            }"
          >
            <path
              :d="`M 0 1 Q ${(sp.width * 0.5).toFixed(1)} -0.8, ${sp.width} 1`"
              fill="none"
              stroke="rgba(46, 138, 196, 0.44)"
              stroke-width="2.0"
              stroke-linecap="round"
            />
            <path
              :d="`M 0 0 Q ${(sp.width * 0.5).toFixed(1)} -1.4, ${sp.width} 0`"
              fill="none"
              stroke="rgba(255, 255, 255, 0.90)"
              stroke-width="1.45"
              stroke-linecap="round"
            />
          </g>
        </g>
      </g>

      <!-- Independent River Surprises: Paper Boat & Floating Ice Floe bobbing cleanly in far-right bend -->
      <g v-for="v in activeDayRiverVisitors" :key="v.uid">
        <g
          v-if="v.kind === 'paper-boat'"
          class="br-river-visitor"
          :style="{ animationDuration: `${v.durationMs}ms` }"
        >
          <g class="paper-boat-detail">
            <path
              d="M -14 7 Q 12 10, 30 6 M 6 11 Q 34 12, 54 7 M 17 14 Q 40 16, 62 12"
              stroke="white"
              stroke-width="1.15"
              stroke-linecap="round"
              fill="none"
              class="boat-stern"
            />
            <path d="M -17 10 L 17 10 L 2 14 L 0 20 L -6 13 Z" fill="#efa158" opacity="0.29" />
            <g class="river-bob">
              <g transform="scale(1.23)" stroke-linejoin="round">
                <path d="M -18 -3 L 0 0 L 18 -3 L 10 6 H -10 Z" fill="#cd7049" />
                <path d="M -10 4 L -1 -15 L 8 4 Z" fill="#fff7d9" />
                <path d="M -1 -15 L 8 4 L 0 3 Z" fill="#ffb555" />
                <path d="M -18 -3 L 1 3 L 10 7 H -10 Z" fill="#ffedbf" stroke="#fff" stroke-width="0.5" />
                <path d="M 18 -3 L 10 7 H -9 Z" fill="#ff9657" stroke="#fff1c4" stroke-width="0.5" />
                <path d="M 18 -3 L 10 7 L 4 5 Z" fill="#ffd281" />
                <path d="M -18 -3 L -10 7 L -5 5 Z" fill="#ffc273" />
              </g>
            </g>
          </g>
        </g>

        <g
          v-else
          class="br-river-visitor"
          :style="{ animationDuration: `${v.durationMs}ms` }"
        >
          <g class="river-bob-slow" opacity="0.90">
            <polygon points="-17,3 -11,9 9,8.5 17,2.5 10,5.2 -10,5.8" fill="rgba(116, 194, 232, 0.56)" />
            <ellipse cx="0" cy="5.5" rx="19" ry="4.2" fill="none" stroke="rgba(255, 255, 255, 0.60)" stroke-width="0.95" />
            <polygon points="-15,1.5 -8,-3.5 6,-4 15,1 8,4 -9,4" fill="#e6f4fc" />
            <polygon points="-1,-3.8 6,-4 15,1 8,4 -2,2.4" fill="#ffffff" />
            <polygon points="-4.5,-3.4 0,-9.2 5,-3.6 0,-1.8" fill="#c6e2f6" />
            <polygon points="0,-9.2 5,-3.6 0,-1.8" fill="#ffffff" />
          </g>
        </g>
      </g>

      <!-- Quiet Sculpted Foreground Snowy Riverbank -->
      <path
        d="M 288 394 C 338 374, 396 360, 452 356 C 474 354, 486 356, 492 358 L 492 396 L 288 396 Z"
        fill="url(#cb-br-snowbank)"
      />
      <path
        d="M 294 392 C 344 373, 400 360, 454 356 C 474 355, 486 356, 492 358"
        fill="none"
        stroke="rgba(255, 255, 255, 0.72)"
        stroke-width="1.2"
      />
    </g>
  </svg>
</template>

<style scoped src="./day.css"></style>
