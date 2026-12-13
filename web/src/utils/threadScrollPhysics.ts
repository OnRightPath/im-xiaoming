/**
 * C1-continuous playful spring-physics scroll choreography for conversation threads.
 *
 * Replaces rigid browser `scrollTo({ behavior: 'smooth' })` + hard 900ms snap with:
 * 1. Micro-anticipation crouch (0–84ms, up to 5px GPU translate3d) with exact velocity handoff
 * 2. Front-loaded unimodal glide (260–840ms, distance-adaptive) with long velvety deceleration
 * 3. Damped harmonic spring cushion at top/bottom boundary (exact C1 velocity carry into
 *    GPU translate3d overshoot + gentle secondary rebound + crisp zero-transform settle)
 * 4. Impact-velocity edge cushion when manually wheeling briskly into the top/bottom edge
 */

export type JumpDirection = 'top' | 'bottom'

export interface JumpPlan {
  /** Micro-anticipation crouch duration in ms (0 for tiny hops). */
  preMs: number
  /** Peak crouch displacement in px (always >= 0). */
  prePx: number
  /** Main scrollTop glide duration in ms. */
  glideMs: number
  /** Dimensionless launch slope p'(0) matching crouch exit velocity. */
  m0: number
  /** Dimensionless arrival slope p'(1) matching spring landing velocity. */
  m1: number
  /** Arrival speed in px/s carried seamlessly into the boundary spring. */
  landingVelocity: number
  /** Expected peak landing overshoot in px (for diagnostics/tests). */
  peakOvershootPx: number
  /** Natural angular frequency (rad/s) of the landing cushion spring. */
  omega0: number
  /** Underdamped ratio zeta in (0, 1) giving one crisp playful rebound. */
  zeta: number
}

export interface SpringState {
  /** Signed displacement in px along travel direction (> 0 means past boundary). */
  displacement: number
  /** Signed velocity in px/s. */
  velocity: number
  /** True once displacement and velocity are both within rest epsilon. */
  settled: boolean
}

const JUMP_OMEGA0 = 15.2
const JUMP_ZETA = 0.49
const EDGE_OMEGA0 = 16.4
const EDGE_ZETA = 0.52
const GLIDE_WARP_ALPHA = 1.65

const REST_DISPLACEMENT_PX = 0.25
const REST_VELOCITY_PX_S = 6.0
const MAX_SPRING_DURATION_MS = 780

function clamp(v: number, lo: number, hi: number): number {
  return v < lo ? lo : v > hi ? hi : v
}

function springPeakFactor(zeta: number): number {
  const beta = Math.sqrt(1 - zeta * zeta)
  return Math.exp((-zeta * Math.acos(zeta)) / beta)
}

const JUMP_PEAK_FACTOR = springPeakFactor(JUMP_ZETA)
const EDGE_PEAK_FACTOR = springPeakFactor(EDGE_ZETA)

/** Front-loaded silky ease F(u) with F(0)=0, F'(0)=0, F(1)=1, F'(1)=0, peak speed at u≈0.30. */
function silkyBellIntegral(u: number): number {
  const g = 1 - Math.pow(1 - u, GLIDE_WARP_ALPHA)
  return g * g * (3 - 2 * g)
}

/**
 * Compute a C1-continuous 3-stage jump plan for a scroll distance in pixels.
 * Guarantees strictly unimodal glide velocity across all distances from 0px to 100,000px+.
 */
export function createJumpPlan(distancePx: number): JumpPlan {
  const dist = Math.max(0, distancePx)
  if (dist <= 2) {
    const peakOvershootPx = 4.5
    const landingVelocity = (peakOvershootPx * JUMP_OMEGA0) / JUMP_PEAK_FACTOR
    return {
      preMs: 0,
      prePx: 0,
      glideMs: 0,
      m0: 0,
      m1: 0,
      landingVelocity,
      peakOvershootPx,
      omega0: JUMP_OMEGA0,
      zeta: JUMP_ZETA,
    }
  }

  const glideMs = clamp(240 + Math.pow(Math.min(dist, 30000), 0.36) * 14.5, 260, 840)
  const glideSec = glideMs / 1000

  let preMs = dist >= 140 ? 84 : 0
  let prePx = dist >= 140 ? clamp(Math.pow((dist - 100) / 550, 0.6) * 4.6, 0, 5.0) : 0
  let vLaunch = preMs > 0 ? (6.75 * prePx) / (preMs / 1000) : 0
  let m0 = (vLaunch * glideSec) / dist

  if (m0 > 0.72) {
    const scale = 0.72 / m0
    prePx *= scale
    vLaunch *= scale
    m0 = 0.72
  }
  if (prePx < 0.4) {
    preMs = 0
    prePx = 0
    m0 = 0
  }

  const desiredPeak = clamp(5.5 + Math.log1p(dist / 120) * 4.2, 5.5, 21.5)
  const desiredV0 = (desiredPeak * JUMP_OMEGA0) / JUMP_PEAK_FACTOR
  const rawM1 = (desiredV0 * glideSec) / dist
  // Keep bell weight >= 0.14 so glide remains strictly unimodal and velvety
  const maxM1 = (1 - 0.25 * m0 - 0.14) / 0.75
  const m1 = Math.min(rawM1, Math.max(0.01, maxM1))

  const landingVelocity = (m1 * dist) / glideSec
  const peakOvershootPx = (landingVelocity / JUMP_OMEGA0) * JUMP_PEAK_FACTOR

  return {
    preMs,
    prePx,
    glideMs,
    m0,
    m1,
    landingVelocity,
    peakOvershootPx,
    omega0: JUMP_OMEGA0,
    zeta: JUMP_ZETA,
  }
}

