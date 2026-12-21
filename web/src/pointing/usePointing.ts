import { t as tr } from '@/i18n'
import { computed, getCurrentScope, onScopeDispose, ref, watch } from 'vue'
import { dispatchCommand } from '@/kernel/protocol'
import type { AnchorView, SnapshotView } from '@/kernel/types'
import { fileArtifactId } from '@/stores/fileAnnotations'
import { useStudioStore } from '@/stores/studio'
import { extractErrorMessage } from '@/utils/errorMessage'
import { parsePointTarget, type PointIntent, type PointPick } from './types'

/**
 * Shared pointing queue, before/after inline diff capture,
 * and green-check acceptance lifecycle for V4 Canvas Surfaces.
 */
export function usePointing(
  activeFilePath: () => string,
  currentContent: () => string,
) {
  const studio = useStudioStore()
  const activePick = ref<PointPick | null>(null)
  const focusedAnchorId = ref('')
  const applyingBatch = ref(false)
  const pendingBatchIds = ref<string[]>([])
  const pendingThreadId = ref('')
  const pendingUserId = ref('')
  let pendingWorkspace = ''
  let pendingArtifact = ''
  const restoring = ref(false)
  let disposed = false
  let noticeTimer: ReturnType<typeof setTimeout> | undefined
  const batchError = ref('')
  const notice = ref('')

  // Captures pre-edit content per file so Canvas surfaces can render immediate in-place red/green Diff
  // (or before/after web preview comparison) the moment the Agent completes the batch.
  const beforeContentByFile = ref<Record<string, string>>({})
  const showInlineDiff = ref(false)

  const workspaceId = computed(() => studio.activeWorkspace?.id || '')
  const artifactWorkspaceId = computed(() => workspaceId.value || 'ws-default')
  const artifactId = computed(() => {
    const p = activeFilePath()
    return p ? fileArtifactId(studio.projected, artifactWorkspaceId.value, p) : ''
  })

  let prevFileAnchors: AnchorView[] = []
  let prevFileAnchorsSig = ''

  const fileAnchors = computed<AnchorView[]>(() => {
    const aid = artifactId.value
    if (!aid) {
      if (prevFileAnchors.length) {
        prevFileAnchors = []
        prevFileAnchorsSig = ''
      }
      return prevFileAnchors
    }
    const matched: AnchorView[] = []
    let sig = ''
    for (const a of studio.projected.anchors) {
      if (a.artifactId === aid && (a.status === 'open' || a.status === 'resolved')) {
        matched.push(a)
        sig += `${a.id}:${a.status}:${a.intent || ''}:${a.line || 0}:${a.note || ''}|`
      }
    }
    if (
      sig === prevFileAnchorsSig &&
      matched.length === prevFileAnchors.length &&
      matched.every((item, i) => item === prevFileAnchors[i])
    ) {
      return prevFileAnchors
    }
    prevFileAnchors = matched
    prevFileAnchorsSig = sig
    return matched
  })

  const openAnchors = computed(() => fileAnchors.value.filter((a) => a.status === 'open'))
  const resolvedAnchors = computed(() => fileAnchors.value.filter((a) => a.status === 'resolved'))
  const beforeContent = computed(() => {
    const p = artifactId.value
    return p ? beforeContentByFile.value[p] ?? null : null
  })

  const running = computed(() => Boolean(studio.activeThread?.running || applyingBatch.value || restoring.value))

  function showNotice(msg: string) {
    if (disposed) return
    clearTimeout(noticeTimer)
    notice.value = msg
    noticeTimer = setTimeout(() => {
      if (notice.value === msg) notice.value = ''
    }, 3000)
  }

  function resetBatch() {
    pendingUserId.value = ''
    pendingWorkspace = ''
    pendingArtifact = ''
    pendingBatchIds.value = []
    pendingThreadId.value = ''
    applyingBatch.value = false
  }

  watch(artifactId, () => {
    activePick.value = null
    focusedAnchorId.value = ''
    showInlineDiff.value = false
    notice.value = ''
    batchError.value = ''
    clearTimeout(noticeTimer)
  }, { flush: 'sync' })

  watch(() => studio.sessionEpoch, () => {
    resetBatch()
    beforeContentByFile.value = {}
  }, { flush: 'sync' })

  if (getCurrentScope()) onScopeDispose(() => {
    disposed = true
    clearTimeout(noticeTimer)
  })

  async function ensureArtifact(filePath: string) {
    const wsId = artifactWorkspaceId.value
    const id = fileArtifactId(studio.projected, wsId, filePath)
    if (!studio.projected.artifacts.some((a) => a.id === id)) {
      await dispatchCommand('artifact.upsert', {
        id,
        workspaceId: wsId,
        kind: 'file',
        title: filePath,
        sourcePath: filePath,
      })
    }
    return id
  }

  async function createAnchorFromPick(pick: PointPick, intent: PointIntent, note: string) {
    const filePath = pick.target.file || activeFilePath()
    if (!filePath || filePath !== activeFilePath()) return null
    batchError.value = ''
    const epoch = studio.sessionEpoch
    const artId = await ensureArtifact(filePath)
    if (disposed || epoch !== studio.sessionEpoch || artifactId.value !== artId) return null
    const quote =
      pick.target.kind === 'text'
        ? pick.target.quote
        : pick.target.kind === 'dom'
          ? pick.target.text || pick.target.css
          : tr("区域 ({0}%, {1}%)", [Math.round(pick.target.x * 100), Math.round(pick.target.y * 100)])
    const line = pick.target.kind === 'text' ? pick.target.line || 0 : 0
    const finalNote =
      note.trim() || (intent === 'delete' ? tr("删除此处内容") : tr("请按批注优化此处"))

    const res = await dispatchCommand<{ anchor: AnchorView }>('anchor.create', {
      artifactId: artId,
      kind: 'annotation',
      intent,
      quote: quote.slice(0, 1200),
      line,
      note: finalNote,
      selector: pick.target,
    })
    if (disposed || epoch !== studio.sessionEpoch || artifactId.value !== artId) return null
    if (activePick.value === pick) activePick.value = null
    return res.anchor
  }

  function formatAnchorPrompt(filePath: string, items: AnchorView[]): string {
    const blocks = items.map((a, idx) => {
      const sel = parsePointTarget(a)
      const actionLabel = a.intent === 'delete' ? tr("[删除]") : tr("[修改]")
      if (sel?.kind === 'dom') {
        const styleSummary = sel.styles
          ? Object.entries(sel.styles)
              .filter(([, v]) => v && v !== '0px' && v !== 'rgba(0, 0, 0, 0)')
              .slice(0, 5)
              .map(([k, v]) => `${k}: ${v}`)
              .join('; ')
          : ''
        return [
          tr("{0}. {1} 页面元素 `{2}`", [idx + 1, actionLabel, sel.css]),
          tr("   HTML 片段：`{0}`", [sel.html.slice(0, 260)]),
          styleSummary ? tr("   当前样式：{0}", [styleSummary]) : '',
          tr("   要求：{0}", [a.note || tr("请优化此处")]),
        ]
          .filter(Boolean)
          .join('\n')
      }
      if (sel?.kind === 'bbox') {
        return tr("{0}. {1} 图像区域 (x={2}%, y={3}%, w={4}%, h={5}%)\n   要求：{6}", [idx + 1, actionLabel, Math.round(sel.x * 100), Math.round(sel.y * 100), Math.round(sel.w * 100), Math.round(sel.h * 100), a.note || tr("请优化此处")])
      }
      const loc = a.line ? tr("第 {0} 行", [a.line]) : tr("选中片段")
      const ctxHint =
        sel?.kind === 'text' && (sel.prefix || sel.suffix)
          ? tr("\n   上下文定位：`{0}【{1}】{2}`", [(sel.prefix || '').slice(-32), sel.quote.slice(0, 120), (sel.suffix || '').slice(0, 32)])
          : ''
      return tr("{0}. {1} 位置：{2}\n   原文：{3}{4}\n   要求：{5}", [idx + 1, actionLabel, loc, a.quote.replace(/\n+/g, ' ').slice(0, 260), ctxHint, a.note || tr("请优化此处")])
    })

    return tr("请直接修改工作区文件 `{0}`，严格按以下 {1} 条红笔批注逐项完成改动，改动完成后用极简要点汇总每条结果：\n\n{2}", [filePath, items.length, blocks.join('\n\n')])
  }

  async function applyOpenBatch(subset?: AnchorView[]) {
    const filePath = activeFilePath()
    const targets = subset && subset.length ? subset : openAnchors.value
    const artifact = artifactId.value
    const epoch = studio.sessionEpoch
    if (!filePath || !targets.length || running.value || targets.some(a => a.artifactId !== artifact)) return
    if (studio.activeThread?.workspaceId && studio.activeThread.workspaceId !== workspaceId.value) return
    batchError.value = ''
    applyingBatch.value = true
    beforeContentByFile.value = {
      ...beforeContentByFile.value,
      [artifact]: currentContent(),
    }
    try {
      if (!studio.activeThreadId) {
        const wsId = studio.activeWorkspace?.id || 'ws-default'
        const defaultAgent = studio.agents[0]?.id || 'codex'
        const created = await studio.createThread({
          workspaceId: wsId,
          agentId: defaultAgent,
          title: tr("精修 · {0}", [filePath.split('/').pop() || filePath]),
          preserveSpoke: 'canvas',
        })
        if (epoch !== studio.sessionEpoch) return
        if (!created || studio.activeThreadId !== created || disposed || artifact !== artifactId.value) {
          throw new Error(studio.lastError || tr("创建对话失败"))
        }
      }
      pendingWorkspace = workspaceId.value
      pendingArtifact = artifact
      pendingBatchIds.value = targets.map((a) => a.id)
      pendingThreadId.value = studio.activeThreadId
      const prompt = formatAnchorPrompt(filePath, targets)
      await studio.sendMessage(prompt, false, id => { pendingUserId.value = id })
    } catch (e: unknown) {
      if (epoch !== studio.sessionEpoch) return
      resetBatch()
      delete beforeContentByFile.value[artifact]
      if (artifact === artifactId.value) batchError.value = extractErrorMessage(e, tr("提交批注失败"))
    }
  }

  async function cancelRunning() {
    const threadId = pendingThreadId.value || studio.activeThreadId
    if (!threadId) return
    const targetArtifact = pendingArtifact || artifactId.value
    await dispatchCommand('thread.cancel', { threadId })
    resetBatch()
    if (targetArtifact && targetArtifact in beforeContentByFile.value) {
      const next = { ...beforeContentByFile.value }
      delete next[targetArtifact]
      beforeContentByFile.value = next
    }
    clearInlineDiff()
    showNotice(tr("已中止本次修改"))
  }

  async function acceptAnchor(id: string) {
    const artifact = artifactId.value
    await dispatchCommand('anchor.update', { id, status: 'accepted' })
    if (artifactId.value !== artifact) return
    if (focusedAnchorId.value === id) focusedAnchorId.value = ''
    if (!resolvedAnchors.value.some(a => a.id !== id)) {
      clearInlineDiff()
    }
  }

  async function acceptAllResolved() {
    const artifact = artifactId.value
    const list = [...resolvedAnchors.value]
    if (!list.length) return
    await Promise.all(list.map((a) => dispatchCommand('anchor.update', { id: a.id, status: 'accepted' })))
    if (artifactId.value !== artifact) return
    focusedAnchorId.value = ''
    clearInlineDiff()
    showNotice(tr("已验收 {0} 处改动", [list.length]))
  }

  function clearInlineDiff() {
    showInlineDiff.value = false
    const p = artifactId.value
    if (p && p in beforeContentByFile.value) {
      const next = { ...beforeContentByFile.value }
      delete next[p]
      beforeContentByFile.value = next
    }
  }

  async function reopenAnchor(id: string, extraNote?: string) {
    await dispatchCommand('anchor.update', {
      id,
      status: 'open',
      ...(extraNote ? { note: extraNote } : {}),
    })
  }

  async function deleteAnchor(id: string) {
    await dispatchCommand('anchor.delete', { id })
    if (focusedAnchorId.value === id) focusedAnchorId.value = ''
  }

  function findSnapshot(snapshotId?: string): SnapshotView | undefined {
    if (!snapshotId) return undefined
    return studio.projected.snapshots.find((s) => s.id === snapshotId)
  }

  async function rollbackSnapshot(snapshotId?: string) {
    if (running.value) return false
    const wsId = workspaceId.value
    const artifact = artifactId.value
    const epoch = studio.sessionEpoch
    const resolved = [...resolvedAnchors.value]
    const snap = [...studio.projected.snapshots].reverse().find(s => s.workspaceId === wsId)
    const linked = resolved.filter(a => a.snapshotId === snap?.id)
    if (!wsId || !snap?.beforeOid || snap.beforeOid === snap.afterOid || (snapshotId && snapshotId !== snap.id) || (resolved.length && !linked.length)) {
      batchError.value = tr("未找到可撤回的快照")
      return false
    }
    if (snap.directoryKey) {
      studio.inspectSnapshot(snap)
      return false
    }
    batchError.value = ''
    restoring.value = true
    try {
      await dispatchCommand('workspace.snapshot.restore', {
        workspaceId: snap.workspaceId,
        snapshotId: snap.id,
        targetOid: snap.beforeOid,
      })
      if (epoch !== studio.sessionEpoch) return false
      const results = await Promise.allSettled(linked.map(a => dispatchCommand('anchor.update', { id: a.id, status: 'open' })))
      if (disposed || epoch !== studio.sessionEpoch || artifactId.value !== artifact) return true
      clearInlineDiff()
      if (results.some(r => r.status === 'rejected')) batchError.value = tr("文件已撤回，部分批注状态更新失败")
      else showNotice(tr("已撤回至 {0}", [snap.beforeOid.slice(0, 7)]))
      return true
    } catch (e: unknown) {
      if (!disposed && epoch === studio.sessionEpoch && artifactId.value === artifact) {
        batchError.value = extractErrorMessage(e, tr("撤回失败"))
      }
      return false
    } finally {
      restoring.value = false
    }
  }

  // A send can be queued behind another turn. Bind to its user ID instead
  // of consuming the next completion broadcast on the thread. Watching the
  // timeline also covers completions delivered only via resync history.
  const batchReply = computed(() => {
    const id = pendingUserId.value
    if (!id) return
    const list = studio.projected.turnsByThread[pendingThreadId.value] || []
    const index = list.findIndex(t => t.id === id && t.role === 'user')
    if (index < 0) return
    const reply = list[index + 1]
    if (reply?.role !== 'assistant' || reply.status === 'streaming') return
    if (reply.recoveryForTurnId && reply.recoveryForTurnId !== id) return
    return reply
  })

  watch(batchReply, async (reply) => {
    if (!reply || !pendingBatchIds.value.length) return
    const epoch = studio.sessionEpoch
    const artifact = pendingArtifact
    const wsId = pendingWorkspace
    const ids = [...pendingBatchIds.value]
    const signal = studio.lastTurnCompleted
    const done = signal?.threadId === reply.threadId && signal.turnId === reply.id ? signal : null
    resetBatch()
    if (reply.status !== 'done' || (done?.workspaceId && done.workspaceId !== wsId)) {
      delete beforeContentByFile.value[artifact]
      if (artifactId.value !== artifact) return
      if (reply.status === 'cancelled') showNotice(tr("已中止本次修改"))
      else batchError.value = done?.error || tr("批注执行失败")
      return
    }
    const latestSnap = [...studio.projected.snapshots].reverse()
      .find(s => s.turnId === reply.id && s.threadId === reply.threadId && s.workspaceId === wsId)
    // An empty snapshotId cannot clear a prior link on the server. Keep
    // reopened annotations open instead of offering a rollback to an old edit.
    if (!latestSnap && studio.projected.anchors.some(a => a.artifactId === artifact && ids.includes(a.id) && a.snapshotId)) {
      if (artifactId.value === artifact) {
        showInlineDiff.value = true
        batchError.value = tr("本次修改没有新快照，批注仍保留为待处理，请核对文件")
      }
      return
    }
    const updates = await Promise.allSettled(
      ids.map(id => dispatchCommand('anchor.update', {
        id,
        status: 'resolved',
        ...(latestSnap?.id ? { snapshotId: latestSnap.id } : {}),
      })),
    )
    if (disposed || epoch !== studio.sessionEpoch || artifactId.value !== artifact) return
    if (updates.some(r => r.status === 'rejected')) {
      batchError.value = tr("批注执行失败")
      return
    }
    showInlineDiff.value = true
    showNotice(tr("已完成 {0} 处改动 · 原位红绿对比已展开", [ids.length]))
  })

  return {
    activePick,
    focusedAnchorId,
    applyingBatch,
    pendingBatchIds,
    batchError,
    notice,
    artifactId,
    fileAnchors,
    openAnchors,
    resolvedAnchors,
    beforeContent,
    showInlineDiff,
    running,
    createAnchorFromPick,
    applyOpenBatch,
    cancelRunning,
    acceptAnchor,
    acceptAllResolved,
    clearInlineDiff,
    reopenAnchor,
    deleteAnchor,
    findSnapshot,
    rollbackSnapshot,
  }
}
