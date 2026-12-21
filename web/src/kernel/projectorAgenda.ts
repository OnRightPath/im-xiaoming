import { t as tr } from '@/i18n'
import type { AgendaFact, AgendaRun, AgendaState } from './journal.generated'
import type { ProjectedState, ReduceResult } from './projectorState'
import type { JournalEvent } from './types'

export function projectAgenda(state: AgendaState, seq: number, { item, run }: AgendaFact): void {
  if (seq <= state.seq) return
  if (item) state.items[item.id] = item
  if (run) {
    const history: AgendaRun[] = [run]
    for (const prior of state.runs[run.itemId] || []) {
      if (prior.id === run.id) continue
      const resolved =
        prior.status === 'uncertain' &&
        run.trigger === 'retry' &&
        prior.key === run.key &&
        prior.attempt < run.attempt
      if (history.length < 20 || prior.status === 'running' || (prior.status === 'uncertain' && !resolved)) {
        history.push(resolved ? { ...prior, status: 'verified', summary: tr('已确认未执行并重试') } : prior)
      }
    }
    state.runs[run.itemId] = history
  }
  state.seq = seq
}

/**
 * Handles background scheduled-thread tracking and `agenda.*` events.
 * Returns a `ReduceResult` when the event is fully handled, or `null` to continue normal reduction.
 */
export function reduceAgendaOrScheduledEvent(
  state: ProjectedState,
  ev: JournalEvent,
): ReduceResult | null {
  // Consume the journal sequence without publishing background turns as dialogue.
  if (ev.kind === 'thread.created' && ev.payload.scheduledJobId) {
    const id = ev.payload.id || ev.threadId
    if (id) state.scheduledThreads.add(id)
    return 'ignored'
  }
  if (ev.kind.startsWith('agenda.')) {
    if (ev.seq <= state.agenda.seq) return 'ignored'
    projectAgenda(state.agenda, ev.seq, ev.payload as AgendaFact)
    return 'applied'
  }
  if (
    ev.threadId &&
    state.scheduledThreads.has(ev.threadId) &&
    (ev.kind === 'turn.permission.requested' || ev.kind === 'turn.permission.resolved')
  ) {
    if (ev.seq <= state.agenda.seq) return 'ignored'
    const run = Object.values(state.agenda.runs)
      .flat()
      .find((entry) => entry.status === 'running' && entry.threadId === ev.threadId)
    const request = ev.payload.requestId
    if (run && request) {
      const approvals = { ...run.approvals }
      if (ev.kind === 'turn.permission.requested') {
        approvals[request] = { turnId: ev.turnId || '', permission: ev.payload }
      } else {
        delete approvals[request]
      }
      projectAgenda(state.agenda, ev.seq, { run: { ...run, approvals } })
      return 'applied'
    }
  }
  if (
    ev.threadId &&
    state.scheduledThreads.has(ev.threadId) &&
    (ev.kind.startsWith('turn.') || ev.kind.startsWith('thread.'))
  ) {
    return 'ignored'
  }
  return null
}
