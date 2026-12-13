/**
 * Unified SVG Step/Say Engine & Geometric Overlap Resolver for im 小明 Whiteboards.
 *
 * Solves five root causes of previous-page content bleeding onto later pages during playback:
 * 1. Combined `data-step="1-1" data-say="1"` on the same element (evaluated jointly so `data-say`
 *    never un-hides an element hidden by `data-step`).
 * 2. Range/list syntax on both `data-step` and `data-say` (`1-1`, `2–3`, `2~3`, `1,3`, `2+`).
 * 3. Overlapping `data-say` captions (e.g. shared bottom caption slot): hides superseded captions
 *    with `.st-off` instead of leaving them visible at `.st-said` opacity behind the new caption.
 * 4. Overlapping `data-step` layers (e.g. slide-style `<g data-step="1">`/`<g data-step="2">` or
 *    in-place state/text replacements missing `-1`): hides superseded earlier layers while preserving
 *    true cumulative diagrams, outer containers, arrows, and stroke-only/translucent focus halos.
 * 5. Unmarked base `<text>` overwritten in-place by a later step's `<text>`.
 */

export interface StepSegment {
  from: number
  to: number // Infinity for open-ended
}

export interface ParsedStepRule {
  segments: StepSegment[]
  /** True when every segment has a finite upper bound (element explicitly disappears after its window). */
  bounded: boolean
  /** Earliest step number in the rule. */
  minFrom: number
}

export interface StepElementEval {
  off: boolean
  said: boolean
  /** Active segment's start step (used to order earlier vs later layers during collision resolution). */
  appearStep: number | null
  hasStep: boolean
  hasSay: boolean
  isBounded: boolean
}

export interface SvgRect {
  x: number
  y: number
  w: number
  h: number
}

export type SvgRectReader = (el: Element) => SvgRect | null

const AUTO_OFF_ATTR = 'data-wb-auto-off'

const LEAF_GRAPHIC_SELECTOR = 'text, rect, circle, ellipse, polygon, path, polyline, line'

const MAX_RULE_CACHE_ENTRIES = 256
const stepRuleCache = new Map<string, ParsedStepRule | null>()

const INLINE_STYLE_PROP_RES: Record<string, RegExp> = {
  opacity: /(?:^|;)\s*opacity\s*:\s*([^;]+)/i,
  fill: /(?:^|;)\s*fill\s*:\s*([^;]+)/i,
  'fill-opacity': /(?:^|;)\s*fill-opacity\s*:\s*([^;]+)/i,
  stroke: /(?:^|;)\s*stroke\s*:\s*([^;]+)/i,
}

/**
 * Parses `data-step` / `data-say` values:
 * - `"2"` -> `[{ from: 2, to: Infinity }]` (bounded: false)
 * - `"2+"` / `"2-"` -> `[{ from: 2, to: Infinity }]` (bounded: false)
 * - `"2-2"` / `"2–3"` / `"2~3"` / `"2..3"` -> `[{ from: 2, to: 3 }]` (bounded: true)
 * - `"1, 3-4"` -> `[{ from: 1, to: 1 }, { from: 3, to: 4 }]` (bounded: true)
 */
