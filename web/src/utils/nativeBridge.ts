export type NativeTheme = 'light' | 'dark'

export type OverlayCloser = () => boolean

export interface CbNativeBridge {
  readonly version: 1
  getTheme(): NativeTheme
  subscribeTheme(listener: (theme: NativeTheme) => void): () => void
  closeTopOverlay(): 'handled' | 'none'
  isDraggableTarget(target: EventTarget | null, clientY?: number): boolean
  applySafeInsets(top: number, bottom: number, left: number, right: number): void
  applyMacLayout(titlebarHeight: number, isFullScreen: boolean): void
  registerOverlayCloser(closer: OverlayCloser): () => void
}

declare global {
  interface Window {
    __cbNativeBridge?: CbNativeBridge
    __cbAndroidApplyInsets?: (t: number, b: number, l: number, r: number) => void
    __cbAndroidTryCloseOverlay?: () => 'handled' | 'none'
    __cbMacUpdateLayout?: (titlebarHeight: number, isFullScreen: boolean) => void
  }
}

const NON_DRAGGABLE_SELECTOR = [
  'button',
  'a',
  'input',
  'textarea',
  'select',
  'option',
  'label',
  '[role="button"]',
  '[role="menuitem"]',
  '[contenteditable="true"]',
  '[data-native-no-drag="true"]',
  '.popover-menu',
].join(',')

const themeListeners = new Set<(theme: NativeTheme) => void>()
const overlayClosers: OverlayCloser[] = []
let installed = false
let bridgeListeners: AbortController | undefined
let cachedSafeTop: number | null = null

function readCurrentTheme(): NativeTheme {
  if (typeof document !== 'undefined') {
    const attr = document.documentElement.getAttribute('data-theme')
    if (attr === 'dark' || attr === 'light') return attr
  }
  try {
    const stored = localStorage.getItem('imx_theme')
    if (stored === 'dark' || stored === 'light') return stored
  } catch {
    // ignore storage access issues
  }
  return 'light'
}

export function notifyNativeBridgeTheme(theme: NativeTheme): void {
  for (const fn of themeListeners) {
    try {
      fn(theme)
    } catch {
      // keep other subscribers isolated
    }
  }
  if (typeof window !== 'undefined' && typeof CustomEvent !== 'undefined') {
    window.dispatchEvent(new CustomEvent('cb-native:theme', { detail: { theme } }))
  }
}

export function registerNativeOverlayCloser(closer: OverlayCloser): () => void {
  const entry = () => closer()
  overlayClosers.push(entry)
  return () => {
    const idx = overlayClosers.indexOf(entry)
    if (idx >= 0) overlayClosers.splice(idx, 1)
  }
}

export function closeRegisteredOverlay(): boolean {
  // LIFO order: most recently mounted/local popovers close before global shell modals/drawers.
  for (let i = overlayClosers.length - 1; i >= 0; i--) {
    try {
      if (overlayClosers[i]()) return true
    } catch {
      // continue checking remaining closers
    }
  }
  return false
}

function closeTopOverlayImpl(): 'handled' | 'none' {
  if (closeRegisteredOverlay()) return 'handled'
  if (typeof document !== 'undefined') {
    const overlay = document.querySelector('[role="dialog"], [data-native-overlay="true"]')
    if (overlay) {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', bubbles: true }))
      return 'handled'
    }
  }
  return 'none'
}

function readSafeTopPx(): number {
  if (cachedSafeTop !== null) return cachedSafeTop
  if (typeof document === 'undefined' || typeof window === 'undefined') return 0
  const root = document.documentElement
  const inlineVal = parseFloat(root.style.getPropertyValue('--safe-top'))
  if (Number.isFinite(inlineVal)) return inlineVal
  return parseFloat(getComputedStyle(root).getPropertyValue('--safe-top')) || 0
}

function isDraggableTargetImpl(target: EventTarget | null, clientY?: number): boolean {
  if (typeof Element === 'undefined' || !(target instanceof Element)) return false
  if (target.closest(NON_DRAGGABLE_SELECTOR)) return false

  if (typeof clientY === 'number') {
    const safeTop = readSafeTopPx()
    if (safeTop > 0 && clientY <= safeTop) {
      return true
    }
  }
  return Boolean(target.closest('[data-native-drag="true"]'))
}

