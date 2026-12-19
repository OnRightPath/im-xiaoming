import { reduceEvent, type ProjectedState } from '@/kernel/projector'
import type { JournalEvent } from '@/kernel/types'

type DeltaEvent = JournalEvent<'turn.text_delta' | 'turn.thought_delta'>

const MAX_PENDING_EVENTS = 256

// History can arrive after a chunk was buffered. Keep sequence boundaries until
// flush so each thread can discard exactly the prefix it has already loaded.
export function createStreamDeltas(state: ProjectedState, onGap: () => void, onApplied?: (event: JournalEvent) => void) {
  let pending: DeltaEvent[] = []
  let cancelFrame: (() => void) | undefined

  function clear() {
    cancelFrame?.()
    cancelFrame = undefined
    pending = []
  }

  function flush(): boolean {
    const batch = pending
    clear()
    for (let i = 0; i < batch.length;) {
      const start = i
      const first = batch[i++]
      const covered = Math.max(state.lastSeq, state.hydratedSeqByThread[first.threadId || ''] || 0)
      let tail = first
      let text = first.seq > covered ? String(first.payload?.text || '') : ''
      while (i < batch.length) {
        const next = batch[i]
        if (next.kind !== first.kind || next.threadId !== first.threadId || next.turnId !== first.turnId) break
        if (next.seq > covered) text += String(next.payload?.text || '')
        tail = next
        i++
      }
      // Even a fully covered group must advance the global stream cursor.
      const event = { ...tail, payload: { ...tail.payload, text } }
      if (reduceEvent(state, event, { mergedFromSeq: first.seq }) === 'gap') {
        onGap()
        return false
      }
      if (onApplied) {
        for (let j = start; j < i; j++) onApplied(batch[j])
      }
    }
    return true
  }

  function push(event: DeltaEvent) {
    const lastSeq = pending.at(-1)?.seq ?? state.lastSeq
    if (event.seq <= lastSeq) return
    if (event.seq !== lastSeq + 1) {
      if (flush()) onGap()
      return
    }
    pending.push(event)
    if (pending.length >= MAX_PENDING_EVENTS) {
      flush()
      return
    }
    if (cancelFrame) return
    const hidden = typeof document !== 'undefined' && document.visibilityState === 'hidden'
    if (!hidden && typeof requestAnimationFrame === 'function') {
      const frame = requestAnimationFrame(flush)
      cancelFrame = () => cancelAnimationFrame(frame)
    } else {
      const timer = setTimeout(flush, hidden ? 250 : 16)
      cancelFrame = () => clearTimeout(timer)
    }
  }

  return { push, flush, clear }
}
