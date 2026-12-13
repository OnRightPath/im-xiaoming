import type { ComputedRef, Ref } from 'vue'
import { t as tr } from '@/i18n'
import type { ProjectedState } from '@/kernel/projector'
import { dispatchCommand } from '@/kernel/protocol'
import type { AnchorView, WorkspaceView } from '@/kernel/types'

// Legacy IDs contain only the path. Reuse them only for the workspace
// that registered the artifact, and namespace new IDs across workspaces.
export function fileArtifactId(projected: Pick<ProjectedState, 'artifacts'>, workspaceId: string, path: string) {
  const legacy = `file:${path}`
  if (!workspaceId || projected.artifacts.some(a => a.id === legacy && a.workspaceId === workspaceId)) {
    return legacy
  }
  return `file@${encodeURIComponent(workspaceId)}:${path}`
}

export function createFileAnnotations(
  projected: Pick<ProjectedState, 'artifacts'>,
  activeWorkspace: ComputedRef<WorkspaceView | null>,
  sendMessage: (content: string) => Promise<void>,
  clearError: () => void,
  sessionEpoch: Ref<number>,
) {
  async function addFileAnnotation(filePath: string, quote: string, note: string, line = 0) {
    clearError()
    const wsId = activeWorkspace.value?.id || 'ws-default'
    const epoch = sessionEpoch.value
    const artifactId = fileArtifactId(projected, activeWorkspace.value?.id || '', filePath)
    if (!projected.artifacts.some((a) => a.id === artifactId)) {
      await dispatchCommand('artifact.upsert', {
        id: artifactId,
        workspaceId: wsId,
        kind: 'file',
        title: filePath,
        sourcePath: filePath,
      })
    }
    if (epoch !== sessionEpoch.value || wsId !== (activeWorkspace.value?.id || 'ws-default')) return
    const res = await dispatchCommand<{ anchor?: AnchorView }>('anchor.create', {
      artifactId,
      kind: 'annotation',
      quote,
      line,
      note: note.trim() || tr("请审阅并优化此处"),
    })
    if (epoch !== sessionEpoch.value || wsId !== (activeWorkspace.value?.id || 'ws-default')) return
    return res.anchor
  }

  async function sendFileEditToChat(filePath: string, items: { quote: string; note?: string; line?: number }[]) {
    if (!items.length) return
    const lines = items.map((it, idx) => {
      const loc = it.line ? tr("第 {0} 行", [it.line]) : tr("选中片段")
      return tr("{0}. 位置：{1}\n   原文：{2}\n   要求：{3}", [idx + 1, loc, it.quote.replace(/\n+/g, ' ').slice(0, 260), it.note || tr("请优化此处")])
    })
    const prompt = tr("请直接修改工作区文件 `{0}`，按以下批注逐项调整并在完成后简要汇总改动：\n\n{1}", [filePath, lines.join('\n\n')])
    await sendMessage(prompt)
  }

  return { addFileAnnotation, sendFileEditToChat }
}
