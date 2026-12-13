import { computed, reactive, ref, type ComputedRef, type Ref } from 'vue'
import type { ProjectedState } from '@/kernel/projector'
import { dispatchCommand } from '@/kernel/protocol'
import type { ThreadView, WorkspaceView } from '@/kernel/types'
import { saveUserPrefs, type UserPrefs } from '@/utils/userPrefs'

interface ThreadListDeps {
  projected: ProjectedState
  activeThreadId: Ref<string>
  activeWorkspace: ComputedRef<WorkspaceView | null>
  workspaceById: ComputedRef<Record<string, WorkspaceView>>
  prefUsername: () => string
}

const tsMsCache = new Map<string, number>()

function parseTsMs(ts?: string): number {
  if (!ts) return 0
  const hit = tsMsCache.get(ts)
  if (hit !== undefined) return hit
  const ms = Date.parse(ts)
  const val = Number.isNaN(ms) ? 0 : ms
  if (tsMsCache.size >= 2000) tsMsCache.clear()
  tsMsCache.set(ts, val)
  return val
}

function byRecentUpdate(a: ThreadView, b: ThreadView) {
  return parseTsMs(b.updatedAt) - parseTsMs(a.updatedAt)
}

function byPinnedThenRecent(a: ThreadView, b: ThreadView) {
  if (a.pinned !== b.pinned) return a.pinned ? -1 : 1
  return byRecentUpdate(a, b)
}

