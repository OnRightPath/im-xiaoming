/**
 * Guards floating text-selection toolbars against accidental multi-click triggers
 * (e.g. double-clicking a word and clicking a third time / triple-clicking a paragraph).
 */

export const MULTI_CLICK_CAPTURE_DELAY_MS = 280
export const POPOVER_CLICK_GUARD_MS = 180

const INTERACTIVE_TARGET_SELECTOR = [
  'button',
  'input',
  'textarea',
  'select',
  'option',
  '[role="button"]',
  '[role="menuitem"]',
  '[contenteditable="true"]',
  '.chat-meta-bar',
  '.turn-head',
  '.code-head',
  '.copy-code-btn',
  '.ask-card',
  '.perm-card',
  '.patch-link',
].join(',')

const LINK_LIKE_SELECTOR = 'a, [data-file-path], summary, label'

function closestElement(node: Node | null): Element | null {
  if (!node) return null
  return node.nodeType === Node.ELEMENT_NODE ? (node as Element) : node.parentElement
}

export function isSelectionInside(container: Element | null, sel: Selection | null): boolean {
  if (!container || !sel || sel.isCollapsed || sel.rangeCount === 0) return false
  const range = sel.getRangeAt(0)
  const start = closestElement(range.startContainer)
  const end = closestElement(range.endContainer)
  return Boolean(start && end && container.contains(start) && container.contains(end))
}

export function isInteractiveSelectionEvent(event: MouseEvent, sel: Selection | null): boolean {
  const target = event.target && typeof event.target === 'object' && 'nodeType' in event.target
    ? closestElement(event.target as Node)
    : null
  if (!target) return false
  if (target.closest(INTERACTIVE_TARGET_SELECTOR)) return true
  const linkLike = target.closest(LINK_LIKE_SELECTOR)
  if (!linkLike) return false
  // Allow drag-selecting across prose that happens to end on an inline link,
  // but ignore clicks/double-clicks whose selection stays inside the link or control.
  if (!sel || sel.isCollapsed || sel.rangeCount === 0) return true
  const range = sel.getRangeAt(0)
  const start = closestElement(range.startContainer)
  const end = closestElement(range.endContainer)
  return Boolean(start && end && linkLike.contains(start) && linkLike.contains(end))
}

export interface SelectionCaptureScheduler {
  handleMouseUp: (event: MouseEvent, capture: () => void, container?: Element | null) => void
  cancel: () => void
}

/**
 * Schedules selection capture on `mouseup`:
 * - Ignores non-primary mouse buttons and interactive targets.
 * - Captures drag selections (`event.detail <= 1`) immediately.
 * - Delays multi-click selections (`event.detail >= 2`) so a rapid follow-up click
 *   (e.g. triple-click) cancels the pending popup instead of clicking through into it.
 */
export function createSelectionCapture(delayMs = MULTI_CLICK_CAPTURE_DELAY_MS): SelectionCaptureScheduler {
  let timer: ReturnType<typeof setTimeout> | null = null
  let cancelListenersBound = false

  function onCancelEvent(ev: Event) {
    if (ev.type === 'keydown' && (ev as KeyboardEvent).key !== 'Escape') return
    cancel()
  }

  function bindCancelListeners() {
    if (cancelListenersBound || typeof document === 'undefined') return
    cancelListenersBound = true
    document.addEventListener('pointerdown', onCancelEvent, true)
    document.addEventListener('mousedown', onCancelEvent, true)
    document.addEventListener('copy', onCancelEvent, true)
    document.addEventListener('keydown', onCancelEvent, true)
  }

  function unbindCancelListeners() {
    if (!cancelListenersBound || typeof document === 'undefined') return
    cancelListenersBound = false
    document.removeEventListener('pointerdown', onCancelEvent, true)
    document.removeEventListener('mousedown', onCancelEvent, true)
    document.removeEventListener('copy', onCancelEvent, true)
    document.removeEventListener('keydown', onCancelEvent, true)
  }

  function cancel() {
    if (timer !== null) {
      clearTimeout(timer)
      timer = null
    }
    unbindCancelListeners()
  }

  function handleMouseUp(event: MouseEvent, capture: () => void, container?: Element | null) {
    cancel()
    if (event.button !== 0) return
    const sel = typeof window !== 'undefined' ? window.getSelection() : null
    if (isInteractiveSelectionEvent(event, sel)) return
    const host = container ?? (event.currentTarget instanceof Element ? event.currentTarget : null)
    if (host && !isSelectionInside(host, sel)) return

    if (event.detail >= 2) {
      bindCancelListeners()
      timer = setTimeout(() => {
        timer = null
        unbindCancelListeners()
        const latest = typeof window !== 'undefined' ? window.getSelection() : null
        if (host && !isSelectionInside(host, latest)) return
        capture()
      }, delayMs)
      return
    }

    capture()
  }

  return { handleMouseUp, cancel }
}
