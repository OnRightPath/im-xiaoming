import { t as tr } from '@/i18n'
import { defineStore, storeToRefs } from 'pinia'
import { computed, markRaw, reactive, ref, shallowRef, watch } from 'vue'
import { isAskQuestionTool, resolveTurnAskCards } from '@/kernel/askQuestion'
import { createEmptyState, reduceEvent } from '@/kernel/projector'
import { apiGet, dispatchCommand, SeqEventStream } from '@/kernel/protocol'
import type { Agent, AgentMeta, BootstrapPayload, KernelInfo } from '@/kernel/types'
import { buildThreadPulse, isSameThreadPulse, type ThreadPulseSummary } from '@/utils/threadPulse'
import { loadUserPrefs, saveAgentPref, saveUserPrefs, type AgentPref, type PermissionProfile } from '@/utils/userPrefs'
import { useAuthStore } from './auth'
import { useStageStore } from './stageStore'
import { createFileAnnotations } from './fileAnnotations'
import { createWhiteboardActions } from './whiteboardActions'
import { createStreamDeltas } from './streamDeltas'
import { createThreadModule } from './threadModule'
import { useUiStore, type SelectionDraft } from './uiStore'
import { createWorkspaceModule } from './workspaceModule'
import { resetAccountQuotaStore } from '@/components/useAccountQuota'

export type { SelectionDraft }

export interface TurnCompletedSignal {
  seq: number
  threadId: string
  workspaceId: string
  turnId?: string
  status?: string
  error?: string
}

interface BootstrapResponse {
  bootstrap: BootstrapPayload
  agents?: Agent[]
  kernel?: KernelInfo
}

