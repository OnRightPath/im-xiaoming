import { t as tr } from '@/i18n'
import { defineStore, storeToRefs } from 'pinia'
import { computed, markRaw, reactive, ref, shallowRef, watch } from 'vue'
import { isAskQuestionTool, resolveTurnAskCards } from '@/kernel/askQuestion'
import { createEmptyState, reduceEvent } from '@/kernel/projector'
import { apiGet, dispatchCommand, SeqEventStream } from '@/kernel/protocol'
import type {
  Agent,
  BootstrapPayload,
  ContactRequestView,
  FamilyMember,
  KernelInfo,
  OwnSharesPayload,
  SharedBootstrapPayload,
} from '@/kernel/types'
import { buildThreadPulse, isSameThreadPulse, type ThreadPulseSummary } from '@/utils/threadPulse'
import { consumePendingReloadTarget } from '@/utils/assetRecovery'
import { loadUserPrefs, saveAgentPref, saveUserPrefs, type AgentPref } from '@/utils/userPrefs'
import { useAuthStore } from './auth'
import { useBtwStore } from './btwStore'
import { useStageStore } from './stageStore'
import { createWhiteboardActions } from './whiteboardActions'
import { createStreamDeltas } from './streamDeltas'
import { createAgentMetadata } from './agentMetadata'
import { createShareModule, isSharedWsKey, sharedWsKey, SHARED_THREADS_FILTER_KEY } from './shareModule'
import { createThreadModule } from './threadModule'
import { useUiStore, type SelectionDraft } from './uiStore'
import { createWorkspaceModule } from './workspaceModule'
import { resetAccountQuotaStore } from '@/components/useAccountQuota'

export type { SelectionDraft }

export interface AgendaNotice {
  itemId: string
  runId: string
  approval?: boolean
  failed?: boolean
  title: string
  detail?: string
}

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
  familyMembers?: FamilyMember[]
  contactRequests?: ContactRequestView[]
  ownShares?: OwnSharesPayload
  shared?: SharedBootstrapPayload
}

