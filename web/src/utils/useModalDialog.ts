import { nextTick, onBeforeUnmount, onMounted, type Ref } from 'vue'
import { isImeComposingEvent } from './imeGuard'
import { registerNativeOverlayCloser } from './nativeBridge'

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]:not([tabindex="-1"])',
].join(', ')

function getFocusableElements(root: HTMLElement): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) => !el.hasAttribute('disabled') && el.getAttribute('aria-hidden') !== 'true',
  )
}

export interface UseModalDialogOptions {
  /** Dialog container element to trap keyboard Tab focus inside. */
  containerRef: Ref<HTMLElement | null>
  /** Invoked on Escape (when handleEscape is true) and Android/native Back button. Return false to decline. */
  onDismiss: () => boolean | void
  /** Whether to handle Escape key automatically (set false if component handles Escape itself). Defaults to true. */
  handleEscape?: boolean
  /** Whether to move initial focus into the modal if nothing inside is already focused. Defaults to true. */
  autoFocus?: boolean
}

/**
 * Standard modal accessibility & cross-platform lifecycle helper:
 * - Captures trigger element on open and restores focus on close
 * - Traps Tab / Shift+Tab inside the dialog container
 * - Handles Escape (IME-safe) and registers native Android/macOS overlay closer
 */
export function useModalDialog(opts: UseModalDialogOptions) {
  let prevActive: HTMLElement | null = null
  let unregisterCloser: (() => void) | null = null

  function onKeydown(e: KeyboardEvent) {
    if (isImeComposingEvent(e)) return
    if (e.key === 'Escape' && opts.handleEscape !== false) {
      e.preventDefault()
      opts.onDismiss()
      return
    }
    if (e.key !== 'Tab') return
    const root = opts.containerRef.value
    if (!root) return
    const focusables = getFocusableElements(root)
    if (!focusables.length) return
    const first = focusables[0]
    const last = focusables[focusables.length - 1]
    const active = document.activeElement as HTMLElement | null
    if (e.shiftKey) {
      if (!active || active === first || !root.contains(active)) {
        e.preventDefault()
        last.focus()
      }
    } else if (!active || active === last || !root.contains(active)) {
      e.preventDefault()
      first.focus()
    }
  }

  onMounted(() => {
    prevActive = document.activeElement instanceof HTMLElement ? document.activeElement : null
    document.addEventListener('keydown', onKeydown)
    unregisterCloser = registerNativeOverlayCloser(() => {
      const handled = opts.onDismiss()
      return handled !== false
    })
    if (opts.autoFocus !== false) {
      void nextTick(() => {
        const root = opts.containerRef.value
        if (!root) return
        if (document.activeElement && root.contains(document.activeElement)) return
        const first = getFocusableElements(root)[0]
        if (first) first.focus()
        else root.focus()
      })
    }
  })

  onBeforeUnmount(() => {
    document.removeEventListener('keydown', onKeydown)
    if (unregisterCloser) {
      unregisterCloser()
      unregisterCloser = null
    }
    if (prevActive && document.contains(prevActive)) {
      try {
        prevActive.focus()
      } catch {
        // ignore unfocusable element
      }
    }
    prevActive = null
  })
}
