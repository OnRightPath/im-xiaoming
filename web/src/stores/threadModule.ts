import { t as tr } from '@/i18n'
import { computed, ref, type ComputedRef, type Ref } from 'vue'
import { createEmptyState, reduceEvent, deletedTurnIds, prepareTurnView, upsertThreadLocally, type ProjectedState } from '@/kernel/projector'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import type { Agent, JournalEvent, SharedThreadView, SharedWorkspaceView, ThreadView, TurnView, WorkspaceView } from '@/kernel/types'
import { loadUserPrefs, saveUserPrefs } from '@/utils/userPrefs'
import { parseSharedWsKey, SHARED_THREADS_FILTER_KEY, sharedWsKey } from './shareModule'
import { applyThreadHistory, prependThreadHistory } from './threadHistory'
import { createThreadList } from './threadList'
import type { ActiveSpoke } from './stageStore'

const EXPLICIT_MENTION_RE = /(?:^|[^A-Za-z0-9._%+\-@＠])[@＠][^\s@＠`"'.,;:!?，。：；！？、/()（）[\]【】]+/

export interface ThreadModuleDeps {
  sessionEpoch: Ref<number>
  projected: ProjectedState
  sharedState: ProjectedState
  sharedThreads: ComputedRef<SharedThreadView[]>
  sharedWorkspaceByKey: ComputedRef<Record<string, SharedWorkspaceView>>
  isOwnThread: (t: ThreadView | null | undefined) => boolean
  onOwnThreadCreated?: (threadId: string, workspaceId: string) => void
  isSharedThreadUnreviewed: (t: ThreadView) => boolean
  markSharedThreadReviewed: (threadId: string, seqOverride?: number) => void
  getCurrentUser: () => { id?: number; username?: string; displayName?: string } | null
  agents: Ref<Agent[]>
  activeThreadId: Ref<string>
  draftAgentId: Ref<string>
  draftModel: Ref<string>
  draftMode: Ref<string>
  draftFastMode: Ref<'on' | 'off' | undefined>
  draftThinkingEffort: Ref<string>
  activeWorkspaceId: Ref<string>
  railFilterWorkspaceId: Ref<string>
  activeWorkspace: ComputedRef<WorkspaceView | null>
  workspaceById: ComputedRef<Record<string, WorkspaceView>>
  wsConnected: Ref<boolean>
  prefUsername: () => string
  loadAgentMeta: (agentId: string, force?: boolean) => Promise<void>
  ensureScratchWorkspace: () => Promise<string>
  closeSpoke: () => void
  getActiveSpoke: () => ActiveSpoke
  setError: (msg: string) => void
  clearError: () => void
  resync: () => Promise<void>
}

export interface CreateThreadOptions {
  workspaceId?: string
  kind?: 'direct' | 'group'
  title?: string
  agentId?: string
  model?: string
  mode?: string
  thinkingEffort?: string
  autoApprove?: boolean
  groupMode?: string
  groupHostId?: string
  groupMembers?: string[]
  persistSelection?: boolean
  /**
   * Optional spoke to keep open instead of returning to the Dialogue Hub
   * (e.g., WhiteboardStage or Canvas pointing creating its own backing thread).
   */
  preserveSpoke?: ActiveSpoke | boolean
  keepWhiteboard?: boolean
  onCreated?: (id: string) => void
}

export function makeClientId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID()
  }
  return `c-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}

const historyPageSize = 80
type HistoryPage = { seq?: number; turns?: TurnView[]; hasMore?: boolean; before?: string }

