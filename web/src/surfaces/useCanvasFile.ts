import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { t as tr } from '@/i18n'
import { dispatchCommand, isAbortError } from '@/kernel/protocol'
import { lastFileChange } from '@/kernel/workspaceEvents'
import { useCanvasDrafts } from '@/stores/canvasDrafts'
import { COMPACT_SPOKE_BREAKPOINT, useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import type { useCanvasDirectory } from './useCanvasDirectory'
import { queryFile, useFilePreview } from './useFilePreview'

interface OpenOptions {
  fromDirectory?: boolean
  refresh?: boolean
  workspaceId?: string
  ownerUserId?: number
  threadId?: string
  line?: number
  expectedVersion?: string
}

export function useCanvasFile(directory: ReturnType<typeof useCanvasDirectory>) {
  const studio = useStudioStore()
  const stage = useStageStore()
  const { drafts, pendingWrites, edit, saved: finishDraftSave } = useCanvasDrafts()
  const { currentDir, dirOpen, dirReadOnly, loadDir } = directory
  const preview = useFilePreview(() => studio.activeFilePath)
  const { showFile, content: fileContent, baseVersion, hasInlineContent, isReadOnlyExternal, serverReadOnly } = preview
  const fileWorkspaceId = ref('')
  const fileOwnerUserId = ref<number | undefined>(undefined)
  const fileThreadId = ref<string | undefined>(undefined)
  const targetLine = ref<number | null>(null)
  const positionWarning = ref('')
  const fileError = ref('')
  const loadingFile = ref(false)
  let fileVersion = 0
  const draftDirty = ref(false)
  const preferSource = ref(false)
  const aiUpdatedBadge = ref(false)
  let openFileAbortCtrl: AbortController | null = null
  let openFileSeq = 0
  let aiUpdatedTimer: ReturnType<typeof setTimeout> | null = null
  let eventRefreshTimer: ReturnType<typeof setTimeout> | null = null
  const isReadOnly = computed(() =>
    Boolean(isReadOnlyExternal.value || serverReadOnly.value || dirReadOnly.value || studio.isActiveCanvasReadOnly),
  )
  const fileKey = computed(() =>
    fileOwnerUserId.value
      ? JSON.stringify([fileOwnerUserId.value, fileWorkspaceId.value, studio.activeFilePath])
      : JSON.stringify([fileWorkspaceId.value, studio.activeFilePath]),
  )
  const saving = computed(() => pendingWrites.has(fileKey.value))
  const currentDraft = computed(() => hasInlineContent.value && !isReadOnly.value
    ? drafts.get(fileKey.value) : undefined)
  const draftConflict = computed(() => !!currentDraft.value && currentDraft.value.version !== baseVersion.value)

  function activeScopeOwnerUserId(): number | undefined {
    return studio.activeWorkspaceOwnerUserId ?? studio.activeOwnerUserId
  }

  function activeScopeThreadId(): string | undefined {
    const isThreadOnly = Boolean(
      studio.activeWorkspace?.threadOnlyShare ||
      (studio.activeThread?.shareSource === 'thread' && !studio.activeWorkspaceOwnerUserId),
    )
    return isThreadOnly && studio.activeThread?.id ? studio.activeThread.id : undefined
  }

  function updateDraft(text: string) {
    if (fileWorkspaceId.value && !isReadOnly.value) {
      edit(fileKey.value, text, fileContent.value, baseVersion.value)
    }
  }

  function acceptBaseVersion() {
    const draft = currentDraft.value
    if (draft) drafts.set(fileKey.value, { ...draft, version: baseVersion.value })
  }

  function cancelRead() {
    openFileAbortCtrl?.abort()
    openFileAbortCtrl = null
    openFileSeq++
  }

  const fromDirectory = ref(false)

  function clearFile() {
    fromDirectory.value = false
    cancelRead()
    fileVersion++
    fileWorkspaceId.value = ''
    fileOwnerUserId.value = undefined
    fileThreadId.value = undefined
    studio.activeFilePath = ''
    draftDirty.value = false
    positionWarning.value = ''
    loadingFile.value = false
    fileError.value = ''
    aiUpdatedBadge.value = false
    preferSource.value = false
    showFile({ kind: 'text' })
    if (eventRefreshTimer) clearTimeout(eventRefreshTimer)
    if (aiUpdatedTimer) clearTimeout(aiUpdatedTimer)
  }

  async function openFileInternal(path: string, options: OpenOptions = {}) {
    const { refresh, workspaceId, expectedVersion } = options
    const wsId = workspaceId || studio.activeWorkspace?.id
    const ownerUserId = options.ownerUserId ?? activeScopeOwnerUserId()
    const threadId = options.threadId ?? activeScopeThreadId()
    if (!wsId || !path) return
    if (refresh) cancelRead()
    else {
      clearFile()
      fromDirectory.value = !!options.fromDirectory
      loadingFile.value = true
    }
    const reqSeq = openFileSeq
    const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null
    openFileAbortCtrl = ctrl
    try {
      const res = await queryFile(wsId, path, ctrl?.signal, { ownerUserId, threadId })
      if (reqSeq !== openFileSeq || wsId !== studio.activeWorkspace?.id || ownerUserId !== activeScopeOwnerUserId()) return
      if (refresh && draftDirty.value) return
      if (res.kind === 'dir') {
        const dirPath = res.path === '.' ? '' : res.path || ''
        if (!dirPath.startsWith('/')) {
          await loadDir(dirPath)
          if (reqSeq !== openFileSeq) return
          dirOpen.value = true
        } else {
          fileError.value = tr("目标为目录：{0}", [dirPath])
        }
        return
      }
      const resolvedPath = res.path || path
      const changed = refresh && (res.kind === 'text' || res.kind === 'spreadsheet') && typeof res.content === 'string' && res.content !== fileContent.value
      studio.activeFilePath = resolvedPath
      fileWorkspaceId.value = wsId
      fileOwnerUserId.value = ownerUserId
      fileThreadId.value = threadId
      showFile(res)
      let line = options.line
      if (expectedVersion && expectedVersion !== res.version) {
        line = undefined
        positionWarning.value = tr('原文件已变化，请重新核对位置')
      }
      if (!hasInlineContent.value) preferSource.value = false
      if (!refresh) {
        dirOpen.value = fromDirectory.value && window.innerWidth > COMPACT_SPOKE_BREAKPOINT
        if (!saving.value && currentDraft.value?.text === fileContent.value) drafts.delete(fileKey.value)
        draftDirty.value = !!currentDraft.value
        preferSource.value = draftDirty.value
        targetLine.value = line && line > 0 ? line : null
        if (!resolvedPath.startsWith('/') && wsId === studio.activeWorkspace?.id && !threadId) {
          const slashIdx = resolvedPath.lastIndexOf('/')
          const parentDir = slashIdx > 0 ? resolvedPath.slice(0, slashIdx) : ''
          if (parentDir !== currentDir.value) void loadDir(parentDir).catch(() => {})
        }
      }
      if (changed) {
        aiUpdatedBadge.value = true
        if (aiUpdatedTimer) clearTimeout(aiUpdatedTimer)
        aiUpdatedTimer = setTimeout(() => {
          aiUpdatedBadge.value = false
          aiUpdatedTimer = null
        }, 2800)
      }
    } catch (e) {
      if (isAbortError(e) || reqSeq !== openFileSeq) return
      if (refresh) {
        studio.setError(e instanceof Error && e.message ? e.message : tr("无法加载文件"))
        return
      }
      fileError.value = tr("无法打开 {0}：{1}", [path, e instanceof Error && e.message ? e.message : tr("文件不存在或无权限")])
    } finally {
      if (reqSeq === openFileSeq) {
        loadingFile.value = false
      }
    }
  }

  async function handleDirectEdit(nextContent: string) {
    const wsId = fileWorkspaceId.value || studio.activeWorkspace?.id
    const ownerUserId = fileOwnerUserId.value ?? activeScopeOwnerUserId()
    if (!wsId || !studio.activeFilePath || isReadOnly.value) return
    if (saving.value || loadingFile.value || draftConflict.value || !hasInlineContent.value) return
    if (new TextEncoder().encode(nextContent).byteLength > 16 * 1024 * 1024) {
      studio.setError(tr('文本文件不能超过 16 MiB'))
      return
    }
    const key = fileKey.value
    const epoch = studio.sessionEpoch
    const previous = currentDraft.value ? currentDraft.value.version : baseVersion.value
    const version = fileVersion
    cancelRead()
    pendingWrites.add(key)
    try {
      const saved = await dispatchCommand<{ version: string }>('workspace.file.write', {
        workspaceId: wsId,
        path: studio.activeFilePath,
        content: nextContent,
        version: previous,
        ...(ownerUserId ? { ownerUserId } : {}),
      })
      if (epoch !== studio.sessionEpoch) return
      finishDraftSave(key, nextContent, previous, saved.version)
      // The user may have reopened this file while the write was in flight.
      if (fileVersion === version || (key === fileKey.value && baseVersion.value === previous)) {
        baseVersion.value = saved.version
        fileContent.value = nextContent
      }
    } catch (e) {
      if (epoch !== studio.sessionEpoch || key !== fileKey.value) return
      if ((e as { status?: number })?.status === 409) {
        // Preserve keystrokes made during the save, including an empty draft.
        if (!drafts.has(key)) drafts.set(key, { text: nextContent, version: previous })
        try {
          const disk = await queryFile(wsId, studio.activeFilePath, undefined, { ownerUserId, threadId: fileThreadId.value })
          if (epoch !== studio.sessionEpoch || fileVersion !== version || key !== fileKey.value) return
          if (typeof disk.content === 'string' && disk.version && !disk.readOnly) {
            showFile(disk)
            draftDirty.value = true
            preferSource.value = true
            return
          }
        } catch {
          // Keep the local draft on failed refresh as well.
        }
      }
      if (fileVersion === version) studio.setError(e instanceof Error && e.message ? e.message : tr("保存失败"))
    } finally {
      if (epoch === studio.sessionEpoch) pendingWrites.delete(key)
    }
  }

  watch([() => studio.activeWorkspace?.id, activeScopeOwnerUserId, () => studio.sessionEpoch], clearFile, { flush: 'sync' })

  watch(
    () => studio.fileOpenRequest,
    (req) => {
      if (!req?.path) return
      // Consume once. Re-entering the canvas must not replay an older link.
      studio.fileOpenRequest = null
      const reqScope = req as OpenOptions & { workspaceId?: string; path: string }
      const reqOwner = reqScope.ownerUserId
      if (req.workspaceId && !reqOwner && req.workspaceId !== studio.activeWorkspace?.id) {
        if (!studio.workspaceById[req.workspaceId]) {
          studio.activeFilePath = ''
          fileError.value = tr("工作区不存在")
          return
        }
        // Keep the directory, annotation queue and editing thread in the same workspace.
        void studio.selectWorkspace(req.workspaceId, { preserveSpoke: 'canvas' })
      }
      void openFileInternal(req.path, reqScope)
    },
    { immediate: true },
  )

  function scheduleSurfaceEventRefresh() {
    if (eventRefreshTimer) clearTimeout(eventRefreshTimer)
    eventRefreshTimer = setTimeout(() => {
      eventRefreshTimer = null
      if (stage.canvasLens !== 'files') return
      if (!activeScopeThreadId()) void loadDir(currentDir.value).catch(() => {})
      if (studio.activeFilePath && !loadingFile.value && !saving.value && !draftDirty.value) {
        void openFileInternal(studio.activeFilePath, {
          refresh: true,
          ownerUserId: fileOwnerUserId.value,
          threadId: fileThreadId.value,
        })
      }
    }, 180)
  }

  watch(
    () => studio.lastTurnCompleted?.seq,
    (seq) => {
      if (!seq || stage.canvasLens !== 'files') return
      const done = studio.lastTurnCompleted
      if (!done) return
      const wsId = fileWorkspaceId.value || studio.activeWorkspace?.id || ''
      if (done.workspaceId && wsId && done.workspaceId !== wsId) return
      if (!done.workspaceId && done.threadId && studio.activeThreadId && done.threadId !== studio.activeThreadId) return
      scheduleSurfaceEventRefresh()
    },
  )

  watch(
    () => lastFileChange(studio.activeRecentEvents ?? studio.projected.recentEvents, fileWorkspaceId.value || studio.activeWorkspace?.id),
    event => {
      if (event && stage.canvasLens === 'files') scheduleSurfaceEventRefresh()
    },
  )

  onMounted(() => {
    if (!loadingFile.value && studio.activeFilePath) void openFileInternal(studio.activeFilePath)
  })
  onBeforeUnmount(() => {
    fileVersion++
    cancelRead()
    if (aiUpdatedTimer) clearTimeout(aiUpdatedTimer)
    if (eventRefreshTimer) clearTimeout(eventRefreshTimer)
  })

  return {
    ...preview, isReadOnly, fileWorkspaceId, fileOwnerUserId, fileThreadId, targetLine, positionWarning, fileError, loadingFile, saving,
    preferSource, aiUpdatedBadge, draftDirty, currentDraft, draftConflict, updateDraft, acceptBaseVersion,
    fromDirectory, openFileInternal, handleDirectEdit, clearFile, fileGeneration: () => fileVersion,
  }
}
