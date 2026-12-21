/**
 * Exact Mathematical Port of Kyant0/AndroidLiquidGlass Shaders.kt
 * (`sdRoundedRect`, `gradSdRoundedRect`, `circleMap`, meniscus refraction,
 * corner chromatic dispersion, and 45° SDF highlight intensity).
 */

/** Exact port of `sdRoundedRect` (Shaders.kt:62-67). Negative inside, 0 on border. */
export function sdRoundedRect(
  cx: number,
  cy: number,
  hx: number,
  hy: number,
  radius: number,
): number {
  const r = Math.max(0, Math.min(radius, Math.min(hx, hy)))
  const qx = Math.abs(cx) - (hx - r)
  const qy = Math.abs(cy) - (hy - r)
  const outside = Math.hypot(Math.max(qx, 0), Math.max(qy, 0)) - r
  const inside = Math.min(Math.max(qx, qy), 0)
  return outside + inside
}

/** Exact port of `gradSdRoundedRect` (Shaders.kt:69-77). Outward unit normal. */
export function gradSdRoundedRect(
  cx: number,
  cy: number,
  hx: number,
  hy: number,
  radius: number,
): [number, number] {
  const r = Math.max(0, Math.min(radius, Math.min(hx, hy)))
  const qx = Math.abs(cx) - (hx - r)
  const qy = Math.abs(cy) - (hy - r)
  const sx = cx < 0 ? -1 : 1
  const sy = cy < 0 ? -1 : 1
  if (qx >= 0 || qy >= 0) {
    const ox = Math.max(qx, 0)
    const oy = Math.max(qy, 0)
    const len = Math.hypot(ox, oy) || 1
    return [sx * (ox / len), sy * (oy / len)]
  }
  const gradX = qy <= qx ? 1 : 0
  return [sx * gradX, sy * (1 - gradX)]
}

/** Smooth central-difference gradient of `sdRoundedRect` (eliminates inner 45° seam). */
export function smoothGradSdRoundedRect(
  cx: number,
  cy: number,
  hx: number,
  hy: number,
  radius: number,
): [number, number] {
  const eps = 0.75
  const gx =
    sdRoundedRect(cx + eps, cy, hx, hy, radius) -
    sdRoundedRect(cx - eps, cy, hx, hy, radius)
  const gy =
    sdRoundedRect(cx, cy + eps, hx, hy, radius) -
    sdRoundedRect(cx, cy - eps, hx, hy, radius)
  const len = Math.hypot(gx, gy)
  if (len < 1e-6) {
    return gradSdRoundedRect(cx, cy, hx, hy, radius)
  }
  return [gx / len, gy / len]
}

/** Exact port of Kyant `circleMap(x) = 1 - sqrt(1 - x^2)` (Shaders.kt:92-94). */
export function circleMap(x: number): number {
  const clamped = Math.max(0, Math.min(1, x))
  return 1 - Math.sqrt(Math.max(0, 1 - clamped * clamped))
}

/**
 * Exact port of Kyant `RoundedRectRefractionShaderString` normalized displacement
 * vector in [-1, 1] (before multiplying by `refractionAmount`).
 * Returns [0, 0] in the flat interior (`-sd >= refractionHeight`) so interior text
 * remains undistorted.
 */
export function computeKyantRefractionVector(
  cx: number,
  cy: number,
  hx: number,
  hy: number,
  radius: number,
  refractionHeight: number,
  depthEffect: number,
): [number, number] {
  if (refractionHeight <= 0 || hx <= 0 || hy <= 0) return [0, 0]
  const r = Math.max(0, Math.min(radius, Math.min(hx, hy)))
  const sd = sdRoundedRect(cx, cy, hx, hy, r)
  if (-sd >= refractionHeight) {
    return [0, 0]
  }
  const clampedSd = Math.min(sd, 0)
  // Full Kyant quarter-circle meniscus profile with gentle 1px outer-contour anti-aliasing
  const edgeFade = Math.min(1, Math.max(0.45, -clampedSd / 1.0))
  const t = Math.min(0.985, 1 - -clampedSd / refractionHeight)
  const d = circleMap(t) * (0.82 + 0.18 * edgeFade)

  const gradRadius = Math.min(r * 1.5, Math.min(hx, hy))
  const [gx0, gy0] = smoothGradSdRoundedRect(cx, cy, hx, hy, gradRadius)
  const clen = Math.hypot(cx, cy) || 1
  const gx = gx0 + depthEffect * (cx / clen)
  const gy = gy0 + depthEffect * (cy / clen)
  const glen = Math.hypot(gx, gy) || 1

  // Lens.kt passes `-refractionAmount`: negative pulls background samples inward across rim
  return [-d * (gx / glen), -d * (gy / glen)]
}

/** Exact port of Kyant corner-quadrant dispersion modulation (Shaders.kt:149). */
export function computeKyantDispersionFactor(
  cx: number,
  cy: number,
  hx: number,
  hy: number,
  chromaticAberration: number,
): number {
  if (chromaticAberration <= 0 || hx <= 0 || hy <= 0) return 0
  return chromaticAberration * ((cx * cy) / (hx * hy))
}

/** Exact port of `DefaultHighlightShaderString` intensity (Shaders.kt:206-208). */
export function computeKyantHighlightIntensity(
  cx: number,
  cy: number,
  hx: number,
  hy: number,
  radius: number,
  angleDeg = 45,
  falloff = 1,
): number {
  const gradRadius = Math.min(radius * 1.5, Math.min(hx, hy))
  const [gx, gy] = gradSdRoundedRect(cx, cy, hx, hy, gradRadius)
  const rad = (angleDeg * Math.PI) / 180
  const d = gx * Math.cos(rad) + gy * Math.sin(rad)
  return Math.pow(Math.abs(d), falloff)
}

export function clampByte(v: number): number {
  if (v <= 0) return 0
  if (v >= 255) return 255
  return Math.round(v)
}

export function sdFast(ax: number, ay: number, qxOff: number, qyOff: number, r: number): number {
  const qx = ax - qxOff
  const qy = ay - qyOff
  const ox = qx > 0 ? qx : 0
  const oy = qy > 0 ? qy : 0
  const outside = (ox > 0 || oy > 0 ? Math.hypot(ox, oy) : 0) - r
  const maxQ = qx > qy ? qx : qy
  const inside = maxQ < 0 ? maxQ : 0
  return outside + inside
}

export function quantize(v: number, step: number): number {
  return Math.max(step, Math.round(v / step) * step)
}
