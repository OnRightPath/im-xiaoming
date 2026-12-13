/**
 * Kyant InteractiveHighlight & Touch Haptics Engine
 *
 * Ports Kyant0/AndroidLiquidGlass `InteractiveHighlight.kt` + `LiquidButton.kt`
 * interaction physics to Web:
 * 1. Stamps `data-pressed="true"` on pointerdown (minimum 140ms window, cancelled on scroll).
 * 2. Tracks local pointer coordinates (`--kyant-px`, `--kyant-py`) and damped magnetic drag
 *    (`maxOffset * tanh(0.05 * delta / maxOffset)` -> `--kyant-tx`, `--kyant-ty`) on liquid
 *    glass pills & buttons, illuminating them with Kyant's radial `plus-lighter` bloom
 *    (`data-kyant-glow="true"`).
 * 3. Preserves flat list/menu rows as calm surface wash only (zero geometric warp).
 */

const INTERACTIVE_SELECTOR = [
  'button:not(:disabled)',
  '[role="button"]',
  '.session-row',
  '.file-ref-code',
  '.popover-item',
  '.prompt-pill',
].join(', ')

const LIQUID_GLOW_SELECTOR = [
  '.btn',
  '.glass-pill-btn',
  '.icon-btn',
  '.bar-pill-icon',
  '.top-glass-orb',
  '.mobile-title-island',
  '.archived-restore-pill',
  '.mini-btn',
  '.mon-icon-btn',
  '.act-btn',
  '.queue-act-btn',
  '.dock-btn',
  '.ws-rebind-trigger',
  '.lens-tab',
  '.prompt-pill',
  '.quiet-trigger',
  '.opt-trigger',
  '.copy-code-btn',
  '.file-ref-code',
  '.scratch-entry-pill',
].join(', ')

const GLOW_EXCLUDE_SELECTOR = '.send-btn, .stop-btn, .seg-btn, .session-row, .popover-item'

const MAGNETIC_SELECTOR =
  '.glass-pill-btn, .top-glass-orb, .mobile-title-island, .archived-restore-pill, .dock-btn, .scratch-entry-pill, .prompt-pill, .btn-outline'

const MIN_PRESS_MS = 140
const GLOW_DECAY_MS = 380
const SCROLL_CANCEL_PX = 14

let installed = false

export function vibrateTap(ms = 8): void {
  if (typeof navigator === 'undefined' || typeof navigator.vibrate !== 'function') return
  try {
    navigator.vibrate(ms)
  } catch {
    // Ignore when blocked by browser autoplay/user-gesture policies.
  }
}

