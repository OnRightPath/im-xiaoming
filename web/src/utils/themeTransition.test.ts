// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  THEME_SWEEP_DURATION_MS,
  THEME_CUSHION_IN_MS,
  THEME_CUSHION_OUT_MS,
  getPendingThemeTarget,
  resetThemeTransitionForTest,
  runThemeSweepTransition,
  type ThemeMode,
} from './themeTransition'

function createDeferred() {
  let resolve!: () => void
  const promise = new Promise<void>((res) => {
    resolve = res
  })
  return { promise, resolve }
}

function setMatchMedia(reduced: boolean) {
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: query.includes('prefers-reduced-motion') ? reduced : false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  })
}

function applyToRoot(next: ThemeMode) {
  document.documentElement.setAttribute('data-theme', next)
  document.documentElement.setAttribute('data-theme-base', next)
}

async function flushMicrotasks() {
  await Promise.resolve()
  await Promise.resolve()
  await Promise.resolve()
}

describe('runThemeSweepTransition', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    resetThemeTransitionForTest()
    document.body.innerHTML = ''
    document.documentElement.setAttribute('data-theme', 'light')
    document.documentElement.setAttribute('data-theme-base', 'light')
    setMatchMedia(false)
    delete (document as unknown as Record<string, unknown>).startViewTransition
  })

  afterEach(() => {
    resetThemeTransitionForTest()
    document.body.innerHTML = ''
    delete (document as unknown as Record<string, unknown>).startViewTransition
    vi.useRealTimers()
  })

  it.each(['dark', 'light'] as const)('sweeps to %s with one stationary snapshot and cleans up', async next => {
    const root = document.documentElement
    applyToRoot(next === 'dark' ? 'light' : 'dark')
    const finished = createDeferred()
    const apply = vi.fn(applyToRoot)
    Object.defineProperty(document, 'startViewTransition', {
      configurable: true,
      value: (update: () => Promise<void>) => {
        expect(root.dataset.themeSweep).toBe('to-' + next)
        return { ready: update(), finished: finished.promise }
      },
    })
    runThemeSweepTransition(next, apply)
    await flushMicrotasks()
    expect(root.dataset.theme).toBe(next)
    expect(apply).toHaveBeenCalledTimes(1)
    expect(getPendingThemeTarget()).toBe(next)
    expect(root.style.getPropertyValue('--cb-sweep-duration')).toBe(THEME_SWEEP_DURATION_MS + 'ms')
    expect(document.querySelectorAll('.cb-theme-twilight')).toHaveLength(1)
    finished.resolve()
    await flushMicrotasks()
    expect(root.dataset.themeSweep).toBeUndefined()
    expect(root.style.getPropertyValue('--cb-sweep-duration')).toBe('')
    expect(document.querySelector('.cb-theme-twilight')).toBeNull()
    expect(getPendingThemeTarget()).toBeNull()
  })

  it('ignores a skipped capture and its late cleanup after a rapid reversal', async () => {
    const first = createDeferred()
    const second = createDeferred()
    const skipTransition = vi.fn()
    const start = vi.fn()
      .mockImplementationOnce((update: () => Promise<void>) => ({
        ready: update(), finished: first.promise, skipTransition,
      }))
      .mockImplementationOnce((update: () => Promise<void>) => ({
        ready: update(), finished: second.promise,
      }))
    Object.defineProperty(document, 'startViewTransition', { configurable: true, value: start })
    runThemeSweepTransition('dark', applyToRoot)
    Object.defineProperty(document, 'getAnimations', {
      configurable: true,
      value: () => [{ animationName: 'cbSunlight', currentTime: 300, effect: { getTiming: () => ({ delay: -100 }) } }],
    })
    runThemeSweepTransition('light', applyToRoot)
    delete (document as unknown as Record<string, unknown>).getAnimations
    first.resolve()
    await flushMicrotasks()
    expect(skipTransition).toHaveBeenCalledTimes(1)
    expect(document.documentElement.dataset.theme).toBe('light')
    expect(document.documentElement.dataset.themeSweep).toBe('to-light')
    expect(document.querySelectorAll('.cb-theme-twilight')).toHaveLength(1)
    expect(getPendingThemeTarget()).toBe('light')
    expect(document.documentElement.style.getPropertyValue('--cb-sweep-delay')).toBe('-1120ms')
    second.resolve()
    await flushMicrotasks()
    expect(getPendingThemeTarget()).toBeNull()
    expect(document.documentElement.dataset.themeSweep).toBeUndefined()
  })

  it('forwards only root clicks over the initiating button during capture', async () => {
    const button = document.createElement('button')
    document.body.appendChild(button)
    const clicked = vi.fn()
    button.addEventListener('click', clicked)
    vi.spyOn(button, 'getBoundingClientRect').mockReturnValue(new DOMRect(10, 20, 30, 30))
    const finished = createDeferred()
    Object.defineProperty(document, 'startViewTransition', {
      configurable: true,
      value: (update: () => Promise<void>) => ({ ready: update(), finished: finished.promise }),
    })
    runThemeSweepTransition('dark', applyToRoot, button)
    const click = (x: number) => document.documentElement.dispatchEvent(
      new MouseEvent('click', { clientX: x, clientY: 30, bubbles: true }),
    )
    click(60)
    click(20)
    expect(clicked).toHaveBeenCalledTimes(1)
    finished.resolve()
    await flushMicrotasks()
    click(20)
    expect(clicked).toHaveBeenCalledTimes(1)
  })

  it('uses a stationary veil when View Transitions are unavailable', () => {
    const rafQueue: FrameRequestCallback[] = []
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb: FrameRequestCallback) => {
      rafQueue.push(cb)
      return rafQueue.length
    })
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})

    runThemeSweepTransition('dark', applyToRoot)

    const cushion = document.getElementById('cb-theme-cushion')
    expect(cushion).not.toBeNull()
    expect(cushion?.getAttribute('data-dir')).toBe('to-dark')
    expect(document.documentElement.getAttribute('data-theme')).toBe('light')
    expect(getPendingThemeTarget()).toBe('dark')

    rafQueue[0](16)
    expect(cushion?.getAttribute('data-state')).toBe('in')

    vi.advanceTimersByTime(THEME_CUSHION_IN_MS)
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
    expect(cushion?.getAttribute('data-state')).toBe('out')

    vi.advanceTimersByTime(THEME_CUSHION_OUT_MS + 70)
    expect(document.getElementById('cb-theme-cushion')).toBeNull()
    expect(getPendingThemeTarget()).toBeNull()
  })

  it('applies immediately without overlays under prefers-reduced-motion', () => {
    setMatchMedia(true)
    const startMock = vi.fn()
    ;(document as unknown as Record<string, unknown>).startViewTransition = startMock

    runThemeSweepTransition('dark', applyToRoot)

    expect(startMock).not.toHaveBeenCalled()
    expect(document.documentElement.getAttribute('data-theme')).toBe('dark')
    expect(document.getElementById('cb-theme-twilight')).toBeNull()
    expect(document.getElementById('cb-theme-cushion')).toBeNull()
    expect(getPendingThemeTarget()).toBeNull()
  })

  it('does not trigger a transition when target matches current theme', () => {
    const startMock = vi.fn()
    ;(document as unknown as Record<string, unknown>).startViewTransition = startMock

    runThemeSweepTransition('light', applyToRoot)

    expect(startMock).not.toHaveBeenCalled()
    expect(document.getElementById('cb-theme-twilight')).toBeNull()
    expect(document.getElementById('cb-theme-cushion')).toBeNull()
  })
})
