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

import {
  acquireFilter,
  buildBackdropFilterCss,
  ensureSvgDefs,
  fitAdaptiveFilter,
  releaseFilterById,
  resetFilterEngine,
  supportsBackdropSvgFilter,
} from './kyantGlassFilter'
import {
  adaptiveFilterPrefix,
  KYANT_PRESETS,
  OBSERVE_GLASS_SELECTOR,
  resolvePresetForElement,
  SKIP_MUTATION_SUBTREE,
  type KyantGlassPreset,
} from './kyantGlassPresets'

export {
  KYANT_PRESETS,
  resolvePresetForElement,
  type KyantGlassPreset,
  type KyantLensSpec,
} from './kyantGlassPresets'
export {
  circleMap,
  computeKyantDispersionFactor,
  computeKyantHighlightIntensity,
  computeKyantRefractionVector,
  gradSdRoundedRect,
  sdRoundedRect,
  smoothGradSdRoundedRect,
} from './kyantGlassMath'
export { supportsBackdropSvgFilter } from './kyantGlassFilter'

const RESIZE_DEBOUNCE_MS = 180
const ADAPTIVE_REBAKE_DEBOUNCE_MS = 650

let resizeObserver: ResizeObserver | null = null
let mutationObserver: MutationObserver | null = null
let visibilityListenerInstalled = false
let inputListenerInstalled = false
let installed = false
let lastTypingAt = 0

const trackedElements = new Map<HTMLElement, string>()
const dirtyElements = new Set<HTMLElement>()
const resizeTimers = new WeakMap<HTMLElement, number>()
const observedSizes = new WeakMap<HTMLElement, { w: number; h: number }>()
let rafHandle: number | null = null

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

function onDocumentTypingInput(e: Event) {
  const target = e.target
  if (target instanceof Element && (target.tagName === 'TEXTAREA' || target.tagName === 'INPUT' || (target as HTMLElement).isContentEditable)) {
    lastTypingAt = Date.now()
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
  const isAdaptive = Boolean(adaptiveFilterPrefix(el))
  const delay = isAdaptive ? ADAPTIVE_REBAKE_DEBOUNCE_MS : RESIZE_DEBOUNCE_MS
  const timer = window.setTimeout(() => {
    resizeTimers.delete(el)
    if (isAdaptive && lastTypingAt > 0 && Date.now() - lastTypingAt < ADAPTIVE_REBAKE_DEBOUNCE_MS) {
      scheduleDebouncedResize(el)
      return
    }
    scheduleUpdate(el)
  }, delay)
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
  if (!inputListenerInstalled) {
    document.addEventListener('input', onDocumentTypingInput, { capture: true, passive: true })
    document.addEventListener('compositionupdate', onDocumentTypingInput, { capture: true, passive: true })
    inputListenerInstalled = true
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
                node.querySelectorAll<HTMLElement>(OBSERVE_GLASS_SELECTOR + ', [data-kyant-filter]').forEach((el) => {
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
  if (inputListenerInstalled && typeof document !== 'undefined') {
    document.removeEventListener('input', onDocumentTypingInput, true)
    document.removeEventListener('compositionupdate', onDocumentTypingInput, true)
    inputListenerInstalled = false
  }
  lastTypingAt = 0
  dirtyElements.clear()
  mutationObserver?.disconnect()
  mutationObserver = null
  resizeObserver?.disconnect()
  resizeObserver = null
  for (const el of Array.from(trackedElements.keys())) {
    untrackElement(el)
  }
  trackedElements.clear()
  resetFilterEngine()
  installed = false
  if (typeof document !== 'undefined') {
    document.documentElement.removeAttribute('data-kyant-glass-engine')
    document.documentElement.removeAttribute('data-kyant-refract')
  }
}