export function createThreadModule(deps: ThreadModuleDeps) {
  const { projected, sharedState, activeThreadId } = deps

  const list = createThreadList(deps)
  const { activeThread, threadById, workspaceThreads, markThreadReviewed } = list

  function stateForThreadId(threadId: string): ProjectedState {
    const th = threadById.value.get(threadId)
    return th && !deps.isOwnThread(th) ? sharedState : projected
  }

  function ownerUserIdForThread(threadId: string): number | undefined {
    const th = threadById.value.get(threadId)
    return th && !deps.isOwnThread(th) ? th.ownerUserId : undefined
  }

  const activeTurns = computed(() => {
    const tid = activeThreadId.value
    if (!tid) return []
    return stateForThreadId(tid).turnsByThread[tid] || []
  })

  const pendingSends = new Set<string>()
  const poppedQueueIds = new Set<string>()
  const uncertainSends = new Map<string, string>()
  let loadingHistory: { threadId: string; ownerUserId?: number; deleted: Set<string>; events: JournalEvent[] } | undefined
  const MAX_CACHED_THREADS = 16
  const threadCacheOrder: string[] = []
  const loadingThreadId = ref('')
  const earlierCursor = ref<Record<string, string>>({})
  const loadingEarlierThreadId = ref('')
  let loadingEarlier: { threadId: string; deleted: Set<string>; controller: AbortController } | undefined
  const threadLoadError = ref('')
  let selectThreadAbort: AbortController | null = null
  let selectThreadSeq = 0
  let createIntentSeq = 0

  function cancelEarlier() {
    loadingEarlier?.controller.abort()
    loadingEarlier = undefined
    loadingEarlierThreadId.value = ''
  }

  function cancelHistory() {
    cancelEarlier()
    selectThreadAbort?.abort()
    selectThreadAbort = null
    selectThreadSeq++
    loadingHistory = undefined
    loadingThreadId.value = ''
  }

  // An already-running turn may have no local row until the first GET returns.
  // Keep delta boundaries so the response cursor can fall inside a frame.
  function trackHistoryEvent(ev: JournalEvent) {
    const owner = ev.ownerUserId && ev.ownerUserId !== deps.getCurrentUser()?.id ? ev.ownerUserId : undefined
    if (loadingHistory && owner === loadingHistory.ownerUserId && ev.threadId === loadingHistory.threadId && ev.turnId &&
        (ev.kind.startsWith('turn.') || ev.kind === 'snapshot.created')) {
      loadingHistory.events.push(ev)
    }
  }

  function onThreadEvent(ev: JournalEvent) {
    const tid = ev.threadId
    if (!tid) return
    if (ev.kind === 'thread.deleted') {
      if (activeThreadId.value === tid) activeThreadId.value = ''
      delete earlierCursor.value[tid]
    }
    // Shared text is tracked before frame coalescing, preserving its exact cursor.
    if (!ev.ownerUserId || (ev.kind !== 'turn.text_delta' && ev.kind !== 'turn.thought_delta')) trackHistoryEvent(ev)
    // Only an in-flight read can reintroduce a deleted turn. Retain its IDs
    // for that request, even if the stream has already advanced by many events.
    if (loadingHistory?.threadId === tid) {
      if (ev.kind === 'turn.deleted') {
        for (const id of deletedTurnIds(ev)) loadingHistory.deleted.add(id)
      } else if (ev.kind === 'thread.deleted') {
        cancelHistory()
      }
    }
    if (loadingEarlier?.threadId === tid) {
      if (ev.kind === 'turn.deleted') {
        for (const id of deletedTurnIds(ev)) loadingEarlier.deleted.add(id)
      } else if (ev.kind === 'thread.deleted') {
        cancelEarlier()
      }
    }

    // A committed stream event can precede or replace the HTTP receipt.
    const targetState = ev.ownerUserId && ev.ownerUserId !== deps.getCurrentUser()?.id ? sharedState : projected
    if (ev.kind === 'turn.queue_popped') {
      const poppedId = typeof ev.payload?.id === 'string' ? ev.payload.id : ''
      if (poppedId) {
        if (pendingSends.size > 0) poppedQueueIds.add(poppedId)
        if (pendingSends.delete(poppedId)) {
          const list = targetState.turnsByThread[tid]
          const index = list?.findIndex((item) => item.id === poppedId) ?? -1
          if (list && index >= 0) list.splice(index, 1)
          if (pendingSends.size === 0) poppedQueueIds.clear()
        }
      }
      return
    }
    const queued = ev.kind === 'turn.queued'
    const id = queued ? ev.payload?.id : ev.kind === 'turn.user_message' ? ev.turnId : ''
    if (!id || !pendingSends.delete(id)) return
    if (pendingSends.size === 0) poppedQueueIds.clear()
    const wrongList = queued ? targetState.turnsByThread[tid] : threadById.value.get(tid)?.queue
    const index = wrongList?.findIndex((item) => item.id === id) ?? -1
    if (wrongList && index >= 0) wrongList.splice(index, 1)
  }

  function pruneThreadCache(touchId?: string) {
    // Drop stale entries removed elsewhere and discover any background WS-populated threads.
    const presentKeys = Object.keys(projected.turnsByThread)
    const presentSet = new Set(presentKeys)
    for (let i = threadCacheOrder.length - 1; i >= 0; i--) {
      if (!presentSet.has(threadCacheOrder[i])) {
        threadCacheOrder.splice(i, 1)
      }
    }
    const trackedSet = new Set(threadCacheOrder)
    for (let i = 0; i < presentKeys.length; i++) {
      const tid = presentKeys[i]
      if (!trackedSet.has(tid) && tid !== touchId) {
        threadCacheOrder.unshift(tid)
      }
    }
    if (touchId && presentSet.has(touchId)) {
      const idx = threadCacheOrder.indexOf(touchId)
      if (idx >= 0) threadCacheOrder.splice(idx, 1)
      threadCacheOrder.push(touchId)
    }
    if (threadCacheOrder.length <= MAX_CACHED_THREADS) return
    const runningSet = new Set<string>()
    for (let i = 0; i < projected.threads.length; i++) {
      if (projected.threads[i].running) runningSet.add(projected.threads[i].id)
    }
    for (let i = 0; i < threadCacheOrder.length && threadCacheOrder.length > MAX_CACHED_THREADS; ) {
      const candidate = threadCacheOrder[i]
      if (candidate === activeThreadId.value || runningSet.has(candidate)) {
        i++
        continue
      }
      threadCacheOrder.splice(i, 1)
      delete projected.turnsByThread[candidate]
      delete projected.hydratedSeqByThread[candidate]
      delete earlierCursor.value[candidate]
    }
  }

  function syncThreadCacheAfterResync(keepTid: string) {
    cancelEarlier()
    for (const tid of Object.keys(earlierCursor.value)) {
      if (!projected.turnsByThread[tid]) delete earlierCursor.value[tid]
    }
    threadCacheOrder.length = 0
    for (const tid of Object.keys(projected.turnsByThread)) {
      if (tid !== keepTid) threadCacheOrder.push(tid)
    }
    if (keepTid && Object.prototype.hasOwnProperty.call(projected.turnsByThread, keepTid)) {
      threadCacheOrder.push(keepTid)
    }
  }

  function activateThread(threadId: string, persist = true) {
    activeThreadId.value = threadId
    threadLoadError.value = ''
    markThreadReviewed(threadId)
    const th = threadById.value.get(threadId)
    const isShared = Boolean(th && !deps.isOwnThread(th))
    if (th?.workspaceId && !isShared && deps.workspaceById.value[th.workspaceId]) {
      deps.activeWorkspaceId.value = th.workspaceId
    }
    if (persist) {
      const wsForThread = isShared && th?.ownerUserId
        ? sharedWsKey(th.ownerUserId, th.workspaceId)
        : (th?.workspaceId || deps.activeWorkspaceId.value)
      if (wsForThread) {
        saveUserPrefs(deps.prefUsername(), {
          activeWorkspaceId: deps.activeWorkspaceId.value || wsForThread,
          activeSharedThreadKey: isShared ? wsForThread : '',
          activeThreadByWorkspace: { [wsForThread]: threadId },
        })
      }
    }
  }

  async function selectThread(threadId: string, opts: { persist?: boolean; force?: boolean; waitForHistory?: boolean } = {}) {
    cancelEarlier()
    selectThreadAbort?.abort()
    loadingHistory = undefined
    const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null
    selectThreadAbort = ctrl
    const reqSeq = ++selectThreadSeq
    const ownerUserId = ownerUserIdForThread(threadId)
    const targetState = ownerUserId ? sharedState : projected
    const hasCachedTurns = Object.prototype.hasOwnProperty.call(targetState.turnsByThread, threadId)
    const hydratedSeq = targetState.hydratedSeqByThread[threadId] || 0
    const cacheFresh =
      !opts.force &&
      hasCachedTurns &&
      hydratedSeq > 0 &&
      (deps.wsConnected.value || (!ownerUserId && hydratedSeq >= projected.lastSeq))
    if (!opts.waitForHistory || cacheFresh) activateThread(threadId, opts.persist)
    if (cacheFresh) {
      loadingThreadId.value = ''
      if (!ownerUserId) pruneThreadCache(threadId)
      const th = threadById.value.get(threadId)
      if (th?.agentId && !ownerUserId) {
        void deps.loadAgentMeta(th.agentId)
      }
      return
    }

    if (!hasCachedTurns) {
      loadingThreadId.value = threadId
    } else if (loadingThreadId.value && loadingThreadId.value !== threadId) {
      loadingThreadId.value = ''
    }

    const visibleThread = activeThreadId.value
    const intent = createIntentSeq
    const current = () => reqSeq === selectThreadSeq && activeThreadId.value === visibleThread &&
      (!opts.waitForHistory || intent === createIntentSeq)
    const requestCursor = targetState.lastSeq
    const deleted = new Set<string>()
    const events: JournalEvent[] = []
    loadingHistory = { threadId, ownerUserId, deleted, events }
    let res: HistoryPage
    try {
      const qs = new URLSearchParams({ id: threadId, limit: String(historyPageSize) })
      if (ownerUserId) qs.set('ownerUserId', String(ownerUserId))
      res = await apiGet<HistoryPage>(
        `/api/query/thread?${qs.toString()}`,
        ctrl ? { signal: ctrl.signal } : undefined,
      )
      if (!Array.isArray(res.turns)) {
        throw new Error(tr("会话数据格式异常"))
      }
    } catch (e: unknown) {
      if ((e as { name?: string })?.name === 'AbortError' || !current()) return
      const msg = e instanceof Error && e.message ? e.message : tr("加载会话内容失败")
      if (!opts.waitForHistory) threadLoadError.value = msg
      deps.setError(tr("加载会话失败：{0}", [msg]))
      return
    } finally {
      if (reqSeq === selectThreadSeq) loadingHistory = undefined
      if (reqSeq === selectThreadSeq && loadingThreadId.value === threadId) {
        loadingThreadId.value = ''
      }
    }
    if (!current()) return
    let turns = deleted.size ? res.turns.filter((t) => !deleted.has(t.id)) : res.turns
    let hydratedThrough = res.seq ?? 0
    if (ownerUserId && res.seq && events.length) {
      // Shared sequences are sparse and belong to the owner. Replay only
      // frames newer than this GET, separate from the recipient's cursor.
      const replay = createEmptyState()
      replay.turnsByThread[threadId] = turns.map(prepareTurnView)
      for (const ev of events) {
        if (ev.ownerUserId !== ownerUserId || ev.seq <= res.seq || (ev.turnId && deleted.has(ev.turnId))) continue
        replay.lastSeq = ev.seq - 1
        reduceEvent(replay, ev)
      }
      turns = replay.turnsByThread[threadId]
      // The animation frame may still contain the same deltas.
      hydratedThrough = Math.max(hydratedThrough, replay.lastSeq)
    }
    if (res.seq && res.seq < (targetState.hydratedSeqByThread[threadId] || 0)) return
    earlierCursor.value[threadId] = res.hasMore ? res.before || '' : ''
    // Global progress may belong to another thread. When the response covers
    // the starting cursor we have a complete record of subsequent changes.
    let newerTurns: Set<string> | undefined
    if (!ownerUserId && res.seq && res.seq >= requestCursor && res.seq < projected.lastSeq) {
      newerTurns = new Set()
      for (const ev of events) {
        if (ev.turnId && ev.seq > res.seq) newerTurns.add(ev.turnId)
      }
    }
    if (!ownerUserId && events.length && res.seq !== undefined && res.seq < projected.lastSeq) {
      // Replay only onto rows missing from the live projection. An isolated
      // reducer avoids counting usage, queue or notifications a second time.
      const local = new Set(targetState.turnsByThread[threadId]?.map(t => t.id))
      const replay = createEmptyState()
      replay.turnsByThread[threadId] = turns.filter(t => !local.has(t.id)).map(prepareTurnView)
      for (const event of events) {
        if (!event.turnId || event.seq <= res.seq || event.seq > projected.lastSeq || local.has(event.turnId)) continue
        replay.lastSeq = event.seq - 1
        reduceEvent(replay, event)
      }
    }
    if (pendingSends.size > 0) {
      const queue = threadById.value.get(threadId)?.queue
      for (const turn of turns) {
        if (pendingSends.delete(turn.id) && queue?.length) {
          const index = queue.findIndex((item) => item.id === turn.id)
          if (index >= 0) queue.splice(index, 1)
        }
      }
      if (pendingSends.size === 0) poppedQueueIds.clear()
    }
    applyThreadHistory(targetState, threadId, turns, hydratedThrough, pendingSends, newerTurns, Boolean(res.hasMore))
    // Switch with the first page already in place so the scroll watcher
    // pins the branch point on its first render, without an empty frame.
    if (opts.waitForHistory) activateThread(threadId, opts.persist)
    if (!ownerUserId) pruneThreadCache(threadId)
    const th = threadById.value.get(threadId)
    if (th?.agentId && !ownerUserId) {
      void deps.loadAgentMeta(th.agentId)
    }
  }

  // Reading an older page must never advance the live stream cursor. It
  // covers only messages before the first visible row, even if its seq is newer.
  async function loadEarlierTurns(beforeInsert?: () => void): Promise<boolean> {
    const threadId = activeThreadId.value
    const before = earlierCursor.value[threadId]
    if (!threadId || !before || loadingEarlier || loadingHistory) return false
    const request = { threadId, deleted: new Set<string>(), controller: new AbortController() }
    loadingEarlier = request
    loadingEarlierThreadId.value = threadId
    const epoch = deps.sessionEpoch.value
    const current = () => loadingEarlier === request && epoch === deps.sessionEpoch.value && activeThreadId.value === threadId
    const ownerUserId = ownerUserIdForThread(threadId)
    const targetState = ownerUserId ? sharedState : projected
    try {
      const params = new URLSearchParams({ id: threadId, before, limit: String(historyPageSize) })
      if (ownerUserId) params.set('ownerUserId', String(ownerUserId))
      const res = await apiGet<HistoryPage>(`/api/query/thread?${params}`, { signal: request.controller.signal })
      if (!current()) return false
      if (!Array.isArray(res.turns) || (res.hasMore && (!res.before || res.before === before))) {
        throw new Error(tr("会话数据格式异常"))
      }
      const older = res.turns.filter((turn) => !request.deleted.has(turn.id))
      beforeInsert?.()
      prependThreadHistory(targetState, threadId, older)
      earlierCursor.value[threadId] = res.hasMore ? res.before || '' : ''
      return true
    } catch (e: unknown) {
      if (current()) deps.setError((e instanceof Error ? e.message : '') || tr("加载更早的消息失败"))
      return false
    } finally {
      if (loadingEarlier === request) {
        loadingEarlier = undefined
        loadingEarlierThreadId.value = ''
      }
    }
  }

  async function ensureTurnLoaded(threadId: string, turnId: string) {
    const selection = selectThreadSeq
    while (activeThreadId.value === threadId && selection === selectThreadSeq) {
      if (activeTurns.value.some((turn) => turn.id === turnId)) return true
      if (!await loadEarlierTurns()) break
    }
    return false
  }

  async function jumpToThread(threadId: string) {
    const th = threadById.value.get(threadId)
    if (!th) return
    deps.closeSpoke()
    if (!deps.isOwnThread(th) && th.ownerUserId) {
      const key = sharedWsKey(th.ownerUserId, th.workspaceId)
      if (deps.sharedWorkspaceByKey.value[key] && deps.activeWorkspaceId.value !== key) {
        deps.activeWorkspaceId.value = key
        saveUserPrefs(deps.prefUsername(), { activeWorkspaceId: key })
      }
    } else if (th.workspaceId && th.workspaceId !== deps.activeWorkspaceId.value) {
      deps.activeWorkspaceId.value = th.workspaceId
      saveUserPrefs(deps.prefUsername(), { activeWorkspaceId: th.workspaceId })
    }
    await selectThread(threadId).catch(() => {})
  }

  async function moveThreadWorkspace(threadId: string, workspaceId: string) {
    if (!threadId || !workspaceId) return
    const th = threadById.value.get(threadId)
    if (!th || th.workspaceId === workspaceId) return
    const prevWsId = th.workspaceId
    deps.clearError()
    th.workspaceId = workspaceId
    if (activeThreadId.value === threadId) {
      deps.activeWorkspaceId.value = workspaceId
      saveUserPrefs(deps.prefUsername(), { activeWorkspaceId: workspaceId })
    }
    const epoch = deps.sessionEpoch.value
    try {
      await dispatchCommand('thread.update', { threadId, workspaceId })
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return
      th.workspaceId = prevWsId
      if (activeThreadId.value === threadId && prevWsId && deps.activeWorkspaceId.value === workspaceId) {
        deps.activeWorkspaceId.value = prevWsId
        saveUserPrefs(deps.prefUsername(), { activeWorkspaceId: prevWsId })
      }
      deps.setError((e instanceof Error ? e.message : '') || tr("切换对话工作目录失败"))
    }
  }

  async function createThread(opts: CreateThreadOptions = {}) {
    const originalWorkspace = deps.activeWorkspaceId.value
    const originalThread = activeThreadId.value
    const originalSelectSeq = selectThreadSeq
    const preservedSpoke: ActiveSpoke | boolean =
      opts.preserveSpoke !== undefined
        ? opts.preserveSpoke
        : opts.keepWhiteboard
          ? 'whiteboard'
          : false
    if (!preservedSpoke) {
      createIntentSeq++
    }
    const originalCreateIntent = createIntentSeq
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    try {
      let targetOwnerUserId: number | undefined
      let targetSharedWs: SharedWorkspaceView | undefined
      let wsId = opts.workspaceId || deps.railFilterWorkspaceId.value || ''
      if (wsId === SHARED_THREADS_FILTER_KEY) {
        wsId = ''
      } else {
        const parsedShared = parseSharedWsKey(wsId)
        if (parsedShared) {
          const sharedWs = deps.sharedWorkspaceByKey.value[wsId]
          if (sharedWs && sharedWs.sharePermission === 'collaborate') {
            targetOwnerUserId = parsedShared.ownerUserId
            targetSharedWs = sharedWs
            wsId = parsedShared.workspaceId
          } else {
            wsId = ''
          }
        }
      }
      if (!wsId) {
        wsId = await deps.ensureScratchWorkspace()
      }
      if (epoch !== deps.sessionEpoch.value) return ''
      const prefs = loadUserPrefs(deps.prefUsername())
      const preferredAgent =
        opts.agentId ||
        activeThread.value?.agentId ||
        (prefs.lastAgentId && deps.agents.value.some((a) => a.id === prefs.lastAgentId) ? prefs.lastAgentId : '') ||
        deps.agents.value[0]?.id ||
        ''
      const ag = deps.agents.value.find((a) => a.id === preferredAgent)
      const agPref = preferredAgent ? prefs.agentPrefs?.[preferredAgent] : undefined
      const fromDraft = !activeThread.value && (!opts.agentId || opts.agentId === deps.draftAgentId.value)
      const chosenModel =
        opts.model !== undefined
          ? opts.model
          : (fromDraft && deps.draftModel.value) || ag?.defaultModel || ''
      const chosenMode =
        opts.mode !== undefined
          ? opts.mode
          : (fromDraft && deps.draftMode.value) || agPref?.mode || ''
      const chosenEffort =
        opts.thinkingEffort !== undefined
          ? opts.thinkingEffort
          : (fromDraft && deps.draftThinkingEffort.value) || ag?.defaultEffort || ''

      const res = await dispatchCommand<{ thread?: ThreadView; seq?: number }>('thread.create', {
        ...(targetOwnerUserId ? { ownerUserId: targetOwnerUserId } : {}),
        workspaceId: wsId,
        kind: opts.kind || 'direct',
        title: opts.title || (opts.kind === 'group' ? tr("多智能体协作组") : tr("新对话")),
        agentId: preferredAgent,
        model: chosenModel,
        mode: chosenMode,
        fastMode: fromDraft && opts.kind !== 'group' ? deps.draftFastMode.value : undefined,
        thinkingEffort: chosenEffort,
        permissionProfile: "auto",
        groupMode: opts.groupMode || 'host',
        groupHostId: opts.groupHostId || '',
        groupMembers: opts.groupMembers || [],
      })
      if (epoch !== deps.sessionEpoch.value) return ''
      if (res.thread?.id) {
        const spokeClosedWhileCreating =
          typeof preservedSpoke === 'string' &&
          preservedSpoke !== 'none' &&
          deps.getActiveSpoke() !== preservedSpoke
        const selectionChanged =
          originalWorkspace !== deps.activeWorkspaceId.value ||
          originalThread !== activeThreadId.value ||
          originalSelectSeq !== selectThreadSeq ||
          originalCreateIntent !== createIntentSeq ||
          spokeClosedWhileCreating
        if (fromDraft && !selectionChanged) {
          deps.draftModel.value = ''
          deps.draftFastMode.value = undefined
          deps.draftThinkingEffort.value = ''
        }
        const targetState = targetOwnerUserId ? sharedState : projected
        const created = upsertThreadLocally(targetState, {
          ...res.thread,
          ...(targetOwnerUserId && targetSharedWs
            ? {
                ownerUserId: targetOwnerUserId,
                ownerUsername: targetSharedWs.ownerUsername,
                ownerName: targetSharedWs.ownerName,
                workspaceName: targetSharedWs.name,
                sharePermission: 'collaborate' as const,
                shareSource: 'workspace',
                isShared: true,
                sharedWith: targetSharedWs.sharedWith,
              }
            : {}),
        })
        if (!targetOwnerUserId && created.id && created.workspaceId) {
          deps.onOwnThreadCreated?.(created.id, created.workspaceId)
        }
        if (!Object.prototype.hasOwnProperty.call(targetState.turnsByThread, created.id)) {
          targetState.turnsByThread[created.id] = []
        }
        const knownSeq = Math.max(res.seq || 0, targetOwnerUserId ? 0 : (projected.lastSeq || 0))
        if (knownSeq > (targetState.hydratedSeqByThread[created.id] || 0)) {
          targetState.hydratedSeqByThread[created.id] = knownSeq
        }
        // Keep the committed thread, but never steal a newer navigation or
        // send the awaiting caller's prompt into the newly selected thread.
        opts.onCreated?.(created.id)
        if (selectionChanged) return ''
        if (!preservedSpoke) {
          deps.closeSpoke()
        }
        const activeWsTarget = targetOwnerUserId ? sharedWsKey(targetOwnerUserId, wsId) : wsId
        if (activeWsTarget && activeWsTarget !== deps.activeWorkspaceId.value) {
          deps.activeWorkspaceId.value = activeWsTarget
          saveUserPrefs(deps.prefUsername(), { activeWorkspaceId: activeWsTarget })
        }
        // Cancel any in-flight fetch of a previous heavy thread and switch instantly without
        // issuing a redundant empty GET /api/query/thread round-trip.
        cancelHistory()
        threadLoadError.value = ''
        activeThreadId.value = created.id
        if (opts.persistSelection !== false && activeWsTarget) {
          saveUserPrefs(deps.prefUsername(), {
            activeWorkspaceId: deps.activeWorkspaceId.value || activeWsTarget,
            activeSharedThreadKey: targetOwnerUserId ? activeWsTarget : '',
            activeThreadByWorkspace: { [activeWsTarget]: created.id },
          })
        }
        if (!targetOwnerUserId) pruneThreadCache(created.id)
        if (created.agentId && !targetOwnerUserId) {
          void deps.loadAgentMeta(created.agentId)
        }
        return created.id
      }
      throw new Error(tr("创建对话失败"))
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return ''
      deps.setError((e instanceof Error ? e.message : '') || tr("创建对话失败"))
      return ''
    }
  }

  async function sendMessage(content: string, interrupt = false, onClientId?: (id: string) => void, retryTurnId?: string, onCreated?: (id: string) => void) {
    deps.clearError()
    const trimmed = content.trim()
    if (!trimmed) return

    const epoch = deps.sessionEpoch.value
    const tid = activeThreadId.value || await createThread({ preserveSpoke: true, onCreated })
    if (epoch !== deps.sessionEpoch.value) return
    if (!tid) throw new Error(tr("创建对话失败"))

    const th = threadById.value.get(tid)
    const ownerUserId = th && !deps.isOwnThread(th) ? th.ownerUserId : undefined
    const targetState = ownerUserId ? sharedState : projected
    const humanOnlyOptimistic = Boolean(ownerUserId) && !EXPLICIT_MENTION_RE.test(trimmed)

    const me = deps.getCurrentUser()
    const retryKey = JSON.stringify([me?.id, ownerUserId, th?.workspaceId, tid, trimmed, interrupt, retryTurnId])
    const prior = uncertainSends.get(retryKey)
    const clientId = prior || makeClientId()
    onClientId?.(clientId)
    if (prior) {
      uncertainSends.delete(retryKey)
      // A late sync may already have confirmed the original send. Otherwise
      // the journal checks the original ID atomically on resubmission.
      if (targetState.turnsByThread[tid]?.some(turn => turn.id === prior) || th?.queue?.some(item => item.id === prior)) return
    }
    const user = me?.username || deps.prefUsername() || 'user'
    const senderName = me?.displayName || user
    const optimisticQueued = !humanOnlyOptimistic && Boolean(th?.running)

    // A resync may replace the thread object while the request is in flight.
    // Resolve the current lists for both the optimistic insert and the receipt.
    let inserted = false
    function insert(queued: boolean, id: string, humanOnly?: boolean) {
      if (queued) {
        if (poppedQueueIds.has(id) || targetState.turnsByThread[tid]?.some((turn) => turn.id === id)) return
        const thread = threadById.value.get(tid)
        if (!thread) return
        thread.queue ||= []
        const queue = thread.queue
        if (queue.some((item) => item.id === id)) return
        const item = {
          id,
          content: trimmed,
          ...(me?.id ? { senderUserId: me.id, senderUsername: user, senderName } : {}),
        }
        if (interrupt) queue.unshift(item)
        else queue.push(item)
        inserted = true
        return
      }
      const turns = (targetState.turnsByThread[tid] ||= [])
      if (turns.some((turn) => turn.id === id)) return
      turns.push({
        id,
        threadId: tid,
        role: 'user',
        actorId: user,
        ...(me?.id ? { senderUserId: me.id, senderUsername: user, senderName } : {}),
        ...(humanOnly ? { humanOnly: true } : {}),
        content: trimmed,
        hasContent: true,
        hasThinking: false,
        status: 'done',
        createdAt: new Date().toISOString(),
      })
      inserted = true
    }

    function removeOptimistic() {
      if (!inserted) return
      const list = optimisticQueued ? threadById.value.get(tid)?.queue : targetState.turnsByThread[tid]
      const index = list?.findIndex((item) => item.id === clientId) ?? -1
      if (list && index >= 0) list.splice(index, 1)
    }

    pendingSends.add(clientId)
    try {
      insert(optimisticQueued, clientId, humanOnlyOptimistic)
      const receipt = await dispatchCommand<{
        queued?: boolean
        humanOnly?: boolean
        duplicate?: boolean
        turnId?: string
        queueItemId?: string
      }>('thread.send', {
        ...(ownerUserId ? { ownerUserId } : {}),
        threadId: tid,
        content: trimmed,
        interrupt,
        clientId,
        ...(retryTurnId ? { retryTurnId } : {}),
      })

      if (epoch !== deps.sessionEpoch.value) return
      if (typeof receipt?.queued !== 'boolean' || !pendingSends.has(clientId)) return
      if (receipt.duplicate) {
        // It may already have left the queue or been deleted on another device.
        pendingSends.delete(clientId)
        removeOptimistic()
        if (!ownerUserId) await deps.resync()
        return
      }
      const id = (receipt.queued ? receipt.queueItemId : receipt.turnId) || clientId
      const changed = receipt.queued !== optimisticQueued || id !== clientId
      if (changed) {
        removeOptimistic()
      }
      // Resync may have replaced the optimistic queue even when the ID matches.
      if (receipt.queued || changed) {
        insert(receipt.queued, id, receipt.humanOnly)
      }
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value || !pendingSends.has(clientId)) return
      removeOptimistic()
      uncertainSends.set(retryKey, clientId)
      deps.setError((e instanceof Error ? e.message : '') || tr("发送失败"))
      throw e
    } finally {
      pendingSends.delete(clientId)
      if (pendingSends.size === 0) poppedQueueIds.clear()
    }
  }

  async function regenerateFromTurn(turnId: string) {
    const turns = activeTurns.value
    const idx = turns.findIndex((t) => t.id === turnId)
    if (idx < 0) return
    const recoveryId = turns[idx].recoveryForTurnId
    if (recoveryId) {
      const original = turns.find(t => t.id === recoveryId && t.role === 'user')
      if (!original?.content.trim()) {
        deps.setError(tr("原消息已不存在，无法重试"))
        return
      }
      await sendMessage(original.content, false, undefined, original.id)
      return
    }
    for (let i = idx - 1; i >= 0; i--) {
      if (turns[i].role === 'user' && turns[i].content.trim()) {
        await sendMessage(turns[i].content, false, undefined, turns[i].id)
        return
      }
    }
  }

  async function forkThread(upToTurnId?: string, excludeTurn = false) {
    const source = activeThreadId.value
    if (!source) return ''
    const selection = selectThreadSeq
    const intent = ++createIntentSeq
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    try {
      const res = await dispatchCommand<{ thread?: ThreadView }>('thread.fork', {
        threadId: source,
        upToTurnId: upToTurnId || '',
        ...(excludeTurn ? { excludeTurn: true } : {}),
      })
      if (epoch !== deps.sessionEpoch.value) return ''
      if (res.thread?.id) {
        upsertThreadLocally(projected, res.thread)
        if (source !== activeThreadId.value || selection !== selectThreadSeq || intent !== createIntentSeq) return ''
        deps.closeSpoke()
        await selectThread(res.thread.id, { force: true, waitForHistory: true })
        return epoch === deps.sessionEpoch.value && activeThreadId.value === res.thread.id ? res.thread.id : ''
      }
      return ''
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return ''
      deps.setError((e instanceof Error ? e.message : '') || tr("创建分支失败"))
      return ''
    }
  }

  async function deleteLastTurn(turnId?: string) {
    if (!activeThreadId.value) return
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    try {
      await dispatchCommand('thread.turn.delete_last', {
        threadId: activeThreadId.value,
        turnId: turnId || '',
      })
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return
      deps.setError((e instanceof Error ? e.message : '') || tr("删除上一条对话失败"))
    }
  }

  async function generateThreadTitle(threadId?: string) {
    const tid = threadId || activeThreadId.value
    if (!tid) return ''
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const ownerUserId = ownerUserIdForThread(tid)
    try {
      const res = await dispatchCommand<{ title?: string }>('thread.title.generate', {
        ...(ownerUserId ? { ownerUserId } : {}),
        threadId: tid,
      })
      if (epoch !== deps.sessionEpoch.value) return ''
      return res.title || ''
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return ''
      deps.setError((e instanceof Error ? e.message : '') || tr("自动生成标题失败"))
      return ''
    }
  }

  async function renameThread(threadId: string, title: string) {
    const trimmed = title.trim()
    if (!threadId || !trimmed) return
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const ownerUserId = ownerUserIdForThread(threadId)
    try {
      await dispatchCommand('thread.update', {
        ...(ownerUserId ? { ownerUserId } : {}),
        threadId,
        title: trimmed,
      })
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return
      deps.setError((e instanceof Error ? e.message : '') || tr("重命名失败"))
    }
  }

  async function setThreadArchived(threadId: string, archived: boolean) {
    if (!threadId) return
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    try {
      await dispatchCommand('thread.update', { threadId, archived })
      if (epoch !== deps.sessionEpoch.value) return
      const local = threadById.value.get(threadId)
      if (local) {
        local.archived = archived
        if (!archived) {
          local.updatedAt = new Date().toISOString()
        }
      }
      if (archived && activeThreadId.value === threadId) {
        deps.closeSpoke()
        const next = workspaceThreads.value.find((t) => t.id !== threadId)
        activeThreadId.value = next?.id || ''
        if (next) {
          await selectThread(next.id).catch(() => {})
        }
      }
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return
      deps.setError((e instanceof Error ? e.message : '') || (archived ? tr("归档会话失败") : tr("恢复会话失败")))
    }
  }

  function resetThreads() {
    pendingSends.clear()
    poppedQueueIds.clear()
    uncertainSends.clear()
    cancelHistory()
    threadLoadError.value = ''
    threadCacheOrder.length = 0
    earlierCursor.value = {}
    activeThreadId.value = ''
    list.resetReview()
  }

  return {
    ...list,
    activeThreadId,
    loadingThreadId,
    threadLoadError,
    activeTurns,
    hasEarlierTurns: computed(() => Boolean(earlierCursor.value[activeThreadId.value])),
    loadingEarlierTurns: computed(() => !!loadingEarlierThreadId.value && loadingEarlierThreadId.value === activeThreadId.value),
    pruneThreadCache,
    syncThreadCacheAfterResync,
    onThreadEvent,
    trackHistoryEvent,
    cancelHistory,
    selectThread,
    loadEarlierTurns,
    ensureTurnLoaded,
    jumpToThread,
    moveThreadWorkspace,
    createThread,
    sendMessage,
    regenerateFromTurn,
    forkThread,
    deleteLastTurn,
    generateThreadTitle,
    renameThread,
    setThreadArchived,
    resetThreads,
  }
}
