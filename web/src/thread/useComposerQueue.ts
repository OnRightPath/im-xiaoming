import { computed, ref, watch } from 'vue'
import { t as tr } from '@/i18n'
import { dispatchCommand } from '@/kernel/protocol'
import type { QueueItem } from '@/kernel/types'
import { useScratchStore } from '@/stores/scratchStore'
import { useStudioStore } from '@/stores/studio'
import { useComposerPulse } from './useComposerPulse'

export function useComposerQueue(restoreDraft: (threadId: string, text: string) => void) {
  const studio = useStudioStore()
  const scratch = useScratchStore()
  const activeThread = computed(() => studio.activeThread)
  const queueItems = computed(() => activeThread.value?.queue || [])
  const queueExpanded = ref(false)
  const { value: queueCatchPulse, trigger: pulseQueue } = useComposerPulse<boolean>(false, 420)
  const { value: zapPulseId, trigger: pulseZap } = useComposerPulse<string>('', 340)
  const triggerQueueCatch = () => pulseQueue(true)

  watch(
    () => [activeThread.value?.id, queueItems.value.length] as const,
    ([id, len], [prevId, prevLen]) => {
      if (len === 0 || id !== prevId) {
        queueExpanded.value = false
      }
      if (id === prevId && len > (prevLen || 0)) {
        triggerQueueCatch()
      }
    },
  )

  const pendingDirectory = computed(() => {
    const thread = activeThread.value
    const item = queueItems.value[0]
    if (!thread?.directory || !item || item.accessId || item.isolatedTargets?.length !== 1 ||
        item.isolatedTargets[0] !== thread.directory.agent) return
    return { threadId: thread.id, accessId: thread.directory.id, itemId: item.id, content: item.content }
  })

  async function confirmDirectory() {
    const request = pendingDirectory.value
    if (!request) return
    try {
      await dispatchCommand('thread.directory.confirm', request)
    } catch {
      studio.setError(tr('队列已变化，请重新操作'))
    }
  }

  async function reviseQueue(itemId: string, value: string | number, expected: QueueItem[]) {
    const threadId = activeThread.value?.id
    if (!threadId) return
    try {
      await dispatchCommand('thread.queue.revise', {
        threadId, itemId, expected,
        ...(typeof value === 'string' ? { content: value } : { position: value }),
      })
    } catch (error) {
      studio.setError(error instanceof Error && error.message ? error.message : tr('队列已变化，请重新操作'))
    }
  }

  async function clearQueue() {
    if (!activeThread.value) return
    const threadId = activeThread.value.id
    const epoch = studio.sessionEpoch
    const { seq } = await dispatchCommand<{ seq?: number }>('thread.queue.clear', { threadId })
    if (!seq || epoch !== studio.sessionEpoch) return
    scratch.flash(tr('队列已清空'), async () => {
      const { review } = await dispatchCommand<{ review?: QueueItem[] }>('thread.queue.undo', { threadId, seq })
      if (!review?.length || epoch !== studio.sessionEpoch) return
      restoreDraft(threadId, review.map(item => item.content).join('\n\n'))
      scratch.flash(tr('队列已变化，内容已放回原会话输入框'))
    })
  }

  async function prioritizeQueueItem(itemId: string, interrupt = false) {
    if (!activeThread.value || !itemId) return
    if (interrupt) pulseZap(itemId)
    triggerQueueCatch()
    await dispatchCommand('thread.queue.prioritize', {
      threadId: activeThread.value.id,
      itemId,
      interrupt,
    })
  }

  async function removeQueueItem(itemId: string) {
    if (!activeThread.value || !itemId) return
    await dispatchCommand('thread.queue.remove', {
      threadId: activeThread.value.id,
      itemId,
    })
  }

  return {
    queueItems, queueExpanded, queueCatchPulse, zapPulseId, triggerQueueCatch, pendingDirectory,
    confirmDirectory, reviseQueue, clearQueue, prioritizeQueueItem, removeQueueItem,
  }
}