export function parseStepRule(raw: string | null | undefined, allowZero = true): ParsedStepRule | null {
  if (!raw) return null
  const cacheKey = `${allowZero ? '1' : '0'}:${raw}`
  if (stepRuleCache.has(cacheKey)) {
    return stepRuleCache.get(cacheKey)!
  }

  const normalized = raw
    .trim()
    .replace(/[–—―−~～至到]+/g, '-')
    .replace(/\.\./g, '-')
    .replace(/[，、;；]+/g, ',')

  if (!normalized) {
    if (stepRuleCache.size >= MAX_RULE_CACHE_ENTRIES) stepRuleCache.clear()
    stepRuleCache.set(cacheKey, null)
    return null
  }

  const parts = normalized
    .split(',')
    .map((p) => p.trim())
    .filter(Boolean)
  if (!parts.length) {
    if (stepRuleCache.size >= MAX_RULE_CACHE_ENTRIES) stepRuleCache.clear()
    stepRuleCache.set(cacheKey, null)
    return null
  }

  const isMultiList = parts.length > 1
  const segments: StepSegment[] = []

  for (const part of parts) {
    // Explicit open-ended "2+" or "2-"
    const openMatch = /^(\d+)\s*(?:\+|-)$/.exec(part)
    if (openMatch) {
      const from = Number(openMatch[1])
      if (!Number.isFinite(from) || (!allowZero && from <= 0)) {
        if (stepRuleCache.size >= MAX_RULE_CACHE_ENTRIES) stepRuleCache.clear()
        stepRuleCache.set(cacheKey, null)
        return null
      }
      segments.push({ from, to: Infinity })
      continue
    }

    // Explicit range "2-3"
    const rangeMatch = /^(\d+)\s*-\s*(\d+)$/.exec(part)
    if (rangeMatch) {
      const a = Number(rangeMatch[1])
      const b = Number(rangeMatch[2])
      if (!Number.isFinite(a) || !Number.isFinite(b)) {
        if (stepRuleCache.size >= MAX_RULE_CACHE_ENTRIES) stepRuleCache.clear()
        stepRuleCache.set(cacheKey, null)
        return null
      }
      const from = Math.min(a, b)
      const to = Math.max(a, b)
      if (!allowZero && from <= 0) {
        if (stepRuleCache.size >= MAX_RULE_CACHE_ENTRIES) stepRuleCache.clear()
        stepRuleCache.set(cacheKey, null)
        return null
      }
      segments.push({ from, to })
      continue
    }

    // Single integer "2"
    const singleMatch = /^(\d+)$/.exec(part)
    if (singleMatch) {
      const n = Number(singleMatch[1])
      if (!Number.isFinite(n) || (!allowZero && n <= 0)) {
        if (stepRuleCache.size >= MAX_RULE_CACHE_ENTRIES) stepRuleCache.clear()
        stepRuleCache.set(cacheKey, null)
        return null
      }
      // In a comma-separated list like "1,3", bare items mean exact steps [1,1] and [3,3].
      // As a standalone value like data-step="2", it means from step 2 onwards [2, Infinity].
      segments.push({ from: n, to: isMultiList ? n : Infinity })
      continue
    }

    if (stepRuleCache.size >= MAX_RULE_CACHE_ENTRIES) stepRuleCache.clear()
    stepRuleCache.set(cacheKey, null)
    return null
  }

  if (!segments.length) {
    if (stepRuleCache.size >= MAX_RULE_CACHE_ENTRIES) stepRuleCache.clear()
    stepRuleCache.set(cacheKey, null)
    return null
  }
  segments.sort((a, b) => a.from - b.from || a.to - b.to)
  const bounded = segments.every((s) => Number.isFinite(s.to))
  const minFrom = segments[0].from
  const result: ParsedStepRule = { segments, bounded, minFrom }
  if (stepRuleCache.size >= MAX_RULE_CACHE_ENTRIES) stepRuleCache.clear()
  stepRuleCache.set(cacheKey, result)
  return result
}

function matchActiveSegment(rule: ParsedStepRule, step: number): StepSegment | null {
  let matched: StepSegment | null = null
  for (const seg of rule.segments) {
    if (step >= seg.from && step <= seg.to) {
      matched = seg
    }
  }
  return matched
}

/**
 * Evaluates combined `data-step` and `data-say` rules for a single SVG element at `step`.
 * Guarantees `data-say` can never un-hide an element whose `data-step` range is inactive.
 */
export function evalStepElementState(
  stepAttr: string | null | undefined,
  sayAttr: string | null | undefined,
  step: number,
): StepElementEval {
  const stepRule = parseStepRule(stepAttr, true)
  const sayRule = parseStepRule(sayAttr, false)

  const hasStep = stepRule !== null
  const hasSay = sayRule !== null

  if (!hasStep && !hasSay) {
    return {
      off: false,
      said: false,
      appearStep: null,
      hasStep: false,
      hasSay: false,
      isBounded: false,
    }
  }

  const activeStepSeg = stepRule ? matchActiveSegment(stepRule, step) : null
  const activeSaySeg = sayRule ? matchActiveSegment(sayRule, step) : null

  const stepOff = hasStep && activeStepSeg === null
  const sayOff = hasSay && activeSaySeg === null
  const off = stepOff || sayOff

  // Dim past `data-say` ONLY when visible and the matched `data-say` segment is open-ended
  // (e.g. `data-say="2"` viewed at step 3+). Bounded ranges like `data-say="2-2"` hide on step 3.
  const said =
    !off &&
    hasSay &&
    activeSaySeg !== null &&
    !Number.isFinite(activeSaySeg.to) &&
    step > activeSaySeg.from

  let appearStep: number | null = null
  if (activeStepSeg && activeSaySeg) {
    appearStep = Math.max(activeStepSeg.from, activeSaySeg.from)
  } else if (activeStepSeg) {
    appearStep = activeStepSeg.from
  } else if (activeSaySeg) {
    appearStep = activeSaySeg.from
  }

  return {
    off,
    said,
    appearStep,
    hasStep,
    hasSay,
    isBounded: Boolean(stepRule?.bounded || sayRule?.bounded),
  }
}

