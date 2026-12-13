export type DayLoginSurpriseKind = 'snow-flurry' | 'distant-flock' | 'ridge-sun-sweep'
export type NightLoginSurpriseKind = 'azimuth-scan' | 'dome-dust' | 'ridge-moon-mist'

export interface SnowFlurryParticle {
  id: string
  startX: number
  startY: number
  r: number
  gold: boolean
  delayMs: number
  durationMs: number
}

export interface ActiveSnowFlurry {
  uid: number
  particles: SnowFlurryParticle[]
  totalMs: number
}

export interface DistantBird {
  id: string
  dx: number
  dy: number
  scale: number
  wingDelayMs: number
}

export interface ActiveDistantFlock {
  uid: number
  startX: number
  startY: number
  birds: DistantBird[]
  durationMs: number
}

export interface ActiveRidgeSweep {
  uid: number
  durationMs: number
}

export interface ActiveAzimuthScan {
  uid: number
  startX: number
  width: number
  durationMs: number
}

export interface DomeDustMote {
  id: string
  x: number
  y: number
  r: number
  warm: boolean
  delayMs: number
  durationMs: number
}

export interface ActiveDomeDust {
  uid: number
  motes: DomeDustMote[]
  totalMs: number
}

export interface ActiveNightMist {
  uid: number
  durationMs: number
}

export interface ChimneyPuff {
  key: string
  delaySec: number
  durationSec: number
  radius: number
  driftX: number
}

/**
 * Login-exclusive layered chimney puffs (quiet arrival cue at the alpine outpost).
 * Distinct from AmbientBackdrop's running-state snowmelt waterfall & coastal gulls.
 */
export const OUTPOST_CHIMNEY_PUFFS: ChimneyPuff[] = [
  { key: 'cp1', delaySec: 0.0, durationSec: 6.4, radius: 5.2, driftX: 16 },
  { key: 'cp2', delaySec: 2.1, durationSec: 6.8, radius: 6.4, driftX: 22 },
  { key: 'cp3', delaySec: 4.3, durationSec: 6.2, radius: 4.8, driftX: 14 },
]

export const LOGIN_HANDOFF_MS = 980
export const LOGIN_REDUCED_HANDOFF_MS = 140

const DAY_KINDS: DayLoginSurpriseKind[] = ['snow-flurry', 'distant-flock', 'ridge-sun-sweep']
const NIGHT_KINDS: NightLoginSurpriseKind[] = ['azimuth-scan', 'dome-dust', 'ridge-moon-mist']

export function pickNextDaySurprise(
  last: DayLoginSurpriseKind | null,
  rand: () => number = Math.random,
): DayLoginSurpriseKind {
  const pool = last ? DAY_KINDS.filter((k) => k !== last) : DAY_KINDS
  const idx = Math.min(pool.length - 1, Math.floor(rand() * pool.length))
  return pool[idx]
}

export function pickNextNightSurprise(
  last: NightLoginSurpriseKind | null,
  rand: () => number = Math.random,
): NightLoginSurpriseKind {
  const pool = last ? NIGHT_KINDS.filter((k) => k !== last) : NIGHT_KINDS
  const idx = Math.min(pool.length - 1, Math.floor(rand() * pool.length))
  return pool[idx]
}

export function nextLoginSurpriseDelayMs(rand: () => number = Math.random): number {
  return 6200 + Math.round(rand() * 3400)
}

export function createSnowFlurry(
  nextUid: () => number,
  rand: () => number = Math.random,
): ActiveSnowFlurry {
  const uid = nextUid()
  const count = 9
  const particles: SnowFlurryParticle[] = []
  let maxEnd = 0
  for (let i = 0; i < count; i++) {
    const delayMs = i * 240 + Math.round(rand() * 260)
    const durationMs = 4600 + Math.round(rand() * 1400)
    maxEnd = Math.max(maxEnd, delayMs + durationMs)
    particles.push({
      id: `sf-${uid}-${i}`,
      startX: 160 + Math.round(rand() * 760),
      startY: 220 + Math.round(rand() * 340),
      r: Number((1.3 + rand() * 1.4).toFixed(2)),
      gold: i % 4 === 1,
      delayMs,
      durationMs,
    })
  }
  return { uid, particles, totalMs: maxEnd + 200 }
}

export function createDistantFlock(
  nextUid: () => number,
  rand: () => number = Math.random,
): ActiveDistantFlock {
  const uid = nextUid()
  const baseY = 390 + Math.round(rand() * 78)
  return {
    uid,
    startX: 690 + Math.round(rand() * 80),
    startY: baseY,
    durationMs: 7400 + Math.round(rand() * 1200),
    birds: [
      { id: `db-${uid}-0`, dx: 0, dy: 0, scale: 1.0, wingDelayMs: 0 },
      { id: `db-${uid}-1`, dx: 24, dy: -11, scale: 0.82, wingDelayMs: 180 },
      { id: `db-${uid}-2`, dx: 42, dy: 8, scale: 0.72, wingDelayMs: 360 },
    ],
  }
}

export function createRidgeSunSweep(nextUid: () => number): ActiveRidgeSweep {
  return {
    uid: nextUid(),
    durationMs: 5600,
  }
}

export function createAzimuthScanPulse(
  nextUid: () => number,
  rand: () => number = Math.random,
): ActiveAzimuthScan {
  return {
    uid: nextUid(),
    startX: 180 + Math.round(rand() * 220),
    width: 140 + Math.round(rand() * 60),
    durationMs: 4200,
  }
}

export function createDomeDustDrift(
  nextUid: () => number,
  rand: () => number = Math.random,
): ActiveDomeDust {
  const uid = nextUid()
  const motes: DomeDustMote[] = []
  let maxEnd = 0
  for (let i = 0; i < 7; i++) {
    const delayMs = i * 260 + Math.round(rand() * 240)
    const durationMs = 5200 + Math.round(rand() * 1400)
    maxEnd = Math.max(maxEnd, delayMs + durationMs)
    motes.push({
      id: `dd-${uid}-${i}`,
      x: 120 + Math.round(rand() * 640),
      y: 360 + Math.round(rand() * 260),
      r: Number((1.1 + rand() * 1.2).toFixed(2)),
      warm: i % 3 === 0,
      delayMs,
      durationMs,
    })
  }
  return { uid, motes, totalMs: maxEnd + 200 }
}

export function createRidgeMoonMist(nextUid: () => number): ActiveNightMist {
  return {
    uid: nextUid(),
    durationMs: 6200,
  }
}
