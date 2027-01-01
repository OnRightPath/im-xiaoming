import { t as tr } from '@/i18n'
import { computed, getCurrentScope, onScopeDispose, ref, watch } from 'vue'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import type { Agent, AnchorView, SnapshotView } from '@/kernel/types'
import { useAuthStore } from '@/stores/auth'
import { fileArtifactId } from '@/stores/fileAnnotations'
import { useStudioStore } from '@/stores/studio'
import { extractErrorMessage } from '@/utils/errorMessage'
import { parsePointTarget, type PointIntent, type PointPick } from './types'

// Git returns a zero-context diff scoped to exactly one file. Require
// evidence for each text selection, even when several share the same line.
function changedAnchors(anchors: AnchorView[], diff: string): string[] {
  if (!diff) return []
  const removed = new Map<number, string>()
  const added: string[] = []
  let line = 0
  for (const row of diff.split('\n')) {
    const hunk = /^@@ -(\d+)/.exec(row)
    if (hunk) line = Number(hunk[1])
    else if (line && row.startsWith('-')) removed.set(line++, row.slice(1))
    else if (line && row.startsWith('+')) added.push(row.slice(1))
  }
  const oldText = [...removed.values()].join('\n')
  const newText = added.join('\n')
  return anchors.filter(a => {
    const target = parsePointTarget(a)
    if (target && target.kind !== 'text') return anchors.length === 1 && (!!removed.size || diff.includes('Binary files '))
    const quote = (target?.quote || a.quote || '').trim()
    const start = target?.line || a.line
    if (!quote || newText.includes(quote)) return false
    if (!start) return oldText.includes(quote)
    const lines = quote.split('\n')
    return lines.some((text, i) => text.trim() && removed.get(start + i)?.includes(text.trim()))
  }).map(a => a.id)
}

/**
 * Shared pointing queue, before/after inline diff capture,
 * and green-check acceptance lifecycle for V4 Canvas Surfaces.
 */
