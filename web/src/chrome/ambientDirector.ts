export interface AstrolabeTick {
  key: number
  x1: string
  y1: string
  x2: string
  y2: string
  major: boolean
}

export interface MeltStreamDrop {
  key: string
  startX: number
  startY: number
  angleDeg: number
  length: number
  delaySec: number
  durationSec: number
  track: 'bl' | 'br'
}

export interface RiverSparkle {
  key: string
  x: number
  y: number
  width: number
  delaySec: number
  durationSec: number
}

export interface ConstellationStar {
  id: string
  x: number
  y: number
  r: number
  delayMs: number
}

export interface ConstellationEdge {
  id: string
  x1: number
  y1: number
  length: number
  angleDeg: number
  delayMs: number
}

export interface ConstellationPattern {
  id: string
  name: string
  stars: ConstellationStar[]
  edges: ConstellationEdge[]
}

export interface MeteorPreset {
  id: string
  startX: number
  startY: number
  dx: number
  dy: number
  angleDeg: number
  length: number
  durationMs: number
  tone: 'gold' | 'indigo' | 'ice'
}

export interface ActiveMeteor extends MeteorPreset {
  uid: number
  scale: number
  delayMs: number
}

export type DayVisitorKind = 'seagulls' | 'paper-boat' | 'ice-floe'
export type DayRiverVisitorKind = 'paper-boat' | 'ice-floe'

export interface ActiveDayVisitor {
  uid: number
  kind: DayVisitorKind
  durationMs: number
  yOffset: number
}

export interface ActiveNightSatellite {
  uid: number
  startX: number
  startY: number
  dx: number
  dy: number
  angleDeg: number
  durationMs: number
}

export type ThreadSwitchDirection = 1 | -1

export interface ThreadSwitchOrigin {
  /** Normalized horizontal viewport fraction (0..1) */
  x: number
  /** Normalized vertical viewport fraction (0..1) */
  y: number
  /** Timestamp (ms) when captured; 0 skips staleness check (useful in tests) */
  at?: number
}

export interface SwitchWaveTimings {
  originX: number
  originY: number
  originPxX: number
  originPxY: number
  maxRadiusPx: number
  primaryDurationMs: number
  sunDelayMs: number
  astrolabeDelayMs: number
  riverPoolDelayMs: number
  mountainDelayMs: number
  auroraDelayMs: number
  reticleDelayMs: number
  cloudTrADelayMs: number
  cloudTrBDelayMs: number
  cloudTlDelayMs: number
  totalDurationMs: number
}

export const DEFAULT_SWITCH_ORIGIN: Readonly<{ x: number; y: number }> = {
  x: 0.095,
  y: 0.28,
}

export interface ThreadScenePose {
  variant: number
  daySunShiftX: number
  daySunShiftY: number
  dayCloudTlX: number
  dayCloudTlY: number
  dayCloudTrAX: number
  dayCloudTrAY: number
  dayCloudTrBX: number
  dayCloudTrBY: number
  dayMountainX: number
  nightDialAngleDeg: number
  nightInnerAngleDeg: number
  nightOuterAngleDeg: number
  nightAuroraX: number
  nightAuroraY: number
}

export const THREAD_SCENE_VARIANT_COUNT = 6
export const THREAD_SWITCH_PRIMARY_MS = 760
export const THREAD_SWITCH_CEREMONY_MS = 1320

export const NEUTRAL_THREAD_SCENE_POSE: ThreadScenePose = {
  variant: 0,
  daySunShiftX: 0,
  daySunShiftY: 0,
  dayCloudTlX: 0,
  dayCloudTlY: 0,
  dayCloudTrAX: 0,
  dayCloudTrAY: 0,
  dayCloudTrBX: 0,
  dayCloudTrBY: 0,
  dayMountainX: 0,
  nightDialAngleDeg: 0,
  nightInnerAngleDeg: 0,
  nightOuterAngleDeg: 0,
  nightAuroraX: 0,
  nightAuroraY: 0,
}

export const ORBIT_CX = 590
export const ORBIT_CY = 52
export const ORBIT_INNER_R = 210
export const ORBIT_TICK_R = 328
export const ORBIT_OUTER_R = 452

export const SUN_CX = 412
export const SUN_CY = 106