/**
 * Stamps `.st-off` / `.st-said` classes directly onto sanitized SVG opening tags for the
 * active step BEFORE mounting via `v-html`, eliminating single-frame / streaming flashes.
 */
export function stampSvgStepClasses(svgHtml: string, step: number): string {
  if (!svgHtml || !/\bdata-(?:step|say)=/.test(svgHtml)) return svgHtml
  return svgHtml.replace(
    /<([a-zA-Z][a-zA-Z0-9:-]*)\b([^>]*?)(\s*\/?)>/g,
    (full, tag: string, attrs: string, selfClose: string) => {
      if (!/\bdata-(?:step|say)=/.test(attrs)) return full

      const stepMatch = /\bdata-step\s*=\s*(?:"([^"]*)"|'([^']*)')/.exec(attrs)
      const sayMatch = /\bdata-say\s*=\s*(?:"([^"]*)"|'([^']*)')/.exec(attrs)
      const stepRaw = stepMatch ? (stepMatch[1] ?? stepMatch[2] ?? '') : null
      const sayRaw = sayMatch ? (sayMatch[1] ?? sayMatch[2] ?? '') : null

      const state = evalStepElementState(stepRaw, sayRaw, step)

      const classRe = /\bclass\s*=\s*(?:"([^"]*)"|'([^']*)')/
      const existingClassMatch = classRe.exec(attrs)
      const tokens = (existingClassMatch ? (existingClassMatch[1] ?? existingClassMatch[2] ?? '') : '')
        .split(/\s+/)
        .filter((c) => c && c !== 'st-off' && c !== 'st-said')
      if (state.off) tokens.push('st-off')
      else if (state.said) tokens.push('st-said')

      let nextAttrs = attrs
      if (existingClassMatch) {
        nextAttrs = tokens.length
          ? attrs.replace(classRe, `class="${tokens.join(' ')}"`)
          : attrs.replace(/\s*\bclass\s*=\s*(?:"[^"]*"|'[^']*')/, '')
      } else if (tokens.length) {
        nextAttrs = `${attrs} class="${tokens.join(' ')}"`
      }
      return `<${tag}${nextAttrs}${selfClose}>`
    },
  )
}

function rectArea(r: SvgRect): number {
  return Math.max(0, r.w) * Math.max(0, r.h)
}

function intersectRects(a: SvgRect, b: SvgRect): { w: number; h: number; area: number } {
  const x1 = Math.max(a.x, b.x)
  const y1 = Math.max(a.y, b.y)
  const x2 = Math.min(a.x + a.w, b.x + b.w)
  const y2 = Math.min(a.y + a.h, b.y + b.h)
  const w = Math.max(0, x2 - x1)
  const h = Math.max(0, y2 - y1)
  return { w, h, area: w * h }
}

function unionRects(rects: SvgRect[]): SvgRect | null {
  if (!rects.length) return null
  let minX = Infinity
  let minY = Infinity
  let maxX = -Infinity
  let maxY = -Infinity
  for (const r of rects) {
    if (r.w <= 0 || r.h <= 0) continue
    if (r.x < minX) minX = r.x
    if (r.y < minY) minY = r.y
    if (r.x + r.w > maxX) maxX = r.x + r.w
    if (r.y + r.h > maxY) maxY = r.y + r.h
  }
  if (!Number.isFinite(minX) || maxX <= minX || maxY <= minY) return null
  return { x: minX, y: minY, w: maxX - minX, h: maxY - minY }
}

