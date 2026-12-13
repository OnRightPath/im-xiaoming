// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  installNativeBridge,
  notifyNativeBridgeTheme,
  registerNativeOverlayCloser,
  resetNativeBridgeForTest,
} from './nativeBridge'

describe('nativeBridge contract (window.__cbNativeBridge)', () => {
  afterEach(() => {
    resetNativeBridgeForTest()
    document.body.innerHTML = ''
    document.documentElement.removeAttribute('data-theme')
    document.documentElement.className = ''
    document.documentElement.style.cssText = ''
  })

  it('installs versioned bridge, theme subscription, and safe-inset / mac-layout setters', () => {
    document.documentElement.setAttribute('data-theme', 'dark')
    const bridge = installNativeBridge()
    expect(bridge).not.toBeNull()
    expect(window.__cbNativeBridge?.version).toBe(1)
    expect(bridge?.getTheme()).toBe('dark')

    const seen: string[] = []
    const unsub = bridge!.subscribeTheme((t) => seen.push(t))
    expect(seen).toEqual(['dark'])

    notifyNativeBridgeTheme('light')
    expect(seen).toEqual(['dark', 'light'])
    unsub()
    notifyNativeBridgeTheme('dark')
    expect(seen).toEqual(['dark', 'light'])

    bridge!.applySafeInsets(24, 16, 0, 8)
    expect(document.documentElement.style.getPropertyValue('--safe-top')).toBe('24px')
    expect(document.documentElement.style.getPropertyValue('--safe-bottom')).toBe('16px')
    expect(document.documentElement.style.getPropertyValue('--safe-right')).toBe('8px')

    bridge!.applyMacLayout(32, true)
    expect(document.documentElement.classList.contains('cb-mac-fullscreen')).toBe(true)
    expect(document.documentElement.style.getPropertyValue('--cb-mac-titlebar-height')).toBe('32px')
  })

  it('resolves overlay closing in LIFO order and via CustomEvent channel', () => {
    const bridge = installNativeBridge()!
    const calls: string[] = []
    const unregShell = registerNativeOverlayCloser(() => {
      calls.push('shell')
      return true
    })
    const unregLocal = registerNativeOverlayCloser(() => {
      calls.push('local')
      return true
    })

    expect(bridge.closeTopOverlay()).toBe('handled')
    expect(calls).toEqual(['local'])

    unregLocal()
    expect(bridge.closeTopOverlay()).toBe('handled')
    expect(calls).toEqual(['local', 'shell'])

    // Verify Gecko-safe CustomEvent round-trip
    const onResult = vi.fn()
    window.addEventListener('cb-native:overlay-result', onResult as EventListener, { once: true })
    window.dispatchEvent(new CustomEvent('cb-native:close-overlay', { detail: { requestId: 'r1' } }))
    expect(onResult).toHaveBeenCalledTimes(1)
    const detail = (onResult.mock.calls[0][0] as CustomEvent).detail
    expect(detail).toEqual({ requestId: 'r1', handled: true })

    unregShell()
    expect(bridge.closeTopOverlay()).toBe('none')
  })

  it('evaluates draggable chrome regions via semantic data-native-drag attributes', () => {
    const bridge = installNativeBridge()!
    document.body.innerHTML = `
      <header data-native-drag="true">
        <span id="drag-empty">Title</span>
        <button id="hdr-btn" type="button">Action</button>
        <div data-native-no-drag="true"><span id="pill-txt">Agent</span></div>
      </header>
      <main><p id="body-p">Chat body</p></main>
    `

    expect(bridge.isDraggableTarget(document.getElementById('drag-empty'))).toBe(true)
    expect(bridge.isDraggableTarget(document.getElementById('hdr-btn'))).toBe(false)
    expect(bridge.isDraggableTarget(document.getElementById('pill-txt'))).toBe(false)
    expect(bridge.isDraggableTarget(document.getElementById('body-p'))).toBe(false)
  })

  it('handles an overlay request only once after reinstalling the bridge', () => {
    installNativeBridge()
    resetNativeBridgeForTest()
    installNativeBridge()
    const closer = vi.fn(() => true)
    registerNativeOverlayCloser(closer)
    window.dispatchEvent(new CustomEvent('cb-native:close-overlay'))
    expect(closer).toHaveBeenCalledTimes(1)
  })
})
