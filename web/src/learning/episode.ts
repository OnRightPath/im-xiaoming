import { nextTick } from 'vue'
import { dispatchCommand } from '@/kernel/protocol'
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

export interface Episode {
  id: string
  revision: number
  origin: TaskAnchor
  previous?: string
  topic?: string
  created: string
  board?: string
  actions?: string[]
  target?: TaskAnchor
  rule?: { order: string[]; axis: string; size: number }
  first?: { seq: number; at: string; result: 'match' | 'mismatch' | 'unknown'; uncertain?: boolean }
  attribution: 'assisted' | 'unknown' | 'unaided' | 'conflict'
  next: Guidance
  hypothesis?: { source: string; reply: string; statement: string; probe: string; related?: string }
  reviewAt?: string
  delayedChange?: boolean
}
export interface Guidance { action: string; reason: string }
export interface TaskSession { workspaceId: string; episode: Episode; decision: Guidance; prompt?: string }

export async function episodeStep(workspaceId: string, action: string, current?: Episode, data?: Record<string, unknown>): Promise<TaskSession> {
  const result = await dispatchCommand<Omit<TaskSession, 'workspaceId'>>('learn.episode', {
    workspaceId, action, id: current?.id, revision: current?.revision, ...data,
  })
  return { ...result, workspaceId }
}

export function discard(session: TaskSession) {
  void dispatchCommand('learn.episode', { action: 'discard', workspaceId: session.workspaceId, id: session.episode.id }).catch(() => {})
}

export const attributionLabel = {
  unknown: '独立性待确认', assisted: '得到过帮助', unaided: '首次改对，本人确认未获提示', conflict: '首次修改与约定不符',
}
export const resultLabel = {
  match: '首次修改符合约定', mismatch: '首次修改与约定不符', unknown: '已保存文件，无法核对这一步',
}

// Thread history may be paged. Never follow a stale selection into another
// workspace or open a different file while waiting for the original turn.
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
