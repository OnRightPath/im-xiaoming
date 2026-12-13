import { nextTick } from 'vue'

export type ThemeMode = 'light' | 'dark'
export type SweepDirection = 'to-light' | 'to-dark'

export const THEME_SWEEP_DURATION_MS = 1520
/** Tier 2 cushion-in duration before flipping theme when View Transitions are unavailable. */
export const THEME_CUSHION_IN_MS = 180
/** Tier 2 cushion-out dissolve duration after flipping theme. */
export const THEME_CUSHION_OUT_MS = 500

const TWILIGHT_ELEMENT_ID = 'cb-theme-twilight'
const CUSHION_ELEMENT_ID = 'cb-theme-cushion'

interface ViewTransitionLike {
  ready: Promise<void>
  finished: Promise<void>
  skipTransition?: () => void
}

type StartViewTransitionFn = (updateCallback: () => void | Promise<void>) => ViewTransitionLike

let transitionToken = 0
let releaseTrigger: (() => void) | null = null
let activeViewTransition: ViewTransitionLike | null = null
let cushionInTimer: ReturnType<typeof setTimeout> | null = null
let cushionOutTimer: ReturnType<typeof setTimeout> | null = null
let cushionFrame = 0
let pendingTargetTheme: ThemeMode | null = null

function prefersReducedMotion(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
    return false
  }
  return window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

function getStartViewTransition(): StartViewTransitionFn | null {
  if (typeof document === 'undefined') return null
  const fn = (document as Document & { startViewTransition?: StartViewTransitionFn }).startViewTransition
  return typeof fn === 'function' ? fn.bind(document) : null
}

function clearCushionScheduling(): void {
  if (cushionInTimer) {
    clearTimeout(cushionInTimer)
    cushionInTimer = null
  }
  if (cushionOutTimer) {
    clearTimeout(cushionOutTimer)
    cushionOutTimer = null
  }
  if (cushionFrame && typeof cancelAnimationFrame === 'function') {
    cancelAnimationFrame(cushionFrame)
    cushionFrame = 0
  }
}

function cleanupDomArtifacts(): void {
  clearCushionScheduling()
  releaseTrigger?.()
  releaseTrigger = null
  if (typeof document === 'undefined') return
  document.getElementById(TWILIGHT_ELEMENT_ID)?.remove()
  document.getElementById(CUSHION_ELEMENT_ID)?.remove()
  const root = document.documentElement
  root.style.removeProperty('--cb-sweep-duration')
  root.style.removeProperty('--cb-sweep-delay')
  root.removeAttribute('data-theme-sweep')
}

export function getPendingThemeTarget(): ThemeMode | null {
  return pendingTargetTheme
}

// Keep the glass, text and sky together in a single snapshot per theme.
// Only the daylight snapshot is masked, so the night underneath stays opaque.
export function runThemeSweepTransition(
  next: ThemeMode,
  applyTheme: (mode: ThemeMode) => void,
  trigger?: EventTarget | null,
  immediate = false,
): void {
  const token = ++transitionToken

  let resumeAt = 0
  if (activeViewTransition) {
    // Mirror elapsed time when the user changes direction halfway through the sweep.
    const sweep = document.getAnimations?.().find(a => 'animationName' in a && a.animationName === 'cbSunlight')
    if (sweep?.effect && typeof sweep.currentTime === 'number' && next !== pendingTargetTheme) {
      const elapsed = sweep.currentTime - (sweep.effect.getTiming().delay ?? 0)
      resumeAt = Math.max(0, THEME_SWEEP_DURATION_MS - elapsed)
    }
    try {
      activeViewTransition.skipTransition?.()
    } catch {
      // Ignore already-finished or aborted transitions.
    }
    activeViewTransition = null
  }
  cleanupDomArtifacts()

  if (immediate || typeof document === 'undefined' || prefersReducedMotion()) {
    pendingTargetTheme = null
    applyTheme(next)
    return
  }

  const root = document.documentElement
  const current = root.getAttribute('data-theme') as ThemeMode | null
  if (current === next) {
    pendingTargetTheme = null
    applyTheme(next)
    return
  }

  const direction: SweepDirection = next === 'dark' ? 'to-dark' : 'to-light'
  const startViewTransition = getStartViewTransition()
  pendingTargetTheme = next

  if (startViewTransition) {
    root.setAttribute('data-theme-sweep', direction)
    root.style.setProperty('--cb-sweep-duration', THEME_SWEEP_DURATION_MS + 'ms')

    if (resumeAt) root.style.setProperty('--cb-sweep-delay', -resumeAt + 'ms')

    const twilight = document.createElement('div')
    twilight.id = TWILIGHT_ELEMENT_ID
    twilight.className = 'cb-theme-twilight'
    twilight.setAttribute('aria-hidden', 'true')
    ;(document.body || document.documentElement).appendChild(twilight)

    let transition: ViewTransitionLike
    try {
      transition = startViewTransition(async () => {
        if (token !== transitionToken) return
        applyTheme(next)
        await nextTick()
      })
    } catch {
      if (token === transitionToken) {
        pendingTargetTheme = null
        cleanupDomArtifacts()
        applyTheme(next)
      }
      return
    }

    activeViewTransition = transition

    // With a root snapshot Chromium delivers pointer clicks to <html>.
    // Forward only a second click inside the same, still mounted theme button.
    if (trigger instanceof HTMLButtonElement) {
      const retry = (event: MouseEvent) => {
        if (event.target !== root || !trigger.isConnected || event.defaultPrevented) return
        const { left, top, right, bottom } = trigger.getBoundingClientRect()
        if (event.clientX >= left && event.clientX < right && event.clientY >= top && event.clientY < bottom) {
          trigger.click()
        }
      }
      root.addEventListener('click', retry)
      releaseTrigger = () => root.removeEventListener('click', retry)
    }

    // The browser rejects ready if an interrupted capture was skipped.
    void transition.ready.catch(() => {})

    void Promise.resolve(transition.finished)
      .catch(() => {})
      .finally(() => {
        if (token !== transitionToken) return
        activeViewTransition = null
        pendingTargetTheme = null
        cleanupDomArtifacts()
      })
    return
  }

  // A short stationary veil for WebViews without snapshots.
  const cushion = document.createElement('div')
  cushion.id = CUSHION_ELEMENT_ID
  cushion.className = 'cb-theme-cushion'
  cushion.setAttribute('data-dir', direction)
  cushion.setAttribute('aria-hidden', 'true')
  ;(document.body || document.documentElement).appendChild(cushion)

  const beginFadeIn = () => {
    if (token !== transitionToken) return
    cushion.setAttribute('data-state', 'in')
    cushionInTimer = setTimeout(() => {
      if (token !== transitionToken) return
      cushionInTimer = null
      applyTheme(next)
      cushion.setAttribute('data-state', 'out')
      cushionOutTimer = setTimeout(() => {
        if (token !== transitionToken) return
        cushionOutTimer = null
        pendingTargetTheme = null
        cleanupDomArtifacts()
      }, THEME_CUSHION_OUT_MS + 60)
    }, THEME_CUSHION_IN_MS)
  }

  if (typeof requestAnimationFrame === 'function') {
    cushionFrame = requestAnimationFrame(() => {
      cushionFrame = 0
      beginFadeIn()
    })
  } else {
    beginFadeIn()
  }
}

export function resetThemeTransitionForTest(): void {
  transitionToken++
  activeViewTransition = null
  pendingTargetTheme = null
  cleanupDomArtifacts()
}
