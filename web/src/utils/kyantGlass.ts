/**
 * Kyant Liquid Glass Optical Engine for Web
 *
 * Faithful TypeScript + SVG Filter + CSS port of Kyant0/AndroidLiquidGlass
 * (`io.github.kyant0:backdrop`):
 *   1. Exact Rounded-Rect SDF (`sdRoundedRect` + smooth `gradSdRoundedRect`)
 *   2. Exact Quarter-Circle Meniscus Profile (`circleMap(x) = 1 - sqrt(1 - x^2)`)
 *   3. Exact Inward Edge Refraction + Depth Effect (`RoundedRectRefractionShaderString`)
 *   4. Exact 4-Quadrant Corner Chromatic Dispersion (`(cx * cy) / (hx * hy)`)
 *   5. Exact Backdrop Effect Pipeline: `vibrancy()` -> `blur(Clamp)` -> `lens()`
 *
 * Cross-browser contract:
 *   - Chromium / Blink (Chrome, Edge, Android WebView): activates live pixel-exact
 *     SVG `backdrop-filter: url(#kyant-...)` refraction & chromatic dispersion,
 *     automatically synced with element geometry via ResizeObserver + LRU cache.
 *   - Safari / macOS WKWebView & Firefox / Android GeckoView: never injects `url()`
 *     into `backdrop-filter` (avoiding invalidation); seamlessly uses CSS Vibrancy +
 *     Crystal Low-Blur + Kyant 45° SDF Twin-Diagonal Specular Rim + Inner Shadow.
 */

export type KyantGlassPreset = 'login' | 'island' | 'topbar' | 'pill' | 'thumb' | 'popover' | 'card'

export interface KyantLensSpec {
  /** Kyant `vibrancy()` saturation multiplier (applied via native GPU CSS `saturate()`) */
  vibrancy: number
  /** Optical blur radius in CSS px (0 = pure crystal water lens; >0 uses native GPU `blur()`) */
  blur: number
  /** Kyant `refractionHeight`: bevel thickness in px where meniscus bends */
  refractionHeight: number
  /** Kyant `refractionAmount`: inward pixel pull strength along SDF normal */
  refractionAmount: number
  /** Kyant `depthEffect`: radial center-outward normal blend [0..1] */
  depthEffect: number
  /**
   * Kyant quadrant corner chromatic dispersion [0..1].
   * Enabled only on single-focal static/tactile heroes (`login`, `thumb`);
   * workspace multi-island surfaces use ultra-fast single-pass `feDisplacementMap` + CSS prismatic rim.
   */
  chromaticAberration: number
}

export const KYANT_PRESETS: Record<KyantGlassPreset, KyantLensSpec> = {
  // Hero login crystal card (single static focal card — full 3-channel RGB dispersion)
  login: {
    vibrancy: 1.75,
    blur: 1.0,
    refractionHeight: 26,
    refractionAmount: 42,
    depthEffect: 0.36,
    chromaticAberration: 0.95,
  },
  // Hero Lens #2: Floating Composer Island (and welcome/search slabs) — full 4-corner RGB dispersion
  island: {
    vibrancy: 1.85,
    blur: 1.35,
    refractionHeight: 24,
    refractionAmount: 40,
    depthEffect: 0.36,
    chromaticAberration: 1.05,
  },
  // Hero Lens #1: TopBar Session Context Island (and mobile center title island) — full 4-corner RGB dispersion
  topbar: {
    vibrancy: 1.88,
    blur: 1.1,
    refractionHeight: 14,
    refractionAmount: 32,
    depthEffect: 0.42,
    chromaticAberration: 1.15,
  },
  // On-demand floating pills (selection anchor / scratch toast) — fast single-pass meniscus
  pill: {
    vibrancy: 1.85,
    blur: 1.2,
    refractionHeight: 15,
    refractionAmount: 28,
    depthEffect: 0.42,
    chromaticAberration: 0,
  },
  // LiquidToggle magnifying refractive droplet thumb (tiny 30x22 focal droplet — full RGB dispersion)
  thumb: {
    vibrancy: 1.9,
    blur: 0.25,
    refractionHeight: 12,
    refractionAmount: 24,
    depthEffect: 0.48,
    chromaticAberration: 1.25,
  },
  // Floating menus, slash palette, modal dialogs (frosted optical blur + fast 1-pass SDF meniscus)
  popover: {
    vibrancy: 1.82,
    blur: 15,
    refractionHeight: 20,
    refractionAmount: 36,
    depthEffect: 0.3,
    chromaticAberration: 0,
  },
  // Detached settings islands (native GPU blur + fast 1-pass SDF meniscus)
  card: {
    vibrancy: 1.68,
    blur: 2.0,
    refractionHeight: 24,
    refractionAmount: 36,
    depthEffect: 0.28,
    chromaticAberration: 0,
  },
}

