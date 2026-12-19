import type { AgendaState, AgendaFact, AgendaRun } from './journal.generated'
import { markRaw } from 'vue'
import { isAskQuestionTool, normalizeAskToolInput } from './askQuestion'
import type {
  AnchorView,
  ArtifactView,
  AskCardItem,
  JournalEvent,
  LearnTopicView,
  ScratchView,
  SnapshotView,
  ThreadView,
  ToolView,
  TurnBlock,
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

const NON_WHITESPACE_RE = /\S/

function markRawSafe<T>(val: T): T {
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

function getThreadIndex(threads: ThreadView[]): ThreadIndexEntry {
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

function validIsoOrFallback(ts: string | undefined, fallback: string): string {
  if (!ts || ts.startsWith('0001-')) return fallback
  return ts
}

/**
 * Optimistically inserts or updates a ThreadView in ProjectedState while keeping
 * `threadIndexCache` consistent with `reduceEvent('thread.created')`.
 */
export function upsertThreadLocally(
  state: ProjectedState,
  raw: Partial<ThreadView> & { id: string },
): ThreadView {
  const nowIso = new Date().toISOString()
  const idx = state.threads.findIndex((t) => t.id === raw.id)
  const existing = idx >= 0 ? state.threads[idx] : undefined
  const th: ThreadView = {
    ...(existing || {}),
    ...raw,
    id: raw.id,
    workspaceId: raw.workspaceId ?? existing?.workspaceId ?? '',
    title: raw.title ?? existing?.title ?? '新对话',
    kind: raw.kind ?? existing?.kind ?? 'direct',
    agentId: raw.agentId ?? existing?.agentId ?? '',
    model: raw.model ?? existing?.model ?? '',
    fastMode: raw.fastMode ?? existing?.fastMode,
    thinkingEffort: raw.thinkingEffort ?? existing?.thinkingEffort ?? 'medium',
    permissionProfile: raw.permissionProfile ?? existing?.permissionProfile,
    autoApprove: raw.autoApprove ?? existing?.autoApprove ?? false,
    pinned: raw.pinned ?? existing?.pinned ?? false,
    archived: raw.archived ?? existing?.archived ?? false,
    acpSessions: raw.acpSessions || existing?.acpSessions || {},
    queue: raw.queue || existing?.queue || [],
    running: existing ? existing.running : Boolean(raw.running),
    createdAt: validIsoOrFallback(raw.createdAt, existing?.createdAt || nowIso),
    updatedAt: validIsoOrFallback(raw.updatedAt, existing?.updatedAt || nowIso),
  }
  if (idx >= 0) {
    state.threads[idx] = th
  } else {
    state.threads.unshift(th)
  }
  const tEntry = threadIndexCache.get(state.threads)
  if (tEntry) {
    tEntry.map.set(th.id, state.threads[idx >= 0 ? idx : 0])
    tEntry.len = state.threads.length
  }
  return state.threads[idx >= 0 ? idx : 0]
}

function findThread(state: ProjectedState, threadId?: string): ThreadView | undefined {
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

export function projectAgenda(state: AgendaState, seq: number, { item, run }: AgendaFact) {
  if (seq <= state.seq) return
  if (item) state.items[item.id] = item
  if (run) {
    const history: AgendaRun[] = [run]
    for (const prior of state.runs[run.itemId] || []) {
      if (prior.id === run.id) continue
      const resolved = prior.status === 'uncertain' && run.trigger === 'retry' && prior.key === run.key && prior.attempt < run.attempt
      if (history.length < 20 || prior.status === 'running' || (prior.status === 'uncertain' && !resolved)) {
        history.push(resolved ? { ...prior, status: 'verified', summary: '已确认未执行并重试' } : prior)
      }
    }
    state.runs[run.itemId] = history
  }
  state.seq = seq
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
    usage: { cost2hUsd: 0, costDailyUsd: 0, costTotalUsd: 0, tokensTotal: 0, unknownTokenTurns: 0, unpricedTurns: 0, unpriced2hTurns: 0, unpriced24hTurns: 0, turnsTotal: 0 },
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
  if (ev.threadId && state.scheduledThreads.has(ev.threadId) &&
      (ev.kind === 'turn.permission.requested' || ev.kind === 'turn.permission.resolved')) {
    if (ev.seq <= state.agenda.seq) return 'ignored'
    const run = Object.values(state.agenda.runs).flat().find(entry => entry.status === 'running' && entry.threadId === ev.threadId)
    const request = ev.payload.requestId
    if (run && request) {
      const approvals = { ...run.approvals }
      if (ev.kind === 'turn.permission.requested') approvals[request] = { turnId: ev.turnId || '', permission: ev.payload }
      else delete approvals[request]
      projectAgenda(state.agenda, ev.seq, { run: { ...run, approvals } })
      return 'applied'
    }
  }
  if (ev.threadId && state.scheduledThreads.has(ev.threadId) &&
      (ev.kind.startsWith('turn.') || ev.kind.startsWith('thread.'))) return 'ignored'

  if (ev.kind !== 'turn.text_delta' && ev.kind !== 'turn.thought_delta') {
    state.recentEvents.unshift(markRaw(ev))
    if (state.recentEvents.length > 80) {
      state.recentEvents.pop()
    }
  }

  const { kind, payload: p } = ev
  // The thread GET contains the timeline only. Even when it covers this event,
  // continue advancing the global cursor, thread metadata, queue and usage.
  const covered = !!ev.threadId && (state.hydratedSeqByThread[ev.threadId] || 0) >= ev.seq

  switch (kind) {
    case 'workspace.registered': {
      const idx = state.workspaces.findIndex((w) => w.id === p.id)
      const item: WorkspaceView = {
        id: p.id,
        name: p.name,
        path: p.path,
        archived: Boolean(p.archived),
        createdAt: ev.ts,
      }
      if (idx >= 0) state.workspaces[idx] = item
      else state.workspaces.push(item)
      break
    }

    case 'workspace.updated': {
      const ws = state.workspaces.find((w) => w.id === (ev.workspaceId || p.id))
      if (ws) {
        if (typeof p.name === 'string' && p.name.trim()) ws.name = p.name.trim()
        if (typeof p.archived === 'boolean') ws.archived = p.archived
      }
      break
    }

    case 'workspace.deleted':
      state.workspaces = state.workspaces.filter((w) => w.id !== ev.workspaceId)
      break

    // Inherited turns are history. Only the paged thread GET populates them.
    case 'thread.forked':
    case 'thread.created': {
      const id = p.id || ev.threadId
      if (!id) break
      upsertThreadLocally(state, {
        ...p,
        id,
        directory: undefined,
        pendingWrite: undefined,
        guestPhase: undefined,
        writeNotice: undefined,
        workspaceId: p.workspaceId || ev.workspaceId || '',
        acpSessions: p.acpSessions || {},
        queue: p.queue || [],
        running: false,
        createdAt: p.createdAt || ev.ts,
        updatedAt: p.updatedAt || ev.ts,
      })
      break
    }

    case 'thread.updated': {
      const th = findThread(state, ev.threadId)
      if (th) {
        if ('directory' in p) {
          th.directory = p.directory
          if (p.directory && ev.turnId) {
            const turns = state.turnsByThread[th.id]
            const source = turns?.find(turn => turn.id === ev.turnId)?.isolatedUserTurn
            const user = source && turns?.find(turn => turn.id === source)
            if (user) user.accessId = p.directory.id
          }
        }
        if ('guestPhase' in p) th.guestPhase = p.guestPhase
        if (p.pendingWrite) {
          th.pendingWrite = p.pendingWrite
          th.writeNotice = undefined
        }
        if (p.recoveringWrite && p.recoveringWrite === th.pendingWrite) th.writeNotice = p.reason
        if (p.finishedWrite && p.finishedWrite === th.pendingWrite) {
          th.pendingWrite = undefined
          th.writeNotice = undefined
        }
        if (typeof p.workspaceId === 'string' && p.workspaceId) {
          if (th.workspaceId && p.workspaceId !== th.workspaceId) {
            th.directory = undefined
            th.acpSessionId = ''
            th.acpSessions = {}
          }
          th.workspaceId = p.workspaceId
        }
        if (typeof p.title === 'string') th.title = p.title
        if (typeof p.agentId === 'string') {
          if (p.agentId !== th.agentId) th.directory = undefined
          if (th.kind !== 'group' && p.agentId && th.agentId && p.agentId !== th.agentId) {
            if (th.acpSessionId) {
              th.acpSessions = { ...(th.acpSessions || {}) }
              if (!th.acpSessions[th.agentId]) {
                th.acpSessions[th.agentId] = th.acpSessionId
              }
            }
            th.agentId = p.agentId
            th.acpSessionId = (th.acpSessions && th.acpSessions[p.agentId]) || ''
          } else {
            th.agentId = p.agentId
          }
        }
        if (typeof p.acpSessionId === 'string') {
          const owner = typeof p.acpSessionAgentId === 'string' ? p.acpSessionAgentId : ''
          if (owner) {
            th.acpSessions = { ...(th.acpSessions || {}) }
            if (p.acpSessionId) th.acpSessions[owner] = p.acpSessionId
            else delete th.acpSessions[owner]
            if (th.kind !== 'group' && owner === th.agentId) th.acpSessionId = p.acpSessionId
          } else {
            th.acpSessionId = p.acpSessionId
            if (th.kind !== 'group' && th.agentId && p.acpSessionId) {
              th.acpSessions = { ...(th.acpSessions || {}), [th.agentId]: p.acpSessionId }
            }
          }
        }
        if (p.acpSessions && typeof p.acpSessions === 'object') {
          if (Object.keys(p.acpSessions).length === 0) {
            th.acpSessions = {}
            if (th.kind !== 'group') th.acpSessionId = ''
          } else {
            const mergedSessions: Record<string, string> = { ...(th.acpSessions || {}) }
            for (const [agent, session] of Object.entries(p.acpSessions)) {
              if (typeof session !== 'string') continue
              if (session) mergedSessions[agent] = session
              else delete mergedSessions[agent]
            }
            th.acpSessions = mergedSessions
            if (th.kind !== 'group' && th.agentId && typeof mergedSessions[th.agentId] === 'string') {
              th.acpSessionId = mergedSessions[th.agentId]
            }
          }
        }
        if (typeof p.model === 'string') th.model = p.model
        if (typeof p.mode === 'string') th.mode = p.mode
        if (typeof p.fastMode === "string") th.fastMode = p.fastMode
        if (typeof p.thinkingEffort === 'string') th.thinkingEffort = p.thinkingEffort
        if (typeof p.autoApprove === 'boolean') {
          th.autoApprove = p.autoApprove
          th.permissionProfile = undefined
        }
        if (p.permissionProfile === 'strict' || p.permissionProfile === 'daily' || p.permissionProfile === 'trusted' || p.permissionProfile === 'auto') {
          th.permissionProfile = p.permissionProfile
        }
        if (typeof p.pinned === 'boolean') th.pinned = p.pinned
        if (typeof p.archived === 'boolean') th.archived = p.archived
        if (typeof p.reviewedSeq === 'number' && p.reviewedSeq > (th.reviewedSeq || 0)) {
          th.reviewedSeq = p.reviewedSeq
        }
        if (typeof p.groupMode === 'string') th.groupMode = p.groupMode
        if (typeof p.groupHostId === 'string') th.groupHostId = p.groupHostId
        if (Array.isArray(p.groupMembers)) th.groupMembers = p.groupMembers.filter((x: unknown): x is string => typeof x === 'string')
        if (p.preserveUpdatedAt !== true) {
          th.updatedAt = ev.ts
        }
      }
      break
    }

    case 'thread.deleted':
      state.threads = state.threads.filter((t) => t.id !== ev.threadId)
      if (ev.threadId) {
        delete state.turnsByThread[ev.threadId]
        delete state.hydratedSeqByThread[ev.threadId]
      }
      break

    case 'turn.deleted': {
      if (!ev.threadId) break
      const removeSet = deletedTurnIds(ev)
      if (!covered && removeSet.size > 0 && state.turnsByThread[ev.threadId]) {
        state.turnsByThread[ev.threadId] = state.turnsByThread[ev.threadId].filter((t) => !removeSet.has(t.id))
      }
      const th = findThread(state, ev.threadId)
      if (th) {
        th.acpSessionId = ''
        th.acpSessions = {}
        const list = state.turnsByThread[ev.threadId] || []
        th.running = list.some((t) => t.status === 'streaming')
        th.updatedAt = ev.ts
      }
      break
    }

    case 'turn.user_message': {
      if (!ev.threadId) break
      const list = (state.turnsByThread[ev.threadId] ||= [])
      const turnId = ev.turnId || ev.id
      const existing = list.find((t) => t.id === turnId)
      if (!covered && existing && p.isolatedTargets) existing.isolatedTargets = p.isolatedTargets
      if (!covered && existing && p.accessId) existing.accessId = p.accessId
      if (!covered && !existing) {
        const content = p.content || ''
        list.push({
          id: turnId,
          threadId: ev.threadId,
          role: 'user',
          ...(p.isolatedTargets ? { isolatedTargets: p.isolatedTargets } : {}),
          ...(p.accessId ? { accessId: p.accessId } : {}),
          actorId: ev.actorId || 'user',
          content,
          hasContent: Boolean(content && NON_WHITESPACE_RE.test(content)),
          hasThinking: false,
          status: 'done',
          createdAt: ev.ts,
        })
      }
      touchThread(state, ev.threadId, ev.ts)
      break
    }

    case 'turn.started': {
      if (!ev.threadId) break
      if (!covered) addAssistantTurn(state, ev, ev.threadId)
      const th = findThread(state, ev.threadId)
      if (th) {
        th.running = true
        th.updatedAt = ev.ts
      }
      break
    }

    case 'turn.text_delta': {
      if (covered) break
      const turn = findTurn(state, ev.threadId, ev.turnId)
      const delta = p.text || ''
      if (turn && delta) {
        appendTurnText(turn, delta)
        if (!turn.hasContent && NON_WHITESPACE_RE.test(delta)) {
          turn.hasContent = true
        }
      }
      break
    }

    case 'turn.thought_delta': {
      if (covered) break
      const turn = findTurn(state, ev.threadId, ev.turnId)
      const delta = p.text || ''
      if (turn && delta) {
        appendTurnThought(turn, delta)
        if (!turn.hasThinking && NON_WHITESPACE_RE.test(delta)) {
          turn.hasThinking = true
        }
      }
      break
    }

    case 'turn.tool': {
      if (covered) break
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (!turn) break
      turn.tools ||= []
      const tv = p as ToolView
      const existing = turn.tools.find((t) => t.toolCallId === tv.toolCallId)
      const wasAskTool = existing ? isAskQuestionTool(existing) : false
      let targetTool: ToolView
      if (existing) {
        if (tv.title) existing.title = tv.title
        if (tv.kind) existing.kind = tv.kind
        if (tv.status) existing.status = tv.status
        if (tv.rawInput !== undefined) existing.rawInput = markRawSafe(tv.rawInput)
        if (tv.rawOutput !== undefined) existing.rawOutput = markRawSafe(tv.rawOutput)
        if (tv.hasDetails !== undefined) existing.hasDetails = tv.hasDetails
        targetTool = existing
      } else {
        targetTool = {
          ...tv,
          rawInput: markRawSafe(tv.rawInput),
          rawOutput: markRawSafe(tv.rawOutput),
        }
        turn.tools.push(targetTool)
        recordTurnToolBlock(turn, tv.toolCallId)
      }
      const isNowAskTool = isAskQuestionTool(targetTool)
      if (wasAskTool || isNowAskTool) {
        const cards = deriveAskCardsFromTools(
          ev.threadId ? state.turnsByThread[ev.threadId] : undefined,
          turn,
        )
        if (cards.length > 0) {
          turn.askCards = markRawSafe(cards)
        } else if (wasAskTool && !isNowAskTool) {
          turn.askCards = undefined
        }
      }
      break
    }

    case 'turn.background': {
      if (covered) break
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (turn?.status === 'streaming') turn.background = true
      break
    }

    case 'turn.context': {
      const turn = ev.threadId && !covered ? findTurn(state, ev.threadId, ev.turnId) : undefined
      if (turn?.status === 'streaming' && (p.contextSize > 0 || p.contextUsed > 0)) {
        turn.contextSize = p.contextSize
        turn.contextUsed = p.contextUsed
      }
      break
    }

    case 'turn.plan': {
      if (covered) break
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (turn && Array.isArray(p)) turn.plan = markRawSafe(p)
      break
    }

    case 'turn.patch': {
      if (covered) break
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (turn && p.id) turn.patch = markRawSafe({ ...p })
      break
    }

    case 'turn.permission.requested': {
      if (covered) break
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (turn) {
        turn.permissions ||= []
        if (p.requestId && turn.permissions.some((perm) => perm.requestId === p.requestId)) break
        turn.permissions.push({
          ...p,
          title: p.title || '',
          rawInput: markRawSafe(p.rawInput),
          options: markRawSafe(p.options || []),
          status: 'pending',
        })
        recordTurnPermissionBlock(turn, p.requestId)
      }
      break
    }

    case 'turn.permission.resolved': {
      if (covered) break
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (turn) {
        turn.permissions ||= []
        const perm = turn.permissions.find((x) => x.requestId === p.requestId)
        if (perm) {
          perm.decision = p.optionId
          if (p.project) perm.project = markRawSafe(p.project)
          perm.status = !p.optionId || String(p.optionId).startsWith('reject') ? 'denied' : 'approved'
        } else if (p.auto && p.requestId) {
          turn.permissions.push({
            requestId: p.requestId,
            toolCallId: p.toolCallId,
            title: p.title || '',
            options: markRaw([]),
            status: !p.optionId || String(p.optionId).startsWith('reject') ? 'denied' : 'approved',
            decision: p.optionId,
          })
          recordTurnPermissionBlock(turn, p.requestId)
        }
      }
      break
    }

    case 'turn.interrupted':
    case 'turn.completed': {
      if (!covered && ev.kind === 'turn.interrupted' && p.startFailed && ev.threadId && findThread(state, ev.threadId)) {
        addAssistantTurn(state, ev, ev.threadId)
      }
      const turn = covered ? undefined : findTurn(state, ev.threadId, ev.turnId)
      const finalStatus = p.status || (ev.kind === 'turn.interrupted' ? 'cancelled' : 'done')
      if (turn) {
        turn.status = finalStatus
        turn.background = false
        if (ev.kind === 'turn.interrupted' && typeof p.recoveryForTurnId === 'string' && p.recoveryForTurnId) {
          turn.recoveryForTurnId = p.recoveryForTurnId
        }
        if ((ev.kind === 'turn.interrupted' || finalStatus !== 'done') && turn.permissions?.length) {
          for (let i = 0; i < turn.permissions.length; i++) {
            if (turn.permissions[i].status === 'pending') {
              turn.permissions[i].status = 'cancelled'
            }
          }
        }
        if (p.askCards) turn.askCards = markRawSafe(p.askCards)
        if (p.error && !turn.content) {
          appendTurnText(turn, `Error: ${p.error}`)
          turn.hasContent = true
        }
        const hasTokenValues = (p.inputTokens || 0) > 0 || (p.outputTokens || 0) > 0
        const tokensReported = p.tokensReported === true || (p.tokensReported === undefined && hasTokenValues)
        turn.tokensReported = tokensReported
        turn.inputTokens = tokensReported ? p.inputTokens || 0 : 0
        turn.cachedReadTokens = tokensReported ? p.cachedReadTokens || 0 : 0
        turn.outputTokens = tokensReported ? p.outputTokens || 0 : 0
        if ((p.contextSize || 0) > 0 || (p.contextUsed || 0) > 0) {
          turn.contextSize = p.contextSize
          turn.contextUsed = p.contextUsed
        }
        const costSource = p.costSource === 'reported' || p.costSource === 'estimated' ? p.costSource : 'unavailable'
        turn.costSource = costSource
        turn.costUsd = costSource === 'unavailable' ? 0 : p.costUsd || 0
        if (typeof p.durationMs === 'number') turn.durationMs = p.durationMs
      }
      const th = findThread(state, ev.threadId)
      if (th) {
        const list = ev.threadId ? state.turnsByThread[ev.threadId] || [] : []
        th.running = list.some((t) => t.status === 'streaming')
        th.updatedAt = ev.ts
        if (!th.running) {
          th.lastCompletedSeq = ev.seq
          th.lastCompletedAt = ev.ts
          th.lastCompletedStatus = finalStatus
        }
      }
      break
    }

    case 'turn.queued': {
      const th = findThread(state, ev.threadId)
      if (th) {
        th.queue ||= []
        const existing = p.id && th.queue.find((q) => q.id === p.id)
        if (existing && p.isolatedTargets) existing.isolatedTargets = p.isolatedTargets
        if (existing && p.accessId) existing.accessId = p.accessId
        if (!existing) {
          th.queue.push({ ...p })
        }
      }
      break
    }

    case 'turn.queue_popped': {
      const th = findThread(state, ev.threadId)
      if (th && th.queue?.length) {
        if (p.id) {
          th.queue = th.queue.filter((item) => item.id !== p.id)
        } else {
          th.queue.shift()
        }
      }
      break
    }

    case 'turn.queue_revised': {
      const th = findThread(state, ev.threadId)
      if (th && Array.isArray(p.items) && p.items.length) th.queue = p.items.map((item: { id: string; content: string }) => ({ ...item }))
      break
    }
    case 'turn.queue_prioritized': {
      const th = findThread(state, ev.threadId)
      if (th && th.queue && th.queue.length > 1 && p.id) {
        const idx = th.queue.findIndex((item) => item.id === p.id)
        if (idx > 0) {
          const [picked] = th.queue.splice(idx, 1)
          th.queue.unshift(picked)
        }
      }
      break
    }

    case 'turn.queue_cleared': {
      const th = findThread(state, ev.threadId)
      if (th) th.queue = []
      break
    }

    case 'snapshot.created': {
      const snap: SnapshotView = markRawSafe({ ...p, workspaceId: p.workspaceId || ev.workspaceId || '', createdAt: ev.ts })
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

function deriveAskCardsFromTools(threadTurns: TurnView[] | undefined, current: TurnView): AskCardItem[] {
  const priorIds = new Set<string>()
  if (threadTurns?.length) {
    for (let i = 0; i < threadTurns.length; i++) {
      const t = threadTurns[i]
      if (t.id === current.id) break
      if (t.actorId !== current.actorId) continue
      const tools = t.tools
      if (!tools?.length) continue
      for (let j = 0; j < tools.length; j++) {
        const tool = tools[j]
        if (tool.toolCallId && isAskQuestionTool(tool)) {
          priorIds.add(tool.toolCallId)
        }
      }
    }
  }
  const out: AskCardItem[] = []
  const tools = current.tools
  if (!tools?.length) return out
  for (let i = 0; i < tools.length; i++) {
    const tool = tools[i]
    if (!isAskQuestionTool(tool)) continue
    if (tool.toolCallId && priorIds.has(tool.toolCallId)) continue
    const items = normalizeAskToolInput(tool.rawInput)
    if (items.length > 0) out.push(...items)
  }
  return out
}

function addAssistantTurn(state: ProjectedState, ev: JournalEvent<'turn.started' | 'turn.interrupted'>, threadId: string) {
  const p = ev.payload || {}
  const list = (state.turnsByThread[threadId] ||= [])
  const turnId = ev.turnId || ev.id
  if (!list.some((t) => t.id === turnId)) {
    list.push({
      id: turnId,
      threadId,
      role: 'assistant',
      actorId: ev.actorId || 'agent',
      actorName: p.actorName || ev.actorId,
      ...(p.isolatedUserTurn ? { isolatedUserTurn: p.isolatedUserTurn } : {}),
      model: p.model || '',
      content: '',
      thinking: '',
      hasContent: false,
      hasThinking: false,
      blocks: [],
      tools: [],
      plan: markRaw([]),
      permissions: [],
      status: 'streaming',
      createdAt: ev.ts,
    })
  }
}

function phaseSeparator(existing: string, incoming: string): string {
  if (!existing || !incoming) return ''
  let trailing = 0
  for (let i = existing.length - 1; i >= 0 && existing[i] === '\n' && trailing < 2; i--) {
    trailing++
  }
  let leading = 0
  for (let i = 0; i < incoming.length && incoming[i] === '\n' && leading < 2; i++) {
    leading++
  }
  const need = 2 - (trailing + leading)
  if (need === 2) return '\n\n'
  if (need === 1) return '\n'
  return ''
}

function ensureTurnBlocks(turn: TurnView): TurnBlock[] {
  if (turn.blocks) return turn.blocks
  const seeded: TurnBlock[] = []
  if (turn.thinking || turn.thinkingOmitted) {
    seeded.push({
      kind: 'thought',
      text: turn.thinking || '',
      omitted: Boolean(turn.thinkingOmitted),
    })
  }
  if (turn.tools?.length) {
    const ids = turn.tools.map((t) => t.toolCallId).filter(Boolean)
    if (ids.length) seeded.push({ kind: 'tool_group', toolCallIds: ids })
  }
  if (turn.permissions?.length) {
    for (const perm of turn.permissions) {
      if (perm.requestId) seeded.push({ kind: 'permission', requestId: perm.requestId })
    }
  }
  if (turn.content) {
    seeded.push({ kind: 'text', text: turn.content })
  }
  turn.blocks = seeded
  return seeded
}

function appendTurnText(turn: TurnView, delta: string) {
  if (!delta) return
  const blocks = ensureTurnBlocks(turn)
  const last = blocks[blocks.length - 1]
  if (last && last.kind === 'text') {
    last.text = (last.text || '') + delta
    turn.content += delta
    return
  }
  if (turn.content) {
    turn.content += phaseSeparator(turn.content, delta)
  }
  turn.content += delta
  blocks.push({ kind: 'text', text: delta })
}

function appendTurnThought(turn: TurnView, delta: string) {
  if (!delta) return
  const blocks = ensureTurnBlocks(turn)
  const last = blocks[blocks.length - 1]
  if (last && last.kind === 'thought') {
    last.text = (last.text || '') + delta
    turn.thinking = (turn.thinking || '') + delta
    return
  }
  if (turn.thinking) {
    turn.thinking += phaseSeparator(turn.thinking, delta)
  }
  turn.thinking = (turn.thinking || '') + delta
  blocks.push({ kind: 'thought', text: delta })
}

function recordTurnToolBlock(turn: TurnView, toolCallId?: string) {
  if (!toolCallId) return
  const blocks = ensureTurnBlocks(turn)
  const last = blocks[blocks.length - 1]
  if (last && last.kind === 'tool_group') {
    last.toolCallIds ||= []
    if (!last.toolCallIds.includes(toolCallId)) {
      last.toolCallIds.push(toolCallId)
    }
    return
  }
  blocks.push({ kind: 'tool_group', toolCallIds: [toolCallId] })
}

function recordTurnPermissionBlock(turn: TurnView, requestId?: string) {
  if (!requestId) return
  const blocks = ensureTurnBlocks(turn)
  if (blocks.some((b) => b.kind === 'permission' && b.requestId === requestId)) return
  blocks.push({ kind: 'permission', requestId })
}

function findTurn(state: ProjectedState, threadId?: string, turnId?: string): TurnView | undefined {
  if (!threadId || !turnId) return undefined
  const list = state.turnsByThread[threadId]
  if (!list) return undefined
  for (let i = list.length - 1; i >= 0; i--) {
    if (list[i].id === turnId) return list[i]
  }
  return undefined
}

function touchThread(state: ProjectedState, threadId: string, ts: string) {
  const th = findThread(state, threadId)
  if (th) th.updatedAt = ts
}