/**
 * Flowing blue-silver snowmelt droplets cascading down the bottom-left snow peak (540x480).
 * Uses fixed CSS keyframe travel (no CSS var() inside @keyframes for Safari/WebKit safety).
 */
export const DAY_BL_MELT_DROPS: MeltStreamDrop[] = [
  { key: 'blm1', startX: 356, startY: 204, angleDeg: 67.5, length: 18, delaySec: 0.0, durationSec: 1.9, track: 'bl' },
  { key: 'blm2', startX: 380, startY: 266, angleDeg: 65.5, length: 22, delaySec: 0.65, durationSec: 1.8, track: 'bl' },
  { key: 'blm3', startX: 406, startY: 326, angleDeg: 64.5, length: 20, delaySec: 1.3, durationSec: 1.75, track: 'bl' },
  { key: 'blm4', startX: 364, startY: 228, angleDeg: 66.5, length: 16, delaySec: 1.0, durationSec: 2.0, track: 'bl' },
]

/**
 * Flowing cyan-white waterfall streaks tumbling down the bottom-right snow hillside (480x390).
 */
export const DAY_BR_CASCADE_DROPS: MeltStreamDrop[] = [
  { key: 'brc1', startX: 406, startY: 210, angleDeg: 112.0, length: 16, delaySec: 0.0, durationSec: 1.3, track: 'br' },
  { key: 'brc2', startX: 392, startY: 242, angleDeg: 110.5, length: 18, delaySec: 0.45, durationSec: 1.25, track: 'br' },
  { key: 'brc3', startX: 438, startY: 236, angleDeg: 113.0, length: 16, delaySec: 0.25, durationSec: 1.4, track: 'br' },
  { key: 'brc4', startX: 398, startY: 224, angleDeg: 111.2, length: 14, delaySec: 0.85, durationSec: 1.35, track: 'br' },
]

/**
 * Crisp flowing current wavelets gliding smoothly along the outermost bottom-right river bend (480x390),
 * staying clearly visible even on 1440px laptop screens.
 */
export const DAY_BR_RIVER_SPARKLES: RiverSparkle[] = [
  { key: 'brs1', x: 444, y: 304, width: 22, delaySec: 0.0, durationSec: 2.6 },
  { key: 'brs2', x: 406, y: 316, width: 26, delaySec: 0.65, durationSec: 2.8 },
  { key: 'brs3', x: 368, y: 328, width: 24, delaySec: 1.3, durationSec: 2.7 },
  { key: 'brs4', x: 334, y: 340, width: 26, delaySec: 0.35, durationSec: 2.9 },
  { key: 'brs5', x: 454, y: 318, width: 20, delaySec: 1.1, durationSec: 2.5 },
  { key: 'brs6', x: 392, y: 334, width: 22, delaySec: 1.8, durationSec: 2.8 },
  { key: 'brs7', x: 350, y: 348, width: 20, delaySec: 2.2, durationSec: 2.6 },
  { key: 'brs8', x: 424, y: 326, width: 22, delaySec: 1.55, durationSec: 2.7 },
]

export function buildAstrolabeTicks(
  cx = ORBIT_CX,
  cy = ORBIT_CY,
  radius = ORBIT_TICK_R,
  count = 36,
): AstrolabeTick[] {
  return Array.from({ length: count }, (_, i) => {
    const angle = (i / count) * Math.PI * 2
    const major = i % 3 === 0
    const len = major ? 12 : 6
    const x1 = cx + Math.cos(angle) * radius
    const y1 = cy + Math.sin(angle) * radius
    const x2 = cx + Math.cos(angle) * (radius + len)
    const y2 = cy + Math.sin(angle) * (radius + len)
    return {
      key: i,
      x1: x1.toFixed(1),
      y1: y1.toFixed(1),
      x2: x2.toFixed(1),
      y2: y2.toFixed(1),
      major,
    }
  })
}

