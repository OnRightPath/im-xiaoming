/**
 * SVG Displacement Filter Cache, 4-way symmetric PNG encoder, and Chromium Blink feature detection.
 */

import { clampByte, gradSdRoundedRect, quantize, sdFast } from './kyantGlassMath'
import { KYANT_PRESETS, type KyantGlassPreset, type KyantLensSpec } from './kyantGlassPresets'

const SVG_NS = 'http://www.w3.org/2000/svg'
const DEFS_SVG_ID = 'kyant-glass-defs-svg'
const MAX_CACHE_ENTRIES = 64
// Smooth quarter-circle meniscus maps upscale seamlessly via GPU bilinear filtering
const MAX_MAP_DIM = 128
const IS_LITTLE_ENDIAN = new Uint8Array(new Uint32Array([1]).buffer)[0] === 1
const NEUTRAL_RGBA32 = IS_LITTLE_ENDIAN ? 0xff808080 : 0x808080ff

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
// SVG Defs Container, Scratch Canvas, and Ref-Counted Filter LRU Cache
// ============================================================================

interface CachedFilter {
  id: string
  el: SVGFilterElement
  refCount: number
  lastUsed: number
  fitW: number
  fitH: number
}

const filterCache = new Map<string, CachedFilter>()
const filterById = new Map<string, CachedFilter>()
let defsContainer: SVGDefsElement | null = null
let svgRoot: SVGSVGElement | null = null
let filterSeq = 0
let useTick = 0

let scratchCanvas: HTMLCanvasElement | null = null
let scratchCtx: CanvasRenderingContext2D | null = null
let scratchW = 0
let scratchH = 0
let scratchImgG: ImageData | null = null
let scratchImgR: ImageData | null = null
let scratchImgB: ImageData | null = null

export function ensureSvgDefs(): SVGDefsElement | null {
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

export function buildBackdropFilterCss(filterId: string, spec: KyantLensSpec): string {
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

export function acquireFilter(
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
  const entry: CachedFilter = { id, el, refCount: 1, lastUsed: ++useTick, fitW: qW, fitH: qH }
  filterCache.set(key, entry)
  filterById.set(id, entry)
  evictUnusedFiltersIfNeeded()
  return id
}

// Stretch the existing displacement maps during the motion. Recompute the exact
// lens profile only after the resize settles, keeping the filter edge on the rim.
export function fitAdaptiveFilter(id: string, w: number, h: number): void {
  const entry = filterById.get(id)
  if (!entry || (entry.fitW === w && entry.fitH === h)) return
  entry.fitW = w
  entry.fitH = h
  const filter = entry.el
  for (const node of [filter, ...filter.querySelectorAll('feImage')]) {
    node.setAttribute('width', String(w))
    node.setAttribute('height', String(h))
  }
}

export function releaseFilterById(id: string): void {
  const entry = filterById.get(id)
  if (entry) {
    entry.refCount = Math.max(0, entry.refCount - 1)
  }
}

export function resetFilterEngine(): void {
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
}
