import { markRaw } from 'vue'
import { reduceAgendaOrScheduledEvent } from './projectorAgenda'
import {
  findTurn,
  markRawSafe,
  recomputeUsageWindows,
  type ProjectedState,
  type ReduceEventOptions,
  type ReduceResult,
} from './projectorState'
import { reduceThreadEvent } from './projectorThread'
import { reduceTurnEvent } from './projectorTurn'
import type {
  AnchorView,
  ArtifactView,
  JournalEvent,
  LearnTopicView,
  ScratchView,
  SnapshotView,
} from './types'

export {
  createEmptyState,
  deletedTurnIds,
  prepareTurnView,
  recomputeUsageWindows,
  type ProjectedState,
  type ReduceEventOptions,
  type ReduceResult,
} from './projectorState'
export { projectAgenda } from './projectorAgenda'
export { upsertThreadLocally } from './projectorThread'

// Pure deterministic reducer mirroring Go's kernel/projection engine.
// Returns 'gap' when seq continuity breaks or server requests __resync__, so caller
// re-bootstraps cleanly instead of silently dropping missed events.
export function reduceEvent(
  state: ProjectedState,
  ev: JournalEvent,
  opts?: ReduceEventOptions,
): ReduceResult {
  if (ev.kind === '__resync__') {
    return 'gap'
  }
  const firstSeq = opts?.mergedFromSeq ?? ev.seq
  if (ev.seq <= state.lastSeq) {
    return 'ignored'
  }
  if (firstSeq > state.lastSeq + 1) {
    return 'gap'
  }
  state.lastSeq = ev.seq

  const agendaHandled = reduceAgendaOrScheduledEvent(state, ev)
  if (agendaHandled !== null) {
    return agendaHandled
  }

  if (ev.kind !== 'turn.text_delta' && ev.kind !== 'turn.thought_delta') {
    state.recentEvents.unshift(markRaw(ev))
    if (state.recentEvents.length > 80) {
      state.recentEvents.pop()
    }
  }

  if (reduceThreadEvent(state, ev)) {
    return 'applied'
  }

  // The thread GET contains the timeline only. Even when it covers this event,
  // continue advancing the global cursor, thread metadata, queue and usage.
  const covered = !!ev.threadId && (state.hydratedSeqByThread[ev.threadId] || 0) >= ev.seq
  if (reduceTurnEvent(state, ev, covered)) {
    return 'applied'
  }

  const { kind, payload: p } = ev
  switch (kind) {
    case 'snapshot.created': {
      const snap: SnapshotView = markRawSafe({
        ...p,
        workspaceId: p.workspaceId || ev.workspaceId || '',
        createdAt: ev.ts,
      })
      state.snapshots.push(snap)
      if (state.snapshots.length > 100) {
        state.snapshots = state.snapshots.slice(-100)
      }
      const turn = findTurn(state, snap.threadId, snap.turnId)
      if (turn) turn.snapshot = snap
      break
    }

    case 'artifact.upserted': {
      const art: ArtifactView = markRawSafe({ ...p, updatedAt: ev.ts })
      const idx = state.artifacts.findIndex((a) => a.id === art.id)
      if (idx >= 0) state.artifacts[idx] = art
      else state.artifacts.unshift(art)
      break
    }

    case 'anchor.created': {
      const anc: AnchorView = { ...p, messages: p.messages || [], updatedAt: ev.ts }
      state.anchors.push(anc)
      break
    }

    case 'anchor.updated': {
      const anc = state.anchors.find((a) => a.id === p.id)
      if (anc) {
        if (p.status) anc.status = p.status
        if (typeof p.note === 'string' && p.note) anc.note = p.note
        if (typeof p.intent === 'string' && p.intent) anc.intent = p.intent
        if (typeof p.snapshotId === 'string' && p.snapshotId) anc.snapshotId = p.snapshotId
        anc.updatedAt = ev.ts
      }
      break
    }

    case 'anchor.replied': {
      const anc = state.anchors.find((a) => a.id === p.anchorId)
      if (anc) {
        anc.messages ||= []
        anc.messages.push({ role: p.role, actorId: p.actorId, content: p.content, createdAt: ev.ts })
        anc.updatedAt = ev.ts
      }
      break
    }

    case 'anchor.deleted':
      state.anchors = state.anchors.filter((a) => a.id !== p.id)
      break

    case 'scratch.created': {
      const sc: ScratchView = {
        ...p,
        status: p.status || 'open',
        createdAt: p.createdAt || ev.ts,
        updatedAt: ev.ts,
      }
      state.scratches = [sc, ...state.scratches.filter((x) => x.id !== sc.id)]
      break
    }

    case 'scratch.updated': {
      const sc = state.scratches.find((x) => x.id === p.id)
      if (sc) {
        if (typeof p.workspaceId === 'string') sc.workspaceId = p.workspaceId
        if (typeof p.title === 'string') sc.title = p.title
        if (typeof p.content === 'string') sc.content = p.content
        if (p.status) sc.status = p.status
        if (Array.isArray(p.tags)) sc.tags = [...p.tags]
        sc.updatedAt = ev.ts
      }
      break
    }

    case 'scratch.deleted':
      state.scratches = state.scratches.filter((x) => x.id !== p.id)
      break

    case 'learn.topic.upserted': {
      const idx = state.learnTopics.findIndex((x) => x.id === p.id)
      const existing = idx >= 0 ? state.learnTopics[idx] : undefined
      const incomingHistory = Array.isArray(p.retellHistory) ? p.retellHistory : []
      const topic: LearnTopicView = {
        ...p,
        retellHistory: incomingHistory.length > 0 ? incomingHistory : existing?.retellHistory || [],
        updatedAt: ev.ts,
      }
      if (idx >= 0) state.learnTopics[idx] = topic
      else state.learnTopics.unshift(topic)
      break
    }

    case 'learn.retell.logged': {
      const topic = state.learnTopics.find((x) => x.id === p.topicId)
      if (topic) {
        topic.retellHistory ||= []
        topic.retellHistory.push({ ...p.attempt, createdAt: ev.ts })
        topic.masteryScore = p.masteryScore
        topic.updatedAt = ev.ts
      }
      break
    }

    case 'usage.recorded': {
      const costSource = p.costSource === 'reported' || p.costSource === 'estimated' ? p.costSource : 'unavailable'
      const costUsd = costSource === 'unavailable' ? 0 : p.costUsd || 0
      const hasTokenValues = (p.inputTokens || 0) > 0 || (p.outputTokens || 0) > 0
      const tokensReported = p.tokensReported === true || (p.tokensReported === undefined && hasTokenValues)
      state.usage.costTotalUsd += costUsd
      if (tokensReported) state.usage.tokensTotal += (p.inputTokens || 0) + (p.outputTokens || 0)
      else state.usage.unknownTokenTurns += 1
      if (costSource === 'unavailable') state.usage.unpricedTurns += 1
      state.usage.turnsTotal += 1
      state.recentUsage.push(
        markRawSafe({
          threadId: p.threadId || ev.threadId || '',
          actorId: p.actorId || ev.actorId || '',
          model: p.model || '',
          inputTokens: tokensReported ? p.inputTokens || 0 : 0,
          cachedReadTokens: tokensReported ? p.cachedReadTokens || 0 : 0,
          tokensReported,
          costSource,
          outputTokens: tokensReported ? p.outputTokens || 0 : 0,
          costUsd,
          durationMs: p.durationMs || 0,
          ts: ev.ts,
        }),
      )
      recomputeUsageWindows(state)
      break
    }
  }
  return 'applied'
}