export function buildOrbitArcPath(
  cx: number,
  cy: number,
  r: number,
  startDeg: number,
  endDeg: number,
): string {
  const rad1 = (startDeg * Math.PI) / 180
  const rad2 = (endDeg * Math.PI) / 180
  const x1 = cx + Math.cos(rad1) * r
  const y1 = cy + Math.sin(rad1) * r
  const x2 = cx + Math.cos(rad2) * r
  const y2 = cy + Math.sin(rad2) * r
  const largeArc = Math.abs(endDeg - startDeg) > 180 ? 1 : 0
  const sweep = endDeg >= startDeg ? 1 : 0
  return `M ${x1.toFixed(1)} ${y1.toFixed(1)} A ${r} ${r} 0 ${largeArc} ${sweep} ${x2.toFixed(1)} ${y2.toFixed(1)}`
}

export function polarPoint(cx: number, cy: number, r: number, deg: number): { x: number; y: number } {
  const rad = (deg * Math.PI) / 180
  return {
    x: Number((cx + Math.cos(rad) * r).toFixed(1)),
    y: Number((cy + Math.sin(rad) * r).toFixed(1)),
  }
}

interface RawConstellation {
  id: string
  name: string
  stars: Array<{ x: number; y: number; r: number }>
  links: Array<[number, number]>
}

const RAW_CONSTELLATIONS: RawConstellation[] = [
  {
    id: 'polar-dipper',
    name: 'Polar Dipper',
    stars: [
      { x: 236, y: 161, r: 2.25 }, { x: 294, y: 169, r: 1.92 },
      { x: 338, y: 196, r: 2.48 }, { x: 388, y: 204, r: 2.1 },
      { x: 479, y: 185, r: 2.68 }, { x: 467, y: 253, r: 2.21 }, { x: 405, y: 261, r: 1.94 },
    ],
    links: [[0,1],[1,2],[2,3],[3,4],[4,5],[5,6],[6,3]],
  },
  {
    id: 'cassiopeia-arc',
    name: 'Cassiopeia Prism',
    stars: [
      { x: 234, y: 288, r: 2.0 },
      { x: 306, y: 234, r: 2.3 },
      { x: 368, y: 306, r: 2.1 },
      { x: 448, y: 254, r: 2.4 },
      { x: 518, y: 330, r: 1.9 },
    ],
    links: [
      [0, 1],
      [1, 2],
      [2, 3],
      [3, 4],
    ],
  },
  {
    id: 'observatory-kite',
    name: 'Observatory Kite',
    stars: [
      { x: 356, y: 118, r: 2.4 },
      { x: 444, y: 184, r: 2.0 },
      { x: 372, y: 284, r: 2.2 },
      { x: 288, y: 198, r: 1.9 },
      { x: 366, y: 196, r: 2.5 },
    ],
    links: [
      [0, 1],
      [1, 2],
      [2, 3],
      [3, 0],
      [0, 4],
      [4, 2],
    ],
  },
]

export function buildConstellations(stepMs = 340): ConstellationPattern[] {
  return RAW_CONSTELLATIONS.map((raw) => {
    const starOrder = new Map<number, number>()
    let order = 0
    for (const [a, b] of raw.links) {
      if (!starOrder.has(a)) starOrder.set(a, order++)
      if (!starOrder.has(b)) starOrder.set(b, order++)
    }

    const stars: ConstellationStar[] = raw.stars.map((s, idx) => ({
      id: `${raw.id}-s${idx}`,
      x: s.x,
      y: s.y,
      r: s.r,
      delayMs: (starOrder.get(idx) ?? idx) * stepMs,
    }))

    const edges: ConstellationEdge[] = raw.links.map(([a, b], idx) => {
      const p1 = raw.stars[a]
      const p2 = raw.stars[b]
      const dx = p2.x - p1.x
      const dy = p2.y - p1.y
      const length = Math.hypot(dx, dy)
      const angleDeg = (Math.atan2(dy, dx) * 180) / Math.PI
      return {
        id: `${raw.id}-e${idx}`,
        x1: p1.x,
        y1: p1.y,
        length: Number(length.toFixed(2)),
        angleDeg: Number(angleDeg.toFixed(2)),
        delayMs: idx * stepMs + 140,
      }
    })

    return {
      id: raw.id,
      name: raw.name,
      stars,
      edges,
    }
  })
}

