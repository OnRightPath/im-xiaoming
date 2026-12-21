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

import { evalStepElementState, type StepElementEval } from './whiteboardStepRules'
import {
  AUTO_OFF_ATTR,
  collectVisibleFilledShapes,
  collectVisibleTextLeaves,
  defaultReadSvgRect,
  getDomDepth,
  getVisibleOwnRect,
  hasTextOverlap,
  intersectRects,
  isHiddenInDom,
  isStrictlyInsetPanel,
  markAutoHidden,
  rectArea,
  type StepReadCaches,
  type SvgRect,
  type SvgRectReader,
} from './whiteboardSvgGeometry'

export {
  evalStepElementState,
  parseStepRule,
  stampSvgStepClasses,
  type ParsedStepRule,
  type StepElementEval,
  type StepSegment,
} from './whiteboardStepRules'
export type { SvgRect, SvgRectReader } from './whiteboardSvgGeometry'

interface StepEntry {
  el: Element
  state: StepElementEval
  depth: number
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
