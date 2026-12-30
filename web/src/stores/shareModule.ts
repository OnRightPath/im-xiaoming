import { t as tr } from '@/i18n'
import { computed, markRaw, reactive, ref, shallowRef, type ComputedRef, type Ref } from 'vue'
import { createEmptyState, markRawSafe, type ProjectedState } from '@/kernel/projectorState'
import { reduceThreadEvent, upsertThreadLocally } from '@/kernel/projectorThread'
import { reduceTurnEvent } from '@/kernel/projectorTurn'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import type {
  AnchorView,
  ArtifactView,
  ContactAcceptedPayload,
  ContactRejectedPayload,
  ContactRemovedPayload,
  ContactRequestedPayload,
  ContactRequestView,
  ContactView,
  FamilyMember,
  JournalEvent,
  OwnSharesPayload,
  OwnThreadShareMeta,
  OwnWorkspaceShareMeta,
  ShareControlPayload,
  SharePermission,
  ShareRecipient,
  ShareSummaryControlPayload,
  ShareSummaryView,
  SharedBootstrapPayload,
  SharedThreadView,
  SharedWorkspaceView,
  SnapshotView,
  ThreadView,
  WorkspaceView,
} from '@/kernel/types'
import { loadUserPrefs, saveUserPrefs } from '@/utils/userPrefs'

export const SHARED_WS_PREFIX = 'shared:'
export const SHARED_THREADS_FILTER_KEY = 'shared:__threads__'

export function sharedWsKey(ownerUserId: number, workspaceId: string): string {
  return `${SHARED_WS_PREFIX}${ownerUserId}:${workspaceId}`
}

export function isSharedWsKey(key?: string): boolean {
  return Boolean(key && key.startsWith(SHARED_WS_PREFIX) && key !== SHARED_THREADS_FILTER_KEY)
}

export function parseSharedWsKey(key?: string): { ownerUserId: number; workspaceId: string } | null {
  if (!key || !key.startsWith(SHARED_WS_PREFIX) || key === SHARED_THREADS_FILTER_KEY) return null
  const rest = key.slice(SHARED_WS_PREFIX.length)
  const sep = rest.indexOf(':')
  if (sep <= 0) return null
  const ownerUserId = Number(rest.slice(0, sep))
  const workspaceId = rest.slice(sep + 1)
  if (!Number.isSafeInteger(ownerUserId) || ownerUserId <= 0 || !workspaceId) return null
  return { ownerUserId, workspaceId }
}

/**
 * Monotonic merge for share summaries across concurrent HTTP responses,
 * WS control frames, and `/api/query/shared` resyncs so a stale or same-seq
 * `generating` payload never regresses an already-delivered `ready`/`error` summary.
 */
export function mergeShareSummary(
  prev?: ShareSummaryView | null,
  next?: ShareSummaryView | null,
): ShareSummaryView | undefined {
  if (!next) return prev || undefined
  if (!prev) return next
  const prevTerminal = prev.status === 'ready' || prev.status === 'error'
  const nextPending = next.status === 'generating' || next.status === 'idle' || !next.status
  const prevSeq = prev.sourceSeq ?? 0
  const nextSeq = next.sourceSeq ?? 0
  if (prevTerminal && nextPending && prevSeq >= nextSeq) {
    return prev
  }
  if (
    prevTerminal &&
    (next.status === 'ready' || next.status === 'error') &&
    !next.editedByUser &&
    prevSeq > nextSeq
  ) {
    return prev
  }
  return next
}

export interface ShareNotice {
  id: string
  kind: 'granted' | 'updated' | 'revoked' | 'contact_request' | 'contact_accepted' | 'contact_removed'
  targetType: 'thread' | 'workspace' | 'contact'
  targetId: string
  ownerUserId: number
  ownerName: string
  title: string
  permission?: SharePermission
  summary?: ShareSummaryView
  request?: ContactRequestView
  createdAt: number
}

export interface ContactRequestResult {
  ok?: boolean
  submitted?: boolean
  alreadyContact?: boolean
  autoAccepted?: boolean
  contact?: ContactView
}

export interface SharedQueryResponse {
  familyMembers?: FamilyMember[]
  contactRequests?: ContactRequestView[]
  ownShares?: OwnSharesPayload
  shared?: SharedBootstrapPayload
}

export interface ShareModuleDeps {
  sessionEpoch: Ref<number>
  projected: ProjectedState
  activeThreadId: Ref<string>
  activeWorkspaceId: Ref<string>
  railFilterWorkspaceId: Ref<string>
  getCurrentUserId: () => number | undefined
  prefUsername: () => string
  closeSpoke: () => void
  getActiveSpoke: () => string
  getCanvasLens: () => string
  selectThread: (threadId: string, opts?: { persist?: boolean; force?: boolean }) => Promise<void>
  onRevokedActiveTarget?: (info: { targetType: 'thread' | 'workspace'; targetId: string; ownerUserId: number }) => void
  onSharedThreadEvent?: (ev: JournalEvent) => void
  setError: (msg: string) => void
  clearError: () => void
}

type SharedDeltaEvent = JournalEvent<'turn.text_delta' | 'turn.thought_delta'>

const MAX_SHARED_PENDING_DELTAS = 256

function normalizeSharedWorkspace(ws: SharedWorkspaceView): SharedWorkspaceView {
  return {
    ...ws,
    key: sharedWsKey(ws.ownerUserId, ws.id),
    isShared: true,
    canShare: false,
  }
}

function normalizeSharedThread(th: SharedThreadView): SharedThreadView {
  return {
    ...th,
    isShared: true,
    queue: th.queue || [],
    acpSessions: th.acpSessions || {},
  }
}

function summaryDismissKey(targetType: 'thread' | 'workspace', targetId: string, ownerUserId?: number): string {
  return `${targetType}:${ownerUserId || 0}:${targetId}`
}