function defaultReadSvgRect(el: Element, svg: SVGSVGElement | null): SvgRect | null {
  if (typeof el.getBoundingClientRect === 'function') {
    const cr = el.getBoundingClientRect()
    if (Number.isFinite(cr.width) && Number.isFinite(cr.height) && cr.width > 0.5 && cr.height > 0.5) {
      return { x: cr.left, y: cr.top, w: cr.width, h: cr.height }
    }
  }

  const gfx = el as unknown as {
    getBBox?: () => { x: number; y: number; width: number; height: number }
    getCTM?: () => DOMMatrix | null
  }
  if (typeof gfx.getBBox === 'function') {
    try {
      const bb = gfx.getBBox()
      if (!Number.isFinite(bb.width) || !Number.isFinite(bb.height) || bb.width <= 0.5 || bb.height <= 0.5) {
        return null
      }
      if (svg && typeof gfx.getCTM === 'function' && typeof svg.getCTM === 'function') {
        const elCtm = gfx.getCTM()
        const svgCtm = svg.getCTM()
        if (elCtm && svgCtm && typeof svgCtm.inverse === 'function') {
          try {
            const rel = svgCtm.inverse().multiply(elCtm)
            const pts = [
              { x: bb.x, y: bb.y },
              { x: bb.x + bb.width, y: bb.y },
              { x: bb.x, y: bb.y + bb.height },
              { x: bb.x + bb.width, y: bb.y + bb.height },
            ].map((p) => ({
              x: rel.a * p.x + rel.c * p.y + rel.e,
              y: rel.b * p.x + rel.d * p.y + rel.f,
            }))
            const xs = pts.map((p) => p.x)
            const ys = pts.map((p) => p.y)
            const minX = Math.min(...xs)
            const maxX = Math.max(...xs)
            const minY = Math.min(...ys)
            const maxY = Math.max(...ys)
            return { x: minX, y: minY, w: maxX - minX, h: maxY - minY }
          } catch {
            // Fall back to local bbox
          }
        }
      }
      return { x: bb.x, y: bb.y, w: bb.width, h: bb.height }
    } catch {
      return null
    }
  }
  return null
}

function readInlineStyleProp(el: Element, prop: string): string {
  const raw = el.getAttribute('style')
  if (!raw) return ''
  let re = INLINE_STYLE_PROP_RES[prop]
  if (!re) {
    re = new RegExp(`(?:^|;)\\s*${prop}\\s*:\\s*([^;]+)`, 'i')
    INLINE_STYLE_PROP_RES[prop] = re
  }
  const m = re.exec(raw)
  return m ? m[1].trim() : ''
}

function parseColorAlpha(color: string): number {
  const c = color.trim().toLowerCase()
  if (!c || c === 'none' || c === 'transparent') return 0
  const rgba = /^rgba?\(\s*[\d.]+[\s,]+[\d.]+[\s,]+[\d.]+(?:\s*[,/]\s*([\d.]+%?))?\s*\)$/.exec(c)
  if (rgba && rgba[1] != null) {
    return rgba[1].endsWith('%') ? parseFloat(rgba[1]) / 100 : parseFloat(rgba[1])
  }
  const hex8 = /^#([0-9a-f]{8})$/.exec(c)
  if (hex8) return parseInt(hex8[1].slice(6, 8), 16) / 255
  const hex4 = /^#([0-9a-f]{4})$/.exec(c)
  if (hex4) return parseInt(hex4[1][3] + hex4[1][3], 16) / 255
  return 1
}

function readEffectiveOpacity(el: Element): number {
  let op = 1
  const attr = el.getAttribute('opacity')
  if (attr != null && attr !== '') {
    const n = parseFloat(attr)
    if (Number.isFinite(n)) op *= n
  }
  const styleOp = readInlineStyleProp(el, 'opacity')
  if (styleOp) {
    const n = parseFloat(styleOp)
    if (Number.isFinite(n)) op *= n
  }
  return op
}

function readEffectiveFillAlpha(el: Element, fillAlphaCache?: WeakMap<Element, number>): number {
  if (fillAlphaCache?.has(el)) return fillAlphaCache.get(el)!
  const tag = el.tagName.toLowerCase()
  if (tag === 'line' || tag === 'polyline') {
    fillAlphaCache?.set(el, 0)
    return 0
  }

  let fillVal = readInlineStyleProp(el, 'fill') || (el.getAttribute('fill') || '').trim()
  if (!fillVal && typeof window !== 'undefined' && typeof window.getComputedStyle === 'function') {
    try {
      fillVal = window.getComputedStyle(el).fill || ''
    } catch {
      // ignore
    }
  }
  const lowered = fillVal.trim().toLowerCase()
  if (lowered === 'none' || lowered === 'transparent') {
    fillAlphaCache?.set(el, 0)
    return 0
  }

  let alpha = lowered ? parseColorAlpha(lowered) : 1
  const foAttr = el.getAttribute('fill-opacity')
  const foStyle = readInlineStyleProp(el, 'fill-opacity')
  const foRaw = foStyle || foAttr || ''
  if (foRaw) {
    const n = parseFloat(foRaw)
    if (Number.isFinite(n)) alpha *= n
  }
  const result = alpha * readEffectiveOpacity(el)
  fillAlphaCache?.set(el, result)
  return result
}

