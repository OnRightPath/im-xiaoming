import { nextTick } from 'vue'
import type { useStudioStore } from '@/stores/studio'
import type { useStageStore } from '@/stores/stageStore'
import { t } from '@/i18n'

export interface TaskAnchor {
  threadId?: string
  turnId?: string
  path?: string
  line?: number
  version?: string
}
export async function returnToTask(studio: ReturnType<typeof useStudioStore>, stage: ReturnType<typeof useStageStore>,
  workspaceId: string, origin: TaskAnchor) {
  const epoch = studio.sessionEpoch
  const current = () => studio.sessionEpoch === epoch && studio.activeWorkspaceId === workspaceId
  if (!current()) return false
  if (origin.threadId) {
    if (!studio.projected.threads.some(th => th.id === origin.threadId && th.workspaceId === workspaceId)) {
      studio.setError(t('原对话已不存在或不在当前工作区'))
      return false
    }
    await studio.selectThread(origin.threadId, { waitForHistory: true })
    if (!current() || studio.activeThreadId !== origin.threadId ||
      !studio.projected.threads.some(th => th.id === origin.threadId && th.workspaceId === workspaceId)) return false
  }
  if (origin.path) {
    studio.openFile(origin.path, origin.line, origin.version)
  } else {
    stage.closeSpoke()
    const { threadId, turnId } = origin
    if (threadId && turnId) {
      const found = await studio.ensureTurnLoaded(threadId, turnId)
      await nextTick()
      if (!current() || studio.activeThreadId !== threadId || stage.spokeOpen) return false
      if (!found) studio.setError(t('原消息已不可用，已返回原对话'))
      else requestAnimationFrame(() => {
        if (!current() || studio.activeThreadId !== threadId || stage.spokeOpen) return
        document.querySelector<HTMLElement>(`[data-turn-id="${CSS.escape(turnId)}"]`)?.scrollIntoView({ block: 'center' })
      })
    }
  }
  return true
}
