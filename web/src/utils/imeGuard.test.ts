// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { handleEnterKey, installImeGuard, isImeComposingEvent } from './imeGuard'

function makeKeyEvent(
  type: 'keydown' | 'keyup',
  opts: {
    key?: string
    code?: string
    keyCode?: number
    isComposing?: boolean
    shiftKey?: boolean
    ctrlKey?: boolean
    metaKey?: boolean
    altKey?: boolean
  } = {},
): KeyboardEvent {
  const ev = new KeyboardEvent(type, {
    key: opts.key ?? 'Enter',
    code: opts.code ?? 'Enter',
    bubbles: true,
    cancelable: true,
    isComposing: opts.isComposing ?? false,
    shiftKey: opts.shiftKey ?? false,
    ctrlKey: opts.ctrlKey ?? false,
    metaKey: opts.metaKey ?? false,
    altKey: opts.altKey ?? false,
  })
  if (opts.keyCode !== undefined) {
    Object.defineProperty(ev, 'keyCode', { value: opts.keyCode })
    Object.defineProperty(ev, 'which', { value: opts.keyCode })
  }
  return ev
}

describe('imeGuard', () => {
  let cleanup: (() => void) | null = null
  let textarea: HTMLTextAreaElement

  beforeEach(() => {
    vi.useFakeTimers()
    cleanup = installImeGuard(document)
    textarea = document.createElement('textarea')
    document.body.appendChild(textarea)
  })

  afterEach(() => {
    textarea.remove()
    cleanup?.()
    cleanup = null
    vi.useRealTimers()
  })

  it('allows normal Enter keydown when not composing', () => {
    const onSubmit = vi.fn()
    textarea.addEventListener('keydown', (e) => {
      handleEnterKey(e, onSubmit, { prevent: true })
    })

    const ev = makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, isComposing: false })
    textarea.dispatchEvent(ev)

    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(ev.defaultPrevented).toBe(true)
  })

  it('blocks standard Chrome/Firefox Enter during active composition without calling preventDefault', () => {
    const onSubmit = vi.fn()
    textarea.addEventListener('keydown', (e) => {
      handleEnterKey(e, onSubmit, { prevent: true })
    })

    textarea.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }))
    const ev = makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 229, isComposing: true })
    textarea.dispatchEvent(ev)
    textarea.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true }))

    expect(onSubmit).not.toHaveBeenCalled()
    expect(ev.defaultPrevented).toBe(false)
  })

  it('blocks Safari / macOS WKWebView Enter firing AFTER compositionend with isComposing=false and keyCode=229', () => {
    const onSubmit = vi.fn()
    textarea.addEventListener('keydown', (e) => {
      handleEnterKey(e, onSubmit, { prevent: true })
    })

    textarea.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }))
    textarea.dispatchEvent(makeKeyEvent('keydown', { key: 'o', code: 'KeyO', keyCode: 229, isComposing: true }))
    textarea.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true }))

    // WebKit fires keydown(Enter) right after compositionend with isComposing=false and keyCode=229.
    vi.advanceTimersByTime(4)
    const confirmEnter = makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 229, isComposing: false })
    textarea.dispatchEvent(confirmEnter)

    expect(onSubmit).not.toHaveBeenCalled()
    expect(confirmEnter.defaultPrevented).toBe(false)

    // Immediate second Enter (user now intentionally sends the message) must go through.
    vi.advanceTimersByTime(50)
    const sendEnter = makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, isComposing: false })
    textarea.dispatchEvent(sendEnter)

    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(sendEnter.defaultPrevented).toBe(true)
  })

  it('blocks third-party IME Enter firing right after compositionend with isComposing=false and keyCode=13', () => {
    const onSubmit = vi.fn()
    textarea.addEventListener('keydown', (e) => {
      handleEnterKey(e, onSubmit, { prevent: true })
    })

    textarea.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }))
    textarea.dispatchEvent(makeKeyEvent('keydown', { key: 'a', code: 'KeyA', keyCode: 229, isComposing: true }))
    textarea.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true }))

    vi.advanceTimersByTime(20)
    const confirmEnter = makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, isComposing: false })
    textarea.dispatchEvent(confirmEnter)

    expect(onSubmit).not.toHaveBeenCalled()
    expect(confirmEnter.defaultPrevented).toBe(false)

    // Subsequent real Enter still sends immediately even within the grace window.
    vi.advanceTimersByTime(30)
    const sendEnter = makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, isComposing: false })
    textarea.dispatchEvent(sendEnter)

    expect(onSubmit).toHaveBeenCalledTimes(1)
  })

  it('allows immediate Space-to-commit followed by Enter-to-send in Chrome (including key rollover)', () => {
    const onSubmit = vi.fn()
    textarea.addEventListener('keydown', (e) => {
      handleEnterKey(e, onSubmit, { prevent: true })
    })

    textarea.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }))
    textarea.dispatchEvent(makeKeyEvent('keydown', { key: 'Process', code: 'Space', keyCode: 229, isComposing: true }))
    vi.advanceTimersByTime(2)
    textarea.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true }))

    // Fast rollover onto Enter 40ms after Space without waiting for Space keyup.
    vi.advanceTimersByTime(40)
    const sendEnter = makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, isComposing: false })
    textarea.dispatchEvent(sendEnter)

    expect(onSubmit).toHaveBeenCalledTimes(1)
  })

  it('allows Space-to-commit followed by Enter-to-send in Safari / WKWebView', () => {
    const onSubmit = vi.fn()
    textarea.addEventListener('keydown', (e) => {
      handleEnterKey(e, onSubmit, { prevent: true })
    })

    textarea.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }))
    textarea.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true }))
    vi.advanceTimersByTime(2)
    textarea.dispatchEvent(makeKeyEvent('keydown', { key: ' ', code: 'Space', keyCode: 229, isComposing: false }))

    vi.advanceTimersByTime(40)
    const sendEnter = makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, isComposing: false })
    textarea.dispatchEvent(sendEnter)

    expect(onSubmit).toHaveBeenCalledTimes(1)
  })

  it('allows fast Enter-to-confirm then Enter-to-send in Chrome once first Enter keyup occurs', () => {
    const onSubmit = vi.fn()
    textarea.addEventListener('keydown', (e) => {
      handleEnterKey(e, onSubmit, { prevent: true })
    })

    textarea.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }))
    textarea.dispatchEvent(makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 229, isComposing: true }))
    vi.advanceTimersByTime(2)
    textarea.dispatchEvent(new CompositionEvent('compositionend', { bubbles: true }))
    vi.advanceTimersByTime(40)
    textarea.dispatchEvent(makeKeyEvent('keyup', { key: 'Enter', code: 'Enter', keyCode: 13, isComposing: false }))

    vi.advanceTimersByTime(30)
    const sendEnter = makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, isComposing: false })
    textarea.dispatchEvent(sendEnter)

    expect(onSubmit).toHaveBeenCalledTimes(1)
  })

  it('does not leave target stuck in composing state after focusout without compositionend', () => {
    let blocked = false
    textarea.addEventListener('keydown', (e) => {
      blocked = isImeComposingEvent(e)
    })

    textarea.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }))
    textarea.dispatchEvent(new FocusEvent('focusout', { bubbles: true }))

    const sendEnter = makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, isComposing: false })
    textarea.dispatchEvent(sendEnter)

    expect(blocked).toBe(false)
  })

  it('respects allowShift and exact options in handleEnterKey', () => {
    const onSubmit = vi.fn()
    textarea.addEventListener('keydown', (e) => {
      handleEnterKey(e, onSubmit, { prevent: true, exact: true })
    })

    textarea.dispatchEvent(makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, shiftKey: true }))
    textarea.dispatchEvent(makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, metaKey: true }))
    expect(onSubmit).not.toHaveBeenCalled()

    textarea.dispatchEvent(makeKeyEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13 }))
    expect(onSubmit).toHaveBeenCalledTimes(1)
  })
})