export function createShareModule(deps: ShareModuleDeps) {
  const familyMembers = shallowRef<FamilyMember[]>([])
  const incomingContactRequests = shallowRef<ContactRequestView[]>([])
  const pendingContactCount = computed(() => incomingContactRequests.value.length)
  const ownShares = reactive<OwnSharesPayload>({
    threads: {},
    workspaces: {},
  })

  // Dedicated ProjectedState container for shared-with-me data.
  // Never shares `lastSeq` or `usage` with own-tenant `deps.projected`.
  const sharedState = reactive<ProjectedState>(createEmptyState())
  const sharedReviewedSeq = reactive<Record<string, number>>({})
  const dismissedSummaries = reactive<Record<string, string>>({})
  const shareNotices = ref<ShareNotice[]>([])

  let resyncTimer: ReturnType<typeof setTimeout> | null = null
  let resyncInFlight: Promise<void> | null = null
  let noticeSeq = 0

  const sharedWorkspaces = computed(() => sharedState.workspaces as SharedWorkspaceView[])
  const sharedThreads = computed(() => sharedState.threads as SharedThreadView[])

  const sharedWorkspaceByKey = computed(() => {
    const map: Record<string, SharedWorkspaceView> = {}
    for (const w of sharedWorkspaces.value) {
      map[w.key || sharedWsKey(w.ownerUserId, w.id)] = w
    }
    return map
  })

  const sharedThreadById = computed(() => {
    const map = new Map<string, SharedThreadView>()
    for (const t of sharedThreads.value) {
      map.set(t.id, t)
    }
    return map
  })

  const threadOnlySharedThreads = computed(() =>
    sharedThreads.value.filter(
      (t) => !t.archived && !sharedWorkspaceByKey.value[sharedWsKey(t.ownerUserId, t.workspaceId)],
    ),
  )

  function isOwnThread(th: ThreadView | null | undefined): boolean {
    if (!th) return true
    const me = deps.getCurrentUserId()
    if (!th.ownerUserId) return true
    return me !== undefined && th.ownerUserId === me
  }

  function isOwnWorkspace(wsIdOrKey: string): boolean {
    if (!wsIdOrKey) return true
    if (wsIdOrKey.startsWith(SHARED_WS_PREFIX)) return false
    return deps.projected.workspaces.some((w) => w.id === wsIdOrKey)
  }

  function getOwnThreadShare(threadId: string): OwnThreadShareMeta | undefined {
    return ownShares.threads[threadId]
  }

  function getOwnWorkspaceShare(workspaceId: string): OwnWorkspaceShareMeta | undefined {
    return ownShares.workspaces[workspaceId]
  }

  function isThreadActivelyShared(th: ThreadView | null | undefined): boolean {
    if (!th) return false
    if (!isOwnThread(th)) return true
    if (th.isShared) return true
    return Boolean(ownShares.threads[th.id]?.isShared)
  }

  function seedOwnThreadShareFromWorkspace(threadId: string, workspaceId: string) {
    if (!threadId || !workspaceId) return
    const wsMeta = ownShares.workspaces[workspaceId]
    if (!wsMeta?.isShared || !wsMeta.sharedWith?.length) return
    const existing = ownShares.threads[threadId]
    if (existing?.isShared && existing.sharedWith?.length) return
    ownShares.threads[threadId] = {
      isShared: true,
      sharedWith: wsMeta.sharedWith.map((r) => ({ ...r, viaWorkspace: true })),
      summary: existing?.summary,
    }
  }

  function effectiveThreadPermission(th: ThreadView | null | undefined): 'owner' | SharePermission {
    if (!th || isOwnThread(th)) return 'owner'
    return th.sharePermission === 'collaborate' ? 'collaborate' : 'view'
  }

  function sharedRecipientsForThread(th: ThreadView | null | undefined): ShareRecipient[] {
    if (!th) return []
    if (!isOwnThread(th)) return th.sharedWith || []
    return ownShares.threads[th.id]?.sharedWith || []
  }

  function summaryForThread(th: ThreadView | null | undefined): ShareSummaryView | null {
    if (!th) return null
    if (!isOwnThread(th)) return th.summary || null
    return ownShares.threads[th.id]?.summary || th.summary || null
  }

  function summaryForWorkspace(ws: WorkspaceView | null | undefined): ShareSummaryView | null {
    if (!ws) return null
    if (ws.ownerUserId && ws.ownerUserId !== deps.getCurrentUserId()) {
      return ws.summary || null
    }
    return ownShares.workspaces[ws.id]?.summary || ws.summary || null
  }

  function restorePrefs(prefs: ReturnType<typeof loadUserPrefs>) {
    for (const key of Object.keys(sharedReviewedSeq)) delete sharedReviewedSeq[key]
    if (prefs.sharedReviewedSeq) {
      for (const [tid, seq] of Object.entries(prefs.sharedReviewedSeq)) {
        if (typeof seq === 'number' && seq > 0) sharedReviewedSeq[tid] = seq
      }
    }
    for (const key of Object.keys(dismissedSummaries)) delete dismissedSummaries[key]
    if (prefs.dismissedShareSummaries) {
      for (const [k, v] of Object.entries(prefs.dismissedShareSummaries)) {
        if (typeof v === 'string') dismissedSummaries[k] = v
      }
    }
  }

  function isSharedThreadUnreviewed(t: ThreadView): boolean {
    if (t.archived || t.running) return false
    const completedSeq = t.lastCompletedSeq || 0
    if (completedSeq <= 0) return false
    const seen = sharedReviewedSeq[t.id] || 0
    return completedSeq > seen
  }

  function markSharedThreadReviewed(threadId: string, seqOverride?: number) {
    const th = sharedThreadById.value.get(threadId)
    if (!th) return
    const nextSeq = Math.max(
      sharedReviewedSeq[threadId] || 0,
      seqOverride || 0,
      th.lastCompletedSeq || 0,
      sharedState.hydratedSeqByThread[threadId] || 0,
    )
    if (nextSeq > 0 && nextSeq !== sharedReviewedSeq[threadId]) {
      sharedReviewedSeq[threadId] = nextSeq
      saveUserPrefs(deps.prefUsername(), { sharedReviewedSeq: { [threadId]: nextSeq } })
    }
  }

  function dismissShareSummary(targetType: 'thread' | 'workspace', targetId: string, updatedAt: string, ownerUserId?: number) {
    const key = summaryDismissKey(targetType, targetId, ownerUserId)
    const stamp = updatedAt || '1'
    dismissedSummaries[key] = stamp
    saveUserPrefs(deps.prefUsername(), { dismissedShareSummaries: { [key]: stamp } })
  }

  function reopenShareSummary(targetType: 'thread' | 'workspace', targetId: string, ownerUserId?: number) {
    const key = summaryDismissKey(targetType, targetId, ownerUserId)
    delete dismissedSummaries[key]
    saveUserPrefs(deps.prefUsername(), { dismissedShareSummaries: { [key]: '' } })
  }

  function isShareSummaryDismissed(
    targetType: 'thread' | 'workspace',
    targetId: string,
    summary?: ShareSummaryView | null,
    ownerUserId?: number,
  ): boolean {
    const key = summaryDismissKey(targetType, targetId, ownerUserId)
    const dismissedAt = dismissedSummaries[key]
    if (!dismissedAt) return false
    const currentStamp = summary?.updatedAt || summary?.generatedAt || '1'
    return dismissedAt === currentStamp
  }

  function hydrateFromBootstrap(data: {
    familyMembers?: FamilyMember[]
    contactRequests?: ContactRequestView[]
    ownShares?: OwnSharesPayload
    shared?: SharedBootstrapPayload
  }) {
    if (Array.isArray(data.familyMembers)) {
      familyMembers.value = data.familyMembers
    }
    if (Array.isArray(data.contactRequests)) {
      incomingContactRequests.value = data.contactRequests
    }
    if (data.ownShares) {
      const prevThreadSummaries = new Map<string, ShareSummaryView>()
      for (const [k, v] of Object.entries(ownShares.threads)) {
        if (v?.summary) prevThreadSummaries.set(k, v.summary)
      }
      const prevWsSummaries = new Map<string, ShareSummaryView>()
      for (const [k, v] of Object.entries(ownShares.workspaces)) {
        if (v?.summary) prevWsSummaries.set(k, v.summary)
      }
      for (const k of Object.keys(ownShares.threads)) delete ownShares.threads[k]
      for (const k of Object.keys(ownShares.workspaces)) delete ownShares.workspaces[k]
      for (const [k, v] of Object.entries(data.ownShares.threads || {})) {
        ownShares.threads[k] = {
          ...v,
          summary: mergeShareSummary(prevThreadSummaries.get(k), v.summary),
        }
      }
      for (const [k, v] of Object.entries(data.ownShares.workspaces || {})) {
        ownShares.workspaces[k] = {
          ...v,
          summary: mergeShareSummary(prevWsSummaries.get(k), v.summary),
        }
      }
    }
    const sh = data.shared
    if (!sh) return
    const prevSharedWsSummaries = new Map<string, ShareSummaryView>()
    for (const w of sharedWorkspaces.value) {
      if (w.summary) prevSharedWsSummaries.set(w.key || sharedWsKey(w.ownerUserId, w.id), w.summary)
    }
    const prevSharedThreadSummaries = new Map<string, ShareSummaryView>()
    for (const t of sharedThreads.value) {
      if (t.summary) prevSharedThreadSummaries.set(t.id, t.summary)
    }
    sharedState.workspaces = (sh.workspaces || []).map((w) => {
      const normalized = normalizeSharedWorkspace(w)
      const wsKey = normalized.key || sharedWsKey(normalized.ownerUserId, normalized.id)
      const merged = mergeShareSummary(prevSharedWsSummaries.get(wsKey), normalized.summary)
      return merged ? { ...normalized, summary: merged } : normalized
    })
    const nextThreads = (sh.threads || []).map((t) => {
      const normalized = normalizeSharedThread(t)
      const merged = mergeShareSummary(prevSharedThreadSummaries.get(normalized.id), normalized.summary)
      return merged ? { ...normalized, summary: merged } : normalized
    })
    sharedState.threads = nextThreads
    sharedState.artifacts = (sh.artifacts || []).map((a) => markRaw(a))
    sharedState.anchors = sh.anchors || []
    sharedState.snapshots = (sh.snapshots || []).map((s) => markRaw(s))

    // Seed local baseline review seq for newly seen shared threads so pre-existing
    // shared conversations do not flash as unreviewed on initial load.
    const validIds = new Set<string>()
    const baselinePatch: Record<string, number> = {}
    for (const t of nextThreads) {
      validIds.add(t.id)
      if (!(t.id in sharedReviewedSeq) && (t.lastCompletedSeq || 0) > 0) {
        sharedReviewedSeq[t.id] = t.lastCompletedSeq || 0
        baselinePatch[t.id] = t.lastCompletedSeq || 0
      }
    }
    if (Object.keys(baselinePatch).length > 0) {
      saveUserPrefs(deps.prefUsername(), { sharedReviewedSeq: baselinePatch })
    }
    // Bootstrap only includes metadata. The next open must re-read each
    // owner's timeline even if a previous socket had fully hydrated it.
    sharedState.hydratedSeqByThread = {}
    // Evict cached turns for threads no longer accessible.
    for (const tid of Object.keys(sharedState.turnsByThread)) {
      if (!validIds.has(tid)) {
        delete sharedState.turnsByThread[tid]
        delete sharedState.hydratedSeqByThread[tid]
      }
    }
    // Validate railFilterWorkspaceId / activeWorkspaceId if pointing at a removed shared workspace.
    if (isSharedWsKey(deps.railFilterWorkspaceId.value) && !sharedWorkspaceByKey.value[deps.railFilterWorkspaceId.value]) {
      deps.railFilterWorkspaceId.value = ''
    }
    if (isSharedWsKey(deps.activeWorkspaceId.value) && !sharedWorkspaceByKey.value[deps.activeWorkspaceId.value]) {
      deps.activeWorkspaceId.value = ''
    }
  }

  function isSameNoticeTarget(
    a: Pick<ShareNotice, 'ownerUserId' | 'targetType' | 'targetId'>,
    b: Pick<ShareNotice, 'ownerUserId' | 'targetType' | 'targetId'>,
  ) {
    return a.ownerUserId === b.ownerUserId && a.targetType === b.targetType && a.targetId === b.targetId
  }

  function pushNotice(notice: Omit<ShareNotice, 'id' | 'createdAt'>) {
    const id = `sn-${++noticeSeq}-${Date.now()}`
    const entry: ShareNotice = { ...notice, id, createdAt: Date.now() }
    if (notice.kind === 'revoked') {
      // Urgent revocation drops any stale granted/updated notices for the same target
      // (including dead "查看" CTAs) and surfaces immediately at index 0.
      const remaining = shareNotices.value.filter((n) => !isSameNoticeTarget(n, notice))
      shareNotices.value = [entry, ...remaining].slice(0, 5)
      return
    }
    // Replace any existing notice for the same target rather than stacking duplicates.
    const existingIdx = shareNotices.value.findIndex((n) => isSameNoticeTarget(n, notice))
    if (existingIdx >= 0) {
      const next = shareNotices.value.slice()
      const prev = next[existingIdx]
      next[existingIdx] = {
        ...entry,
        summary: mergeShareSummary(prev.summary, entry.summary),
      }
      shareNotices.value = next
    } else {
      shareNotices.value = [...shareNotices.value, entry].slice(-5)
    }
  }

  function dismissNotice(id?: string) {
    if (!id) {
      shareNotices.value = shareNotices.value.slice(1)
      return
    }
    shareNotices.value = shareNotices.value.filter((n) => n.id !== id)
  }

  function dismissContactRequestNotice(userId: number) {
    shareNotices.value = shareNotices.value.filter(
      (n) => !(n.kind === 'contact_request' && n.ownerUserId === userId),
    )
  }

  function upsertContactLocally(contact: ContactView) {
    if (!contact?.id) return
    const idx = familyMembers.value.findIndex((m) => m.id === contact.id)
    if (idx >= 0) {
      const next = familyMembers.value.slice()
      next[idx] = contact
      familyMembers.value = next
    } else {
      familyMembers.value = [...familyMembers.value, contact]
    }
  }

  function upsertIncomingRequestLocally(req: ContactRequestView) {
    if (!req?.userId) return
    const idx = incomingContactRequests.value.findIndex((r) => r.userId === req.userId)
    if (idx >= 0) {
      const next = incomingContactRequests.value.slice()
      next[idx] = req
      incomingContactRequests.value = next
    } else {
      incomingContactRequests.value = [req, ...incomingContactRequests.value]
    }
  }

  function removeIncomingRequestLocally(userId: number) {
    incomingContactRequests.value = incomingContactRequests.value.filter((r) => r.userId !== userId)
  }

  function stripOwnSharesForUser(userId: number) {
    for (const [tid, meta] of Object.entries(ownShares.threads)) {
      if (!meta?.sharedWith?.some((r) => r.userId === userId)) continue
      const next = meta.sharedWith.filter((r) => r.userId !== userId)
      ownShares.threads[tid] = {
        ...meta,
        isShared: next.length > 0,
        sharedWith: next,
      }
    }
    for (const [wid, meta] of Object.entries(ownShares.workspaces)) {
      if (!meta?.sharedWith?.some((r) => r.userId === userId)) continue
      const next = meta.sharedWith.filter((r) => r.userId !== userId)
      ownShares.workspaces[wid] = {
        ...meta,
        isShared: next.length > 0,
        sharedWith: next,
      }
    }
  }

  function removeContactLocally(userId: number) {
    familyMembers.value = familyMembers.value.filter((m) => m.id !== userId)
    removeIncomingRequestLocally(userId)
    dismissContactRequestNotice(userId)
    stripOwnSharesForUser(userId)
  }

  function onContactControlEvent(ev: JournalEvent) {
    const me = deps.getCurrentUserId()

    if (ev.kind === 'contact.requested') {
      const p = ev.payload as ContactRequestedPayload
      const req = p?.request
      if (!req?.userId) return
      upsertIncomingRequestLocally(req)
      pushNotice({
        kind: 'contact_request',
        targetType: 'contact',
        targetId: String(req.userId),
        ownerUserId: req.userId,
        ownerName: req.displayName || req.username || tr('联系人'),
        title: req.username || '',
        request: req,
      })
      return
    }

    if (ev.kind === 'contact.accepted') {
      const p = ev.payload as ContactAcceptedPayload
      const contact = p?.contact
      if (!contact?.id) return
      upsertContactLocally(contact)
      removeIncomingRequestLocally(contact.id)
      dismissContactRequestNotice(contact.id)
      if (me === undefined || p.acceptedByUserId !== me) {
        pushNotice({
          kind: 'contact_accepted',
          targetType: 'contact',
          targetId: String(contact.id),
          ownerUserId: contact.id,
          ownerName: contact.displayName || contact.username || tr('联系人'),
          title: contact.username || '',
        })
      }
      return
    }

    if (ev.kind === 'contact.rejected') {
      const p = ev.payload as ContactRejectedPayload
      if (!p?.userId) return
      removeIncomingRequestLocally(p.userId)
      dismissContactRequestNotice(p.userId)
      return
    }

    if (ev.kind === 'contact.removed') {
      const p = ev.payload as ContactRemovedPayload
      if (!p?.userId) return
      const existing = familyMembers.value.find((m) => m.id === p.userId)
      const existingReq = incomingContactRequests.value.find((r) => r.userId === p.userId)
      const contactName =
        p.displayName ||
        p.username ||
        existing?.displayName ||
        existing?.username ||
        existingReq?.displayName ||
        existingReq?.username ||
        tr('联系人')
      removeContactLocally(p.userId)
      scheduleSharedResync()
      if (me === undefined || p.removedByUserId !== me) {
        pushNotice({
          kind: 'contact_removed',
          targetType: 'contact',
          targetId: String(p.userId),
          ownerUserId: p.userId,
          ownerName: contactName,
          title: existing?.username || p.username || '',
        })
      }
    }
  }

  function patchNoticeSummary(ownerUserId: number, targetType: 'thread' | 'workspace', targetId: string, summary: ShareSummaryView) {
    let changed = false
    const next = shareNotices.value.map((n) => {
      if (n.ownerUserId === ownerUserId && n.targetType === targetType && n.targetId === targetId) {
        const merged = mergeShareSummary(n.summary, summary)
        if (merged !== n.summary) {
          changed = true
          return { ...n, summary: merged }
        }
      }
      return n
    })
    if (changed) shareNotices.value = next
  }

  function reduceSharedEvent(ev: JournalEvent): boolean {
    const ownerUserId = ev.ownerUserId
    if (!ownerUserId || ownerUserId === deps.getCurrentUserId()) return false
    const { kind, payload: p } = ev

    // Never allow private-spoke or usage events into shared state.
    if (
      kind.startsWith('scratch.') ||
      kind.startsWith('learn.') ||
      kind.startsWith('agenda.') ||
      kind === 'schedule.updated' ||
      kind === 'usage.recorded' ||
      kind === 'workspace.registered'
    ) {
      return false
    }

    if (kind !== 'turn.text_delta' && kind !== 'turn.thought_delta') {
      sharedState.recentEvents.unshift(markRaw(ev))
      if (sharedState.recentEvents.length > 80) {
        sharedState.recentEvents.pop()
      }
    }

    if (kind === 'workspace.updated') {
      const targetId = ev.workspaceId || (p as { id?: string }).id
      const ws = sharedWorkspaces.value.find((w) => w.ownerUserId === ownerUserId && w.id === targetId)
      if (ws) {
        const patch = p as Partial<WorkspaceView>
        if (typeof patch.name === 'string' && patch.name.trim()) ws.name = patch.name.trim()
        if (typeof patch.archived === 'boolean') ws.archived = patch.archived
      }
      return true
    }

    if (kind === 'workspace.deleted') {
      const targetId = ev.workspaceId || (p as { id?: string }).id
      sharedState.workspaces = sharedWorkspaces.value.filter(
        (w) => !(w.ownerUserId === ownerUserId && w.id === targetId),
      )
      return true
    }

    if (kind === 'workspace.file.mutated') {
      return true
    }

    if (kind === 'thread.created' || kind === 'thread.forked') {
      const raw = p as Partial<ThreadView>
      const id = raw.id || ev.threadId
      if (!id) return true
      const wsId = raw.workspaceId || ev.workspaceId || ''
      const sharedWs = sharedWorkspaceByKey.value[sharedWsKey(ownerUserId, wsId)]
      if (!sharedWs && !sharedThreadById.value.has(id)) {
        // Thread belongs to an unshared workspace; ignore unless explicitly granted.
        return false
      }
      const existing = sharedThreadById.value.get(id)
      upsertThreadLocally(sharedState, {
        ...raw,
        id,
        workspaceId: wsId,
        ownerUserId,
        ownerUsername: existing?.ownerUsername || sharedWs?.ownerUsername || '',
        ownerName: existing?.ownerName || sharedWs?.ownerName || '',
        workspaceName: existing?.workspaceName || sharedWs?.name || '',
        sharePermission: existing?.sharePermission || sharedWs?.sharePermission || 'view',
        shareSource: existing?.shareSource || 'workspace',
        isShared: true,
        sharedWith: existing?.sharedWith || sharedWs?.sharedWith,
        createdAt: raw.createdAt || ev.ts,
        updatedAt: raw.updatedAt || ev.ts,
      })
      deps.onSharedThreadEvent?.(ev)
      return true
    }

    if (kind === 'thread.updated' || kind === 'thread.deleted') {
      const handled = reduceThreadEvent(sharedState, ev)
      if (handled) deps.onSharedThreadEvent?.(ev)
      return handled
    }

    const covered = Boolean(ev.threadId && (sharedState.hydratedSeqByThread[ev.threadId] || 0) >= ev.seq)
    if (reduceTurnEvent(sharedState, ev, covered)) {
      deps.onSharedThreadEvent?.(ev)
      return true
    }

    switch (kind) {
      case 'snapshot.created': {
        const snapPayload = p as Omit<SnapshotView, 'createdAt'> & { createdAt?: string }
        const snap: SnapshotView = markRawSafe({
          ...snapPayload,
          workspaceId: snapPayload.workspaceId || ev.workspaceId || '',
          createdAt: ev.ts,
        })
        sharedState.snapshots.push(snap)
        if (sharedState.snapshots.length > 100) sharedState.snapshots = sharedState.snapshots.slice(-100)
        const list = snap.threadId ? sharedState.turnsByThread[snap.threadId] : undefined
        const turn = list?.find((t) => t.id === snap.turnId)
        if (turn) turn.snapshot = snap
        return true
      }
      case 'artifact.upserted': {
        const art: ArtifactView = markRawSafe({ ...(p as Omit<ArtifactView, 'updatedAt'>), updatedAt: ev.ts })
        const idx = sharedState.artifacts.findIndex((a) => a.id === art.id)
        if (idx >= 0) sharedState.artifacts[idx] = art
        else sharedState.artifacts.unshift(art)
        return true
      }
      case 'anchor.created': {
        const ancPayload = p as Omit<AnchorView, 'updatedAt' | 'messages'> & { messages?: AnchorView['messages'] }
        sharedState.anchors.push({ ...ancPayload, messages: ancPayload.messages || [], updatedAt: ev.ts })
        return true
      }
      case 'anchor.updated': {
        const ancPayload = p as Partial<AnchorView>
        const anc = sharedState.anchors.find((a) => a.id === ancPayload.id)
        if (anc) {
          if (ancPayload.status) anc.status = ancPayload.status
          if (typeof ancPayload.note === 'string' && ancPayload.note) anc.note = ancPayload.note
          if (typeof ancPayload.intent === 'string' && ancPayload.intent) anc.intent = ancPayload.intent
          if (typeof ancPayload.snapshotId === 'string' && ancPayload.snapshotId) anc.snapshotId = ancPayload.snapshotId
          anc.updatedAt = ev.ts
        }
        return true
      }
      case 'anchor.replied': {
        const rep = p as { anchorId: string; role: string; actorId?: string; content: string }
        const anc = sharedState.anchors.find((a) => a.id === rep.anchorId)
        if (anc) {
          anc.messages ||= []
          anc.messages.push({ role: rep.role, actorId: rep.actorId, content: rep.content, createdAt: ev.ts })
          anc.updatedAt = ev.ts
        }
        return true
      }
      case 'anchor.deleted': {
        const del = p as { id: string }
        sharedState.anchors = sharedState.anchors.filter((a) => a.id !== del.id)
        return true
      }
    }
    return false
  }

  // Coalesce high-frequency relayed text/thought deltas at rAF without touching own `lastSeq`.
  function createSharedStreamDeltas() {
    let pending: SharedDeltaEvent[] = []
    let cancelFrame: (() => void) | undefined

    function clear() {
      cancelFrame?.()
      cancelFrame = undefined
      pending = []
    }

    function flush() {
      const batch = pending
      clear()
      for (let i = 0; i < batch.length; ) {
        const first = batch[i++]
        const covered = sharedState.hydratedSeqByThread[first.threadId || ''] || 0
        let tail = first
        let text = first.seq > covered ? String(first.payload?.text || '') : ''
        while (i < batch.length) {
          const next = batch[i]
          if (
            next.ownerUserId !== first.ownerUserId ||
            next.kind !== first.kind ||
            next.threadId !== first.threadId ||
            next.turnId !== first.turnId
          ) {
            break
          }
          if (next.seq > covered) text += String(next.payload?.text || '')
          tail = next
          i++
        }
        if (text) {
          reduceSharedEvent({ ...tail, payload: { ...tail.payload, text } })
        }
      }
    }

    function push(ev: SharedDeltaEvent) {
      pending.push(ev)
      if (pending.length >= MAX_SHARED_PENDING_DELTAS) {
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

  const sharedDeltas = createSharedStreamDeltas()

  function handleRevokedForRecipient(payload: ShareControlPayload) {
    const { targetType, targetId, ownerUserId } = payload
    const activeTh = sharedThreadById.value.get(deps.activeThreadId.value)
    const wsKey = sharedWsKey(ownerUserId, targetId)
    let impactedActive = false

    if (targetType === 'thread') {
      sharedState.threads = sharedThreads.value.filter(
        (t) => !(t.ownerUserId === ownerUserId && t.id === targetId),
      )
      delete sharedState.turnsByThread[targetId]
      delete sharedState.hydratedSeqByThread[targetId]
      if (deps.activeThreadId.value === targetId) impactedActive = true
    } else {
      sharedState.workspaces = sharedWorkspaces.value.filter(
        (w) => !(w.ownerUserId === ownerUserId && w.id === targetId),
      )
      // Remove workspace-inherited threads for this workspace; explicit thread_shares stay
      // (a background resync keeps exact parity with server state).
      const removedThreadIds: string[] = []
      sharedState.threads = sharedThreads.value.filter((t) => {
        if (t.ownerUserId === ownerUserId && t.workspaceId === targetId && t.shareSource === 'workspace') {
          removedThreadIds.push(t.id)
          return false
        }
        return true
      })
      for (const tid of removedThreadIds) {
        delete sharedState.turnsByThread[tid]
        delete sharedState.hydratedSeqByThread[tid]
      }
      if (deps.railFilterWorkspaceId.value === wsKey) {
        deps.railFilterWorkspaceId.value = ''
        saveUserPrefs(deps.prefUsername(), { railFilterWorkspaceId: '' })
      }
      const wasActiveWs = deps.activeWorkspaceId.value === wsKey
      if (wasActiveWs) {
        deps.activeWorkspaceId.value = deps.projected.workspaces.find((w) => !w.archived)?.id || ''
      }
      if (
        wasActiveWs ||
        (activeTh && activeTh.ownerUserId === ownerUserId && activeTh.workspaceId === targetId && removedThreadIds.includes(activeTh.id))
      ) {
        impactedActive = true
      }
    }

    if (impactedActive) {
      deps.closeSpoke()
      deps.onRevokedActiveTarget?.({ targetType, targetId, ownerUserId })
      if (
        (targetType === 'thread' && deps.activeThreadId.value === targetId) ||
        (targetType === 'workspace' && !sharedThreadById.value.has(deps.activeThreadId.value) && !deps.projected.threads.some((t) => t.id === deps.activeThreadId.value))
      ) {
        const fallback = deps.projected.threads.find((t) => !t.archived) || sharedThreads.value.find((t) => !t.archived)
        if (fallback) {
          void deps.selectThread(fallback.id).catch(() => {})
        } else {
          deps.activeThreadId.value = ''
        }
      }
    }

    pushNotice({
      kind: 'revoked',
      targetType,
      targetId,
      ownerUserId,
      ownerName: payload.ownerName || payload.ownerUsername || tr('家庭成员'),
      title: payload.title || targetId,
    })
  }

  function onShareControlEvent(ev: JournalEvent) {
    const me = deps.getCurrentUserId()

    if (ev.kind === 'share.summary.updated') {
      const p = ev.payload as ShareSummaryControlPayload
      if (!p?.targetId || !p.summary) return
      if (me !== undefined && p.ownerUserId === me) {
        if (p.targetType === 'thread') {
          const cur = ownShares.threads[p.targetId]
          if (cur) cur.summary = mergeShareSummary(cur.summary, p.summary)
          else ownShares.threads[p.targetId] = { isShared: false, sharedWith: [], summary: p.summary }
        } else {
          const cur = ownShares.workspaces[p.targetId]
          if (cur) cur.summary = mergeShareSummary(cur.summary, p.summary)
          else ownShares.workspaces[p.targetId] = { isShared: false, canShare: true, sharedWith: [], summary: p.summary }
        }
      } else {
        if (p.targetType === 'thread') {
          const th = sharedThreadById.value.get(p.targetId)
          if (th) th.summary = mergeShareSummary(th.summary, p.summary)
        } else {
          const ws = sharedWorkspaceByKey.value[sharedWsKey(p.ownerUserId, p.targetId)]
          if (ws) ws.summary = mergeShareSummary(ws.summary, p.summary)
        }
      }
      patchNoticeSummary(p.ownerUserId, p.targetType, p.targetId, p.summary)
      return
    }

    const p = ev.payload as ShareControlPayload
    if (!p?.targetId) return

    // Owner's own session receiving a share sync update across devices/tabs.
    if (me !== undefined && p.ownerUserId === me) {
      if (p.sharedWith) {
        if (p.targetType === 'thread') {
          const prev = ownShares.threads[p.targetId]
          ownShares.threads[p.targetId] = {
            isShared: p.sharedWith.length > 0,
            sharedWith: p.sharedWith,
            summary: mergeShareSummary(prev?.summary, p.summary),
          }
        } else {
          const prev = ownShares.workspaces[p.targetId]
          ownShares.workspaces[p.targetId] = {
            isShared: p.sharedWith.length > 0,
            canShare: prev?.canShare ?? true,
            sharedWith: p.sharedWith,
            summary: mergeShareSummary(prev?.summary, p.summary),
          }
          scheduleSharedResync()
        }
      } else {
        scheduleSharedResync()
      }
      return
    }

    if (ev.kind === 'share.revoked') {
      handleRevokedForRecipient(p)
      scheduleSharedResync()
      return
    }

    if (ev.kind === 'share.granted' || ev.kind === 'share.updated') {
      let resolvedSummary: ShareSummaryView | undefined
      if (p.targetType === 'workspace') {
        const wsKey = sharedWsKey(p.ownerUserId, p.targetId)
        const existing = sharedWorkspaceByKey.value[wsKey]
        resolvedSummary = mergeShareSummary(existing?.summary, p.summary ?? p.workspace?.summary)
        if (p.workspace) {
          const normalized = normalizeSharedWorkspace({
            ...p.workspace,
            summary: resolvedSummary,
          })
          const idx = sharedWorkspaces.value.findIndex((w) => (w.key || sharedWsKey(w.ownerUserId, w.id)) === wsKey)
          if (idx >= 0) sharedState.workspaces[idx] = normalized
          else sharedState.workspaces.unshift(normalized)
        } else if (existing && p.permission) {
          existing.sharePermission = p.permission
          if (resolvedSummary) existing.summary = resolvedSummary
        }
        // Close terminal if downgraded to view while open on this workspace.
        if (
          ev.kind === 'share.updated' &&
          p.permission === 'view' &&
          deps.getActiveSpoke() === 'canvas' &&
          deps.getCanvasLens() === 'terminal' &&
          deps.activeWorkspaceId.value === wsKey
        ) {
          deps.closeSpoke()
        }
        if (ev.kind === 'share.updated' || p.includeExistingThreads || !p.workspace) {
          scheduleSharedResync()
        }
      } else {
        const existing = sharedThreadById.value.get(p.targetId)
        resolvedSummary = mergeShareSummary(existing?.summary, p.summary ?? p.thread?.summary)
        if (p.thread) {
          const normalized = normalizeSharedThread({
            ...p.thread,
            summary: resolvedSummary,
          })
          upsertThreadLocally(sharedState, normalized)
          if (!(normalized.id in sharedReviewedSeq) && (normalized.lastCompletedSeq || 0) > 0) {
            sharedReviewedSeq[normalized.id] = normalized.lastCompletedSeq || 0
          }
        } else if (existing && p.permission) {
          existing.sharePermission = p.permission
          if (resolvedSummary) existing.summary = resolvedSummary
        } else {
          scheduleSharedResync()
        }
      }

      pushNotice({
        kind: ev.kind === 'share.granted' ? 'granted' : 'updated',
        targetType: p.targetType,
        targetId: p.targetId,
        ownerUserId: p.ownerUserId,
        ownerName: p.ownerName || p.ownerUsername || tr('家庭成员'),
        title: p.title || p.thread?.title || p.workspace?.name || p.targetId,
        permission: p.permission,
        summary: resolvedSummary,
      })
    }
  }

  function scheduleSharedResync(ownerUserId?: number) {
    if (resyncTimer) clearTimeout(resyncTimer)
    resyncTimer = setTimeout(() => {
      resyncTimer = null
      void resyncShared(ownerUserId)
    }, 150)
  }

  async function resyncShared(ownerUserId?: number) {
    if (resyncInFlight) return resyncInFlight
    const epoch = deps.sessionEpoch.value
    const task = (async () => {
      try {
        const data = await apiGet<SharedQueryResponse>('/api/query/shared')
        if (epoch !== deps.sessionEpoch.value) return
        const prevActiveThreadId = deps.activeThreadId.value
        const prevSharedThread = prevActiveThreadId ? sharedThreadById.value.get(prevActiveThreadId) : undefined
        hydrateFromBootstrap(data)
        const cur = sharedThreadById.value.get(deps.activeThreadId.value)
        if (cur && (!ownerUserId || cur.ownerUserId === ownerUserId)) {
          await deps.selectThread(cur.id, { force: true }).catch(() => {})
        } else if (
          prevSharedThread &&
          prevActiveThreadId &&
          deps.activeThreadId.value === prevActiveThreadId &&
          !sharedThreadById.value.has(prevActiveThreadId) &&
          !deps.projected.threads.some((t) => t.id === prevActiveThreadId)
        ) {
          deps.closeSpoke()
          deps.onRevokedActiveTarget?.({
            targetType: 'thread',
            targetId: prevActiveThreadId,
            ownerUserId: prevSharedThread.ownerUserId || 0,
          })
          const fallback = deps.projected.threads.find((t) => !t.archived) || sharedThreads.value.find((t) => !t.archived)
          if (fallback) {
            void deps.selectThread(fallback.id).catch(() => {})
          } else {
            deps.activeThreadId.value = ''
          }
        }
      } catch {
        // Non-fatal; next WS sync or explicit navigation will retry.
      }
    })()
    resyncInFlight = task
    try {
      await task
    } finally {
      if (resyncInFlight === task) resyncInFlight = null
    }
  }

  async function refreshFamilyMembers(): Promise<FamilyMember[]> {
    const epoch = deps.sessionEpoch.value
    try {
      const res = await apiGet<{
        members?: FamilyMember[]
        contacts?: FamilyMember[]
        incomingRequests?: ContactRequestView[]
        contactRequests?: ContactRequestView[]
      }>('/api/family/members')
      if (epoch !== deps.sessionEpoch.value) return familyMembers.value
      const nextMembers = Array.isArray(res.members)
        ? res.members
        : Array.isArray(res.contacts)
          ? res.contacts
          : null
      if (nextMembers) {
        familyMembers.value = nextMembers
      }
      const nextRequests = Array.isArray(res.incomingRequests)
        ? res.incomingRequests
        : Array.isArray(res.contactRequests)
          ? res.contactRequests
          : null
      if (nextRequests) {
        incomingContactRequests.value = nextRequests
      }
    } catch {
      // Keep cached contacts on transient network error.
    }
    return familyMembers.value
  }

  async function requestContact(username: string, note?: string): Promise<ContactRequestResult> {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const trimmedName = username.trim()
    const trimmedNote = note?.trim() || ''
    const res = await dispatchCommand<ContactRequestResult>('contact.request', {
      username: trimmedName,
      ...(trimmedNote ? { note: trimmedNote } : {}),
    })
    if (epoch !== deps.sessionEpoch.value) return res
    if (res?.contact?.id) {
      upsertContactLocally(res.contact)
      if (res.autoAccepted) {
        removeIncomingRequestLocally(res.contact.id)
        dismissContactRequestNotice(res.contact.id)
      }
    }
    if (res?.autoAccepted || res?.alreadyContact) {
      void refreshFamilyMembers()
    }
    return res
  }

  async function acceptContact(userId: number) {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const res = await dispatchCommand<{
      ok?: boolean
      contact?: ContactView
      contacts?: ContactView[]
      incomingRequests?: ContactRequestView[]
    }>('contact.accept', { userId })
    if (epoch !== deps.sessionEpoch.value) return res
    if (Array.isArray(res?.contacts)) {
      familyMembers.value = res.contacts
    } else if (res?.contact?.id) {
      upsertContactLocally(res.contact)
    }
    if (Array.isArray(res?.incomingRequests)) {
      incomingContactRequests.value = res.incomingRequests
    } else {
      removeIncomingRequestLocally(userId)
    }
    dismissContactRequestNotice(userId)
    if (!Array.isArray(res?.contacts) || !Array.isArray(res?.incomingRequests)) {
      void refreshFamilyMembers()
    }
    return res
  }

  async function rejectContact(userId: number) {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const res = await dispatchCommand<{
      ok?: boolean
      incomingRequests?: ContactRequestView[]
    }>('contact.reject', { userId })
    if (epoch !== deps.sessionEpoch.value) return res
    if (Array.isArray(res?.incomingRequests)) {
      incomingContactRequests.value = res.incomingRequests
    } else {
      removeIncomingRequestLocally(userId)
    }
    dismissContactRequestNotice(userId)
    if (!Array.isArray(res?.incomingRequests)) {
      void refreshFamilyMembers()
    }
    return res
  }

  async function removeContact(userId: number) {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const res = await dispatchCommand<{
      ok?: boolean
      contacts?: ContactView[]
      revokedCount?: number
    }>('contact.remove', { userId })
    if (epoch !== deps.sessionEpoch.value) return res
    removeContactLocally(userId)
    if (Array.isArray(res?.contacts)) {
      familyMembers.value = res.contacts
    } else {
      void refreshFamilyMembers()
    }
    if ((res?.revokedCount ?? 0) > 0) {
      scheduleSharedResync()
    }
    return res
  }

  async function upsertThreadShare(payload: {
    threadId: string
    targetUserId: number
    permission: SharePermission
    includeWorkspace?: boolean
  }) {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const res = await dispatchCommand<{
      ok?: boolean
      sharedWith?: ShareRecipient[]
      summary?: ShareSummaryView
      workspaceShared?: boolean
    }>('share.thread.upsert', payload)
    if (epoch !== deps.sessionEpoch.value) return res
    const nextList = res.sharedWith || []
    ownShares.threads[payload.threadId] = {
      isShared: nextList.length > 0,
      sharedWith: nextList,
      summary: mergeShareSummary(ownShares.threads[payload.threadId]?.summary, res.summary),
    }
    if (res.workspaceShared) {
      void resyncShared()
    }
    return res
  }

  async function revokeThreadShare(payload: { threadId: string; targetUserId: number }) {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const res = await dispatchCommand<{
      ok?: boolean
      sharedWith?: ShareRecipient[]
      stillViaWorkspace?: boolean
    }>('share.thread.revoke', payload)
    if (epoch !== deps.sessionEpoch.value) return res
    const nextList = res.sharedWith || []
    const prev = ownShares.threads[payload.threadId]
    ownShares.threads[payload.threadId] = {
      isShared: nextList.length > 0,
      sharedWith: nextList,
      summary: prev?.summary,
    }
    return res
  }

  async function upsertWorkspaceShare(payload: {
    workspaceId: string
    targetUserId: number
    permission: SharePermission
    includeExistingThreads?: boolean
  }) {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const res = await dispatchCommand<{
      ok?: boolean
      sharedWith?: ShareRecipient[]
      summary?: ShareSummaryView
    }>('share.workspace.upsert', payload)
    if (epoch !== deps.sessionEpoch.value) return res
    const nextList = res.sharedWith || []
    const prev = ownShares.workspaces[payload.workspaceId]
    ownShares.workspaces[payload.workspaceId] = {
      isShared: nextList.length > 0,
      canShare: prev?.canShare ?? true,
      sharedWith: nextList,
      summary: mergeShareSummary(prev?.summary, res.summary),
    }
    void resyncShared()
    return res
  }

  async function revokeWorkspaceShare(payload: { workspaceId: string; targetUserId: number }) {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const res = await dispatchCommand<{
      ok?: boolean
      sharedWith?: ShareRecipient[]
    }>('share.workspace.revoke', payload)
    if (epoch !== deps.sessionEpoch.value) return res
    const nextList = res.sharedWith || []
    const prev = ownShares.workspaces[payload.workspaceId]
    ownShares.workspaces[payload.workspaceId] = {
      isShared: nextList.length > 0,
      canShare: prev?.canShare ?? true,
      sharedWith: nextList,
      summary: prev?.summary,
    }
    void resyncShared()
    return res
  }

  async function forkSharedThread(opts: {
    ownerUserId: number
    threadId: string
    targetWorkspaceId?: string
    upToTurnId?: string
    title?: string
  }): Promise<string> {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const active = deps.projected.workspaces.find((w) => w.id === deps.activeWorkspaceId.value && !w.archived)
    const targetWorkspaceId = opts.targetWorkspaceId || (
      active && active.path && active.path !== '/' && !ownShares.workspaces[active.id]?.isShared ? active.id : ''
    )
    const res = await dispatchCommand<{ thread?: ThreadView; copiedTurns?: number; seq?: number }>(
      'share.thread.fork',
      {
        ownerUserId: opts.ownerUserId,
        threadId: opts.threadId,
        ...(targetWorkspaceId ? { targetWorkspaceId } : {}),
        ...(opts.upToTurnId ? { upToTurnId: opts.upToTurnId } : {}),
        ...(opts.title ? { title: opts.title } : {}),
      },
    )
    if (epoch !== deps.sessionEpoch.value) return ''
    if (!res.thread?.id) throw new Error(tr('复制对话失败'))
    const created = upsertThreadLocally(deps.projected, res.thread)
    deps.closeSpoke()
    if (created.workspaceId) {
      deps.activeWorkspaceId.value = created.workspaceId
      saveUserPrefs(deps.prefUsername(), { activeWorkspaceId: created.workspaceId })
    } else if (isSharedWsKey(deps.activeWorkspaceId.value)) {
      deps.activeWorkspaceId.value = deps.projected.workspaces.find((w) => !w.archived)?.id || ''
    }
    if (deps.railFilterWorkspaceId.value && deps.railFilterWorkspaceId.value !== created.workspaceId) {
      deps.railFilterWorkspaceId.value = ''
      saveUserPrefs(deps.prefUsername(), { railFilterWorkspaceId: '' })
    }
    await deps.selectThread(created.id, { force: true })
    return created.id
  }

  async function updateShareSummary(payload: {
    targetType: 'thread' | 'workspace'
    targetId: string
    summary: string
    highlights?: string[]
  }) {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const res = await dispatchCommand<{ ok?: boolean; summary?: ShareSummaryView }>('share.summary.update', payload)
    if (epoch !== deps.sessionEpoch.value) return res
    if (res.summary) {
      if (payload.targetType === 'thread') {
        const cur = ownShares.threads[payload.targetId]
        if (cur) cur.summary = res.summary
      } else {
        const cur = ownShares.workspaces[payload.targetId]
        if (cur) cur.summary = res.summary
      }
    }
    return res
  }

  async function regenerateShareSummary(payload: { targetType: 'thread' | 'workspace'; targetId: string }) {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    const curTarget =
      payload.targetType === 'thread'
        ? ownShares.threads[payload.targetId]
        : ownShares.workspaces[payload.targetId]
    const prevSummary = curTarget?.summary
    // Mark local status generating BEFORE awaiting HTTP so a fast WS `share.summary.updated`
    // (`ready`) arriving during the round-trip is preserved when the HTTP `generating` resolves.
    if (curTarget) {
      curTarget.summary = {
        ...(prevSummary || { summary: '', highlights: [] }),
        status: 'generating',
      }
    }
    try {
      const res = await dispatchCommand<{ ok?: boolean; summary?: ShareSummaryView }>('share.summary.regenerate', payload)
      if (epoch !== deps.sessionEpoch.value) return res
      if (res.summary) {
        if (payload.targetType === 'thread') {
          const cur = ownShares.threads[payload.targetId]
          if (cur) cur.summary = mergeShareSummary(cur.summary, res.summary)
        } else {
          const cur = ownShares.workspaces[payload.targetId]
          if (cur) cur.summary = mergeShareSummary(cur.summary, res.summary)
        }
      }
      return res
    } catch (e) {
      if (epoch === deps.sessionEpoch.value && curTarget && curTarget.summary?.status === 'generating') {
        curTarget.summary = prevSummary
      }
      throw e
    }
  }

  function resetShares() {
    if (resyncTimer) {
      clearTimeout(resyncTimer)
      resyncTimer = null
    }
    resyncInFlight = null
    sharedDeltas.clear()
    familyMembers.value = []
    incomingContactRequests.value = []
    for (const k of Object.keys(ownShares.threads)) delete ownShares.threads[k]
    for (const k of Object.keys(ownShares.workspaces)) delete ownShares.workspaces[k]
    Object.assign(sharedState, createEmptyState())
    for (const k of Object.keys(sharedReviewedSeq)) delete sharedReviewedSeq[k]
    for (const k of Object.keys(dismissedSummaries)) delete dismissedSummaries[k]
    shareNotices.value = []
  }

  function createSharedCapabilities(activeThread: ComputedRef<ThreadView | null>, activeWorkspace: ComputedRef<WorkspaceView | null>) {
    const activeOwnerUserId = computed<number | undefined>(() => {
      const th = activeThread.value
      if (th && !isOwnThread(th)) return th.ownerUserId
      const ws = activeWorkspace.value
      const me = deps.getCurrentUserId()
      if (ws?.ownerUserId && ws.ownerUserId !== me) return ws.ownerUserId
      return undefined
    })

    const activeWorkspaceOwnerUserId = computed<number | undefined>(() => {
      const ws = activeWorkspace.value
      const me = deps.getCurrentUserId()
      if (ws?.ownerUserId && ws.ownerUserId !== me) return ws.ownerUserId
      const th = activeThread.value
      if (th && !isOwnThread(th)) return th.ownerUserId
      return undefined
    })

    const activeThreadPermission = computed<'owner' | SharePermission>(() =>
      effectiveThreadPermission(activeThread.value),
    )

    const isActiveThreadShared = computed(() => isThreadActivelyShared(activeThread.value))
    const isActiveThreadReadOnly = computed(() => activeThreadPermission.value === 'view')

    const isActiveCanvasReadOnly = computed(() => {
      const th = activeThread.value
      const ws = activeWorkspace.value
      if (th && !isOwnThread(th)) {
        if (th.sharePermission === 'view') return true
        // Thread-only shares only allow reading files referenced by the thread; workspace writes
        // require an explicit workspace share with collaborate permission.
        const sharedWs = sharedWorkspaceByKey.value[sharedWsKey(th.ownerUserId!, th.workspaceId)]
        if (!sharedWs) return true
        return sharedWs.sharePermission !== 'collaborate'
      }
      const me = deps.getCurrentUserId()
      if (ws?.ownerUserId && ws.ownerUserId !== me) {
        if (ws.threadOnlyShare) return true
        return ws.sharePermission !== 'collaborate'
      }
      return false
    })

    const canOpenTerminal = computed(() => {
      if (isActiveCanvasReadOnly.value) return false
      const ws = activeWorkspace.value
      if (!ws) return false
      if (ws.threadOnlyShare) return false
      const me = deps.getCurrentUserId()
      if (ws.ownerUserId && ws.ownerUserId !== me) {
        return ws.sharePermission === 'collaborate'
      }
      return true
    })

    const canRenameActiveThread = computed(() => {
      const th = activeThread.value
      if (!th) return false
      return isOwnThread(th) || th.sharePermission === 'collaborate'
    })

    const canMoveActiveThreadWorkspace = computed(() => {
      const th = activeThread.value
      return Boolean(th && isOwnThread(th))
    })

    const activeThreadSummary = computed<ShareSummaryView | null>(() => summaryForThread(activeThread.value))
    const activeWorkspaceSummary = computed<ShareSummaryView | null>(() => summaryForWorkspace(activeWorkspace.value))

    return {
      activeOwnerUserId,
      activeWorkspaceOwnerUserId,
      activeThreadPermission,
      isActiveThreadShared,
      isActiveThreadReadOnly,
      isActiveCanvasReadOnly,
      canOpenTerminal,
      canRenameActiveThread,
      canMoveActiveThreadWorkspace,
      activeThreadSummary,
      activeWorkspaceSummary,
    }
  }

  return {
    familyMembers,
    incomingContactRequests,
    pendingContactCount,
    ownShares,
    sharedState,
    sharedWorkspaces,
    sharedThreads,
    sharedWorkspaceByKey,
    sharedThreadById,
    threadOnlySharedThreads,
    shareNotices,
    sharedDeltas,
    isOwnThread,
    isOwnWorkspace,
    getOwnThreadShare,
    getOwnWorkspaceShare,
    isThreadActivelyShared,
    seedOwnThreadShareFromWorkspace,
    effectiveThreadPermission,
    sharedRecipientsForThread,
    summaryForThread,
    summaryForWorkspace,
    restorePrefs,
    isSharedThreadUnreviewed,
    markSharedThreadReviewed,
    dismissShareSummary,
    reopenShareSummary,
    isShareSummaryDismissed,
    hydrateFromBootstrap,
    reduceSharedEvent,
    onShareControlEvent,
    onContactControlEvent,
    scheduleSharedResync,
    resyncShared,
    refreshFamilyMembers,
    requestContact,
    acceptContact,
    rejectContact,
    removeContact,
    upsertThreadShare,
    revokeThreadShare,
    upsertWorkspaceShare,
    revokeWorkspaceShare,
    forkSharedThread,
    updateShareSummary,
    regenerateShareSummary,
    dismissNotice,
    resetShares,
    createSharedCapabilities,
  }
}