export function usePointing(
  activeFilePath: () => string,
  currentContent: () => string,
) {
  const auth = useAuthStore()
  const studio = useStudioStore()
  const activePick = ref<PointPick | null>(null)
  const focusedAnchorId = ref('')
  const applyingBatch = ref(false)
  const pendingBatchIds = ref<string[]>([])
  const pendingThreadId = ref('')
  const pendingUserId = ref('')
  let pendingWorkspace = ''
  let pendingArtifact = ''
  let pendingPath = ''
  let submitted: AnchorView[] = []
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
  const ownerUserId = computed(() => studio.activeWorkspaceOwnerUserId ?? studio.activeOwnerUserId)
  const isReadOnly = computed(() => Boolean(studio.isActiveCanvasReadOnly))
  const artifactWorkspaceId = computed(() => workspaceId.value || 'ws-default')
  const activeArtifacts = computed(() => studio.activeArtifacts ?? studio.projected.artifacts)
  const activeAnchors = computed(() => studio.activeAnchors ?? studio.projected.anchors)
  const activeSnapshots = computed(() => studio.activeSnapshots ?? studio.projected.snapshots)
  const artifactId = computed(() => {
    const p = activeFilePath()
    return p ? fileArtifactId({ artifacts: activeArtifacts.value }, artifactWorkspaceId.value, p) : ''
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
    for (const a of activeAnchors.value) {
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
    pendingArtifact = pendingPath = ''
    submitted = []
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
    const owner = ownerUserId.value
    const id = fileArtifactId({ artifacts: activeArtifacts.value }, wsId, filePath)
    if (!activeArtifacts.value.some((a) => a.id === id)) {
      await dispatchCommand('artifact.upsert', {
        id,
        workspaceId: wsId,
        kind: 'file',
        title: filePath,
        sourcePath: filePath,
        ...(owner ? { ownerUserId: owner } : {}),
      })
    }
    return id
  }

  async function createAnchorFromPick(pick: PointPick, intent: PointIntent, note: string) {
    if (isReadOnly.value) return null
    const filePath = pick.target.file || activeFilePath()
    if (!filePath || filePath !== activeFilePath()) return null
    batchError.value = ''
    const epoch = studio.sessionEpoch
    const owner = ownerUserId.value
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
      ...(owner ? { ownerUserId: owner } : {}),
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

  function isIsolatedAgent(ag: Agent): boolean {
    return ag.backend === 'isolated' || ag.id.startsWith('isolated-') || Boolean(ag.sandboxId)
  }

  function isCallableSharedAgent(ag: Agent): boolean {
    if (ag.enabled === false || isIsolatedAgent(ag)) return false
    const user = auth.user
    if (ag.adminOnly && user && user.role !== 'admin') return false
    const allowed = user?.allowedAgents
    if (
      user &&
      user.role !== 'admin' &&
      Array.isArray(allowed) &&
      allowed.length > 0 &&
      !allowed.includes('*') &&
      !allowed.includes(ag.id)
    ) {
      return false
    }
    return true
  }

  function pickSharedAgentId(): string {
    const preferred = studio.activeThread?.agentId || ''
    if (studio.agents.length > 0) {
      const callable = studio.agents.filter(isCallableSharedAgent)
      if (preferred && callable.some((a) => a.id === preferred)) return preferred
      return callable[0]?.id || ''
    }
    return preferred && !preferred.startsWith('isolated-') ? preferred : ''
  }

  async function applyOpenBatch(subset?: AnchorView[]) {
    if (isReadOnly.value) return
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
        const wsId = studio.activeWorkspaceKey || studio.activeWorkspace?.id || 'ws-default'
        const defaultAgent = (ownerUserId.value ? pickSharedAgentId() : '') || studio.agents[0]?.id || 'codex'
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
      pendingPath = filePath
      submitted = targets.map(a => ({ ...a }))
      pendingBatchIds.value = targets.map((a) => a.id)
      pendingThreadId.value = studio.activeThreadId
      const rawPrompt = formatAnchorPrompt(filePath, targets)
      let prompt = rawPrompt
      if (studio.isActiveThreadShared) {
        const mentionAgentId = pickSharedAgentId()
        if (!mentionAgentId) {
          throw new Error(tr("提交批注失败"))
        }
        prompt = `@${mentionAgentId} ${rawPrompt}`
      }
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
    if (!threadId || isReadOnly.value) return
    const targetArtifact = pendingArtifact || artifactId.value
    const owner = ownerUserId.value
    await dispatchCommand('thread.cancel', { threadId, ...(owner ? { ownerUserId: owner } : {}) })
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
    if (isReadOnly.value) return
    const artifact = artifactId.value
    const owner = ownerUserId.value
    await dispatchCommand('anchor.update', { id, status: 'accepted', ...(owner ? { ownerUserId: owner } : {}) })
    if (artifactId.value !== artifact) return
    if (focusedAnchorId.value === id) focusedAnchorId.value = ''
    if (!resolvedAnchors.value.some(a => a.id !== id)) {
      clearInlineDiff()
    }
  }

  async function acceptAllResolved() {
    if (isReadOnly.value) return
    const artifact = artifactId.value
    const owner = ownerUserId.value
    const list = [...resolvedAnchors.value]
    if (!list.length) return
    await Promise.all(list.map((a) => dispatchCommand('anchor.update', { id: a.id, status: 'accepted', ...(owner ? { ownerUserId: owner } : {}) })))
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
    if (isReadOnly.value) return
    const owner = ownerUserId.value
    await dispatchCommand('anchor.update', {
      id,
      status: 'open',
      ...(extraNote ? { note: extraNote } : {}),
      ...(owner ? { ownerUserId: owner } : {}),
    })
  }

  async function deleteAnchor(id: string) {
    if (isReadOnly.value) return
    const owner = ownerUserId.value
    await dispatchCommand('anchor.delete', { id, ...(owner ? { ownerUserId: owner } : {}) })
    if (focusedAnchorId.value === id) focusedAnchorId.value = ''
  }

  function findSnapshot(snapshotId?: string): SnapshotView | undefined {
    if (!snapshotId) return undefined
    return activeSnapshots.value.find((s) => s.id === snapshotId)
  }

  async function fileDiff(snap: SnapshotView, path: string) {
    const query = new URLSearchParams({ workspaceId: snap.workspaceId, from: snap.beforeOid, to: snap.afterOid, path })
    if (ownerUserId.value) query.set('ownerUserId', String(ownerUserId.value))
    if (snap.threadId) query.set('threadId', snap.threadId)
    const preview = await apiGet<{ files: string[], diff: string }>('/api/query/git/diff?' + query)
    return preview.files?.includes(path) ? preview.diff : ''
  }

  const rollbackCandidate = computed(() => {
    const snap = [...activeSnapshots.value].reverse().find(s => s.workspaceId === workspaceId.value)
    if (!snap?.beforeOid || snap.beforeOid === snap.afterOid || !snap.changedFiles?.includes(activeFilePath())) return
    if (resolvedAnchors.value.some(a => a.snapshotId === snap.id)) return snap
  })
  const rollbackId = ref('')
  watch([rollbackCandidate, activeFilePath, ownerUserId], async ([snap, path], _, cleanup) => {
    rollbackId.value = ''
    if (!snap || isReadOnly.value) return
    let valid = true
    cleanup(() => { valid = false })
    try {
      if (await fileDiff(snap, path) && valid) rollbackId.value = snap.id
    } catch {
      if (valid) batchError.value = tr('快照不可用，无法撤回')
    }
  }, { immediate: true, flush: 'sync' })

  async function rollbackSnapshot(snapshotId?: string) {
    if (running.value || isReadOnly.value) return false
    const wsId = workspaceId.value
    const owner = ownerUserId.value
    const artifact = artifactId.value
    const epoch = studio.sessionEpoch
    const resolved = [...resolvedAnchors.value]
    const snap = rollbackCandidate.value
    const linked = resolved.filter(a => a.snapshotId === snap?.id)
    if (!wsId || !snap || rollbackId.value !== snap.id || (snapshotId && snapshotId !== snap.id)) {
      batchError.value = tr("未找到可撤回的快照")
      return false
    }
    const path = activeFilePath()
    if (!window.confirm(tr('仅撤回这个文件在本轮的全部改动？') + '\n' + path)) return false
    batchError.value = ''
    restoring.value = true
    try {
      await dispatchCommand('workspace.snapshot.restore', {
        workspaceId: snap.workspaceId,
        snapshotId: snap.id,
        targetOid: snap.beforeOid,
        files: [path],
        ...(owner ? { ownerUserId: owner } : {}),
      })
      if (epoch !== studio.sessionEpoch) return false
      const results = await Promise.allSettled(linked.map(a => dispatchCommand('anchor.update', { id: a.id, status: 'open', ...(owner ? { ownerUserId: owner } : {}) })))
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
    const list = ownerUserId.value
      ? (studio.sharedState?.turnsByThread[pendingThreadId.value] || (pendingThreadId.value === studio.activeThreadId ? studio.activeTurns : []))
      : (studio.projected.turnsByThread[pendingThreadId.value] || [])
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
    const owner = ownerUserId.value
    const artifact = pendingArtifact
    const wsId = pendingWorkspace
    const targets = submitted
    const path = pendingPath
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
    const latestSnap = [...activeSnapshots.value].reverse()
      .find(s => s.turnId === reply.id && s.threadId === reply.threadId && s.workspaceId === wsId)
    if (!latestSnap?.beforeOid || !latestSnap.afterOid || latestSnap.beforeOid === latestSnap.afterOid ||
        !latestSnap.changedFiles?.includes(path)) {
      delete beforeContentByFile.value[artifact]
      if (artifactId.value === artifact) {
        showInlineDiff.value = false
        batchError.value = tr('目标文件没有新快照或改动，批注仍待处理')
      }
      return
    }
    applyingBatch.value = true
    const diff = await fileDiff(latestSnap, path).catch(() => '')
    if (disposed || epoch !== studio.sessionEpoch) return
    applyingBatch.value = false
    if (artifactId.value !== artifact || owner !== ownerUserId.value) return
    const ids = changedAnchors(targets, diff).filter(id => {
      const sent = targets.find(a => a.id === id)
      return openAnchors.value.some(a => a.id === id && a.updatedAt === sent?.updatedAt && a.note === sent.note)
    })
    showInlineDiff.value = Boolean(diff)
    if (!ids.length) {
      batchError.value = tr('未能核实批注位置的改动，批注仍待处理')
      return
    }
    const updates = await Promise.allSettled(
      ids.map(id => dispatchCommand('anchor.update', {
        id,
        status: 'resolved',
        snapshotId: latestSnap.id,
        ...(owner ? { ownerUserId: owner } : {}),
      })),
    )
    if (disposed || epoch !== studio.sessionEpoch || artifactId.value !== artifact) return
    if (updates.some(r => r.status === 'rejected')) {
      batchError.value = tr("批注执行失败")
      return
    }
    showInlineDiff.value = true
    showNotice(tr('检测到 {0} 处相关改动，请核对后验收', [ids.length]))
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
    rollbackId,
  }
}