export function createThreadList({ projected, activeThreadId, activeWorkspace, workspaceById, prefUsername }: ThreadListDeps) {
  const reviewBaselineSeq = ref(0)
  const threadReviewedSeq = reactive<Record<string, number>>({})

  const threadById = computed(() => {
    const map = new Map<string, ThreadView>()
    for (let i = 0; i < projected.threads.length; i++) {
      const t = projected.threads[i]
      map.set(t.id, t)
    }
    return map
  })

  function isThreadUnreviewed(t: {
    id: string
    archived?: boolean
    running?: boolean
    lastCompletedSeq?: number
    reviewedSeq?: number
  }): boolean {
    if (t.archived || t.running) return false
    const completedSeq = t.lastCompletedSeq || 0
    if (completedSeq <= 0) return false
    const seenSeq = Math.max(
      reviewBaselineSeq.value,
      threadReviewedSeq[t.id] || 0,
      t.reviewedSeq || 0,
    )
    return completedSeq > seenSeq
  }

  function markThreadReviewed(threadId: string, seqOverride?: number) {
    if (!threadId) return
    const th = threadById.value.get(threadId)
    const serverReviewed = th?.reviewedSeq || 0
    const completedSeq = th?.lastCompletedSeq || 0
    const nextSeq = Math.max(
      threadReviewedSeq[threadId] || 0,
      serverReviewed,
      seqOverride || 0,
      completedSeq,
      projected.lastSeq || 0,
    )
    if (nextSeq > 0 && nextSeq !== threadReviewedSeq[threadId]) {
      threadReviewedSeq[threadId] = nextSeq
      saveUserPrefs(prefUsername(), { threadReviewedSeq: { [threadId]: nextSeq } })
    }

    const syncSeq = Math.max(seqOverride || 0, completedSeq)
    if (th && syncSeq > serverReviewed) {
      th.reviewedSeq = syncSeq
      void dispatchCommand('thread.review', {
        threadId,
        reviewedSeq: syncSeq,
      }).catch(() => {})
    }
  }

  function markThreadsReviewed(threadIds: string[]) {
    if (!threadIds.length) return
    const idSet = new Set(threadIds)
    const patch: Record<string, number> = {}
    const syncIds: string[] = []
    for (const t of projected.threads) {
      if (!idSet.has(t.id) || !isThreadUnreviewed(t)) continue
      const nextSeq = Math.max(
        threadReviewedSeq[t.id] || 0,
        t.reviewedSeq || 0,
        t.lastCompletedSeq || 0,
        projected.lastSeq || 0,
      )
      if (nextSeq > 0) {
        threadReviewedSeq[t.id] = nextSeq
        patch[t.id] = nextSeq
      }
      const completedSeq = t.lastCompletedSeq || 0
      if (completedSeq > (t.reviewedSeq || 0)) {
        t.reviewedSeq = completedSeq
        syncIds.push(t.id)
      }
    }
    if (Object.keys(patch).length > 0) {
      saveUserPrefs(prefUsername(), { threadReviewedSeq: patch })
    }
    if (syncIds.length > 0) {
      void dispatchCommand('thread.review', { threadIds: syncIds }).catch(() => {})
    }
  }

  const activeThread = computed(() =>
    activeThreadId.value ? threadById.value.get(activeThreadId.value) || null : null,
  )

  // Isolate archived-workspace active thread ID so switching between normal threads
  // never invalidates or re-sorts allActiveThreads.
  const archivedWsActiveThreadId = computed(() => {
    const cur = activeThread.value
    if (!cur || cur.archived || cur.running || !cur.workspaceId) return ''
    return workspaceById.value[cur.workspaceId]?.archived ? cur.id : ''
  })

  const workspaceThreads = computed(() => {
    const wsId = activeWorkspace.value?.id
    return projected.threads
      .filter((t) => !t.archived && (!wsId || !t.workspaceId || t.workspaceId === wsId))
      .sort(byPinnedThenRecent)
  })

  const archivedWorkspaceThreads = computed(() => {
    const wsId = activeWorkspace.value?.id
    return projected.threads
      .filter((t) => Boolean(t.archived) && (!wsId || !t.workspaceId || t.workspaceId === wsId))
      .sort(byRecentUpdate)
  })

  const allActiveThreads = computed(() => {
    const pinnedArchivedCurId = archivedWsActiveThreadId.value
    return projected.threads
      .filter((t) => {
        if (t.archived) return false
        if (t.id === pinnedArchivedCurId || t.running || isThreadUnreviewed(t)) return true
        if (!t.workspaceId) return true
        const ws = workspaceById.value[t.workspaceId]
        return !ws?.archived
      })
      .sort(byPinnedThenRecent)
  })

  const allArchivedThreads = computed(() => {
    return projected.threads
      .filter((t) => {
        if (!t.archived) return false
        if (!t.workspaceId) return true
        const ws = workspaceById.value[t.workspaceId]
        return !ws?.archived
      })
      .sort(byRecentUpdate)
  })

  const otherRunningThreads = computed(() => {
    const curWsId = activeWorkspace.value?.id || ''
    return projected.threads
      .filter((t) => !t.archived && t.running && Boolean(t.workspaceId) && t.workspaceId !== curWsId)
      .sort(byRecentUpdate)
  })

  const otherUnreviewedThreads = computed(() => {
    const curWsId = activeWorkspace.value?.id || ''
    return projected.threads
      .filter((t) => isThreadUnreviewed(t) && Boolean(t.workspaceId) && t.workspaceId !== curWsId)
      .sort((a, b) => (b.lastCompletedSeq || 0) - (a.lastCompletedSeq || 0))
  })

  const otherRecentThreads = computed(() => {
    const curWsId = activeWorkspace.value?.id || ''
    return projected.threads
      .filter((t) => {
        if (t.archived || t.running || isThreadUnreviewed(t) || !t.workspaceId || t.workspaceId === curWsId) {
          return false
        }
        const ws = workspaceById.value[t.workspaceId]
        return !ws?.archived
      })
      .sort(byRecentUpdate)
      .slice(0, 30)
  })

  function markAllOtherThreadsReviewed() {
    markThreadsReviewed(otherUnreviewedThreads.value.map((t) => t.id))
  }

  function restoreReview(prefs: UserPrefs) {
    if (prefs.threadReviewedSeq) {
      for (const [tid, seq] of Object.entries(prefs.threadReviewedSeq)) {
        if (typeof seq === 'number' && seq > (threadReviewedSeq[tid] || 0)) {
          threadReviewedSeq[tid] = seq
        }
      }
    }
    if (typeof prefs.reviewBaselineSeq === 'number' && prefs.reviewBaselineSeq > 0) {
      const clamped = Math.min(prefs.reviewBaselineSeq, projected.lastSeq)
      reviewBaselineSeq.value = clamped
      if (clamped !== prefs.reviewBaselineSeq) {
        saveUserPrefs(prefUsername(), { reviewBaselineSeq: clamped })
      }
    } else {
      reviewBaselineSeq.value = projected.lastSeq
      saveUserPrefs(prefUsername(), { reviewBaselineSeq: projected.lastSeq })
    }
  }

  function resetReview() {
    reviewBaselineSeq.value = 0
    for (const id of Object.keys(threadReviewedSeq)) delete threadReviewedSeq[id]
  }

  return {
    threadById,
    restoreReview,
    isThreadUnreviewed,
    markThreadReviewed,
    markThreadsReviewed,
    markAllOtherThreadsReviewed,
    workspaceThreads,
    archivedWorkspaceThreads,
    allActiveThreads,
    allArchivedThreads,
    otherRunningThreads,
    otherUnreviewedThreads,
    otherRecentThreads,
    activeThread,
    resetReview,
  }
}