const PRESET_SELECTORS: Array<{ preset: KyantGlassPreset; selector: string }> = [
  {
    preset: 'login',
    selector: '.login-card',
  },
  {
    preset: 'island',
    selector: '.composer-card, .agent-welcome, .crystal-island',
  },
  {
    preset: 'topbar',
    selector: '.top-context-island, .mobile-title-island',
  },
  {
    preset: 'pill',
    selector: '.anchor-pop, .scratch-toast, .queue-strip, .queue-panel',
  },
  {
    preset: 'thumb',
    selector: '.glass-switch-thumb',
  },
  // Transient menus/popovers/modals intentionally use synchronous native GPU CSS
  // `backdrop-filter: var(--glass-blur-popover)` rather than async `<feImage>` SVG filters
  // so opening never flashes for 1-3 frames while a data-URI displacement map decodes.
  // Explicit `data-kyant-glass="popover"` opt-in remains supported via `KYANT_PRESETS.popover`.
  {
    preset: 'card',
    selector: '.set-island',
  },
]

const OBSERVE_GLASS_SELECTOR = [
  '[data-kyant-glass]',
  ...PRESET_SELECTORS.map((entry) =>
    entry.preset === 'thumb' ? '.glass-switch-thumb.is-liquid' : entry.selector,
  ),
].join(', ')

// Subtrees that stream/animate rapidly and never host SVG-refracted chrome overlays
const SKIP_MUTATION_SUBTREE =
  '.turn-stack, .prose, .code-card, .thread-list, .wb-stage, .mon-grid, .doc-scroll, .docx-scroll, .table-scroll, .xterm, .ambient-backdrop'

const SVG_NS = 'http://www.w3.org/2000/svg'
const DEFS_SVG_ID = 'kyant-glass-defs-svg'
const MAX_CACHE_ENTRIES = 64
// Smooth quarter-circle meniscus maps upscale seamlessly via GPU bilinear filtering
const MAX_MAP_DIM = 128
const RESIZE_DEBOUNCE_MS = 180
const IS_LITTLE_ENDIAN = new Uint8Array(new Uint32Array([1]).buffer)[0] === 1
const NEUTRAL_RGBA32 = IS_LITTLE_ENDIAN ? 0xff808080 : 0x808080ff

// ============================================================================
// Exact Mathematical Port of Kyant0/AndroidLiquidGlass Shaders.kt
// ============================================================================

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

// ============================================================================
// Runtime Feature Detection (Chromium Blink SVG Backdrop Filter Safety Gate)
// ============================================================================

export function supportsBackdropSvgFilter(): boolean {
  if (typeof window === 'undefined' || typeof document === 'undefined') return false
  if (typeof window.matchMedia === 'function') {
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return false
  }
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent || '' : ''
  // Gecko (Firefox / Android GeckoView) and WebKit (Safari / macOS WKWebView)
  // do not support `backdrop-filter: url(#svg)` and can invalidate blur when given `url()`.
  if (/Firefox|FxiOS|Gecko\/\d/i.test(ua)) return false
  const isChromium =
    'chrome' in window || /Chrome\/|Chromium\/|Edg\/|Android.*AppleWebKit/i.test(ua)
  if (!isChromium) return false
  if (typeof CSS === 'undefined' || typeof CSS.supports !== 'function') return false
  if (!CSS.supports('backdrop-filter', 'url(#kyant-probe)')) return false
  try {
    const c = document.createElement('canvas')
    c.width = 2
    c.height = 2
    const ctx = c.getContext('2d')
    return Boolean(ctx && typeof c.toDataURL === 'function')
  } catch {
    return false
  }
}

// ============================================================================
// SVG Displacement Filter Cache & Live DOM Observer Engine
// ============================================================================

interface CachedFilter {
  id: string
  el: SVGFilterElement
  refCount: number
  lastUsed: number
}

const filterCache = new Map<string, CachedFilter>()
const filterById = new Map<string, CachedFilter>()
let defsContainer: SVGDefsElement | null = null
let svgRoot: SVGSVGElement | null = null
let resizeObserver: ResizeObserver | null = null
let mutationObserver: MutationObserver | null = null
let visibilityListenerInstalled = false
let installed = false
let filterSeq = 0
let useTick = 0

let scratchCanvas: HTMLCanvasElement | null = null
let scratchCtx: CanvasRenderingContext2D | null = null
let scratchW = 0
let scratchH = 0
let scratchImgG: ImageData | null = null
let scratchImgR: ImageData | null = null
let scratchImgB: ImageData | null = null

const trackedElements = new Map<HTMLElement, string>()
const dirtyElements = new Set<HTMLElement>()
const resizeTimers = new WeakMap<HTMLElement, number>()
const observedSizes = new WeakMap<HTMLElement, { w: number; h: number }>()
let rafHandle: number | null = null

