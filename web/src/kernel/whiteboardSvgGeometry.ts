/**
 * SVG bounding-box measurement, style/opacity inspection, and DOM visibility helpers
 * for the Whiteboard SVG overlap resolver.
 */

export interface SvgRect {
  x: number
  y: number
  w: number
  h: number
}

export type SvgRectReader = (el: Element) => SvgRect | null

export const AUTO_OFF_ATTR = 'data-wb-auto-off'

const LEAF_GRAPHIC_SELECTOR = 'text, rect, circle, ellipse, polygon, path, polyline, line'

const INLINE_STYLE_PROP_RES: Record<string, RegExp> = {
  opacity: /(?:^|;)\s*opacity\s*:\s*([^;]+)/i,
  fill: /(?:^|;)\s*fill\s*:\s*([^;]+)/i,
  'fill-opacity': /(?:^|;)\s*fill-opacity\s*:\s*([^;]+)/i,
  stroke: /(?:^|;)\s*stroke\s*:\s*([^;]+)/i,
}

export interface StepReadCaches {
  rectCache: WeakMap<Element, SvgRect | null>
  fillAlphaCache: WeakMap<Element, number>
  invisibleCache: WeakMap<Element, boolean>
  primitivesWithSay: WeakMap<Element, Element[]>
  primitivesNoSay: WeakMap<Element, Element[]>
  textsWithSay: WeakMap<Element, Element[]>
  textsNoSay: WeakMap<Element, Element[]>
  autoHidden: Set<Element>
}

interface SvgBBoxCapable extends Element {
  getBBox: () => { x: number; y: number; width: number; height: number }
  getCTM?: () => DOMMatrix | null
}

function isSvgBBoxCapable(el: Element): el is SvgBBoxCapable {
  return 'getBBox' in el && typeof (el as Partial<SvgBBoxCapable>).getBBox === 'function'
}

export function rectArea(r: SvgRect): number {
  return Math.max(0, r.w) * Math.max(0, r.h)
}

export function intersectRects(a: SvgRect, b: SvgRect): { w: number; h: number; area: number } {
  const x1 = Math.max(a.x, b.x)
  const y1 = Math.max(a.y, b.y)
  const x2 = Math.min(a.x + a.w, b.x + b.w)
  const y2 = Math.min(a.y + a.h, b.y + b.h)
  const w = Math.max(0, x2 - x1)
  const h = Math.max(0, y2 - y1)
  return { w, h, area: w * h }
}

export function unionRects(rects: SvgRect[]): SvgRect | null {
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

export function defaultReadSvgRect(el: Element, svg: SVGSVGElement | null): SvgRect | null {
  if (typeof el.getBoundingClientRect === 'function') {
    const cr = el.getBoundingClientRect()
    if (Number.isFinite(cr.width) && Number.isFinite(cr.height) && cr.width > 0.5 && cr.height > 0.5) {
      return { x: cr.left, y: cr.top, w: cr.width, h: cr.height }
    }
  }

  if (isSvgBBoxCapable(el)) {
    try {
      const bb = el.getBBox()
      if (!Number.isFinite(bb.width) || !Number.isFinite(bb.height) || bb.width <= 0.5 || bb.height <= 0.5) {
        return null
      }
      if (svg && typeof el.getCTM === 'function' && typeof svg.getCTM === 'function') {
        const elCtm = el.getCTM()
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

export function readEffectiveFillAlpha(el: Element, fillAlphaCache?: WeakMap<Element, number>): number {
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

export function isHiddenInDom(el: Element, stopAt: Element, autoHidden?: Set<Element>): boolean {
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

export function collectVisibleTextLeaves(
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

export function getVisibleOwnRect(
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

export function collectVisibleFilledShapes(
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

export function isStrictlyInsetPanel(inner: SvgRect, outer: SvgRect): boolean {
  const padLeft = inner.x - outer.x
  const padRight = outer.x + outer.w - (inner.x + inner.w)
  const padTop = inner.y - outer.y
  const padBottom = outer.y + outer.h - (inner.y + inner.h)
  return padLeft >= 6 && padRight >= 6 && padTop >= 18 && padBottom >= 6
}

export function getDomDepth(el: Element, root: Element): number {
  let d = 0
  let cur: Element | null = el
  while (cur && cur !== root) {
    d++
    cur = cur.parentElement
  }
  return d
}

export function markAutoHidden(el: Element): void {
  el.classList.add('st-off')
  el.classList.remove('st-said')
  el.setAttribute(AUTO_OFF_ATTR, '1')
}

export function hasTextOverlap(a: SvgRect, b: SvgRect, ratioThreshold = 0.15): boolean {
  const inter = intersectRects(a, b)
  if (inter.w <= 2.5 || inter.h <= 2.5) return false
  const minArea = Math.min(rectArea(a), rectArea(b))
  if (minArea <= 0) return false
  return inter.area / minArea >= ratioThreshold
}