export const useStudioStore = defineStore('studio', () => {
  const projected = reactive(createEmptyState())
  const agents = shallowRef<Agent[]>([])
  const settingsAgentAuthId = ref('')
  const wsConnected = ref(false)
  const kernelInfo = shallowRef<KernelInfo>({})
  const lastTurnCompleted = shallowRef<TurnCompletedSignal | null>(null)
  const agendaNotices = shallowRef<AgendaNotice[]>([])
  const agendaNotice = computed(() => agendaNotices.value[0])
  const agendaReviewedAt = ref('')
  function queueAgendaNotice(notice: AgendaNotice) {
    if (!agendaNotices.value.some(entry => entry.runId === notice.runId && entry.approval === notice.approval)) {
      agendaNotices.value = [...agendaNotices.value, notice]
    }
  }
  function dismissAgendaNotice() {
    agendaNotices.value = agendaNotices.value.slice(1)
  }
  function isNotifyingAgendaRun(
    item: { actions?: { id: string; watch?: boolean }[] } | undefined,
    run: { actionId?: string; status?: string; changed?: boolean } | undefined,
  ): boolean {
    if (!run) return false
    if (run.status === 'failed' || run.status === 'uncertain') return true
    if (run.status !== 'succeeded') return false
    const action = (item?.actions || []).find(a => a.id === run.actionId)
    return Boolean(run.changed || !action?.watch)
  }
  function markAgendaReviewed(ts = new Date().toISOString()) {
    if (agendaReviewedAt.value && ts <= agendaReviewedAt.value) return
    agendaReviewedAt.value = ts
    saveUserPrefs(prefUsername(), { agendaReviewedAt: ts })
  }
  const unreadAgendaItemIds = computed(() => {
    const items = projected.agenda?.items || {}
    const runsByItem = projected.agenda?.runs || {}
    const parsedReviewed = agendaReviewedAt.value ? Date.parse(agendaReviewedAt.value) : NaN
    const cutoff = Number.isFinite(parsedReviewed) ? parsedReviewed : Date.now() - 24 * 60 * 60 * 1000
    const unread = new Set<string>()
    for (const [id, history] of Object.entries(runsByItem)) {
      const item = items[id]
      if (!item || item.deleted) continue
      const latest = history?.[0]
      if (!isNotifyingAgendaRun(item, latest)) continue
      const ts = Date.parse(latest.finishedAt || latest.startedAt || '')
      if (Number.isFinite(ts) && ts > cutoff) unread.add(id)
    }
    return unread
  })

  const waitingAgendaItemIds = computed(() => new Set(
    Object.entries(projected.agenda?.runs || {})
      .filter(([id, history]) => !projected.agenda?.items?.[id]?.deleted && (history || []).some(run =>
        run.status === 'uncertain' || (run.status === 'running' && Object.keys(run.approvals || {}).length)))
      .map(([id]) => id),
  ))
  const agendaBadgeCount = computed(() => {
    const ids = new Set(waitingAgendaItemIds.value)
    for (const id of unreadAgendaItemIds.value) ids.add(id)
    return ids.size
  })

  const draftAgentId = ref('')
  const draftModel = ref('')
  const draftMode = ref('')
  const draftFastMode = ref<'on' | 'off'>()
  const draftThinkingEffort = ref('')

  const stage = useStageStore()
  const ui = useUiStore()
  const uiRefs = storeToRefs(ui)

  let stream: SeqEventStream | null = null
  const sessionEpoch = ref(0)
  let resyncing: Promise<void> | null = null
  let bootSeq = 0
  let lastSkipRestoreThread = false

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

  // Late-bound cross-module references keep workspace, share & thread domains cleanly decoupled.
  const activeThreadIdRef = ref('')
  const activeWorkspaceIdRef = ref('')
  const railFilterWorkspaceIdRef = ref('')
  let selectThreadImpl: (threadId: string, opts?: { persist?: boolean; force?: boolean }) => Promise<void> = async () => {}
  let onThreadEventImpl: (ev: import('@/kernel/types').JournalEvent) => void = () => {}
  let isThreadUnreviewedImpl: (t: {
    id: string
    archived?: boolean
    running?: boolean
    lastCompletedSeq?: number
    reviewedSeq?: number
    ownerUserId?: number
  }) => boolean = () => false

  const shareMod = createShareModule({
    sessionEpoch,
    projected,
    activeThreadId: activeThreadIdRef,
    activeWorkspaceId: activeWorkspaceIdRef,
    railFilterWorkspaceId: railFilterWorkspaceIdRef,
    getCurrentUserId: () => useAuthStore().user?.id,
    prefUsername,
    closeSpoke: () => stage.closeSpoke(),
    getActiveSpoke: () => stage.activeSpoke,
    getCanvasLens: () => stage.canvasLens,
    selectThread: (id, opts) => selectThreadImpl(id, opts),
    onRevokedActiveTarget: () => {
      useBtwStore().close()
    },
    onSharedThreadEvent: (ev) => onThreadEventImpl(ev),
    setError: ui.setError,
    clearError: ui.clearError,
  })

  const wsMod = createWorkspaceModule({
    sessionEpoch,
    projected,
    sharedWorkspaces: shareMod.sharedWorkspaces,
    sharedWorkspaceByKey: shareMod.sharedWorkspaceByKey,
    sharedThreads: shareMod.sharedThreads,
    sharedThreadById: shareMod.sharedThreadById,
    prefUsername,
    isThreadUnreviewed: (t) => isThreadUnreviewedImpl(t),
    selectThread: (id, opts) => selectThreadImpl(id, opts),
    activeThreadId: activeThreadIdRef,
    activeFilePath: uiRefs.activeFilePath,
    fileOpenRequest: uiRefs.fileOpenRequest,
    openCanvas: lens => ui.openCanvas(lens, true),
    closeSpoke: () => stage.closeSpoke(),
    setError: ui.setError,
    clearError: ui.clearError,
  })

  // Keep shareMod's workspace refs synced with wsMod's canonical refs.
  watch(wsMod.activeWorkspaceId, (v) => { activeWorkspaceIdRef.value = v }, { immediate: true, flush: 'sync' })
  watch(activeWorkspaceIdRef, (v) => { if (wsMod.activeWorkspaceId.value !== v) wsMod.activeWorkspaceId.value = v }, { flush: 'sync' })
  watch(wsMod.railFilterWorkspaceId, (v) => { railFilterWorkspaceIdRef.value = v }, { immediate: true, flush: 'sync' })
  watch(railFilterWorkspaceIdRef, (v) => { if (wsMod.railFilterWorkspaceId.value !== v) wsMod.railFilterWorkspaceId.value = v }, { flush: 'sync' })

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

  const { agentMetaById, agentAuthNeeded, agentMetaFor, loadAgentMeta, invalidateAgentMeta, probingAgent } =
    createAgentMetadata((agentId) => {
      const ownWs =
        wsMod.activeWorkspace.value && !wsMod.activeWorkspace.value.ownerUserId
          ? wsMod.activeWorkspace.value.id
          : (wsMod.activeWorkspaces.value[0]?.id || projected.workspaces[0]?.id || '')
      const isOwnActiveThread =
        Boolean(activeThreadIdRef.value) &&
        (!thMod.activeThread.value || shareMod.isOwnThread(thMod.activeThread.value))
      return {
        agentId,
        workspaceId: ownWs,
        model: modelForAgent(agentId),
        threadId: isOwnActiveThread ? activeThreadIdRef.value : '',
      }
    }, () => activeAgentId.value)

  const thMod = createThreadModule({
    sessionEpoch,
    projected,
    sharedState: shareMod.sharedState,
    sharedThreads: shareMod.sharedThreads,
    sharedWorkspaceByKey: shareMod.sharedWorkspaceByKey,
    isOwnThread: shareMod.isOwnThread,
    onOwnThreadCreated: shareMod.seedOwnThreadShareFromWorkspace,
    isSharedThreadUnreviewed: shareMod.isSharedThreadUnreviewed,
    markSharedThreadReviewed: shareMod.markSharedThreadReviewed,
    getCurrentUser: () => useAuthStore().user,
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

  const shareCaps = shareMod.createSharedCapabilities(thMod.activeThread, wsMod.activeWorkspace)
  const fallbackOwnWorkspaceId = computed(
    () => wsMod.activeWorkspaces.value[0]?.id || projected.workspaces[0]?.id || 'ws-default',
  )

  const activeArtifacts = computed(() =>
    shareCaps.activeOwnerUserId.value ? shareMod.sharedState.artifacts : projected.artifacts,
  )
  const activeAnchors = computed(() =>
    shareCaps.activeOwnerUserId.value ? shareMod.sharedState.anchors : projected.anchors,
  )
  const activeSnapshots = computed(() =>
    shareCaps.activeOwnerUserId.value ? shareMod.sharedState.snapshots : projected.snapshots,
  )
  const activeRecentEvents = computed(() =>
    shareCaps.activeOwnerUserId.value ? shareMod.sharedState.recentEvents : projected.recentEvents,
  )

  const deltas = createStreamDeltas(projected, triggerResync, thMod.trackHistoryEvent)
  const whiteboard = createWhiteboardActions({
    activeThread: thMod.activeThread,
    activeWorkspace: wsMod.activeWorkspace,
    isCanvasReadOnly: shareCaps.isActiveCanvasReadOnly,
    fallbackOwnWorkspaceId,
    agents,
    getAgentPref,
    sendMessage: thMod.sendMessage,
  })

  selectThreadImpl = thMod.selectThread
  onThreadEventImpl = thMod.onThreadEvent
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
  const activeAgentMeta = computed(() => agentMetaFor(activeAgentId.value))

  async function boot(opts: { skipRestoreThread?: boolean } = {}) {
    const seq = ++bootSeq
    lastSkipRestoreThread = Boolean(opts.skipRestoreThread)
    ui.clearError()
    ui.bindViewportListener(() => {
      deltas.flush()
      shareMod.sharedDeltas.flush()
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
    shareMod.sharedDeltas.clear()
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
    projected.agenda = {
      seq: b.agenda?.seq || 0,
      items: b.agenda?.items || {},
      runs: b.agenda?.runs || {},
    }
    projected.scheduledThreads = new Set([...(b.scheduledThreads || []), ...(b.threads || []).filter(t => t.scheduledJobId).map(t => t.id)])
    projected.threads = (b.threads || []).filter(t => !t.scheduledJobId)
    projected.artifacts = (b.artifacts || []).map((a) => markRaw(a))
    projected.anchors = b.anchors || []
    projected.scratches = b.scratches || []
    projected.snapshots = (b.snapshots || []).map((s) => markRaw(s))
    projected.usage = b.usage || createEmptyState().usage
    projected.recentUsage = (b.recentUsage || []).map((u) => markRaw(u))
    agents.value = res.agents || []
    kernelInfo.value = res.kernel || {}

    const prefs = loadUserPrefs(prefUsername())
    thMod.restoreReview(prefs)
    shareMod.restorePrefs(prefs)
    shareMod.hydrateFromBootstrap({
      familyMembers: res.familyMembers ?? b.familyMembers,
      contactRequests: res.contactRequests ?? b.contactRequests,
      ownShares: res.ownShares ?? b.ownShares,
      shared: res.shared ?? b.shared,
    })
    agendaReviewedAt.value = typeof prefs.agendaReviewedAt === 'string' ? prefs.agendaReviewedAt : ''

    ui.hydrateLayoutPrefs(prefs)
    if (typeof prefs.railFilterWorkspaceId === 'string') {
      const savedFilter = prefs.railFilterWorkspaceId
      const validOwnFilter = projected.workspaces.some((w) => w.id === savedFilter)
      const validSharedFilter =
        savedFilter === SHARED_THREADS_FILTER_KEY ||
        (isSharedWsKey(savedFilter) && Boolean(shareMod.sharedWorkspaceByKey.value[savedFilter]))
      wsMod.railFilterWorkspaceId.value = savedFilter && (validOwnFilter || validSharedFilter) ? savedFilter : ''
    }

    const validActiveWs =
      projected.workspaces.some((w) => w.id === wsMod.activeWorkspaceId.value) ||
      (isSharedWsKey(wsMod.activeWorkspaceId.value) &&
        Boolean(shareMod.sharedWorkspaceByKey.value[wsMod.activeWorkspaceId.value]))
    if (!validActiveWs) {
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
    const validSharedThreadIds = new Set(shareMod.sharedThreads.value.map((t) => t.id))
    if (!validThreadIds.has(thMod.activeThreadId.value) && !validSharedThreadIds.has(thMod.activeThreadId.value)) {
      thMod.activeThreadId.value = ''
    }
    const sharedKey = prefs.activeSharedThreadKey || (isSharedWsKey(prefs.activeWorkspaceId) ? prefs.activeWorkspaceId : '')
    const savedSharedId = sharedKey && prefs.activeThreadByWorkspace?.[sharedKey]
    const savedShared = savedSharedId && shareMod.sharedThreadById.value.get(savedSharedId)
    const restoredShared = savedShared && sharedWsKey(savedShared.ownerUserId, savedShared.workspaceId) === sharedKey
      ? savedShared : undefined
    const selected = thMod.activeThread.value || restoredShared
    if (selected) {
      const workspaceKey = selected.ownerUserId && !shareMod.isOwnThread(selected)
        ? sharedWsKey(selected.ownerUserId, selected.workspaceId)
        : selected.workspaceId
      // A direct thread grant has no workspace grant. Keep the user's last
      // personal workspace as the destination for new conversations.
      if (workspaceKey && wsMod.workspaceById.value[workspaceKey]) wsMod.activeWorkspaceId.value = workspaceKey
    }
    const savedThreadId = selected?.id || prefs.activeThreadByWorkspace?.[wsMod.activeWorkspaceId.value] || ''
    const hasSavedThread = Boolean(selected || (savedThreadId && thMod.workspaceThreads.value.some((t) => t.id === savedThreadId)))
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
      const pendingReload = consumePendingReloadTarget(auth.user?.id)
      if (pendingReload) {
        if (pendingReload.workspaceId && wsMod.workspaceById.value[pendingReload.workspaceId]) {
          wsMod.activeWorkspaceId.value = pendingReload.workspaceId
        }
        if (pendingReload.path) {
          wsMod.openFile(pendingReload.path, pendingReload.line)
        } else if (pendingReload.spoke === 'schedule') {
          stage.openSchedule(undefined, ui.isMobile)
        } else if (pendingReload.spoke === 'whiteboard') {
          stage.openWhiteboard()
        } else if (pendingReload.spoke === 'scratch') {
          stage.openScratch(ui.isMobile)
        }
      }
    }

    const firstAgent = thMod.activeThread.value?.agentId || prefs.lastAgentId || agents.value[0]?.id || ''
    if (firstAgent) {
      draftAgentId.value = firstAgent
      const agPref = prefs.agentPrefs?.[firstAgent]
      draftModel.value = ''
      draftMode.value = agPref?.mode || ''
      draftFastMode.value = undefined
      draftThinkingEffort.value = ''
      void loadAgentMeta(firstAgent)
    }

    let reconnecting = false
    const currentStream = new SeqEventStream(
      () => {
        deltas.flush()
        return projected.lastSeq
      },
      (ev) => {
        if (stream !== currentStream) return
        if (ev.kind === '__shared_resync__') {
          shareMod.scheduleSharedResync((ev.payload as { ownerUserId?: number })?.ownerUserId)
          return
        }
        if (ev.kind.startsWith('share.')) {
          shareMod.onShareControlEvent(ev)
          return
        }
        if (ev.kind.startsWith('contact.')) {
          shareMod.onContactControlEvent(ev)
          return
        }
        const meId = useAuthStore().user?.id
        if (ev.ownerUserId && meId !== undefined && ev.ownerUserId !== meId) {
          if (ev.kind === 'turn.text_delta' || ev.kind === 'turn.thought_delta') {
            thMod.trackHistoryEvent(ev)
            shareMod.sharedDeltas.push(ev)
            return
          }
          shareMod.sharedDeltas.flush()
          const applied = shareMod.reduceSharedEvent(ev)
          if (applied && ev.threadId && (ev.kind === 'turn.completed' || ev.kind === 'turn.interrupted')) {
            const isViewingNow =
              ev.threadId === thMod.activeThreadId.value &&
              (typeof document === 'undefined' || document.visibilityState === 'visible')
            if (isViewingNow) {
              shareMod.markSharedThreadReviewed(ev.threadId, ev.seq)
            }
          }
          return
        }
        if (ev.kind === 'turn.text_delta' || ev.kind === 'turn.thought_delta') {
          deltas.push(ev)
          return
        }
        if (!deltas.flush()) return
        const result = reduceEvent(projected, ev)
        if (result === 'applied') {
          if (ev.kind === 'thread.created' || ev.kind === 'thread.forked') {
            const p = ev.payload as { id?: string; workspaceId?: string }
            const tid = ev.threadId || p?.id || ''
            const wid = ev.workspaceId || p?.workspaceId || ''
            if (tid && wid) shareMod.seedOwnThreadShareFromWorkspace(tid, wid)
          }
          thMod.onThreadEvent(ev)
        }
        if (result === 'gap') {
          void triggerResync()
        } else if (result === 'applied' && ev.kind === 'agenda.run.finished') {
          const run = ev.payload.run
          if (run) {
            const item = projected.agenda.items[run.itemId]
            if (isNotifyingAgendaRun(item, run)) {
              const failed = run.status === 'failed' || run.status === 'uncertain'
              const rawDetail = (failed ? (run.error || run.summary) : run.summary) || ''
              const firstLine = rawDetail.split('\n').map(line => line.trim()).find(Boolean) || ''
              queueAgendaNotice({
                itemId: run.itemId,
                runId: run.id,
                failed,
                title: item?.title || run.name,
                detail: firstLine && firstLine !== (item?.title || run.name) ? firstLine.slice(0, 140) : undefined,
              })
            }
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
        if (!ok) {
          deltas.flush()
          shareMod.sharedDeltas.flush()
          shareMod.sharedState.hydratedSeqByThread = {}
          reconnecting = true
        }
        wsConnected.value = ok
        // Own afterSeq replay never covers another tenant. Refresh after
        // subscribing, including the gap between bootstrap and first open.
        if (ok && (reconnecting || shareMod.sharedThreads.value.length || shareMod.sharedWorkspaces.value.length)) {
          reconnecting = false
          void shareMod.resyncShared()
        }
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
      await boot({ skipRestoreThread: lastSkipRestoreThread })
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

  function shutdown() {
    bootSeq++
    resyncing = null
    thMod.cancelHistory()
    deltas.clear()
    shareMod.sharedDeltas.clear()
    if (stream) {
      stream.disconnect()
      stream = null
    }
    wsConnected.value = false
    ui.unbindViewportListener()
  }

  function reset() {
    shutdown()
    lastSkipRestoreThread = false
    sessionEpoch.value++
    invalidateAgentMeta()
    settingsAgentAuthId.value = ''
    draftAgentId.value = ''
    draftModel.value = ''
    draftMode.value = ''
    draftFastMode.value = undefined
    draftThinkingEffort.value = ''
    Object.assign(projected, createEmptyState())
    agents.value = []
    kernelInfo.value = {}
    lastTurnCompleted.value = null
    agendaNotices.value = []
    agendaReviewedAt.value = ''
    lastStablePulse = null
    wsMod.resetWorkspaces()
    thMod.resetThreads()
    shareMod.resetShares()
    useBtwStore().reset()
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
    invalidateAgentMeta,
    agentAuthNeeded,
    settingsAgentAuthId,
    activeAgentMeta,
    agentMetaFor,
    selectedModel,
    activeThreadPulse,
    lastTurnCompleted,
    agendaNotice,
    unreadAgendaItemIds,
    waitingAgendaItemIds,
    agendaBadgeCount,
    markAgendaReviewed,
    dismissAgendaNotice,
    probingAgent,
    wsConnected,
    kernelInfo,
    draftAgentId,
    draftModel,
    draftMode,
    draftFastMode,
    draftThinkingEffort,
    threadAutoArchiveDays,
    getAgentPref,
    rememberAgentConfig,
    setAgentDefaults,
    syncThrough,
    loadAgentMeta,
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
    settingsOpen: uiRefs.settingsOpen,
    searchOpen: uiRefs.searchOpen,
    createGroupOpen: uiRefs.createGroupOpen,
    workspaceModalOpen: uiRefs.workspaceModalOpen,
    workspaceModalTab: uiRefs.workspaceModalTab,
    contactsModalOpen: uiRefs.contactsModalOpen,
    selectionDraft: uiRefs.selectionDraft,
    threadSwitchOrigin: uiRefs.threadSwitchOrigin,
    setError: ui.setError,
    clearError: ui.clearError,
    insertQuote: ui.insertQuote,
    openWorkspaceModal: ui.openWorkspaceModal,
    openContactsModal: ui.openContactsModal,
    closeContactsModal: ui.closeContactsModal,
    openCanvas: ui.openCanvas,
    inspectSnapshot: ui.inspectSnapshot,
    setThreadSwitchOrigin: ui.setThreadSwitchOrigin,

    // Workspace domain module
    activeWorkspaceId: wsMod.activeWorkspaceId,
    activeWorkspaceKey: wsMod.activeWorkspaceKey,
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

    // Family sharing & mutual contacts domain module & canvas/thread capability contract
    familyMembers: shareMod.familyMembers,
    incomingContactRequests: shareMod.incomingContactRequests,
    pendingContactCount: shareMod.pendingContactCount,
    ownShares: shareMod.ownShares,
    sharedState: shareMod.sharedState,
    sharedWorkspaces: shareMod.sharedWorkspaces,
    sharedThreads: shareMod.sharedThreads,
    sharedWorkspaceByKey: shareMod.sharedWorkspaceByKey,
    sharedThreadById: shareMod.sharedThreadById,
    threadOnlySharedThreads: shareMod.threadOnlySharedThreads,
    shareNotices: shareMod.shareNotices,
    dismissShareNotice: shareMod.dismissNotice,
    isOwnThread: shareMod.isOwnThread,
    isOwnWorkspace: shareMod.isOwnWorkspace,
    getOwnThreadShare: shareMod.getOwnThreadShare,
    getOwnWorkspaceShare: shareMod.getOwnWorkspaceShare,
    isThreadActivelyShared: shareMod.isThreadActivelyShared,
    effectiveThreadPermission: shareMod.effectiveThreadPermission,
    sharedRecipientsForThread: shareMod.sharedRecipientsForThread,
    summaryForThread: shareMod.summaryForThread,
    summaryForWorkspace: shareMod.summaryForWorkspace,
    dismissShareSummary: shareMod.dismissShareSummary,
    reopenShareSummary: shareMod.reopenShareSummary,
    isShareSummaryDismissed: shareMod.isShareSummaryDismissed,
    refreshFamilyMembers: shareMod.refreshFamilyMembers,
    requestContact: shareMod.requestContact,
    acceptContact: shareMod.acceptContact,
    rejectContact: shareMod.rejectContact,
    removeContact: shareMod.removeContact,
    upsertThreadShare: shareMod.upsertThreadShare,
    revokeThreadShare: shareMod.revokeThreadShare,
    upsertWorkspaceShare: shareMod.upsertWorkspaceShare,
    revokeWorkspaceShare: shareMod.revokeWorkspaceShare,
    forkSharedThread: shareMod.forkSharedThread,
    updateShareSummary: shareMod.updateShareSummary,
    regenerateShareSummary: shareMod.regenerateShareSummary,
    resyncShared: shareMod.resyncShared,
    activeOwnerUserId: shareCaps.activeOwnerUserId,
    activeWorkspaceOwnerUserId: shareCaps.activeWorkspaceOwnerUserId,
    activeThreadPermission: shareCaps.activeThreadPermission,
    isActiveThreadShared: shareCaps.isActiveThreadShared,
    isActiveThreadReadOnly: shareCaps.isActiveThreadReadOnly,
    isActiveCanvasReadOnly: shareCaps.isActiveCanvasReadOnly,
    canOpenTerminal: shareCaps.canOpenTerminal,
    canRenameActiveThread: shareCaps.canRenameActiveThread,
    canMoveActiveThreadWorkspace: shareCaps.canMoveActiveThreadWorkspace,
    activeThreadSummary: shareCaps.activeThreadSummary,
    activeWorkspaceSummary: shareCaps.activeWorkspaceSummary,
    activeArtifacts,
    activeAnchors,
    activeSnapshots,
    activeRecentEvents,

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
    ...whiteboard,
  }
})