function ensureSvgDefs(): SVGDefsElement | null {
  if (typeof document === 'undefined' || !document.body) return null
  if (defsContainer && svgRoot && document.body.contains(svgRoot)) {
    return defsContainer
  }
  const existing = document.getElementById(DEFS_SVG_ID) as SVGSVGElement | null
  if (existing) {
    existing.remove()
  }
  const svg = document.createElementNS(SVG_NS, 'svg')
  svg.setAttribute('id', DEFS_SVG_ID)
  svg.setAttribute('aria-hidden', 'true')
  svg.setAttribute('focusable', 'false')
  svg.setAttribute('width', '0')
  svg.setAttribute('height', '0')
  svg.style.position = 'fixed'
  svg.style.width = '0'
  svg.style.height = '0'
  svg.style.pointerEvents = 'none'
  svg.style.overflow = 'hidden'
  const defs = document.createElementNS(SVG_NS, 'defs')
  svg.appendChild(defs)
  document.body.appendChild(svg)
  svgRoot = svg
  defsContainer = defs
  return defs
}

function clampByte(v: number): number {
  if (v <= 0) return 0
  if (v >= 255) return 255
  return Math.round(v)
}

function sdFast(ax: number, ay: number, qxOff: number, qyOff: number, r: number): number {
  const qx = ax - qxOff
  const qy = ay - qyOff
  const ox = qx > 0 ? qx : 0
  const oy = qy > 0 ? qy : 0
  const outside = (ox > 0 || oy > 0 ? Math.hypot(ox, oy) : 0) - r
  const maxQ = qx > qy ? qx : qy
  const inside = maxQ < 0 ? maxQ : 0
  return outside + inside
}

function ensureScratchBuffers(
  mapW: number,
  mapH: number,
  needChromatic: boolean,
): {
  canvas: HTMLCanvasElement
  ctx: CanvasRenderingContext2D
  imgG: ImageData
  imgR: ImageData | null
  imgB: ImageData | null
} | null {
  if (!scratchCanvas || scratchCanvas.ownerDocument !== document) {
    scratchCanvas = document.createElement('canvas')
    scratchCtx = scratchCanvas.getContext('2d')
    scratchW = 0
    scratchH = 0
    scratchImgG = null
    scratchImgR = null
    scratchImgB = null
  }
  if (!scratchCtx) return null
  if (scratchW !== mapW || scratchH !== mapH || !scratchImgG) {
    scratchCanvas.width = mapW
    scratchCanvas.height = mapH
    scratchW = mapW
    scratchH = mapH
    scratchImgG = scratchCtx.createImageData(mapW, mapH)
    scratchImgR = needChromatic ? scratchCtx.createImageData(mapW, mapH) : null
    scratchImgB = needChromatic ? scratchCtx.createImageData(mapW, mapH) : null
  } else if (needChromatic && (!scratchImgR || !scratchImgB)) {
    scratchImgR = scratchCtx.createImageData(mapW, mapH)
    scratchImgB = scratchCtx.createImageData(mapW, mapH)
  }
  return {
    canvas: scratchCanvas,
    ctx: scratchCtx,
    imgG: scratchImgG,
    imgR: needChromatic ? scratchImgR : null,
    imgB: needChromatic ? scratchImgB : null,
  }
}

function fillNeutralRgba(data: Uint8ClampedArray): void {
  if (data.byteOffset % 4 === 0 && data.byteLength % 4 === 0) {
    new Uint32Array(data.buffer, data.byteOffset, data.byteLength >>> 2).fill(NEUTRAL_RGBA32)
    return
  }
  for (let i = 0; i < data.length; i += 4) {
    data[i] = 128
    data[i + 1] = 128
    data[i + 2] = 128
    data[i + 3] = 255
  }
}

/**
 * Computes displacement PNG data-URIs in a single pass exploiting exact 4-way rounded-rect
 * mirror symmetry (evaluating 1 quadrant and mirroring `(±dx, ±dy)` to all 4 quadrants)
 * and reusing one scratch canvas + ImageData buffers across R/G/B channels.
 */