export function installTouchHaptics(): void {
  if (installed || typeof document === 'undefined') return
  installed = true

  // Unlocks native CSS `:active` pseudo-classes in iOS Safari.
  document.addEventListener('touchstart', () => {}, { passive: true })

  let activeEl: HTMLElement | null = null
  let activeRect: DOMRect | null = null
  let activeGlowEligible = false
  let activeIsMagnetic = false
  let pressedAt = 0
  let startX = 0
  let startY = 0
  let moveRafId: number | null = null
  let pendingMoveX = 0
  let pendingMoveY = 0
  let releaseTimer: ReturnType<typeof setTimeout> | null = null
  const glowTimers = new WeakMap<HTMLElement, ReturnType<typeof setTimeout>>()

  function cancelPendingMoveFrame() {
    if (moveRafId !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(moveRafId)
      moveRafId = null
    }
  }

  function updateLocalPointerVars(el: HTMLElement, clientX: number, clientY: number, rect: DOMRect) {
    if (rect.width <= 0 || rect.height <= 0) return
    const lx = Math.max(0, Math.min(rect.width, clientX - rect.left))
    const ly = Math.max(0, Math.min(rect.height, clientY - rect.top))
    el.style.setProperty('--kyant-px', `${lx.toFixed(1)}px`)
    el.style.setProperty('--kyant-py', `${ly.toFixed(1)}px`)
  }

  function resetMagneticOffset(el: HTMLElement) {
    el.style.removeProperty('--kyant-tx')
    el.style.removeProperty('--kyant-ty')
  }

  function startInteractiveGlow(el: HTMLElement, clientX: number, clientY: number, rect: DOMRect) {
    const prev = glowTimers.get(el)
    if (prev) {
      clearTimeout(prev)
      glowTimers.delete(el)
    }
    updateLocalPointerVars(el, clientX, clientY, rect)
    el.setAttribute('data-kyant-glow', 'on')
    // Preserve legacy attribute for any external selector hooks
    el.setAttribute('data-sheen', 'true')
  }

  function decayInteractiveGlow(el: HTMLElement) {
    resetMagneticOffset(el)
    if (!el.hasAttribute('data-kyant-glow')) return
    el.setAttribute('data-kyant-glow', 'fade')
    const prev = glowTimers.get(el)
    if (prev) clearTimeout(prev)
    const timer = setTimeout(() => {
      el.removeAttribute('data-kyant-glow')
      el.removeAttribute('data-sheen')
      glowTimers.delete(el)
    }, GLOW_DECAY_MS)
    glowTimers.set(el, timer)
  }

  function clearPressedNow() {
    cancelPendingMoveFrame()
    if (releaseTimer) {
      clearTimeout(releaseTimer)
      releaseTimer = null
    }
    if (activeEl) {
      const el = activeEl
      el.removeAttribute('data-pressed')
      decayInteractiveGlow(el)
      activeEl = null
      activeRect = null
      activeGlowEligible = false
      activeIsMagnetic = false
    }
  }

  function releasePressed() {
    cancelPendingMoveFrame()
    const el = activeEl
    if (!el) return
    decayInteractiveGlow(el)
    const elapsed = performance.now() - pressedAt
    const remaining = Math.max(0, MIN_PRESS_MS - elapsed)
    if (releaseTimer) clearTimeout(releaseTimer)
    if (remaining === 0) {
      el.removeAttribute('data-pressed')
      if (activeEl === el) {
        activeEl = null
        activeRect = null
        activeGlowEligible = false
        activeIsMagnetic = false
      }
      return
    }
    releaseTimer = setTimeout(() => {
      el.removeAttribute('data-pressed')
      if (activeEl === el) {
        activeEl = null
        activeRect = null
        activeGlowEligible = false
        activeIsMagnetic = false
      }
      releaseTimer = null
    }, remaining)
  }

  function flushPointerMove() {
    moveRafId = null
    if (!activeEl || !activeGlowEligible || !activeRect) return
    updateLocalPointerVars(activeEl, pendingMoveX, pendingMoveY, activeRect)
    // Kyant LiquidButton.kt damped magnetic drag: maxOffset * tanh(0.05 * delta / maxOffset)
    if (activeIsMagnetic) {
      const dx = pendingMoveX - startX
      const dy = pendingMoveY - startY
      const maxOffset = Math.min(3.5, Math.min(activeRect.width, activeRect.height) * 0.1)
      const tx = maxOffset * Math.tanh((0.05 * dx) / Math.max(1, maxOffset))
      const ty = maxOffset * Math.tanh((0.05 * dy) / Math.max(1, maxOffset))
      activeEl.style.setProperty('--kyant-tx', `${tx.toFixed(2)}px`)
      activeEl.style.setProperty('--kyant-ty', `${ty.toFixed(2)}px`)
    }
  }

  document.addEventListener(
    'pointerdown',
    (e: PointerEvent) => {
      if (e.button !== 0 && e.pointerType === 'mouse') return
      const target = e.target as Element | null
      const hit = target?.closest?.(INTERACTIVE_SELECTOR) as HTMLElement | null
      if (!hit || hit.hasAttribute('disabled') || hit.getAttribute('aria-disabled') === 'true') {
        return
      }
      clearPressedNow()
      activeEl = hit
      pressedAt = performance.now()
      startX = e.clientX
      startY = e.clientY
      activeGlowEligible = document.documentElement.dataset.visualStyle !== 'still'
        && !hit.matches(GLOW_EXCLUDE_SELECTOR) && hit.matches(LIQUID_GLOW_SELECTOR)
      activeIsMagnetic = activeGlowEligible && hit.matches(MAGNETIC_SELECTOR)
      if (activeGlowEligible) {
        // Read rect before writing `data-pressed` to avoid forcing synchronous reflow after style mutation
        activeRect = hit.getBoundingClientRect()
        hit.setAttribute('data-pressed', 'true')
        startInteractiveGlow(hit, e.clientX, e.clientY, activeRect)
      } else {
        activeRect = null
        hit.setAttribute('data-pressed', 'true')
      }
    },
    { passive: true, capture: true },
  )

  document.addEventListener(
    'pointermove',
    (e: PointerEvent) => {
      if (!activeEl) return
      const dx = e.clientX - startX
      const dy = e.clientY - startY
      if (Math.abs(dx) > SCROLL_CANCEL_PX || Math.abs(dy) > SCROLL_CANCEL_PX) {
        clearPressedNow()
        return
      }
      if (activeGlowEligible && activeRect) {
        pendingMoveX = e.clientX
        pendingMoveY = e.clientY
        if (moveRafId === null) {
          if (typeof requestAnimationFrame === 'function') {
            moveRafId = requestAnimationFrame(flushPointerMove)
          } else {
            flushPointerMove()
          }
        }
      }
    },
    { passive: true, capture: true },
  )

  document.addEventListener('pointerup', releasePressed, { passive: true, capture: true })
  document.addEventListener('pointercancel', clearPressedNow, { passive: true, capture: true })
}