function isInvisiblePrimitive(
  el: Element,
  fillAlphaCache?: WeakMap<Element, number>,
  invisibleCache?: WeakMap<Element, boolean>,
): boolean {
  if (invisibleCache?.has(el)) return invisibleCache.get(el)!
  const tag = el.tagName.toLowerCase()
  let result = true
  if (tag === 'text') {
    result = !((el.textContent || '').trim())
  } else if (readEffectiveOpacity(el) <= 0.01) {
    result = true
  } else if (readEffectiveFillAlpha(el, fillAlphaCache) > 0.01) {
    result = false
  } else {
    const strokeVal = (readInlineStyleProp(el, 'stroke') || el.getAttribute('stroke') || '').trim().toLowerCase()
    if (strokeVal && strokeVal !== 'none' && strokeVal !== 'transparent') {
      result = false
    } else if (typeof window !== 'undefined' && typeof window.getComputedStyle === 'function') {
      try {
        const cs = window.getComputedStyle(el)
        if (cs.stroke && cs.stroke !== 'none' && cs.stroke !== 'transparent') result = false
      } catch {
        // ignore
      }
    }
  }
  invisibleCache?.set(el, result)
  return result
}

function isHiddenInDom(el: Element, stopAt: Element, autoHidden?: Set<Element>): boolean {
  let cur: Element | null = el
  while (cur && cur !== stopAt) {
    if (autoHidden?.has(cur) || cur.classList.contains('st-off')) return true
    cur = cur.parentElement
  }
  return false
}

function isInsideNestedSay(el: Element, owner: Element): boolean {
  let cur: Element | null = el.parentElement
  while (cur && cur !== owner) {
    if (cur.hasAttribute('data-say')) return true
    cur = cur.parentElement
  }
  return false
}

interface StepReadCaches {
  rectCache: WeakMap<Element, SvgRect | null>
  fillAlphaCache: WeakMap<Element, number>
  invisibleCache: WeakMap<Element, boolean>
  primitivesWithSay: WeakMap<Element, Element[]>
  primitivesNoSay: WeakMap<Element, Element[]>
  textsWithSay: WeakMap<Element, Element[]>
  textsNoSay: WeakMap<Element, Element[]>
  autoHidden: Set<Element>
}

function getBaseTextLeaves(
  owner: Element,
  stopAt: Element,
  excludeNestedSay: boolean,
  caches: StepReadCaches,
): Element[] {
  const store = excludeNestedSay ? caches.textsNoSay : caches.textsWithSay
  const hit = store.get(owner)
  if (hit) return hit
  const out: Element[] = []
  const candidates =
    owner.tagName.toLowerCase() === 'text'
      ? [owner]
      : Array.from(owner.querySelectorAll('text'))
  for (const t of candidates) {
    if (!(t.textContent || '').trim()) continue
    if (isHiddenInDom(t, stopAt)) continue
    if (excludeNestedSay && t !== owner && isInsideNestedSay(t, owner)) continue
    out.push(t)
  }
  store.set(owner, out)
  return out
}

function collectVisibleTextLeaves(
  owner: Element,
  stopAt: Element,
  excludeNestedSay: boolean,
  caches: StepReadCaches,
): Element[] {
  const base = getBaseTextLeaves(owner, stopAt, excludeNestedSay, caches)
  if (caches.autoHidden.size === 0) return base
  const out: Element[] = []
  for (let i = 0; i < base.length; i++) {
    if (!isHiddenInDom(base[i], stopAt, caches.autoHidden)) out.push(base[i])
  }
  return out
}

function getBaseOwnPrimitives(
  owner: Element,
  stopAt: Element,
  excludeNestedSay: boolean,
  caches: StepReadCaches,
): Element[] {
  const store = excludeNestedSay ? caches.primitivesNoSay : caches.primitivesWithSay
  const hit = store.get(owner)
  if (hit) return hit
  const tag = owner.tagName.toLowerCase()
  const candidates =
    tag === 'text' ||
    tag === 'rect' ||
    tag === 'circle' ||
    tag === 'ellipse' ||
    tag === 'polygon' ||
    tag === 'path' ||
    tag === 'polyline' ||
    tag === 'line'
      ? [owner]
      : Array.from(owner.querySelectorAll(LEAF_GRAPHIC_SELECTOR))

  const out: Element[] = []
  for (const el of candidates) {
    if (isHiddenInDom(el, stopAt)) continue
    if (excludeNestedSay && el !== owner && isInsideNestedSay(el, owner)) continue
    if (isInvisiblePrimitive(el, caches.fillAlphaCache, caches.invisibleCache)) continue
    out.push(el)
  }
  store.set(owner, out)
  return out
}