function encodeDisplacementMaps(
  cssW: number,
  cssH: number,
  radius: number,
  spec: KyantLensSpec,
  chromatic: boolean,
): { R: string; G: string; B: string } {
  const scaleDown = Math.min(1, MAX_MAP_DIM / Math.max(cssW, cssH))
  const mapW = Math.max(16, Math.round(cssW * scaleDown))
  const mapH = Math.max(12, Math.round(cssH * scaleDown))

  const scratch = ensureScratchBuffers(mapW, mapH, chromatic)
  if (!scratch) return { R: '', G: '', B: '' }

  const { canvas, ctx, imgG, imgR, imgB } = scratch
  const dataG = imgG.data
  const dataR = imgR ? imgR.data : null
  const dataB = imgB ? imgB.data : null

  fillNeutralRgba(dataG)
  if (dataR && dataB) {
    fillNeutralRgba(dataR)
    fillNeutralRgba(dataB)
  }

  const hx = cssW * 0.5
  const hy = cssH * 0.5
  const r = Math.max(0, Math.min(radius, Math.min(hx, hy)))
  const refrH = Math.min(spec.refractionHeight, Math.min(hx, hy) * 0.85)

  if (refrH > 0 && hx > 0 && hy > 0) {
    const gradRadius = Math.min(r * 1.5, Math.min(hx, hy))
    const qxOff = hx - r
    const qyOff = hy - r
    const gqxOff = hx - gradRadius
    const gqyOff = hy - gradRadius
    const invScaleX = cssW / mapW
    const invScaleY = cssH / mapH
    const halfW = (mapW + 1) >> 1
    const halfH = (mapH + 1) >> 1
    const invHxHy = 1 / (hx * hy)
    const ca = spec.chromaticAberration
    const depth = spec.depthEffect
    const eps = 0.75

    for (let py = 0; py < halfH; py++) {
      const cy = (py + 0.5) * invScaleY - hy
      const ay = -cy
      const my = mapH - 1 - py
      const rowTop = py * mapW
      const rowBot = my * mapW

      for (let px = 0; px < halfW; px++) {
        const cx = (px + 0.5) * invScaleX - hx
        const ax = -cx
        const sd = sdFast(ax, ay, qxOff, qyOff, r)
        if (-sd >= refrH) continue

        const clampedSd = sd < 0 ? sd : 0
        const negSd = -clampedSd
        const edgeFade = negSd >= 1 ? 1 : negSd <= 0.45 ? 0.45 : negSd
        const tRaw = 1 - negSd / refrH
        const t = tRaw >= 0.985 ? 0.985 : tRaw <= 0 ? 0 : tRaw
        const d = (1 - Math.sqrt(Math.max(0, 1 - t * t))) * (0.82 + 0.18 * edgeFade)

        const gxS =
          sdFast(Math.abs(cx + eps), ay, gqxOff, gqyOff, gradRadius) -
          sdFast(Math.abs(cx - eps), ay, gqxOff, gqyOff, gradRadius)
        const gyS =
          sdFast(ax, Math.abs(cy + eps), gqxOff, gqyOff, gradRadius) -
          sdFast(ax, Math.abs(cy - eps), gqxOff, gqyOff, gradRadius)
        const gLenS = Math.hypot(gxS, gyS)
        let gx0: number
        let gy0: number
        if (gLenS < 1e-6) {
          ;[gx0, gy0] = gradSdRoundedRect(cx, cy, hx, hy, gradRadius)
        } else {
          gx0 = gxS / gLenS
          gy0 = gyS / gLenS
        }

        const clen = Math.hypot(cx, cy) || 1
        const gx = gx0 + depth * (cx / clen)
        const gy = gy0 + depth * (cy / clen)
        const glen = Math.hypot(gx, gy) || 1
        const dx = -d * (gx / glen)
        const dy = -d * (gy / glen)
        if (dx === 0 && dy === 0) continue

        const mx = mapW - 1 - px
        const iTL = (rowTop + px) << 2
        const iTR = (rowTop + mx) << 2
        const iBL = (rowBot + px) << 2
        const iBR = (rowBot + mx) << 2

        const gDxPos = clampByte(128 + dx * 126)
        const gDxNeg = clampByte(128 - dx * 126)
        const gDyPos = clampByte(128 + dy * 126)
        const gDyNeg = clampByte(128 - dy * 126)

        dataG[iTL] = gDxPos
        dataG[iTL + 1] = gDyPos
        dataG[iTR] = gDxNeg
        dataG[iTR + 1] = gDyPos
        dataG[iBL] = gDxPos
        dataG[iBL + 1] = gDyNeg
        dataG[iBR] = gDxNeg
        dataG[iBR + 1] = gDyNeg

        if (dataR && dataB && ca > 0) {
          const quad = ca * (cx * cy * invHxHy)
          const fPlus = 1 + quad
          const fMinus = 1 - quad
          const dxP = dx * fPlus * 126
          const dyP = dy * fPlus * 126
          const dxM = dx * fMinus * 126
          const dyM = dy * fMinus * 126

          const pxPlus = clampByte(128 + dxP)
          const pxMinus = clampByte(128 - dxP)
          const pyPlus = clampByte(128 + dyP)
          const pyMinus = clampByte(128 - dyP)
          const mxPlus = clampByte(128 + dxM)
          const mxMinus = clampByte(128 - dxM)
          const myPlus = clampByte(128 + dyM)
          const myMinus = clampByte(128 - dyM)

          // R channel (sign = +1): TL/BR use (1 + quad), TR/BL use (1 - quad)
          dataR[iTL] = pxPlus
          dataR[iTL + 1] = pyPlus
          dataR[iTR] = mxMinus
          dataR[iTR + 1] = myPlus
          dataR[iBL] = mxPlus
          dataR[iBL + 1] = myMinus
          dataR[iBR] = pxMinus
          dataR[iBR + 1] = pyMinus

          // B channel (sign = -1): TL/BR use (1 - quad), TR/BL use (1 + quad)
          dataB[iTL] = mxPlus
          dataB[iTL + 1] = myPlus
          dataB[iTR] = pxMinus
          dataB[iTR + 1] = pyPlus
          dataB[iBL] = pxPlus
          dataB[iBL + 1] = pyMinus
          dataB[iBR] = mxMinus
          dataB[iBR + 1] = myMinus
        }
      }
    }
  }

  ctx.putImageData(imgG, 0, 0)
  const urlG = canvas.toDataURL('image/png')
  if (!chromatic || !imgR || !imgB) {
    return { R: '', G: urlG, B: '' }
  }
  ctx.putImageData(imgR, 0, 0)
  const urlR = canvas.toDataURL('image/png')
  ctx.putImageData(imgB, 0, 0)
  const urlB = canvas.toDataURL('image/png')
  return { R: urlR, G: urlG, B: urlB }
}

