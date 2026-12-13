import { t as tr } from '@/i18n'
import { computed, ref, type Ref } from 'vue'
import type { ProjectedState } from '@/kernel/projector'
import { dispatchCommand } from '@/kernel/protocol'
import type { CanvasLens, ThreadView, WorkspaceView } from '@/kernel/types'
import { loadUserPrefs, saveUserPrefs } from '@/utils/userPrefs'
import type { FileOpenRequest } from './uiStore'

export interface WorkspaceModuleDeps {
  sessionEpoch: Ref<number>
  projected: ProjectedState
  prefUsername: () => string
  isThreadUnreviewed: (t: Pick<ThreadView, 'id' | 'archived' | 'running' | 'lastCompletedSeq' | 'reviewedSeq'>) => boolean
  selectThread: (threadId: string, opts?: { persist?: boolean }) => Promise<void>
  activeThreadId: Ref<string>
  activeFilePath: Ref<string>
  fileOpenRequest: Ref<FileOpenRequest | null>
  openCanvas: (lens: CanvasLens) => void
  setError: (msg: string) => void
  clearError: () => void
}

const SCRATCH_WORKSPACE_NAME = '临时'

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

export function createWorkspaceModule(deps: WorkspaceModuleDeps) {
  const { projected } = deps

  const activeWorkspaceId = ref('')
  const railFilterWorkspaceId = ref('')

  const activeWorkspaces = computed(() =>
    projected.workspaces.filter((w) => !w.archived),
  )

  const archivedWorkspaces = computed(() =>
    projected.workspaces.filter((w) => Boolean(w.archived)),
  )

  const activeWorkspace = computed(() =>
    projected.workspaces.find((w) => w.id === activeWorkspaceId.value) ||
    activeWorkspaces.value[0] ||
    projected.workspaces[0] ||
    null,
  )

  const workspaceById = computed(() => {
    const map: Record<string, WorkspaceView> = {}
    for (const w of projected.workspaces) map[w.id] = w
    return map
  })

  const workspaceThreadStats = computed(() => {
    const total: Record<string, number> = {}
    const running: Record<string, number> = {}
    const unreviewed: Record<string, number> = {}
    for (let i = 0; i < projected.threads.length; i++) {
      const t = projected.threads[i]
      if (t.archived) continue
      const wid = t.workspaceId || 'ws-default'
      total[wid] = (total[wid] || 0) + 1
      if (t.running) {
        running[wid] = (running[wid] || 0) + 1
      } else if (deps.isThreadUnreviewed(t)) {
        unreviewed[wid] = (unreviewed[wid] || 0) + 1
      }
    }
    return { total, running, unreviewed }
  })

  const threadCountByWorkspace = computed(() => workspaceThreadStats.value.total)
  const runningCountByWorkspace = computed(() => workspaceThreadStats.value.running)
  const unreviewedCountByWorkspace = computed(() => workspaceThreadStats.value.unreviewed)

  async function selectWorkspace(wsId: string) {
    if (!wsId) return
    activeWorkspaceId.value = wsId
    saveUserPrefs(deps.prefUsername(), { activeWorkspaceId: wsId })
    const prefs = loadUserPrefs(deps.prefUsername())
    const remembered = prefs.activeThreadByWorkspace?.[wsId]
    const candidates = projected.threads
      .filter((t) => !t.archived && (!t.workspaceId || t.workspaceId === wsId))
      .sort((a, b) => {
        if (a.pinned !== b.pinned) return a.pinned ? -1 : 1
        return parseTsMs(b.updatedAt) - parseTsMs(a.updatedAt)
      })
    const target = (remembered && candidates.find((t) => t.id === remembered)) || candidates[0] || null
    if (target) {
      await deps.selectThread(target.id).catch(() => {})
    } else {
      deps.activeThreadId.value = ''
    }
  }

  async function setRailFilterWorkspace(wsId: string) {
    railFilterWorkspaceId.value = wsId
    saveUserPrefs(deps.prefUsername(), { railFilterWorkspaceId: wsId })
    if (wsId) {
      await selectWorkspace(wsId)
    }
  }

  async function setWorkspaceArchived(id: string, archived: boolean) {
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    try {
      await dispatchCommand('workspace.update', { id, archived })
      if (epoch !== deps.sessionEpoch.value) return
      const localWs = projected.workspaces.find((w) => w.id === id)
      if (localWs) localWs.archived = archived
      if (archived && activeWorkspace.value?.id === id) {
        const next = projected.workspaces.find((w) => w.id !== id && !w.archived)
        if (next) void selectWorkspace(next.id)
      }
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return
      const msg = e instanceof Error ? e.message : ''
      deps.setError(msg || (archived ? tr("归档项目失败") : tr("恢复项目失败")))
    }
  }

  async function batchArchiveWorkspaces(ids: string[], archived: boolean) {
    if (!ids.length) return
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    try {
      await dispatchCommand('workspace.archive_batch', { ids, archived })
      if (epoch !== deps.sessionEpoch.value) return
      const idSet = new Set(ids)
      for (const w of projected.workspaces) {
        if (idSet.has(w.id)) w.archived = archived
      }
      if (archived && activeWorkspace.value && idSet.has(activeWorkspace.value.id)) {
        const next = projected.workspaces.find((w) => !w.archived && !idSet.has(w.id))
        if (next) void selectWorkspace(next.id)
      }
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return
      const msg = e instanceof Error ? e.message : ''
      deps.setError(msg || (archived ? tr("批量归档失败") : tr("批量恢复失败")))
    }
  }

  async function renameWorkspace(id: string, name: string) {
    const trimmed = name.trim()
    if (!id || !trimmed) return
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    try {
      await dispatchCommand('workspace.update', { id, name: trimmed })
      if (epoch !== deps.sessionEpoch.value) return
      const localWs = projected.workspaces.find((w) => w.id === id)
      if (localWs) localWs.name = trimmed
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return
      const msg = e instanceof Error ? e.message : ''
      deps.setError(msg || tr("重命名项目失败"))
    }
  }

  async function deleteWorkspace(id: string) {
    if (projected.workspaces.length <= 1) return
    deps.clearError()
    const epoch = deps.sessionEpoch.value
    try {
      await dispatchCommand('workspace.delete', { id })
      if (epoch !== deps.sessionEpoch.value) return
      if (activeWorkspaceId.value === id) {
        const next =
          projected.workspaces.find((w) => w.id !== id && !w.archived) ||
          projected.workspaces.find((w) => w.id !== id)
        if (next) void selectWorkspace(next.id)
      }
    } catch (e: unknown) {
      if (epoch !== deps.sessionEpoch.value) return
      const msg = e instanceof Error ? e.message : ''
      deps.setError(msg || tr("移除项目失败"))
    }
  }

  function findScratchWorkspace() {
    return (
      projected.workspaces.find((w) => !w.archived && w.name.trim() === SCRATCH_WORKSPACE_NAME) ||
      projected.workspaces.find((w) => w.name.trim() === SCRATCH_WORKSPACE_NAME) ||
      null
    )
  }

  async function ensureScratchWorkspace(): Promise<string> {
    const existing = findScratchWorkspace()
    if (existing && !existing.archived) return existing.id
    const epoch = deps.sessionEpoch.value
    try {
      const res = await dispatchCommand<{ id?: string; name?: string; path?: string }>('workspace.register', {
        name: SCRATCH_WORKSPACE_NAME,
        createNew: true,
      })
      if (epoch !== deps.sessionEpoch.value) return ''
      if (res?.id) {
        if (!projected.workspaces.some((w) => w.id === res.id)) {
          projected.workspaces.push({
            id: res.id,
            name: res.name || SCRATCH_WORKSPACE_NAME,
            path: res.path || '',
            archived: false,
            createdAt: new Date().toISOString(),
          })
        } else {
          const local = projected.workspaces.find((w) => w.id === res.id)
          if (local) local.archived = false
        }
        return res.id
      }
    } catch {
      if (epoch !== deps.sessionEpoch.value) return ''
      // Fallback gracefully if register fails
    }
    return existing?.id || activeWorkspace.value?.id || 'ws-default'
  }

  function normalizeWorkspaceFileTarget(rawPath: string): { targetPath: string; targetWsId: string } {
    const cleaned = (rawPath || '').trim()
    let targetPath = cleaned
    let targetWsId = activeWorkspace.value?.id || ''

    if (cleaned.startsWith('/')) {
      // Nested workspaces can share a prefix. Use the most specific root
      // for both the canvas and standalone links, preferring the current ID on ties.
      let best = ''
      for (const ws of projected.workspaces) {
        const root = ws.path?.replace(/\/+$/, '')
        if (!root || (cleaned !== root && !cleaned.startsWith(root + '/'))) continue
        if (root.length > best.length || (root === best && ws.id === activeWorkspace.value?.id)) {
          best = root
          targetWsId = ws.id
        }
      }
      if (best) targetPath = cleaned.slice(best.length).replace(/^\/+/, '') || '.'
    } else {
      targetPath = cleaned.replace(/^\.\//, '')
    }
    return { targetPath, targetWsId }
  }

  function openFile(rawPath: string, line?: number) {
    const cleaned = (rawPath || '').trim()
    if (!cleaned) return
    const { targetPath, targetWsId } = normalizeWorkspaceFileTarget(cleaned)
    deps.fileOpenRequest.value = {
      path: targetPath,
      line: line && line > 0 ? line : undefined,
      workspaceId: targetWsId || undefined,
      nonce: Date.now() + Math.random(),
    }
    deps.activeFilePath.value = targetPath
    deps.openCanvas('files')
  }

  function openFileInNewTab(rawPath: string, line?: number) {
    const cleaned = (rawPath || '').trim()
    if (!cleaned) return
    const { targetPath, targetWsId } = normalizeWorkspaceFileTarget(cleaned)
    const params = new URLSearchParams({ view: 'file', path: targetPath })
    if (targetWsId) params.set('workspaceId', targetWsId)
    if (line && line > 0) params.set('line', String(line))
    window.open(`${window.location.origin}/?${params.toString()}`, '_blank')
  }

  function resetWorkspaces() {
    activeWorkspaceId.value = ''
    railFilterWorkspaceId.value = ''
  }

  return {
    activeWorkspaceId,
    railFilterWorkspaceId,
    activeWorkspaces,
    archivedWorkspaces,
    activeWorkspace,
    workspaceById,
    threadCountByWorkspace,
    runningCountByWorkspace,
    unreviewedCountByWorkspace,
    selectWorkspace,
    setRailFilterWorkspace,
    setWorkspaceArchived,
    batchArchiveWorkspaces,
    renameWorkspace,
    deleteWorkspace,
    ensureScratchWorkspace,
    openFile,
    openFileInNewTab,
    resetWorkspaces,
  }
}
