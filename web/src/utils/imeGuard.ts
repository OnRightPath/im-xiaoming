/**
 * Cross-browser / Cross-IME Composition Guard
 *
 * Prevents IME candidate confirmation (especially pressing Enter in Safari,
 * macOS WKWebView, WeType, Sogou, Rime, or Linux fcitx/ibus) from prematurely
 * triggering message send or form submission.
 *
 * Covers four real-world failure modes:
 * 1. Standard active composition: `e.isComposing === true`.
 * 2. WebKit bug #165004 (Safari / macOS WKWebView): `compositionend` fires BEFORE
 *    the confirming `keydown(Enter)`, leaving `e.isComposing === false` while
 *    `e.keyCode === 229` (VK_PROCESSKEY) or `e.key === 'Process'`.
 * 3. Buggy WebViews where `e.isComposing` is false between `compositionstart`
 *    and `compositionend`.
 * 4. Third-party IMEs where `compositionend` fires immediately before the
 *    confirming `keydown(Enter)` with both `e.isComposing === false` and
 *    `e.keyCode === 13`.
 */

const IME_PROCESS_KEY_CODE = 229
const POST_COMPOSITION_END_GRACE_MS = 120
const PRE_END_NON_ENTER_COMMIT_WINDOW_MS = 60

const NON_ENTER_COMMIT_KEYS = new Set([
  'Space',
  ' ',
  'Escape',
  'Backspace',
  'Digit1',
  'Digit2',
  'Digit3',
  'Digit4',
  'Digit5',
  'Digit6',
  'Digit7',
  'Digit8',
  'Digit9',
  'Numpad1',
  'Numpad2',
  'Numpad3',
  'Numpad4',
  'Numpad5',
  'Numpad6',
  'Numpad7',
  'Numpad8',
  'Numpad9',
  '1',
  '2',
  '3',
  '4',
  '5',
  '6',
  '7',
  '8',
  '9',
])

interface TargetImeState {
  composing: boolean
  lastCompositionEndAt: number
  lastComposingKeydownId: string
  lastComposingKeydownAt: number
  endedByNonEnterKey: boolean
  postEndKeydownConsumed: boolean
}

const targetStates = new WeakMap<EventTarget, TargetImeState>()
const classifiedKeydowns = new WeakMap<KeyboardEvent, boolean>()
const installedDocs = new WeakSet<Document>()

function nowMs(): number {
  return typeof performance !== 'undefined' && typeof performance.now === 'function'
    ? performance.now()
    : Date.now()
}

function getOrCreateState(target: EventTarget | null): TargetImeState | null {
  if (!target) return null
  let state = targetStates.get(target)
  if (!state) {
    state = {
      composing: false,
      lastCompositionEndAt: -1,
      lastComposingKeydownId: '',
      lastComposingKeydownAt: -1,
      endedByNonEnterKey: false,
      postEndKeydownConsumed: false,
    }
    targetStates.set(target, state)
  }
  return state
}

export function isEnterKey(e: KeyboardEvent): boolean {
  return (
    e.key === 'Enter' ||
    e.code === 'Enter' ||
    e.code === 'NumpadEnter' ||
    e.keyCode === 13 ||
    e.which === 13
  )
}

function evaluateKeydown(e: KeyboardEvent, t: number): boolean {
  if (e.isComposing) return true

  const legacyCode = e.keyCode || e.which || 0
  if (legacyCode === IME_PROCESS_KEY_CODE || e.key === 'Process') return true

  const state = e.target ? targetStates.get(e.target) : undefined
  if (!state) return false

  if (state.composing) return true

  if (
    isEnterKey(e) &&
    state.lastCompositionEndAt >= 0 &&
    !state.postEndKeydownConsumed &&
    !state.endedByNonEnterKey &&
    t - state.lastCompositionEndAt >= 0 &&
    t - state.lastCompositionEndAt <= POST_COMPOSITION_END_GRACE_MS
  ) {
    return true
  }

  return false
}