function quantize(v: number, step: number): number {
  return Math.max(step, Math.round(v / step) * step)
}

function buildBackdropFilterCss(filterId: string, spec: KyantLensSpec): string {
  const parts: string[] = []
  if (spec.vibrancy > 1.01) {
    parts.push(`saturate(${Math.round(spec.vibrancy * 100)}%)`)
  }
  if (spec.blur > 0.1) {
    parts.push(`blur(${spec.blur}px)`)
  }
  parts.push(`url(#${filterId})`)
  return parts.join(' ')
}

function createFilterElement(
  id: string,
  w: number,
  h: number,
  r: number,
  spec: KyantLensSpec,
): SVGFilterElement {
  const filter = document.createElementNS(SVG_NS, 'filter')
  filter.setAttribute('id', id)
  // userSpaceOnUse guarantees 100% edge-to-edge coverage at 1x/2x Retina DPR & under CSS scale transforms
  filter.setAttribute('filterUnits', 'userSpaceOnUse')
  filter.setAttribute('primitiveUnits', 'userSpaceOnUse')
  filter.setAttribute('x', '0')
  filter.setAttribute('y', '0')
  filter.setAttribute('width', String(w))
  filter.setAttribute('height', String(h))
  filter.setAttribute('color-interpolation-filters', 'sRGB')

  // Vibrancy (`saturate()`) and optional blur (`blur()`) run on Skia's native GPU fast path
  // BEFORE `url(#id)`, so the SVG filter executes ONLY the SDF meniscus displacement pass!
  // SVG feDisplacementMap shifts by `scale * (channel/255 - 0.5)`, so max px shift is `scale / 2`.
  const dispScale = String(Math.round(spec.refractionAmount * 2))
  const chromatic = spec.chromaticAberration > 0.05
  const maps = encodeDisplacementMaps(w, h, r, spec, chromatic)

  if (chromatic) {
    const channels: Array<{ mapUrl: string; key: string; matrix: string }> = [
      { mapUrl: maps.R, key: 'R', matrix: '1 0 0 0 0  0 0 0 0 0  0 0 0 0 0  0 0 0 1 0' },
      { mapUrl: maps.G, key: 'G', matrix: '0 0 0 0 0  0 1 0 0 0  0 0 0 0 0  0 0 0 1 0' },
      { mapUrl: maps.B, key: 'B', matrix: '0 0 0 0 0  0 0 0 0 0  0 0 1 0 0  0 0 0 1 0' },
    ]
    for (const ch of channels) {
      const img = document.createElementNS(SVG_NS, 'feImage')
      img.setAttribute('href', ch.mapUrl)
      img.setAttribute('x', '0')
      img.setAttribute('y', '0')
      img.setAttribute('width', String(w))
      img.setAttribute('height', String(h))
      img.setAttribute('preserveAspectRatio', 'none')
      img.setAttribute('result', `m${ch.key}`)
      filter.appendChild(img)

      const disp = document.createElementNS(SVG_NS, 'feDisplacementMap')
      disp.setAttribute('in', 'SourceGraphic')
      disp.setAttribute('in2', `m${ch.key}`)
      disp.setAttribute('scale', dispScale)
      disp.setAttribute('xChannelSelector', 'R')
      disp.setAttribute('yChannelSelector', 'G')
      disp.setAttribute('result', `d${ch.key}`)
      filter.appendChild(disp)

      const mat = document.createElementNS(SVG_NS, 'feColorMatrix')
      mat.setAttribute('in', `d${ch.key}`)
      mat.setAttribute('type', 'matrix')
      mat.setAttribute('values', ch.matrix)
      mat.setAttribute('result', `c${ch.key}`)
      filter.appendChild(mat)
    }

    const rg = document.createElementNS(SVG_NS, 'feComposite')
    rg.setAttribute('in', 'cR')
    rg.setAttribute('in2', 'cG')
    rg.setAttribute('operator', 'arithmetic')
    rg.setAttribute('k1', '0')
    rg.setAttribute('k2', '1')
    rg.setAttribute('k3', '1')
    rg.setAttribute('k4', '0')
    rg.setAttribute('result', 'rg')
    filter.appendChild(rg)

    const rgb = document.createElementNS(SVG_NS, 'feComposite')
    rgb.setAttribute('in', 'rg')
    rgb.setAttribute('in2', 'cB')
    rgb.setAttribute('operator', 'arithmetic')
    rgb.setAttribute('k1', '0')
    rgb.setAttribute('k2', '1')
    rgb.setAttribute('k3', '1')
    rgb.setAttribute('k4', '0')
    filter.appendChild(rgb)
  } else {
    // Ultra-fast single-pass SDF meniscus displacement (2 SVG primitives vs 11!)
    const img = document.createElementNS(SVG_NS, 'feImage')
    img.setAttribute('href', maps.G)
    img.setAttribute('x', '0')
    img.setAttribute('y', '0')
    img.setAttribute('width', String(w))
    img.setAttribute('height', String(h))
    img.setAttribute('preserveAspectRatio', 'none')
    img.setAttribute('result', 'mG')
    filter.appendChild(img)

    const disp = document.createElementNS(SVG_NS, 'feDisplacementMap')
    disp.setAttribute('in', 'SourceGraphic')
    disp.setAttribute('in2', 'mG')
    disp.setAttribute('scale', dispScale)
    disp.setAttribute('xChannelSelector', 'R')
    disp.setAttribute('yChannelSelector', 'G')
    filter.appendChild(disp)
  }

  return filter
}