function collectVisibleOwnPrimitives(
  owner: Element,
  stopAt: Element,
  excludeNestedSay: boolean,
  caches: StepReadCaches,
): Element[] {
  const base = getBaseOwnPrimitives(owner, stopAt, excludeNestedSay, caches)
  if (caches.autoHidden.size === 0) return base
  const out: Element[] = []
  for (let i = 0; i < base.length; i++) {
    if (!isHiddenInDom(base[i], stopAt, caches.autoHidden)) out.push(base[i])
  }
  return out
}

function getVisibleOwnRect(
  owner: Element,
  stopAt: Element,
  excludeNestedSay: boolean,
  readRect: SvgRectReader,
  caches: StepReadCaches,
): SvgRect | null {
  const primitives = collectVisibleOwnPrimitives(owner, stopAt, excludeNestedSay, caches)
  if (!primitives.length) return readRect(owner)
  const rects: SvgRect[] = []
  for (const p of primitives) {
    const r = readRect(p)
    if (r) rects.push(r)
  }
  return unionRects(rects) || readRect(owner)
}

function collectVisibleFilledShapes(
  owner: Element,
  stopAt: Element,
  excludeNestedSay: boolean,
  caches: StepReadCaches,
): Element[] {
  const primitives = collectVisibleOwnPrimitives(owner, stopAt, excludeNestedSay, caches)
  const out: Element[] = []
  for (const p of primitives) {
    const tag = p.tagName.toLowerCase()
    if (tag === 'text' || tag === 'line' || tag === 'polyline') continue
    if (readEffectiveFillAlpha(p, caches.fillAlphaCache) >= 0.35) out.push(p)
  }
  return out
}

function isStrictlyInsetPanel(inner: SvgRect, outer: SvgRect): boolean {
  const padLeft = inner.x - outer.x
  const padRight = outer.x + outer.w - (inner.x + inner.w)
  const padTop = inner.y - outer.y
  const padBottom = outer.y + outer.h - (inner.y + inner.h)
  return padLeft >= 6 && padRight >= 6 && padTop >= 18 && padBottom >= 6
}

function getDomDepth(el: Element, root: Element): number {
  let d = 0
  let cur: Element | null = el
  while (cur && cur !== root) {
    d++
    cur = cur.parentElement
  }
  return d
}

interface StepEntry {
  el: Element
  state: StepElementEval
  depth: number
}

function markAutoHidden(el: Element) {
  el.classList.add('st-off')
  el.classList.remove('st-said')
  el.setAttribute(AUTO_OFF_ATTR, '1')
}

function hasTextOverlap(a: SvgRect, b: SvgRect, ratioThreshold = 0.15): boolean {
  const inter = intersectRects(a, b)
  if (inter.w <= 2.5 || inter.h <= 2.5) return false
  const minArea = Math.min(rectArea(a), rectArea(b))
  if (minArea <= 0) return false
  return inter.area / minArea >= ratioThreshold
}

export interface ApplyStepOptions {
  /** Optional custom bounding-box reader (used by unit tests without browser layout). */
  readRect?: SvgRectReader
}

/**
 * Applies step visibility classes (`.st-off` / `.st-said`) to a mounted SVG stage container
 * and automatically hides earlier-page elements that spatially collide with active/later-page
 * content (shared caption slots, full-page slides, and in-place text/state replacements).
 *
 * Returns `true` if SVG geometry was measurable (or no collision check was needed),
 * or `false` if step >= 2 and layout rects were unavailable (caller can retry on rAF).
 */