export const METEOR_PRESETS: MeteorPreset[] = [
  {
    id: 'high-gold',
    startX: 790,
    startY: 78,
    dx: -380,
    dy: 148,
    angleDeg: 158.7,
    length: 126,
    durationMs: 1080,
    tone: 'gold',
  },
  {
    id: 'zenith-ice',
    startX: 642,
    startY: 62,
    dx: -348,
    dy: 176,
    angleDeg: 153.2,
    length: 136,
    durationMs: 1180,
    tone: 'ice',
  },
  {
    id: 'flank-indigo',
    startX: 834,
    startY: 196,
    dx: -328,
    dy: 134,
    angleDeg: 157.8,
    length: 112,
    durationMs: 1020,
    tone: 'indigo',
  },
  {
    id: 'long-comet',
    startX: 742,
    startY: 124,
    dx: -436,
    dy: 198,
    angleDeg: 155.6,
    length: 154,
    durationMs: 1320,
    tone: 'gold',
  },
]

export function pickDistinctIndex(length: number, previous: number, rng: () => number = Math.random): number {
  if (length <= 1) return 0
  const idx = Math.floor(rng() * length)
  if (idx === previous) {
    return (idx + 1 + Math.floor(rng() * (length - 1))) % length
  }
  return idx
}

export function createMeteorBurst(
  nextUid: () => number,
  lastPresetIndex: number,
  rng: () => number = Math.random,
): { meteors: ActiveMeteor[]; presetIndex: number } {
  const presetIndex = pickDistinctIndex(METEOR_PRESETS.length, lastPresetIndex, rng)
  const base = METEOR_PRESETS[presetIndex]
  const meteors: ActiveMeteor[] = [
    {
      ...base,
      uid: nextUid(),
      scale: 1,
      delayMs: 0,
    },
  ]

  if (rng() < 0.28) {
    meteors.push({
      ...base,
      id: `${base.id}-twin`,
      uid: nextUid(),
      startX: base.startX + 26,
      startY: base.startY + 28,
      length: Math.round(base.length * 0.72),
      durationMs: Math.round(base.durationMs * 0.94),
      tone: base.tone === 'gold' ? 'ice' : 'gold',
      scale: 0.76,
      delayMs: 190,
    })
  }

  return { meteors, presetIndex }
}

const DAY_VISITOR_POOL: DayVisitorKind[] = ['seagulls', 'paper-boat', 'ice-floe']

export function createDayVisitor(
  nextUid: () => number,
  lastKind: DayVisitorKind | null,
  rng: () => number = Math.random,
): ActiveDayVisitor {
  const lastIdx = lastKind ? DAY_VISITOR_POOL.indexOf(lastKind) : -1
  const idx = pickDistinctIndex(DAY_VISITOR_POOL.length, lastIdx, rng)
  const kind = DAY_VISITOR_POOL[idx]
  const durationMs = kind === 'seagulls' ? 6800 : kind === 'paper-boat' ? 8400 : 9200
  const yOffset = kind === 'seagulls' ? Math.round((rng() - 0.5) * 32) : 0
  return {
    uid: nextUid(),
    kind,
    durationMs,
    yOffset,
  }
}

export function createDaySkySeagulls(
  nextUid: () => number,
  rng: () => number = Math.random,
): ActiveDayVisitor {
  return {
    uid: nextUid(),
    kind: 'seagulls',
    durationMs: 6800 + Math.round(rng() * 1000),
    yOffset: Math.round((rng() - 0.5) * 30),
  }
}

export function createDayRiverVisitor(
  nextUid: () => number,
  lastKind: DayRiverVisitorKind | null,
  rng: () => number = Math.random,
): ActiveDayVisitor {
  const kind: DayRiverVisitorKind =
    lastKind === 'paper-boat'
      ? 'ice-floe'
      : lastKind === 'ice-floe'
        ? 'paper-boat'
        : rng() < 0.55
          ? 'paper-boat'
          : 'ice-floe'
  return {
    uid: nextUid(),
    kind,
    durationMs: kind === 'paper-boat' ? 8200 : 9000,
    yOffset: 0,
  }
}

export function createNightSatellite(
  nextUid: () => number,
  rng: () => number = Math.random,
): ActiveNightSatellite {
  const fromLeft = rng() < 0.5
  const startX = fromLeft ? 210 : 810
  const startY = fromLeft ? 286 : 112
  const dx = fromLeft ? 590 : -570
  const dy = fromLeft ? -184 : 172
  const angleDeg = Number(((Math.atan2(dy, dx) * 180) / Math.PI).toFixed(1))
  return {
    uid: nextUid(),
    startX,
    startY,
    dx,
    dy,
    angleDeg,
    durationMs: 6200,
  }
}