export function installImeGuard(doc: Document | undefined = typeof document !== 'undefined' ? document : undefined): () => void {
  if (!doc || installedDocs.has(doc)) return () => {}
  installedDocs.add(doc)

  const onCompositionStart = (e: Event) => {
    const state = getOrCreateState(e.target)
    if (!state) return
    state.composing = true
    state.lastComposingKeydownId = ''
    state.lastComposingKeydownAt = -1
    state.endedByNonEnterKey = false
    state.postEndKeydownConsumed = false
  }

  const onCompositionUpdate = (e: Event) => {
    const state = getOrCreateState(e.target)
    if (!state) return
    state.composing = true
  }

  const onCompositionEnd = (e: Event) => {
    const state = getOrCreateState(e.target)
    if (!state) return
    const t = nowMs()
    state.composing = false
    state.lastCompositionEndAt = t
    state.postEndKeydownConsumed = false
    state.endedByNonEnterKey = Boolean(
      state.lastComposingKeydownId &&
        state.lastComposingKeydownAt >= 0 &&
        NON_ENTER_COMMIT_KEYS.has(state.lastComposingKeydownId) &&
        t - state.lastComposingKeydownAt >= 0 &&
        t - state.lastComposingKeydownAt <= PRE_END_NON_ENTER_COMMIT_WINDOW_MS,
    )
  }

  const onInput = (e: Event) => {
    const inputType = (e as InputEvent).inputType
    if (inputType !== 'insertFromComposition') return
    const state = getOrCreateState(e.target)
    if (!state) return
    const t = nowMs()
    if (!state.composing && (state.lastCompositionEndAt < 0 || t - state.lastCompositionEndAt > 50)) {
      state.lastCompositionEndAt = t
      state.postEndKeydownConsumed = false
      state.endedByNonEnterKey = false
    }
  }

  const onKeydownCapture = (e: KeyboardEvent) => {
    const t = nowMs()
    const isIme = evaluateKeydown(e, t)
    classifiedKeydowns.set(e, isIme)

    const state = getOrCreateState(e.target)
    if (!state) return
    if (state.composing) {
      state.lastComposingKeydownId = e.code || e.key || ''
      state.lastComposingKeydownAt = t
    } else if (state.lastCompositionEndAt >= 0) {
      state.postEndKeydownConsumed = true
    }
  }

  const onKeyupCapture = (e: KeyboardEvent) => {
    const state = e.target ? targetStates.get(e.target) : undefined
    if (!state) return
    if (!state.composing && state.lastCompositionEndAt >= 0) {
      state.postEndKeydownConsumed = true
    }
  }

  const onFocusOut = (e: Event) => {
    const state = e.target ? targetStates.get(e.target) : undefined
    if (!state) return
    state.composing = false
    state.postEndKeydownConsumed = true
  }

  doc.addEventListener('compositionstart', onCompositionStart, true)
  doc.addEventListener('compositionupdate', onCompositionUpdate, true)
  doc.addEventListener('compositionend', onCompositionEnd, true)
  doc.addEventListener('input', onInput, true)
  doc.addEventListener('keydown', onKeydownCapture, true)
  doc.addEventListener('keyup', onKeyupCapture, true)
  doc.addEventListener('focusout', onFocusOut, true)

  return () => {
    doc.removeEventListener('compositionstart', onCompositionStart, true)
    doc.removeEventListener('compositionupdate', onCompositionUpdate, true)
    doc.removeEventListener('compositionend', onCompositionEnd, true)
    doc.removeEventListener('input', onInput, true)
    doc.removeEventListener('keydown', onKeydownCapture, true)
    doc.removeEventListener('keyup', onKeyupCapture, true)
    doc.removeEventListener('focusout', onFocusOut, true)
    installedDocs.delete(doc)
  }
}

export function isImeComposingEvent(e: KeyboardEvent): boolean {
  if (typeof document !== 'undefined' && !installedDocs.has(document)) {
    installImeGuard(document)
  }
  const cached = classifiedKeydowns.get(e)
  if (cached !== undefined) return cached
  return evaluateKeydown(e, nowMs())
}

export interface EnterKeyOptions {
  prevent?: boolean
  allowShift?: boolean
  exact?: boolean
}

export function handleEnterKey(
  e: KeyboardEvent,
  action: () => unknown,
  options?: EnterKeyOptions,
): boolean {
  if (isImeComposingEvent(e)) return false
  if (!isEnterKey(e)) return false
  if (!options?.allowShift && e.shiftKey) return false
  if (options?.exact && (e.ctrlKey || e.metaKey || e.altKey || e.shiftKey)) return false
  if (options?.prevent) e.preventDefault()
  action()
  return true
}