function evictUnusedFiltersIfNeeded() {
  if (filterCache.size <= MAX_CACHE_ENTRIES) return
  const unused = Array.from(filterCache.entries())
    .filter(([, entry]) => entry.refCount <= 0)
    .sort((a, b) => a[1].lastUsed - b[1].lastUsed)
  for (const [key, entry] of unused) {
    entry.el.remove()
    filterCache.delete(key)
    filterById.delete(entry.id)
    if (filterCache.size <= MAX_CACHE_ENTRIES) break
  }
}

function adaptiveFilterPrefix(el: HTMLElement): string {
  if (el.classList.contains('composer-card')) return 'composer:'
  if (el.classList.contains('queue-panel')) return 'queue-panel:'
  if (el.classList.contains('queue-strip')) return 'queue-strip:'
  return ''
}

function acquireFilter(
  preset: KyantGlassPreset,
  w: number,
  h: number,
  radius: number,
  adaptivePrefix: string,
): string | null {
  const defs = ensureSvgDefs()
  if (!defs) return null
  const spec = KYANT_PRESETS[preset]
  const qW = quantize(w, w > 200 ? 16 : w > 64 ? 8 : 4)
  const qH = quantize(h, h > 120 ? 8 : 4)
  const qR = Math.min(Math.round(radius / 2) * 2, Math.floor(Math.min(qW, qH) / 2))
  // Composer and queue surfaces adapt their SVG viewport while resizing. Other islands keep fixed maps.
  const key = `${adaptivePrefix}${preset}:${qW}x${qH}:r${qR}`

  const cached = filterCache.get(key)
  if (cached) {
    cached.refCount++
    cached.lastUsed = ++useTick
    return cached.id
  }

  const id = `kyant-f-${++filterSeq}`
  const el = createFilterElement(id, qW, qH, qR, spec)
  defs.appendChild(el)
  const entry: CachedFilter = { id, el, refCount: 1, lastUsed: ++useTick }
  filterCache.set(key, entry)
  filterById.set(id, entry)
  evictUnusedFiltersIfNeeded()
  return id
}

// Stretch the existing displacement maps during the motion. Recompute the exact
// lens profile only after the resize settles, keeping the filter edge on the rim.
function fitAdaptiveFilter(id: string, w: number, h: number) {
  const filter = filterById.get(id)?.el
  if (!filter) return
  for (const node of [filter, ...filter.querySelectorAll('feImage')]) {
    node.setAttribute('width', String(w))
    node.setAttribute('height', String(h))
  }
}

function releaseFilterById(id: string) {
  const entry = filterById.get(id)
  if (entry) {
    entry.refCount = Math.max(0, entry.refCount - 1)
  }
}

export function resolvePresetForElement(el: HTMLElement): KyantGlassPreset | null {
  const explicit = el.getAttribute('data-kyant-glass') as KyantGlassPreset | null
  if (explicit && explicit in KYANT_PRESETS) {
    return explicit
  }
  for (const entry of PRESET_SELECTORS) {
    if (el.matches(entry.selector)) {
      return entry.preset
    }
  }
  return null
}