export const useStudioStore = defineStore('studio', () => {
  const projected = reactive(createEmptyState())
  const agents = shallowRef<Agent[]>([])
  const agentMetaById = reactive<Record<string, AgentMeta>>({})
  const agentAuthNeeded = reactive<Record<string, boolean>>({})
  const settingsAgentAuthId = ref('')
  const probingAgent = ref(false)
  const wsConnected = ref(false)
  const kernelInfo = shallowRef<KernelInfo>({})
  const lastTurnCompleted = shallowRef<TurnCompletedSignal | null>(null)
  type AgendaNotice = { itemId: string, runId: string, approval?: boolean, title: string }
  const agendaNotices = shallowRef<AgendaNotice[]>([])
  const agendaNotice = computed(() => agendaNotices.value[0])
  function queueAgendaNotice(notice: AgendaNotice) {
    if (!agendaNotices.value.some(entry => entry.runId === notice.runId && entry.approval === notice.approval)) {
      agendaNotices.value = [...agendaNotices.value, notice]
    }
  }
  function dismissAgendaNotice() {
    agendaNotices.value = agendaNotices.value.slice(1)
  }

  const draftAgentId = ref('')
  const draftModel = ref('')
  const draftMode = ref('')
  const draftFastMode = ref<'on' | 'off'>()
  const draftThinkingEffort = ref('')
  const draftAutoApprove = ref(false)
  const workspaceApprovals = ref<Record<string, PermissionProfile>>({})
  function rememberWorkspaceApproval(workspaceId: string, profile: PermissionProfile) {
    if (!workspaceId) return
    workspaceApprovals.value = { ...workspaceApprovals.value, [workspaceId]: profile }
    saveUserPrefs(prefUsername(), { workspaceApprovals: workspaceApprovals.value })
  }

  const stage = useStageStore()
  const ui = useUiStore()
  const uiRefs = storeToRefs(ui)

  let stream: SeqEventStream | null = null
  const sessionEpoch = ref(0)
  let resyncing: Promise<void> | null = null
  let bootSeq = 0
  let activeProbeCount = 0
  const agentMetaKeyById = reactive<Record<string, string>>({})
  const agentMetaInFlight = new Map<string, Promise<void>>()

  function prefUsername(): string {
    const auth = useAuthStore()
    return auth.user?.username || 'default'
  }

  function getAgentPref(agentId: string): AgentPref {
    const prefs = loadUserPrefs(prefUsername())
    return prefs.agentPrefs?.[agentId] || {}
  }

  function rememberAgentConfig(agentId: string, patch: Partial<AgentPref>) {
    if (!agentId) return
    saveAgentPref(prefUsername(), agentId, patch)
    if (patch.autoApprove !== undefined) {
      draftAutoApprove.value = patch.autoApprove
      saveUserPrefs(prefUsername(), { lastAutoApprove: patch.autoApprove })
    }
    draftAgentId.value = agentId
    if (patch.model !== undefined) draftModel.value = patch.model
    if (patch.mode !== undefined) draftMode.value = patch.mode
    if (patch.thinkingEffort !== undefined) draftThinkingEffort.value = patch.thinkingEffort
  }

  async function setAgentDefaults(
    agentId: string,
    patch: { defaultModel?: string; defaultEffort?: string },
  ) {
    if (!agentId) return
    const epoch = sessionEpoch.value
    const res = await dispatchCommand<{
      ok?: boolean
      agentId?: string
      defaultModel?: string
      defaultEffort?: string
    }>('user.agent_defaults.set', {
      agentId,
      ...(patch.defaultModel !== undefined ? { defaultModel: patch.defaultModel } : {}),
      ...(patch.defaultEffort !== undefined ? { defaultEffort: patch.defaultEffort } : {}),
    })
    if (epoch !== sessionEpoch.value) return
    const nextModel = res?.defaultModel !== undefined ? res.defaultModel : patch.defaultModel
    const nextEffort = res?.defaultEffort !== undefined ? res.defaultEffort : patch.defaultEffort
    agents.value = agents.value.map((ag) => {
      if (ag.id !== agentId) return ag
      return {
        ...ag,
        ...(nextModel !== undefined ? { defaultModel: nextModel } : {}),
        ...(nextEffort !== undefined ? { defaultEffort: nextEffort } : {}),
      }
    })
    const localPatch: Partial<AgentPref> = {}
    if (nextModel !== undefined) localPatch.model = nextModel
    if (nextEffort !== undefined) localPatch.thinkingEffort = nextEffort
    if (Object.keys(localPatch).length > 0) {
      saveAgentPref(prefUsername(), agentId, localPatch)
    }
    return res
  }

  // Late-bound cross-module references keep workspace & thread domains cleanly decoupled.
  const activeThreadIdRef = ref('')
  let selectThreadImpl: (threadId: string, opts?: { persist?: boolean; force?: boolean }) => Promise<void> = async () => {}
  let isThreadUnreviewedImpl: (t: {
    id: string
    archived?: boolean
    running?: boolean
    lastCompletedSeq?: number
    reviewedSeq?: number
  }) => boolean = () => false

  const wsMod = createWorkspaceModule({
    sessionEpoch,
    projected,
    prefUsername,
    isThreadUnreviewed: (t) => isThreadUnreviewedImpl(t),
    selectThread: (id, opts) => selectThreadImpl(id, opts),
    activeThreadId: activeThreadIdRef,
    activeFilePath: uiRefs.activeFilePath,
    fileOpenRequest: uiRefs.fileOpenRequest,
    openCanvas: ui.openCanvas,
    closeSpoke: () => stage.closeSpoke(),
    setError: ui.setError,
    clearError: ui.clearError,
  })

  watch(() => wsMod.activeWorkspace.value?.id, () => {
    for (const id of Object.keys(agentAuthNeeded)) delete agentAuthNeeded[id]
  }, { flush: 'sync' })

  watch([activeThreadIdRef, () => wsMod.activeWorkspace.value?.id], () => {
    ui.activePatchId = ''
  }, { flush: 'sync' })

  function modelForAgent(agentId: string) {
    const thread = thMod.activeThread.value
    const override = thread
      ? (thread.agentId === agentId && thread.kind !== 'group' ? thread.model : '')
      : ((draftAgentId.value || agents.value[0]?.id) === agentId ? draftModel.value : '')
    return override || agentById.value.get(agentId)?.defaultModel || ''
  }

  function agentMetaKey(agentId: string) {
    return JSON.stringify([agentId, wsMod.activeWorkspace.value?.id || '', modelForAgent(agentId), activeThreadIdRef.value])
  }

  async function loadAgentMeta(agentId: string, force = false) {
    if (!agentId) return
    const wsId = wsMod.activeWorkspace.value?.id || ''
    const model = modelForAgent(agentId)
    const key = agentMetaKey(agentId)
    if (!force && agentMetaById[agentId] && agentMetaKeyById[agentId] === key) return
    if (!force) {
      const existing = agentMetaInFlight.get(key)
      if (existing) return existing
    }
    const epoch = sessionEpoch.value
    let req!: Promise<void>
    req = (async () => {
      activeProbeCount++
      probingAgent.value = true
      try {
        const res = await apiGet<{ meta?: AgentMeta; authRequired?: boolean }>(
          `/api/query/agent/meta?agentId=${encodeURIComponent(agentId)}&workspaceId=${encodeURIComponent(wsId)}&model=${encodeURIComponent(model)}&threadId=${encodeURIComponent(activeThreadIdRef.value)}`,
        )
        if (epoch !== sessionEpoch.value || agentMetaInFlight.get(key) !== req ||
            agentMetaKey(agentId) !== key) return
        agentAuthNeeded[agentId] = !!res.authRequired
        if (res.authRequired) {
          delete agentMetaById[agentId]
          delete agentMetaKeyById[agentId]
        }
        if (res.meta && !res.authRequired) {
          agentMetaById[agentId] = markRaw(res.meta)
          agentMetaKeyById[agentId] = key
        }
      } catch {
        // Keep UI responsive even if a specific host binary takes longer or is offline
      } finally {
        if (epoch === sessionEpoch.value) {
          activeProbeCount--
          probingAgent.value = activeProbeCount > 0
        }
        if (agentMetaInFlight.get(key) === req) {
          agentMetaInFlight.delete(key)
        }
      }
    })()
    agentMetaInFlight.set(key, req)
    return req
  }

  const thMod = createThreadModule({
    sessionEpoch,
    projected,
    agents,
    activeThreadId: activeThreadIdRef,
    draftAgentId,
    draftModel,
    draftMode,
    draftFastMode,
    draftThinkingEffort,
    activeWorkspaceId: wsMod.activeWorkspaceId,
    railFilterWorkspaceId: wsMod.railFilterWorkspaceId,
    activeWorkspace: wsMod.activeWorkspace,
    workspaceById: wsMod.workspaceById,
    wsConnected,
    prefUsername,
    loadAgentMeta,
    ensureScratchWorkspace: wsMod.ensureScratchWorkspace,
    resync: triggerResync,
    closeSpoke: () => stage.closeSpoke(),
    getActiveSpoke: () => stage.activeSpoke,
    setError: ui.setError,
    clearError: ui.clearError,
  })

  const deltas = createStreamDeltas(projected, triggerResync, thMod.trackHistoryEvent)
  const annotations = createFileAnnotations(projected, wsMod.activeWorkspace, thMod.sendMessage, ui.clearError, sessionEpoch)
  const whiteboard = createWhiteboardActions({
    activeThread: thMod.activeThread,
    activeWorkspace: wsMod.activeWorkspace,
    agents,
    getAgentPref,
    sendMessage: thMod.sendMessage,
  })

  selectThreadImpl = thMod.selectThread
  isThreadUnreviewedImpl = thMod.isThreadUnreviewed

  const agentById = computed(() => {
    const map = new Map<string, Agent>()
    const list = agents.value
    for (let i = 0; i < list.length; i++) {
      map.set(list[i].id, list[i])
    }
    return map
  })

  let lastStablePulse: ThreadPulseSummary | null = null
  const activeThreadPulse = computed<ThreadPulseSummary>(() => {
    const next = buildThreadPulse(Boolean(thMod.activeThread.value?.running), thMod.activeTurns.value)
    if (lastStablePulse && isSameThreadPulse(lastStablePulse, next)) {
      return lastStablePulse
    }
    lastStablePulse = next
    return next
  })

  const threadAutoArchiveDays = computed(() => {
    const raw = Number(kernelInfo.value?.threadAutoArchiveDays)
    return Number.isFinite(raw) && raw > 0 ? raw : 15
  })

  const activeAgentId = computed(() => thMod.activeThread.value?.agentId || draftAgentId.value || agents.value[0]?.id || '')
  const selectedModel = computed(() => modelForAgent(activeAgentId.value))
  function agentMetaFor(aid: string) {
    if (!aid) return null
    const source = agentMetaKeyById[aid]
    if (source !== undefined && source !== agentMetaKey(aid)) return null
    return agentMetaById[aid] || null
  }
  const activeAgentMeta = computed(() => agentMetaFor(activeAgentId.value))

  async function boot(opts: { skipRestoreThread?: boolean } = {}) {
    const seq = ++bootSeq
    ui.clearError()
    ui.bindViewportListener(() => {
      deltas.flush()
      if (thMod.activeThreadId.value) {
        const cur = thMod.threadById.value.get(thMod.activeThreadId.value)
        if (cur && !cur.running) {
          thMod.markThreadReviewed(cur.id, cur.lastCompletedSeq)
        }
      }
    })

    const res = await apiGet<BootstrapResponse>('/api/query/bootstrap').catch((error) => {
      if (seq === bootSeq) throw error
    })
    if (!res || seq !== bootSeq) return
    const auth = useAuthStore()
    if (auth.user && res.kernel?.tenantUserId != null && auth.user.id !== res.kernel.tenantUserId) {
      // Another tab may have replaced the session cookie. Never mix accounts
      // in one projection or persist the new user's settings under the old ID.
      reset()
      auth.user = null
      // Standalone whiteboard initialization awaits boot before sending its seed.
      if (opts.skipRestoreThread) throw new DOMException(tr("需要重新登录"), 'AbortError')
      return
    }
    // Retire the old stream before fetching history. The next stream replays
    // from the new bootstrap cursor, including events received during the GET.
    deltas.clear()
    stream?.disconnect()
    stream = null
    wsConnected.value = false
    thMod.cancelHistory()
    const b = res.bootstrap
    const nextSeq = b.seq || 0
    // A restored journal can reuse sequence numbers from an old timeline.
    if (nextSeq < projected.lastSeq) {
      projected.hydratedSeqByThread = {}
      projected.recentEvents = []
      lastTurnCompleted.value = null
    }
    projected.lastSeq = nextSeq
    projected.workspaces = b.workspaces || []
    projected.agenda = b.agenda || createEmptyState().agenda
    projected.scheduledThreads = new Set([...(b.scheduledThreads || []), ...(b.threads || []).filter(t => t.scheduledJobId).map(t => t.id)])
    projected.threads = (b.threads || []).filter(t => !t.scheduledJobId)
    projected.artifacts = (b.artifacts || []).map((a) => markRaw(a))
    projected.anchors = b.anchors || []
    projected.scratches = b.scratches || []
    projected.learnTopics = b.learnTopics || []
    projected.snapshots = (b.snapshots || []).map((s) => markRaw(s))
    projected.usage = b.usage || createEmptyState().usage
    projected.recentUsage = (b.recentUsage || []).map((u) => markRaw(u))
    agents.value = res.agents || []
    kernelInfo.value = res.kernel || {}

    const prefs = loadUserPrefs(prefUsername())
    thMod.restoreReview(prefs)

    ui.hydrateLayoutPrefs(prefs)
    if (typeof prefs.railFilterWorkspaceId === 'string') {
      const savedFilter = prefs.railFilterWorkspaceId
      wsMod.railFilterWorkspaceId.value =
        savedFilter && projected.workspaces.some((w) => w.id === savedFilter) ? savedFilter : ''
    }

    if (!projected.workspaces.some(w => w.id === wsMod.activeWorkspaceId.value)) {
      wsMod.activeWorkspaceId.value = ''
    }
    if (!wsMod.activeWorkspaceId.value && projected.workspaces.length > 0) {
      const savedObj = prefs.activeWorkspaceId
        ? projected.workspaces.find((w) => w.id === prefs.activeWorkspaceId)
        : undefined
      const fallbackWs = wsMod.activeWorkspaces.value[0] || projected.workspaces[0]
      wsMod.activeWorkspaceId.value = (savedObj && !savedObj.archived ? savedObj.id : '') || fallbackWs.id
    }

    const validThreadIds = new Set(projected.threads.map((t) => t.id))
    if (!validThreadIds.has(thMod.activeThreadId.value)) thMod.activeThreadId.value = ''
    const selectedWorkspace = thMod.activeThread.value?.workspaceId
    if (selectedWorkspace && selectedWorkspace !== wsMod.activeWorkspaceId.value && wsMod.workspaceById.value[selectedWorkspace]) {
      wsMod.activeWorkspaceId.value = selectedWorkspace
    }
    const savedThreadId =
      thMod.activeThreadId.value ||
      prefs.activeThreadByWorkspace?.[wsMod.activeWorkspaceId.value] ||
      ''
    const hasSavedThread = Boolean(savedThreadId && thMod.workspaceThreads.value.some((t) => t.id === savedThreadId))
    // Keep the thread that will be force-rehydrated below so in-flight optimistic sends
    // survive merge in applyThreadHistory, while still invalidating its hydratedSeq cursor.
    const keepTid = !opts.skipRestoreThread && hasSavedThread ? savedThreadId : ''

    for (const tid of Object.keys(projected.hydratedSeqByThread)) {
      const hSeq = projected.hydratedSeqByThread[tid] || 0
      if (!validThreadIds.has(tid) || hSeq <= nextSeq) {
        delete projected.hydratedSeqByThread[tid]
      }
    }
    for (const tid of Object.keys(projected.turnsByThread)) {
      if (!validThreadIds.has(tid)) {
        delete projected.turnsByThread[tid]
        continue
      }
      if ((projected.hydratedSeqByThread[tid] || 0) > nextSeq) continue
      if (tid === keepTid) continue
      delete projected.turnsByThread[tid]
    }
    thMod.syncThreadCacheAfterResync(keepTid)

    if (!opts.skipRestoreThread) {
      if (hasSavedThread) {
        await thMod.selectThread(savedThreadId, { force: true }).catch(() => {})
      } else if (thMod.workspaceThreads.value.length > 0) {
        await thMod.selectThread(thMod.workspaceThreads.value[0].id, { force: true }).catch(() => {})
      }
      if (seq !== bootSeq) return
    }

    workspaceApprovals.value = prefs.workspaceApprovals || {}
    const firstAgent = thMod.activeThread.value?.agentId || prefs.lastAgentId || agents.value[0]?.id || ''
    if (firstAgent) {
      draftAgentId.value = firstAgent
      const agPref = prefs.agentPrefs?.[firstAgent]
      draftModel.value = ''
      draftMode.value = agPref?.mode || ''
      draftFastMode.value = undefined
      draftThinkingEffort.value = ''
      draftAutoApprove.value = agPref?.autoApprove ?? prefs.lastAutoApprove ?? false
      void loadAgentMeta(firstAgent)
    }

    const currentStream = new SeqEventStream(
      () => {
        deltas.flush()
        return projected.lastSeq
      },
      (ev) => {
        if (stream !== currentStream) return
        if (ev.kind === 'turn.text_delta' || ev.kind === 'turn.thought_delta') {
          deltas.push(ev)
          return
        }
        if (!deltas.flush()) return
        const result = reduceEvent(projected, ev)
        if (result === 'applied') thMod.onThreadEvent(ev)
        if (result === 'gap') {
          void triggerResync()
        } else if (result === 'applied' && ev.kind === 'agenda.run.finished') {
          const run = ev.payload.run
          if (run?.changed && run.status === 'succeeded') {
            queueAgendaNotice({ itemId: run.itemId, runId: run.id, title: run.summary || run.name })
          }
        } else if (result === 'applied' && ev.kind === 'turn.permission.requested' && ev.threadId && projected.scheduledThreads.has(ev.threadId)) {
          const run = Object.values(projected.agenda.runs).flat().find(entry => entry.threadId === ev.threadId && entry.status === 'running')
          if (run) queueAgendaNotice({ itemId: run.itemId, runId: run.id, approval: true, title: run.name })
        } else if (result === 'applied' && ev.threadId && (ev.kind === 'turn.completed' || ev.kind === 'turn.interrupted')) {
          const th = thMod.threadById.value.get(ev.threadId)
          lastTurnCompleted.value = {
            seq: ev.seq,
            turnId: ev.turnId,
            status: ev.payload?.status || (ev.kind === 'turn.interrupted' ? 'cancelled' : 'done'),
            error: ev.payload?.error,
            threadId: ev.threadId,
            workspaceId: ev.workspaceId || th?.workspaceId || '',
          }
          const isViewingNow =
            ev.threadId === thMod.activeThreadId.value &&
            (typeof document === 'undefined' || document.visibilityState === 'visible')
          if (isViewingNow) {
            thMod.markThreadReviewed(ev.threadId, ev.seq)
          } else if (ev.threadId !== thMod.activeThreadId.value) {
            thMod.pruneThreadCache()
          }
        }
      },
      (ok) => {
        if (stream !== currentStream) return
        if (!ok) deltas.flush()
        wsConnected.value = ok
      },
    )
    stream = currentStream
    currentStream.connect()
  }

  async function triggerResync() {
    if (resyncing) return resyncing
    const task = resync()
    resyncing = task
    try {
      await task
    } finally {
      if (resyncing === task) resyncing = null
    }
  }

  async function resync() {
    try {
      deltas.clear()
      const keepTid = thMod.activeThreadId.value
      for (const tid of Object.keys(projected.turnsByThread)) {
        if (tid !== keepTid) {
          delete projected.turnsByThread[tid]
          delete projected.hydratedSeqByThread[tid]
        }
      }
      thMod.syncThreadCacheAfterResync(keepTid)
      await boot()
    } catch (e: unknown) {
      const msg = e instanceof Error ? e.message : ''
      if (msg) ui.setError(tr("同步会话状态失败：{0}", [msg]))
    }
  }

  async function syncThrough(seq: number) {
    const currentStream = stream
    if (!currentStream || projected.lastSeq >= seq) return
    try {
      if (await currentStream.catchUpTo(seq)) return
    } catch {
      // Fall back to the bootstrap snapshot when replay is unavailable.
    }
    if (stream === currentStream && projected.lastSeq < seq) {
      await triggerResync()
    }
  }

  async function setPrivacyEnabled(enabled: boolean) {
    const epoch = sessionEpoch.value
    const res = await dispatchCommand<{
      ok?: boolean
      privacyEnabled?: boolean
      evictedConnections?: number
      privacy?: KernelInfo['privacy']
    }>('user.privacy.set', { enabled })
    if (epoch !== sessionEpoch.value) return
    if (res?.privacy) {
      kernelInfo.value = {
        ...kernelInfo.value,
        privacy: res.privacy,
      }
    }
    const auth = useAuthStore()
    if (auth.user) {
      auth.user = {
        ...auth.user,
        privacyEnabled: res?.privacyEnabled ?? enabled,
      }
    }
    return res
  }

  function shutdown() {
    bootSeq++
    resyncing = null
    thMod.cancelHistory()
    deltas.clear()
    if (stream) {
      stream.disconnect()
      stream = null
    }
    wsConnected.value = false
    ui.unbindViewportListener()
  }

  function reset() {
    shutdown()
    sessionEpoch.value++
    agentMetaInFlight.clear()
    for (const record of [agentMetaById, agentMetaKeyById, agentAuthNeeded]) {
      for (const key of Object.keys(record)) delete record[key]
    }
    activeProbeCount = 0
    probingAgent.value = false
    settingsAgentAuthId.value = ''
    draftAgentId.value = ''
    draftModel.value = ''
    draftMode.value = ''
    draftFastMode.value = undefined
    draftThinkingEffort.value = ''
    workspaceApprovals.value = {}
    draftAutoApprove.value = false
    Object.assign(projected, createEmptyState())
    agents.value = []
    kernelInfo.value = {}
    lastTurnCompleted.value = null
    agendaNotices.value = []
    lastStablePulse = null
    wsMod.resetWorkspaces()
    thMod.resetThreads()
    ui.resetUi()
    resetAccountQuotaStore()
  }

  // 1.B Auto-Slide Approval Watcher: track pending PermissionCards & unanswered AskQuestionCards.
  // O(N) single pass; skips streaming turns before inspecting askCards/content so 30-100Hz text deltas don't retrigger.
  watch(
    () => {
      const turns = thMod.activeTurns.value
      let blocking = 0
      let lastUserIdx = -1
      for (let i = turns.length - 1; i >= 0; i--) {
        if (turns[i].role === 'user') {
          lastUserIdx = i
          break
        }
      }
      let seenAskToolIds: Set<string> | undefined
      for (let i = 0; i < turns.length; i++) {
        const t = turns[i]
        const perms = t.permissions
        if (perms && perms.length > 0) {
          for (let j = 0; j < perms.length; j++) {
            if (perms[j].status === 'pending') blocking++
          }
        }
        if (i > lastUserIdx && t.status !== 'streaming') {
          const cards = resolveTurnAskCards(t, seenAskToolIds)
          if (cards.length > 0) blocking += 1
        }
        const tools = t.tools
        if (tools && tools.length > 0) {
          for (let j = 0; j < tools.length; j++) {
            const tool = tools[j]
            if (tool.toolCallId && isAskQuestionTool(tool)) {
              if (!seenAskToolIds) seenAskToolIds = new Set<string>()
              seenAskToolIds.add(tool.toolCallId)
            }
          }
        }
      }
      return `${stage.activeSpoke}:${blocking}`
    },
    (sig) => {
      const count = Number(sig.split(':')[1] || 0)
      stage.syncBlockingApprovals(count)
    },
    { immediate: true },
  )

  return {
    sessionEpoch,
    projected,
    agents,
    agentById,
    agentMetaById,
    agentAuthNeeded,
    settingsAgentAuthId,
    activeAgentMeta,
    agentMetaFor,
    selectedModel,
    activeThreadPulse,
    lastTurnCompleted,
    agendaNotice,
    dismissAgendaNotice,
    probingAgent,
    wsConnected,
    kernelInfo,
    draftAgentId,
    draftModel,
    draftMode,
    draftFastMode,
    draftThinkingEffort,
    draftAutoApprove, workspaceApprovals, rememberWorkspaceApproval,
    threadAutoArchiveDays,
    getAgentPref,
    rememberAgentConfig,
    setAgentDefaults,
    syncThrough,
    loadAgentMeta,
    setPrivacyEnabled,
    boot,
    reset,
    shutdown,

    // UI store refs & actions (synchronized bidirectionally with useUiStore)
    lastError: uiRefs.lastError,
    quoteInsert: uiRefs.quoteInsert,
    isMobile: uiRefs.isMobile,
    railOpen: uiRefs.railOpen,
    canvasOpen: uiRefs.canvasOpen,
    canvasExpanded: uiRefs.canvasExpanded,
    activeLens: uiRefs.activeLens,
    activeFilePath: uiRefs.activeFilePath,
    fileOpenRequest: uiRefs.fileOpenRequest,
    activeSnapshot: uiRefs.activeSnapshot,
    activePatchId: uiRefs.activePatchId,
    inspectPatch: ui.inspectPatch,
    activeAnchorId: uiRefs.activeAnchorId,
    activeTopicId: uiRefs.activeTopicId,
    settingsOpen: uiRefs.settingsOpen,
    searchOpen: uiRefs.searchOpen,
    createGroupOpen: uiRefs.createGroupOpen,
    workspaceModalOpen: uiRefs.workspaceModalOpen,
    workspaceModalTab: uiRefs.workspaceModalTab,
    selectionDraft: uiRefs.selectionDraft,
    threadSwitchOrigin: uiRefs.threadSwitchOrigin,
    setError: ui.setError,
    clearError: ui.clearError,
    insertQuote: ui.insertQuote,
    openWorkspaceModal: ui.openWorkspaceModal,
    openCanvas: ui.openCanvas,
    inspectSnapshot: ui.inspectSnapshot,
    setThreadSwitchOrigin: ui.setThreadSwitchOrigin,

    // Workspace domain module
    activeWorkspaceId: wsMod.activeWorkspaceId,
    railFilterWorkspaceId: wsMod.railFilterWorkspaceId,
    setRailFilterWorkspace: wsMod.setRailFilterWorkspace,
    activeWorkspace: wsMod.activeWorkspace,
    activeWorkspaces: wsMod.activeWorkspaces,
    archivedWorkspaces: wsMod.archivedWorkspaces,
    workspaceById: wsMod.workspaceById,
    threadCountByWorkspace: wsMod.threadCountByWorkspace,
    archivedThreadCountByWorkspace: wsMod.archivedThreadCountByWorkspace,
    runningCountByWorkspace: wsMod.runningCountByWorkspace,
    unreviewedCountByWorkspace: wsMod.unreviewedCountByWorkspace,
    ensureScratchWorkspace: wsMod.ensureScratchWorkspace,
    selectWorkspace: wsMod.selectWorkspace,
    setWorkspaceArchived: wsMod.setWorkspaceArchived,
    batchArchiveWorkspaces: wsMod.batchArchiveWorkspaces,
    renameWorkspace: wsMod.renameWorkspace,
    deleteWorkspace: wsMod.deleteWorkspace,
    openFile: wsMod.openFile,
    openFileInNewTab: wsMod.openFileInNewTab,

    // Thread & review domain module
    activeThreadId: thMod.activeThreadId,
    loadingThreadId: thMod.loadingThreadId,
    threadLoadError: thMod.threadLoadError,
    threadById: thMod.threadById,
    workspaceThreads: thMod.workspaceThreads,
    archivedWorkspaceThreads: thMod.archivedWorkspaceThreads,
    allActiveThreads: thMod.allActiveThreads,
    allArchivedThreads: thMod.allArchivedThreads,
    otherRunningThreads: thMod.otherRunningThreads,
    otherUnreviewedThreads: thMod.otherUnreviewedThreads,
    otherRecentThreads: thMod.otherRecentThreads,
    isThreadUnreviewed: thMod.isThreadUnreviewed,
    markThreadReviewed: thMod.markThreadReviewed,
    markThreadsReviewed: thMod.markThreadsReviewed,
    markAllOtherThreadsReviewed: thMod.markAllOtherThreadsReviewed,
    activeThread: thMod.activeThread,
    activeTurns: thMod.activeTurns,
    hasEarlierTurns: thMod.hasEarlierTurns,
    loadingEarlierTurns: thMod.loadingEarlierTurns,
    loadEarlierTurns: thMod.loadEarlierTurns,
    ensureTurnLoaded: thMod.ensureTurnLoaded,
    selectThread: thMod.selectThread,
    jumpToThread: thMod.jumpToThread,
    moveThreadWorkspace: thMod.moveThreadWorkspace,
    createThread: thMod.createThread,
    sendMessage: thMod.sendMessage,
    regenerateFromTurn: thMod.regenerateFromTurn,
    forkThread: thMod.forkThread,
    deleteLastTurn: thMod.deleteLastTurn,
    generateThreadTitle: thMod.generateThreadTitle,
    renameThread: thMod.renameThread,
    setThreadArchived: thMod.setThreadArchived,
    ...annotations,
    ...whiteboard,
  }
})
