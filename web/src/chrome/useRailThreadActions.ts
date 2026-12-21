import { getCurrentScope, onScopeDispose, ref, type ComputedRef } from 'vue'
import { t as tr } from '@/i18n'
import { dispatchCommand } from '@/kernel/protocol'
import { useScratchStore } from '@/stores/scratchStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { useConfirmAction } from '@/utils/useConfirmAction'

export function useRailThreadActions(opts: {
  isAllMode: ComputedRef<boolean>
  closeRailOnMobile: () => void
}) {
  const studio = useStudioStore()
  const stage = useStageStore()
  const notices = useScratchStore()

  const pinTapId = ref('')
  const ackingIds = ref<Set<string>>(new Set())
  const archivingIds = ref<Set<string>>(new Set())
  const confirmDelete = useConfirmAction(3200)
  const confirmDeleteId = confirmDelete.armedId

  let disposed = false
  const pendingTimers = new Set<ReturnType<typeof setTimeout>>()
  let pinTapTimer: ReturnType<typeof setTimeout> | null = null

  function scheduleTimer(fn: () => void, ms: number): ReturnType<typeof setTimeout> {
    const handle = setTimeout(() => {
      pendingTimers.delete(handle)
      if (disposed) return
      fn()
    }, ms)
    pendingTimers.add(handle)
    return handle
  }

  function cancelTimer(handle: ReturnType<typeof setTimeout> | null) {
    if (handle === null) return
    clearTimeout(handle)
    pendingTimers.delete(handle)
  }

  function clearConfirmDelete() {
    confirmDelete.reset()
  }

  function captureSwitchOrigin(e?: MouseEvent) {
    if (typeof window === 'undefined') return
    const vw = window.innerWidth || 1440
    const vh = window.innerHeight || 900
    let cx = e?.clientX || 0
    let cy = e?.clientY || 0
    if (!cx && !cy && e?.currentTarget instanceof HTMLElement) {
      const rect = e.currentTarget.getBoundingClientRect()
      cx = rect.left + rect.width * 0.5
      cy = rect.top + rect.height * 0.5
    }
    if (cx > 0 || cy > 0) {
      studio.setThreadSwitchOrigin(cx / vw, cy / vh)
    }
  }

  async function togglePin(threadId: string, pinned: boolean) {
    pinTapId.value = threadId
    cancelTimer(pinTapTimer)
    pinTapTimer = scheduleTimer(() => {
      pinTapId.value = ''
      pinTapTimer = null
    }, 280)
    await dispatchCommand('thread.update', { threadId, pinned: !pinned })
  }

  function acknowledgeThread(threadId: string) {
    const next = new Set(ackingIds.value)
    next.add(threadId)
    ackingIds.value = next
    scheduleTimer(() => {
      studio.markThreadReviewed(threadId)
      const cleaned = new Set(ackingIds.value)
      cleaned.delete(threadId)
      ackingIds.value = cleaned
    }, 190)
  }

  async function setThreadArchived(threadId: string, archived: boolean, e?: MouseEvent) {
    if (archived) {
      if (archivingIds.value.has(threadId)) return
      if (studio.activeThreadId === threadId) {
        captureSwitchOrigin(e)
      }
      const next = new Set(archivingIds.value)
      next.add(threadId)
      archivingIds.value = next
      const epoch = studio.sessionEpoch
      scheduleTimer(() => {
        if (studio.sessionEpoch !== epoch) return
        void studio.setThreadArchived(threadId, true).then(() => {
          if (!disposed && studio.sessionEpoch === epoch && studio.threadById.get(threadId)?.archived) {
            notices.flash(tr('会话已归档'), () => studio.setThreadArchived(threadId, false))
          }
        }).finally(() => {
          if (disposed) return
          const cleaned = new Set(archivingIds.value)
          cleaned.delete(threadId)
          archivingIds.value = cleaned
        })
      }, 150)
      return
    }
    await studio.setThreadArchived(threadId, false)
  }

  async function deleteThread(threadId: string) {
    const wasActive = studio.activeThreadId === threadId
    await dispatchCommand('thread.delete', { threadId })
    if (wasActive && (studio.activeThreadId === threadId || !studio.activeThreadId)) {
      const pool = opts.isAllMode.value ? studio.allActiveThreads : studio.workspaceThreads
      const next = pool.find((t) => t.id !== threadId)
      if (next) {
        await studio.jumpToThread(next.id)
      } else {
        stage.closeSpoke()
        studio.activeThreadId = ''
      }
    }
  }

  async function onClickArchivedDelete(threadId: string, e?: MouseEvent) {
    if (!confirmDelete.armOrConfirm(threadId)) return
    if (studio.activeThreadId === threadId) {
      captureSwitchOrigin(e)
    }
    await deleteThread(threadId)
  }

  function onSelectThread(threadId: string, e?: MouseEvent) {
    captureSwitchOrigin(e)
    void studio.jumpToThread(threadId)
    opts.closeRailOnMobile()
  }

  function onCreateDirectThread(e?: MouseEvent) {
    captureSwitchOrigin(e)
    void studio.createThread({ kind: 'direct' })
    opts.closeRailOnMobile()
  }

  function dispose() {
    disposed = true
    for (const handle of pendingTimers) {
      clearTimeout(handle)
    }
    pendingTimers.clear()
    pinTapTimer = null
  }

  if (getCurrentScope()) {
    onScopeDispose(dispose)
  }

  return {
    pinTapId,
    ackingIds,
    archivingIds,
    confirmDeleteId,
    clearConfirmDelete,
    togglePin,
    acknowledgeThread,
    setThreadArchived,
    onClickArchivedDelete,
    deleteThread,
    captureSwitchOrigin,
    onSelectThread,
    onCreateDirectThread,
  }
}