interface FilterUpdatePlan {
  el: HTMLElement
  preset: KyantGlassPreset
  w: number
  h: number
  radius: number
}

function isDocumentHidden(): boolean {
  return typeof document !== 'undefined' && document.visibilityState === 'hidden'
}

function flushDirtyElements() {
  if (isDocumentHidden()) return
  if (rafHandle !== null && typeof window !== 'undefined') {
    window.cancelAnimationFrame(rafHandle)
    rafHandle = null
  }
  const batch = Array.from(dirtyElements)
  dirtyElements.clear()
  if (batch.length === 0) return

  // Phase 1 (READ ONLY): gather layout geometry & computed radii before any DOM/style mutation
  const toUntrack: HTMLElement[] = []
  const plans: FilterUpdatePlan[] = []
  for (let i = 0; i < batch.length; i++) {
    const el = batch[i]
    if (!el.isConnected || !el.matches(OBSERVE_GLASS_SELECTOR)) {
      toUntrack.push(el)
      continue
    }
    const preset = resolvePresetForElement(el)
    if (!preset) {
      toUntrack.push(el)
      continue
    }
    const cachedSize = observedSizes.get(el)
    const w = cachedSize ? cachedSize.w : Math.round(el.offsetWidth)
    const h = cachedSize ? cachedSize.h : Math.round(el.offsetHeight)
    if (w < 16 || h < 12) continue

    const style = window.getComputedStyle(el)
    const rawRadius = parseFloat(style.borderTopLeftRadius) || 0
    const radius = Math.min(rawRadius, Math.min(w, h) / 2)
    plans.push({ el, preset, w, h, radius })
  }

  // Phase 2 (WRITE ONLY): mutate SVG defs, attributes, and CSS custom properties
  for (let i = 0; i < toUntrack.length; i++) {
    untrackElement(toUntrack[i])
  }
  for (let i = 0; i < plans.length; i++) {
    const { el, preset, w, h, radius } = plans[i]
    const prevId = trackedElements.get(el)
    const adaptivePrefix = adaptiveFilterPrefix(el)
    let nextId: string | null = null
    try {
      nextId = acquireFilter(preset, w, h, radius, adaptivePrefix)
      if (!nextId) continue
      if (adaptivePrefix) fitAdaptiveFilter(nextId, w, h)
    } catch {
      if (nextId) releaseFilterById(nextId)
      untrackElement(el)
      continue
    }

    if (prevId && prevId !== nextId) {
      releaseFilterById(prevId)
    }
    if (prevId === nextId) {
      releaseFilterById(nextId)
      continue
    }

    trackedElements.set(el, nextId)
    el.setAttribute('data-kyant-filter', nextId)
    el.style.setProperty('--kyant-lens-filter', buildBackdropFilterCss(nextId, KYANT_PRESETS[preset]))
  }
}

function untrackElement(el: HTMLElement) {
  const pendingTimer = resizeTimers.get(el)
  if (pendingTimer !== undefined) {
    window.clearTimeout(pendingTimer)
    resizeTimers.delete(el)
  }
  observedSizes.delete(el)
  dirtyElements.delete(el)
  const prevId = trackedElements.get(el)
  if (prevId) releaseFilterById(prevId)
  // Elements observed while hidden have an empty filter ID.
  trackedElements.delete(el)
  resizeObserver?.unobserve(el)
  el.removeAttribute('data-kyant-filter')
  el.style.removeProperty('--kyant-lens-filter')
}

function scheduleUpdate(el: HTMLElement) {
  dirtyElements.add(el)
  if (isDocumentHidden()) return
  if (rafHandle !== null) return
  rafHandle = window.requestAnimationFrame(() => {
    rafHandle = null
    flushDirtyElements()
  })
}

function onVisibilityChange() {
  if (isDocumentHidden()) return
  if (dirtyElements.size > 0 && rafHandle === null) {
    rafHandle = window.requestAnimationFrame(() => {
      rafHandle = null
      flushDirtyElements()
    })
  }
}

function scheduleDebouncedResize(el: HTMLElement) {
  // First-time filter assignment runs immediately on next frame; subsequent hover/layout resizes debounce cleanly
  if (!trackedElements.get(el)) {
    scheduleUpdate(el)
    return
  }
  const prev = resizeTimers.get(el)
  if (prev !== undefined) {
    window.clearTimeout(prev)
  }
  const timer = window.setTimeout(() => {
    resizeTimers.delete(el)
    scheduleUpdate(el)
  }, RESIZE_DEBOUNCE_MS)
  resizeTimers.set(el, timer)
}