export function rampPlaybackRate(
  elements: Array<Element | null | undefined>,
  targetRate: number,
  durationMs: number,
  reducedMotion: boolean,
): () => void {
  if (reducedMotion || typeof window === 'undefined') {
    return () => {}
  }

  const animations: Animation[] = []
  for (const el of elements) {
    if (!el || typeof el.getAnimations !== 'function') continue
    for (const anim of el.getAnimations({ subtree: false })) {
      animations.push(anim)
    }
  }
  if (animations.length === 0) return () => {}

  if (durationMs <= 0 || typeof window.requestAnimationFrame !== 'function') {
    for (const anim of animations) {
      try {
        anim.updatePlaybackRate(targetRate)
      } catch {
        // Ignore
      }
    }
    return () => {}
  }

  const startRates = animations.map((a) => (Number.isFinite(a.playbackRate) ? a.playbackRate : targetRate))
  const lastAppliedRates = startRates.slice()
  const startTime = performance.now()
  let rafId = 0
  let cancelled = false

  const tick = (now: number) => {
    if (cancelled) return
    const t = Math.min(1, (now - startTime) / durationMs)
    const eased = 1 - (1 - t) * (1 - t) * (1 - t)
    for (let i = 0; i < animations.length; i++) {
      const nextRate = Math.max(0.05, startRates[i] + (targetRate - startRates[i]) * eased)
      if (t < 1 && Math.abs(nextRate - lastAppliedRates[i]) < 0.02) continue
      lastAppliedRates[i] = nextRate
      try {
        animations[i].updatePlaybackRate(nextRate)
      } catch {
        // Ignore
      }
    }
    if (t < 1) {
      rafId = window.requestAnimationFrame(tick)
    }
  }

  rafId = window.requestAnimationFrame(tick)
  return () => {
    cancelled = true
    if (rafId) window.cancelAnimationFrame(rafId)
  }
}

function hashThreadKey(input: string): number {
  let h = 0x811c9dc5
  for (let i = 0; i < input.length; i++) {
    h ^= input.charCodeAt(i)
    h = Math.imul(h, 0x01000193)
  }
  // Murmur3 avalanche finalizer so sequential IDs (e.g. thread-1 / thread-2) spread cleanly
  h ^= h >>> 16
  h = Math.imul(h, 0x85ebca6b)
  h ^= h >>> 13
  h = Math.imul(h, 0xc2b2ae35)
  h ^= h >>> 16
  return h >>> 0
}

function mapSeedRange(seed: number, min: number, max: number): number {
  const unit = (seed & 0xffff) / 0xffff
  return Math.round((min + (max - min) * unit) * 10) / 10
}

/**
 * Deterministically maps a conversation key to a serene, margin-safe spatial vantage pose
 * so each conversation holds a recognizable atmospheric nuance in both day and night scenes.
 */
export function deriveThreadScenePose(threadKey?: string | null): ThreadScenePose {
  const key = (threadKey || '').trim()
  if (!key) return { ...NEUTRAL_THREAD_SCENE_POSE }

  const h1 = hashThreadKey(key)
  const h2 = hashThreadKey(`${key}#sky`)
  const h3 = hashThreadKey(`${key}#astro`)

  return {
    variant: h1 % THREAD_SCENE_VARIANT_COUNT,
    // Keep the top-right Sun epicenter calmly anchored in XY (like the Astrolabe center)
    // so solar ripples radiate cleanly without sideways jitter while surrounding layers parallax.
    daySunShiftX: 0,
    daySunShiftY: 0,
    dayCloudTlX: mapSeedRange(h2, -12, 10),
    dayCloudTlY: mapSeedRange(h2 >>> 16, -8, 10),
    dayCloudTrAX: mapSeedRange(h2 >>> 8, -10, 12),
    dayCloudTrAY: mapSeedRange(h3, -10, 10),
    dayCloudTrBX: mapSeedRange(h3 >>> 8, -26, 12),
    dayCloudTrBY: mapSeedRange(h3 >>> 16, -12, 12),
    dayMountainX: mapSeedRange(h1 >>> 8, -18, 18),
    nightDialAngleDeg: mapSeedRange(h3, -58, 58),
    nightInnerAngleDeg: mapSeedRange(h1 >>> 4, -46, 46),
    nightOuterAngleDeg: mapSeedRange(h2 >>> 4, -36, 36),
    nightAuroraX: mapSeedRange(h2 >>> 12, -16, 14),
    nightAuroraY: mapSeedRange(h3 >>> 12, -10, 14),
  }
}

