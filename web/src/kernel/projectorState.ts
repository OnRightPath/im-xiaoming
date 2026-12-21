import type { AgendaState } from './journal.generated'
import { markRaw } from 'vue'
import type {
  AnchorView,
  ArtifactView,
  JournalEvent,
  LearnTopicView,
  ScratchView,
  SnapshotView,
  ThreadView,
  TurnView,
  UsageEntry,
  UsageSummary,
  WorkspaceView,
} from './types'

export type ReduceResult = 'applied' | 'ignored' | 'gap'

export interface ReduceEventOptions {
  /** First seq of a contiguous merged delta batch; validates continuity and updates lastSeq once. */
  mergedFromSeq?: number
}

export const NON_WHITESPACE_RE = /\S/

export function markRawSafe<T>(val: T): T {
  if (val !== null && typeof val === 'object') {
    return markRaw(val as object) as T
  }
  return val
}

/**
 * Marks immutable nested payloads on a TurnView with markRaw and hydrates O(1)
 * hasContent/hasThinking flags so reactive proxies stay shallow and thread pulse stays O(1).
 */
export function prepareTurnView(turn: TurnView): TurnView {
  if (turn.hasContent === undefined) {
    turn.hasContent = Boolean(turn.content && NON_WHITESPACE_RE.test(turn.content))
  }
  if (turn.thinkingOmitted) {
    turn.hasThinking = true
  } else if (turn.hasThinking === undefined) {
    turn.hasThinking = Boolean(turn.thinking && NON_WHITESPACE_RE.test(turn.thinking))
  }
  if (turn.plan) turn.plan = markRawSafe(turn.plan)
  if (turn.askCards) turn.askCards = markRawSafe(turn.askCards)
  if (turn.snapshot) turn.snapshot = markRawSafe(turn.snapshot)
  if (turn.tools?.length) {
    for (let i = 0; i < turn.tools.length; i++) {
      const tool = turn.tools[i]
      if (tool.rawInput !== undefined) tool.rawInput = markRawSafe(tool.rawInput)
      if (tool.rawOutput !== undefined) tool.rawOutput = markRawSafe(tool.rawOutput)
    }
  }
  if (turn.permissions?.length) {
    for (let i = 0; i < turn.permissions.length; i++) {
      const perm = turn.permissions[i]
      if (perm.rawInput !== undefined) perm.rawInput = markRawSafe(perm.rawInput)
      if (perm.options) perm.options = markRawSafe(perm.options)
    }
  }
  return turn
}

interface ThreadIndexEntry {
  len: number
  map: Map<string, ThreadView>
}

const threadIndexCache = new WeakMap<object, ThreadIndexEntry>()

export function getThreadIndex(threads: ThreadView[]): ThreadIndexEntry {
  const cached = threadIndexCache.get(threads)
  if (cached && cached.len === threads.length) {
    return cached
  }
  const map = new Map<string, ThreadView>()
  for (let i = 0; i < threads.length; i++) {
    map.set(threads[i].id, threads[i])
  }
  const entry: ThreadIndexEntry = { len: threads.length, map }
  threadIndexCache.set(threads, entry)
  return entry
}

export function syncThreadIndex(threads: ThreadView[], thread: ThreadView): void {
  const tEntry = threadIndexCache.get(threads)
  if (tEntry) {
    tEntry.map.set(thread.id, thread)
    tEntry.len = threads.length
  }
}

export function findThread(state: ProjectedState, threadId?: string): ThreadView | undefined {
  if (!threadId) return undefined
  const entry = getThreadIndex(state.threads)
  const hit = entry.map.get(threadId)
  if (hit && hit.id === threadId) return hit
  // Fallback rebuild if threads array was mutated in-place without changing length
  for (let i = 0; i < state.threads.length; i++) {
    const t = state.threads[i]
    entry.map.set(t.id, t)
    if (t.id === threadId) return t
  }
  return undefined
}

export function findTurn(state: ProjectedState, threadId?: string, turnId?: string): TurnView | undefined {
  if (!threadId || !turnId) return undefined
  const list = state.turnsByThread[threadId]
  if (!list) return undefined
  for (let i = list.length - 1; i >= 0; i--) {
    if (list[i].id === turnId) return list[i]
  }
  return undefined
}

export function touchThread(state: ProjectedState, threadId: string, ts: string): void {
  const th = findThread(state, threadId)
  if (th) th.updatedAt = ts
}

export interface ProjectedState {
  lastSeq: number
  hydratedSeqByThread: Record<string, number>
  workspaces: WorkspaceView[]
  scheduledThreads: Set<string>
  threads: ThreadView[]
  turnsByThread: Record<string, TurnView[]>
  artifacts: ArtifactView[]
  anchors: AnchorView[]
  agenda: AgendaState
  scratches: ScratchView[]
  learnTopics: LearnTopicView[]
  snapshots: SnapshotView[]
  usage: UsageSummary
  recentUsage: UsageEntry[]
  recentEvents: JournalEvent[]
}

export function createEmptyState(): ProjectedState {
  return {
    lastSeq: 0,
    hydratedSeqByThread: {},
    workspaces: [],
    scheduledThreads: new Set(),
    threads: [],
    turnsByThread: {},
    artifacts: [],
    anchors: [],
    agenda: { items: {}, runs: {}, seq: 0 },
    scratches: [],
    learnTopics: [],
    snapshots: [],
    usage: {
      cost2hUsd: 0,
      costDailyUsd: 0,
      costTotalUsd: 0,
      tokensTotal: 0,
      unknownTokenTurns: 0,
      unpricedTurns: 0,
      unpriced2hTurns: 0,
      unpriced24hTurns: 0,
      turnsTotal: 0,
    },
    recentUsage: [],
    recentEvents: [],
  }
}

export function recomputeUsageWindows(state: ProjectedState, nowMs = Date.now()): void {
  const c2h = nowMs - 2 * 60 * 60 * 1000
  const c24h = nowMs - 24 * 60 * 60 * 1000
  let cost2h = 0
  let cost24h = 0
  let unpriced2h = 0
  let unpriced24h = 0
  const kept: UsageEntry[] = []
  for (const u of state.recentUsage) {
    const t = Date.parse(u.ts)
    if (Number.isNaN(t) || t < c24h) continue
    kept.push(u)
    cost24h += u.costUsd || 0
    if (u.costSource === 'unavailable') unpriced24h += 1
    if (t >= c2h) {
      cost2h += u.costUsd || 0
      if (u.costSource === 'unavailable') unpriced2h += 1
    }
  }
  state.recentUsage = kept
  state.usage.cost2hUsd = cost2h
  state.usage.costDailyUsd = cost24h
  state.usage.unpriced2hTurns = unpriced2h
  state.usage.unpriced24hTurns = unpriced24h
}

export function deletedTurnIds(ev: JournalEvent<'turn.deleted'>): Set<string> {
  const ids = new Set<string>()
  if (ev.turnId) ids.add(ev.turnId)
  if (Array.isArray(ev.payload?.turnIds)) {
    for (const id of ev.payload.turnIds) {
      if (typeof id === 'string' && id) ids.add(id)
    }
  }
  return ids
}