function shouldIgnoreMutationTarget(node: Node | null): boolean {
  if (!(node instanceof Element)) return false
  return Boolean(node.closest(SKIP_MUTATION_SUBTREE))
}

function scanSubtree(root: ParentNode) {
  if (root instanceof HTMLElement) {
    if (shouldIgnoreMutationTarget(root)) return
    if (root.matches(OBSERVE_GLASS_SELECTOR)) {
      observeElement(root)
    }
  }
  const list = root.querySelectorAll<HTMLElement>(OBSERVE_GLASS_SELECTOR)
  for (let i = 0; i < list.length; i++) {
    observeElement(list[i])
  }
}

function observeElement(el: HTMLElement) {
  if (trackedElements.has(el)) {
    scheduleUpdate(el)
    return
  }
  trackedElements.set(el, '')
  resizeObserver?.observe(el)
  scheduleUpdate(el)
}

export function installKyantGlassEngine(): void {
  if (installed || typeof document === 'undefined') return
  installed = true

  document.documentElement.setAttribute('data-kyant-glass-engine', 'active')

  if (!supportsBackdropSvgFilter()) {
    document.documentElement.setAttribute('data-kyant-refract', 'css')
    return
  }

  document.documentElement.setAttribute('data-kyant-refract', 'svg')
  ensureSvgDefs()

  if (!visibilityListenerInstalled) {
    document.addEventListener('visibilitychange', onVisibilityChange)
    visibilityListenerInstalled = true
  }

  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver((entries) => {
      for (const entry of entries) {
        if (!(entry.target instanceof HTMLElement) || !trackedElements.has(entry.target)) continue
        const box = entry.borderBoxSize?.[0]
        if (box && box.inlineSize > 0 && box.blockSize > 0) {
          const w = Math.round(box.inlineSize)
          const h = Math.round(box.blockSize)
          observedSizes.set(entry.target, { w, h })
          const id = trackedElements.get(entry.target)
          if (id && adaptiveFilterPrefix(entry.target)) fitAdaptiveFilter(id, w, h)
        } else {
          observedSizes.delete(entry.target)
        }
        scheduleDebouncedResize(entry.target)
      }
    })
  }

  if (typeof MutationObserver !== 'undefined' && document.body) {
    mutationObserver = new MutationObserver((mutations) => {
      let addedGlass = false
      for (const m of mutations) {
        if (m.type === 'childList') {
          if (shouldIgnoreMutationTarget(m.target)) continue
          m.addedNodes.forEach((node) => {
            if (node instanceof HTMLElement) {
              const prevDirty = dirtyElements.size
              scanSubtree(node)
              if (dirtyElements.size > prevDirty) addedGlass = true
            }
          })
          m.removedNodes.forEach((node) => {
            if (node instanceof HTMLElement) {
              if (trackedElements.has(node)) untrackElement(node)
              if (node.childElementCount > 0) {
                node.querySelectorAll<HTMLElement>(OBSERVE_GLASS_SELECTOR + ', [data-kyant-filter]').forEach(el => {
                  if (trackedElements.has(el)) untrackElement(el)
                })
              }
            }
          })
        } else if (m.type === 'attributes' && m.target instanceof HTMLElement) {
          if (m.target.matches(OBSERVE_GLASS_SELECTOR)) {
            observeElement(m.target)
            addedGlass = true
          } else if (trackedElements.has(m.target)) {
            untrackElement(m.target)
          }
        }
      }
      // Attach refraction filters to newly mounted popovers/modals in the microtask
      // before first paint so they never flash a 1-frame CSS-fallback -> SVG jump.
      if (addedGlass && dirtyElements.size > 0) {
        flushDirtyElements()
      }
    })
    mutationObserver.observe(document.body, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: ['data-kyant-glass'],
    })
  }

  if (document.body) {
    scanSubtree(document.body)
  }
}

export function teardownKyantGlassEngine(): void {
  if (rafHandle !== null && typeof window !== 'undefined') {
    window.cancelAnimationFrame(rafHandle)
    rafHandle = null
  }
  if (visibilityListenerInstalled && typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', onVisibilityChange)
    visibilityListenerInstalled = false
  }
  dirtyElements.clear()
  mutationObserver?.disconnect()
  mutationObserver = null
  resizeObserver?.disconnect()
  resizeObserver = null
  for (const el of Array.from(trackedElements.keys())) {
    untrackElement(el)
  }
  trackedElements.clear()
  filterCache.clear()
  filterById.clear()
  scratchCanvas = null
  scratchCtx = null
  scratchW = 0
  scratchH = 0
  scratchImgG = null
  scratchImgR = null
  scratchImgB = null
  svgRoot?.remove()
  svgRoot = null
  defsContainer = null
  installed = false
  if (typeof document !== 'undefined') {
    document.documentElement.removeAttribute('data-kyant-glass-engine')
    document.documentElement.removeAttribute('data-kyant-refract')
  }
}