export function applySvgStepState(
  root: HTMLElement | null,
  step: number,
  options?: ApplyStepOptions,
): boolean {
  if (!root) return true
  const svg = root.querySelector('svg') as SVGSVGElement | null
  if (!svg) return true

  // === PHASE 1 (WRITE): reset previous auto-off & stamp explicit step/say classes ===
  svg.querySelectorAll(`[${AUTO_OFF_ATTR}="1"]`).forEach((el) => {
    el.removeAttribute(AUTO_OFF_ATTR)
    if (!el.hasAttribute('data-step') && !el.hasAttribute('data-say')) {
      el.classList.remove('st-off')
    }
  })

  const entries: StepEntry[] = []
  svg.querySelectorAll('[data-step], [data-say]').forEach((el) => {
    const state = evalStepElementState(
      el.getAttribute('data-step'),
      el.getAttribute('data-say'),
      step,
    )
    el.classList.toggle('st-off', state.off)
    el.classList.toggle('st-said', state.said)
    entries.push({ el, state, depth: getDomDepth(el, svg) })
  })

  if (!entries.length || step <= 1) return true

  // === PHASE 2 (BATCHED READ + IN-MEMORY COLLISION RESOLUTION — ZERO DOM WRITES) ===
  const readRect: SvgRectReader =
    options?.readRect || ((el: Element) => defaultReadSvgRect(el, svg))

  const visibleEntries = entries.filter(
    (e) => !e.state.off && !isHiddenInDom(e.el, svg) && e.state.appearStep !== null,
  )
  if (!visibleEntries.length) return true

  let measuredAny = false
  const caches: StepReadCaches = {
    rectCache: new WeakMap<Element, SvgRect | null>(),
    fillAlphaCache: new WeakMap<Element, number>(),
    invisibleCache: new WeakMap<Element, boolean>(),
    primitivesWithSay: new WeakMap<Element, Element[]>(),
    primitivesNoSay: new WeakMap<Element, Element[]>(),
    textsWithSay: new WeakMap<Element, Element[]>(),
    textsNoSay: new WeakMap<Element, Element[]>(),
    autoHidden: new Set<Element>(),
  }
  const { autoHidden } = caches

  const cachedReadRect: SvgRectReader = (el) => {
    if (caches.rectCache.has(el)) return caches.rectCache.get(el) || null
    const r = readRect(el)
    if (r) measuredAny = true
    caches.rectCache.set(el, r)
    return r
  }

  // Probe at least one visible element to detect unlaid-out SVGs (e.g. offscreen content-visibility).
  for (const e of visibleEntries) {
    if (getVisibleOwnRect(e.el, svg, false, cachedReadRect, caches)) break
  }
  if (!measuredAny) return false

  // 2. Rule A: Resolve overlapping [data-say] captions first (newest/deepest wins).
  const sayEntries = visibleEntries
    .filter((e) => e.state.hasSay)
    .sort((a, b) => (b.state.appearStep! - a.state.appearStep!) || (b.depth - a.depth))

  for (let i = 0; i < sayEntries.length; i++) {
    const later = sayEntries[i]
    if (isHiddenInDom(later.el, svg, autoHidden)) continue
    const laterRect = getVisibleOwnRect(later.el, svg, false, cachedReadRect, caches)
    if (!laterRect) continue

    for (let j = i + 1; j < sayEntries.length; j++) {
      const earlier = sayEntries[j]
      if (earlier.state.appearStep! >= later.state.appearStep!) continue
      if (isHiddenInDom(earlier.el, svg, autoHidden)) continue
      if (earlier.el.contains(later.el) || later.el.contains(earlier.el)) continue

      const earlierRect = getVisibleOwnRect(earlier.el, svg, false, cachedReadRect, caches)
      if (!earlierRect) continue

      const inter = intersectRects(earlierRect, laterRect)
      const minArea = Math.min(rectArea(earlierRect), rectArea(laterRect))
      if (inter.w > 2 && inter.h > 2 && minArea > 0 && inter.area / minArea >= 0.08) {
        autoHidden.add(earlier.el)
      }
    }
  }

  // 3. Rule B: Resolve overlapping [data-step] / [data-say] layers (newest first, deepest first).
  const layerEntries = visibleEntries
    .filter((e) => !isHiddenInDom(e.el, svg, autoHidden))
    .sort((a, b) => (b.state.appearStep! - a.state.appearStep!) || (b.depth - a.depth))

  for (let i = 0; i < layerEntries.length; i++) {
    const later = layerEntries[i]
    if (isHiddenInDom(later.el, svg, autoHidden)) continue

    const laterExcludeSay = !later.state.hasSay
    const laterTexts = collectVisibleTextLeaves(later.el, svg, laterExcludeSay, caches)
    const laterHasText = laterTexts.length > 0
    const laterFilledRects = collectVisibleFilledShapes(later.el, svg, laterExcludeSay, caches)
      .map((s) => cachedReadRect(s))
      .filter((r): r is SvgRect => r !== null)
    const laterHasFill = laterFilledRects.length > 0

    if (!laterHasText && (!laterHasFill || later.state.isBounded)) continue

    const laterRect = getVisibleOwnRect(later.el, svg, laterExcludeSay, cachedReadRect, caches)
    const laterTextRects = laterTexts
      .map((t) => ({ el: t, rect: cachedReadRect(t) }))
      .filter((x): x is { el: Element; rect: SvgRect } => x.rect !== null)

    for (let j = i + 1; j < layerEntries.length; j++) {
      const earlier = layerEntries[j]
      if (earlier.state.appearStep! >= later.state.appearStep!) continue
      if (isHiddenInDom(earlier.el, svg, autoHidden)) continue
      if (earlier.el.contains(later.el) || later.el.contains(earlier.el)) continue

      const earlierExcludeSay = !earlier.state.hasSay
      const earlierRect = getVisibleOwnRect(earlier.el, svg, earlierExcludeSay, cachedReadRect, caches)
      const earlierTexts = collectVisibleTextLeaves(earlier.el, svg, earlierExcludeSay, caches)

      if (earlierTexts.length > 0 && (laterTextRects.length > 0 || (laterHasFill && !later.state.isBounded))) {
        const collidedEarlierTexts: Element[] = []
        for (const et of earlierTexts) {
          const er = cachedReadRect(et)
          if (!er) continue
          const hitsText = laterTextRects.some((lt) => hasTextOverlap(er, lt.rect, 0.15))
          const hitsOpaqueFill =
            !later.state.isBounded &&
            laterFilledRects.some((fr) => {
              const inter = intersectRects(er, fr)
              const erArea = rectArea(er)
              return inter.w > 2.5 && inter.h > 2.5 && erArea > 0 && inter.area / erArea >= 0.45
            })
          if (hitsText || hitsOpaqueFill) {
            collidedEarlierTexts.push(et)
          }
        }

        if (collidedEarlierTexts.length > 0) {
          const containerOverlapRatio =
            earlierRect && laterRect && rectArea(earlierRect) > 0
              ? intersectRects(earlierRect, laterRect).area / rectArea(earlierRect)
              : 0
          const textCollisionRatio = collidedEarlierTexts.length / earlierTexts.length

          if (
            earlier.el.tagName.toLowerCase() === 'text' ||
            containerOverlapRatio >= 0.35 ||
            textCollisionRatio >= 0.5
          ) {
            autoHidden.add(earlier.el)
          } else {
            for (const ct of collidedEarlierTexts) {
              autoHidden.add(ct)
            }
          }
          continue
        }
      }

      if (laterHasFill && !later.state.isBounded) {
        const earlierFilledRects = collectVisibleFilledShapes(earlier.el, svg, earlierExcludeSay, caches)
          .map((s) => cachedReadRect(s))
          .filter((r): r is SvgRect => r !== null)

        if (earlierFilledRects.length > 0) {
          let replacedCount = 0
          for (const er of earlierFilledRects) {
            const areaA = rectArea(er)
            if (areaA <= 0) continue
            const matched = laterFilledRects.some((lr) => {
              const areaB = rectArea(lr)
              if (areaB <= 0) return false
              if (earlierTexts.length > 0 && isStrictlyInsetPanel(lr, er)) return false
              const inter = intersectRects(er, lr)
              return inter.area / areaA >= 0.6 && inter.area / areaB >= 0.6
            })
            if (matched) replacedCount++
          }
          if (replacedCount > 0 && replacedCount / earlierFilledRects.length >= 0.5) {
            autoHidden.add(earlier.el)
          }
        }
      }
    }
  }

  // 4. Rule C: Hide unmarked base <text> leaves directly overwritten by a later step's visible <text>.
  const activeStepTextRects: SvgRect[] = []
  for (const e of visibleEntries) {
    if (e.state.appearStep! < 2) continue
    if (isHiddenInDom(e.el, svg, autoHidden)) continue
    const leaves = collectVisibleTextLeaves(e.el, svg, false, caches)
    for (const t of leaves) {
      const r = cachedReadRect(t)
      if (r) activeStepTextRects.push(r)
    }
  }

  if (activeStepTextRects.length > 0) {
    svg.querySelectorAll('text').forEach((t) => {
      if (!(t.textContent || '').trim()) return
      if (t.closest('[data-step], [data-say]')) return
      if (isHiddenInDom(t, svg, autoHidden)) return
      const tr = cachedReadRect(t)
      if (!tr) return
      if (activeStepTextRects.some((sr) => hasTextOverlap(tr, sr, 0.18))) {
        autoHidden.add(t)
      }
    })
  }

  // === PHASE 3 (BATCHED WRITE): apply all auto-hidden marks in one DOM commit ===
  for (const el of autoHidden) {
    markAutoHidden(el)
  }

  return true
}