export function resolveThreadSwitchDirection(
  prevId: string,
  nextId: string,
  orderedIds: readonly string[],
  fallback: ThreadSwitchDirection = 1,
): ThreadSwitchDirection {
  if (!prevId || !nextId || prevId === nextId) return fallback
  const prevIdx = orderedIds.indexOf(prevId)
  const nextIdx = orderedIds.indexOf(nextId)
  if (prevIdx >= 0 && nextIdx >= 0 && prevIdx !== nextIdx) {
    return nextIdx > prevIdx ? 1 : -1
  }
  return fallback
}

function clamp01(v: number, min = 0, max = 1): number {
  if (!Number.isFinite(v)) return min
  return Math.max(min, Math.min(max, v))
}

function sampleCubicBezier1D(t: number, p1: number, p2: number): number {
  const u = 1 - t
  return 3 * u * u * t * p1 + 3 * u * t * t * p2 + t * t * t
}

/**
 * Inverts cubic-bezier(0.22, 0.78, 0.36, 1) (matching the CSS radial wavefront easing)
 * to return the normalized time u in [0, 1] at which the expanding ring reaches progress y.
 */
function invertWaveEase(targetY: number): number {
  const y = clamp01(targetY, 0, 1)
  if (y <= 0) return 0
  if (y >= 1) return 1
  // Find parameter t where BezierY(t) = y (p1y = 0.78, p2y = 1.0)
  let lo = 0
  let hi = 1
  for (let i = 0; i < 14; i++) {
    const mid = (lo + hi) * 0.5
    if (sampleCubicBezier1D(mid, 0.78, 1.0) < y) lo = mid
    else hi = mid
  }
  const t = (lo + hi) * 0.5
  // Evaluate BezierX(t) = time fraction u (p1x = 0.22, p2x = 0.36)
  return clamp01(sampleCubicBezier1D(t, 0.22, 0.36), 0, 1)
}

/**
 * Computes the exact expanding radial wavefront geometry from the clicked conversation
 * and the real arrival delay (ms) at which the ring physically touches each celestial
 * or landscape landmark so secondary ripples resonate right on contact.
 */
