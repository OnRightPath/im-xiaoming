import { onBeforeUnmount, type Ref } from 'vue'

let coarsePointerMql: MediaQueryList | null = null
let coarsePointerCached: boolean | null = null

/**
 * Cached coarse-pointer check so keydown handlers never re-evaluate
 * `window.matchMedia('(pointer: coarse)')` on every keystroke.
 */
export function isCoarsePointer(): boolean {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
    return false
  }
  if (coarsePointerCached === null) {
    coarsePointerMql = window.matchMedia('(pointer: coarse)')
    coarsePointerCached = coarsePointerMql.matches
    const onChange = (ev: MediaQueryListEvent) => {
      coarsePointerCached = ev.matches
    }
    coarsePointerMql.addEventListener?.('change', onChange)
  }
  return coarsePointerCached
}

function countNewlines(text: string): number {
  let count = 0
  let idx = text.indexOf('\n')
  while (idx !== -1) {
    count++
    idx = text.indexOf('\n', idx + 1)
  }
  return count
}

/**
 * rAF-coalesced textarea auto-resizer that avoids write-before-read layout thrash:
 * - Clearing to empty skips `scrollHeight` reads entirely.
 * - Growing text never resets `height = 'auto'` before measuring, and skips style writes
 *   when the clamped height is unchanged (or already capped at `maxHeight`).
 * - Shrinking text only resets `height = 'auto'` when previously expanded above 1 line.
 */
export function useAutoResizeTextarea(
  elRef: Ref<HTMLTextAreaElement | null>,
  maxHeight = 210,
) {
  let rafId: number | null = null
  let pendingVal: string | undefined
  let lastWrittenHeight = 0 // 0 means natural 1-line height (`style.height = ''`)
  let baseHeight = 0
  let prevLen = 0
  let prevNewlines = 0

  function cancelPending() {
    if (rafId !== null && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(rafId)
    }
    rafId = null
  }

  function applyNow(explicitVal?: string) {
    const el = elRef.value
    if (!el) return
    const text = explicitVal !== undefined ? explicitVal : el.value
    if (!text) {
      prevLen = 0
      prevNewlines = 0
      if (lastWrittenHeight !== 0 || el.style.height) {
        el.style.height = ''
        lastWrittenHeight = 0
      }
      return
    }

    const len = text.length
    const nl = countNewlines(text)
    const mayHaveShrunk = len < prevLen || nl < prevNewlines
    prevLen = len
    prevNewlines = nl

    // Already at natural single-line height and text only got shorter -> cannot shrink further.
    if (mayHaveShrunk && lastWrittenHeight === 0) {
      return
    }

    // Already capped at maxHeight and text only grew -> height cannot increase further.
    if (!mayHaveShrunk && lastWrittenHeight >= maxHeight) {
      return
    }

    if (mayHaveShrunk) {
      el.style.height = 'auto'
    }

    const scrollH = el.scrollHeight
    if (scrollH <= 0) {
      if (mayHaveShrunk) {
        el.style.height = ''
        lastWrittenHeight = 0
      }
      return
    }

    if (baseHeight === 0 && nl === 0 && lastWrittenHeight === 0) {
      // The first input can be an entire wrapped draft, already taller than its field.
      baseHeight = el.clientHeight || scrollH
    }

    const clamped = Math.min(scrollH, maxHeight)
    if (baseHeight > 0 && clamped <= baseHeight) {
      if (lastWrittenHeight !== 0 || el.style.height) {
        el.style.height = ''
        lastWrittenHeight = 0
      }
      return
    }

    if (clamped !== lastWrittenHeight) {
      el.style.height = `${clamped}px`
      lastWrittenHeight = clamped
    }
  }

  function scheduleResize(explicitVal?: string) {
    pendingVal = explicitVal
    // Fast path for clearing to empty (no layout read needed).
    const val = explicitVal !== undefined ? explicitVal : elRef.value?.value
    if (val === '') {
      cancelPending()
      applyNow('')
      return
    }
    if (typeof requestAnimationFrame !== 'function') {
      applyNow(explicitVal)
      return
    }
    if (rafId !== null) return
    rafId = requestAnimationFrame(() => {
      rafId = null
      const v = pendingVal
      pendingVal = undefined
      applyNow(v)
    })
  }

  function resetHeight() {
    cancelPending()
    pendingVal = undefined
    prevLen = 0
    prevNewlines = 0
    lastWrittenHeight = 0
    if (elRef.value && elRef.value.style.height) {
      elRef.value.style.height = ''
    }
  }

  onBeforeUnmount(() => {
    cancelPending()
  })

  return {
    scheduleResize,
    applyNow,
    resetHeight,
  }
}