/**
 * Evaluate the anticipation crouch offset along travel direction for normalized s in [0, 1].
 * Returns <= 0 (pulls gently backward to -prePx at s = 2/3, exits through 0 at s = 1 with exact vLaunch).
 */
export function evalCrouchOffset(s: number, prePx: number): number {
  const u = clamp(s, 0, 1)
  if (prePx <= 0 || u <= 0 || u >= 1) return 0
  return 6.75 * prePx * u * u * (u - 1)
}

/**
 * Evaluate normalized glide progress p(u) in [0, 1] with exact endpoint slopes p'(0)=m0, p'(1)=m1.
 */
export function evalGlideProgress(u: number, m0: number, m1: number): number {
  const t = clamp(u, 0, 1)
  const wBell = 1 - 0.25 * m0 - 0.75 * m1
  const q = (1 - Math.pow(1 - t, 4)) * 0.25
  return wBell * silkyBellIntegral(t) + m0 * q + m1 * (t - q)
}

/**
 * Evaluate exact analytical damped harmonic spring response for x(0)=0, x'(0)=v0.
 */
export function evalDampedSpring(
  elapsedMs: number,
  initialVelocityPxPerSec: number,
  omega0 = JUMP_OMEGA0,
  zeta = JUMP_ZETA,
): SpringState {
  if (elapsedMs <= 0) {
    return { displacement: 0, velocity: initialVelocityPxPerSec, settled: false }
  }
  const t = elapsedMs / 1000
  const beta = Math.sqrt(1 - zeta * zeta)
  const omegaD = omega0 * beta
  const env = Math.exp(-zeta * omega0 * t)
  const sinT = Math.sin(omegaD * t)
  const cosT = Math.cos(omegaD * t)

  const displacement = (initialVelocityPxPerSec / omegaD) * env * sinT
  const velocity = initialVelocityPxPerSec * env * (cosT - (zeta / beta) * sinT)
  const pastFirstHalfCycle = elapsedMs >= (Math.PI / omegaD) * 1000 * 0.9
  const settled =
    elapsedMs >= MAX_SPRING_DURATION_MS ||
    (pastFirstHalfCycle &&
      Math.abs(displacement) < REST_DISPLACEMENT_PX &&
      Math.abs(velocity) < REST_VELOCITY_PX_S)

  return settled ? { displacement: 0, velocity: 0, settled: true } : { displacement, velocity, settled: false }
}

/**
 * Convert a manual wheel-scroll arrival speed (px/s) at top/bottom boundary into a
 * bounded playful cushion spring velocity. Returns 0 when speed is too gentle.
 */
export function computeManualEdgeBounceVelocity(impactSpeedPxPerSec: number): {
  initialVelocity: number
  omega0: number
  zeta: number
} | null {
  const speed = Math.abs(impactSpeedPxPerSec)
  if (speed < 240) return null
  const peakPx = 14.5 * Math.tanh((speed - 120) / 1700)
  if (peakPx < 2.2) return null
  const initialVelocity = (peakPx * EDGE_OMEGA0) / EDGE_PEAK_FACTOR
  return {
    initialVelocity,
    omega0: EDGE_OMEGA0,
    zeta: EDGE_ZETA,
  }
}

/**
 * Map a signed boundary overshoot (displacement > 0 means past target edge along travel direction)
 * to CSS `translateY` on `contentEl`:
 * - Heading 'top' (content slides downward): positive overshoot -> positive translateY (downward)
 * - Heading 'bottom' (content slides upward): positive overshoot -> negative translateY (upward)
 */
export function overshootToTranslateY(direction: JumpDirection, displacementPx: number): number {
  return direction === 'top' ? displacementPx : -displacementPx
}