export function computeSwitchWaveTimings(
  origin?: ThreadSwitchOrigin | null,
  viewportWidth = 1440,
  viewportHeight = 900,
): SwitchWaveTimings {
  const vw = Math.max(320, Number.isFinite(viewportWidth) ? viewportWidth : 1440)
  const vh = Math.max(320, Number.isFinite(viewportHeight) ? viewportHeight : 900)
  const originX = clamp01(origin?.x ?? DEFAULT_SWITCH_ORIGIN.x, 0, 1)
  const originY = clamp01(origin?.y ?? DEFAULT_SWITCH_ORIGIN.y, 0, 1)
  const ox = Math.round(originX * vw)
  const oy = Math.round(originY * vh)

  const maxRadiusPx = Math.ceil(
    Math.max(
      Math.hypot(ox, oy),
      Math.hypot(vw - ox, oy),
      Math.hypot(ox, vh - oy),
      Math.hypot(vw - ox, vh - oy),
      320,
    ),
  )

  const primaryDurationMs = THREAD_SWITCH_PRIMARY_MS
  const isMobile = vw <= 768

  // Match AmbientBackdrop CSS responsive SVG dimensions & preserveAspectRatio anchors
  const trW = isMobile ? Math.min(320, vw * 0.62) : Math.min(500, vw * 0.34)
  const trH = isMobile ? Math.min(260, vh * 0.36) : Math.min(410, vh * 0.46)
  const trScale = Math.min(trW / 500, trH / 410)
  const sunPt = { x: vw - (500 - SUN_CX) * trScale, y: SUN_CY * trScale }
  const cloudTrAPt = { x: vw - (500 - 400) * trScale, y: 215 * trScale }
  const cloudTrBPt = { x: vw - (500 - 430) * trScale, y: 276 * trScale }

  const tlW = isMobile ? Math.min(240, vw * 0.46) : Math.min(390, vw * 0.27)
  const tlH = isMobile ? Math.min(170, vh * 0.24) : Math.min(250, vh * 0.30)
  const tlScale = Math.min(tlW / 390, tlH / 250)
  const cloudTlPt = { x: 150 * tlScale, y: 120 * tlScale }

  const blW = isMobile ? Math.min(300, vw * 0.56) : Math.min(540, vw * 0.34)
  const blH = isMobile ? Math.min(260, vh * 0.34) : Math.min(480, vh * 0.52)
  const blScale = Math.min(blW / 540, blH / 480)
  const mountainPt = { x: 354 * blScale, y: vh - (480 - 210) * blScale }

  const brW = isMobile ? Math.min(320, vw * 0.62) : Math.min(480, vw * 0.31)
  const brH = isMobile ? Math.min(250, vh * 0.34) : Math.min(390, vh * 0.44)
  const brScale = Math.min(brW / 480, brH / 390)
  const riverPoolPt = { x: vw - (480 - 378) * brScale, y: vh - (390 - 294) * brScale }

  const orbitSize = isMobile ? Math.min(480, vw * 0.94) : Math.min(760, vw * 0.86)
  const orbitScale = orbitSize / 640
  // Target the glowing inner orbital ring / comet focal point where the wave visually strikes first
  const astrolabePt = { x: vw - (640 - 472) * orbitScale, y: 148 * orbitScale }

  const auW = isMobile ? Math.min(560, vw * 0.96) : Math.min(940, vw * 0.84)
  const auH = isMobile ? Math.min(320, vh * 0.44) : Math.min(520, vh * 0.60)
  const auScale = Math.min(auW / 940, auH / 520)
  const auroraPt = { x: 340 * auScale, y: vh - (520 - 245) * auScale }

  const reticlePt = { x: vw * (1378 / 1440), y: vh * (826 / 900) }

  // Primary ring scales from 0.015 * maxRadiusPx to 1.06 * maxRadiusPx along cubic-bezier(0.22, 0.78, 0.36, 1)
  const arrivalMsAt = (pt: { x: number; y: number }): number => {
    const dist = Math.hypot(pt.x - ox, pt.y - oy)
    const frac = clamp01((dist / maxRadiusPx - 0.015) / (1.06 - 0.015), 0, 1)
    return Math.max(25, Math.round(invertWaveEase(frac) * primaryDurationMs))
  }

  const sunDelayMs = arrivalMsAt(sunPt)
  const astrolabeDelayMs = arrivalMsAt(astrolabePt)
  const riverPoolDelayMs = arrivalMsAt(riverPoolPt)
  const mountainDelayMs = arrivalMsAt(mountainPt)
  const auroraDelayMs = arrivalMsAt(auroraPt)
  const reticleDelayMs = arrivalMsAt(reticlePt)
  const cloudTrADelayMs = arrivalMsAt(cloudTrAPt)
  const cloudTrBDelayMs = arrivalMsAt(cloudTrBPt)
  const cloudTlDelayMs = arrivalMsAt(cloudTlPt)

  const latestEchoStart = Math.max(
    sunDelayMs + 115,
    astrolabeDelayMs + 115,
    riverPoolDelayMs + 120,
    mountainDelayMs,
    auroraDelayMs,
    reticleDelayMs,
  )
  const totalDurationMs = Math.max(primaryDurationMs + 220, latestEchoStart + 820)

  return {
    originX,
    originY,
    originPxX: ox,
    originPxY: oy,
    maxRadiusPx,
    primaryDurationMs,
    sunDelayMs,
    astrolabeDelayMs,
    riverPoolDelayMs,
    mountainDelayMs,
    auroraDelayMs,
    reticleDelayMs,
    cloudTrADelayMs,
    cloudTrBDelayMs,
    cloudTlDelayMs,
    totalDurationMs,
  }
}