function applySafeInsetsImpl(top: number, bottom: number, left: number, right: number): void {
  if (typeof document === 'undefined') return
  const root = document.documentElement
  const topPx = Math.max(0, Number(top) || 0)
  cachedSafeTop = topPx
  root.style.setProperty('--safe-top', `${topPx}px`)
  root.style.setProperty('--safe-bottom', `${Math.max(0, Number(bottom) || 0)}px`)
  root.style.setProperty('--safe-left', `${Math.max(0, Number(left) || 0)}px`)
  root.style.setProperty('--safe-right', `${Math.max(0, Number(right) || 0)}px`)
}

function applyMacLayoutImpl(titlebarHeight: number, isFullScreen: boolean): void {
  if (typeof document === 'undefined') return
  const root = document.documentElement
  const full = Boolean(isFullScreen)
  const tbPx = Math.max(0, Math.round(Number(titlebarHeight) || 0))
  cachedSafeTop = full ? 0 : tbPx
  root.classList.toggle('cb-mac-fullscreen', full)
  root.style.setProperty('--cb-mac-titlebar-height', `${tbPx}px`)
}

export function createNativeBridge(): CbNativeBridge {
  return {
    version: 1,
    getTheme: readCurrentTheme,
    subscribeTheme(listener: (theme: NativeTheme) => void) {
      themeListeners.add(listener)
      try {
        listener(readCurrentTheme())
      } catch {
        // ignore listener startup error
      }
      return () => {
        themeListeners.delete(listener)
      }
    },
    closeTopOverlay: closeTopOverlayImpl,
    isDraggableTarget: isDraggableTargetImpl,
    applySafeInsets: applySafeInsetsImpl,
    applyMacLayout: applyMacLayoutImpl,
    registerOverlayCloser: registerNativeOverlayCloser,
  }
}

/**
 * Installs the stable `window.__cbNativeBridge` contract and cross-world CustomEvent
 * endpoints for macOS WKWebView, Android WebView, and Android GeckoView clients.
 */
export function installNativeBridge(): CbNativeBridge | null {
  if (typeof window === 'undefined') return null
  if (installed && window.__cbNativeBridge) return window.__cbNativeBridge
  installed = true

  bridgeListeners?.abort()
  bridgeListeners = new window.AbortController()
  const { signal } = bridgeListeners
  const bridge = createNativeBridge()
  window.__cbNativeBridge = bridge

  // Backward-compatible global hooks so existing installed native shells also use the bridge.
  window.__cbAndroidApplyInsets = bridge.applySafeInsets
  window.__cbAndroidTryCloseOverlay = bridge.closeTopOverlay
  window.__cbMacUpdateLayout = bridge.applyMacLayout

  // Cross-world CustomEvent channel (especially for GeckoView WebExtension isolated content scripts).
  window.addEventListener('cb-native:insets', (ev: Event) => {
    const detail = (ev as CustomEvent<{ top?: number; bottom?: number; left?: number; right?: number }>).detail
    if (!detail) return
    bridge.applySafeInsets(detail.top || 0, detail.bottom || 0, detail.left || 0, detail.right || 0)
  }, { signal })
  window.addEventListener('cb-native:mac-layout', (ev: Event) => {
    const detail = (ev as CustomEvent<{ titlebarHeight?: number; isFullScreen?: boolean }>).detail
    if (!detail) return
    bridge.applyMacLayout(detail.titlebarHeight || 0, Boolean(detail.isFullScreen))
  }, { signal })
  window.addEventListener('cb-native:close-overlay', (ev: Event) => {
    const detail = (ev as CustomEvent<{ requestId?: string }>).detail
    const handled = bridge.closeTopOverlay() === 'handled'
    window.dispatchEvent(
      new CustomEvent('cb-native:overlay-result', {
        detail: { requestId: detail?.requestId || '', handled },
      }),
    )
  }, { signal })
  window.addEventListener('cb-native:query-theme', () => {
    window.dispatchEvent(
      new CustomEvent('cb-native:theme', { detail: { theme: bridge.getTheme() } }),
    )
  }, { signal })

  if (typeof CustomEvent !== 'undefined') {
    window.dispatchEvent(new CustomEvent('cb-native-bridge-ready', { detail: { version: bridge.version } }))
  }
  return bridge
}

export function resetNativeBridgeForTest(): void {
  bridgeListeners?.abort()
  bridgeListeners = undefined
  themeListeners.clear()
  overlayClosers.length = 0
  installed = false
  cachedSafeTop = null
  if (typeof window !== 'undefined') {
    delete window.__cbNativeBridge
    delete window.__cbAndroidApplyInsets
    delete window.__cbAndroidTryCloseOverlay
    delete window.__cbMacUpdateLayout
  }
}
