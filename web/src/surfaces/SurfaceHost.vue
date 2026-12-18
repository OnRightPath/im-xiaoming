<script setup lang="ts">
import { lastFileChange } from '@/kernel/workspaceEvents'
import { t as tr } from '@/i18n'
import { usePreviewRecovery } from '@/surfaces/usePreviewRecovery'
import { computed, defineAsyncComponent, onBeforeUnmount, onErrorCaptured, onMounted, ref, watch } from 'vue'
import {
  Activity,
  ArrowLeft,
  ArrowUpRight,
  Check,
  Crosshair,
  ChevronDown,
  Download,
  FilePlus2,
  FileText,
  Folder,
  FolderOpen,
  FolderPlus,
  GitCompare,
  Loader2,
  Plus,
  RefreshCw,
  RotateCcw,
  Send,
  TerminalSquare,
  Trash2,
  Upload,
  X,
} from 'lucide-vue-next'
import UploadProgressBar from '@/components/UploadProgressBar.vue'
import { apiGet, apiPostForm, dispatchCommand, isAbortError, type UploadProgress } from '@/kernel/protocol'
import { PartialUploadError } from '@/kernel/upload'
import type { FileNode } from '@/kernel/types'
import ExecutionDock from '@/pointing/ExecutionDock.vue'
import SymbolActionBar from '@/pointing/SymbolActionBar.vue'
import { describeAnchorTarget, type PointIntent, type PointPick } from '@/pointing/types'
import { usePointing } from '@/pointing/usePointing'
import { useScratchStore } from '@/stores/scratchStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { handleEnterKey } from '@/utils/imeGuard'
import { registerCommand } from '@/shortcuts/registry'
import { runLocalShortcut } from '@/shortcuts/registry'
import { fileDownloadUrl } from '@/utils/fileRenderers'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'
import CanvasMore from './CanvasMore.vue'
import { deleteDirectTextTarget } from './directDelete'
const ArchiveSurface = defineAsyncComponent(() => import('./ArchiveSurface.vue'))
const PatchSurface = defineAsyncComponent(() => import('./PatchSurface.vue'))
const DiffSurface = defineAsyncComponent(() => import('./DiffSurface.vue'))
const DocSurface = defineAsyncComponent(() => import('./DocSurface.vue'))
const DocxSurface = defineAsyncComponent(() => import('./DocxSurface.vue'))
const MediaSurface = defineAsyncComponent(() => import('./MediaSurface.vue'))
const MonitorSurface = defineAsyncComponent(() => import('./MonitorSurface.vue'))
const SpreadsheetSurface = defineAsyncComponent(() => import('./SpreadsheetSurface.vue'))
const TerminalSurface = defineAsyncComponent(() => import('./TerminalSurface.vue'))
const WebSurface = defineAsyncComponent(() => import('./WebSurface.vue'))

const studio = useStudioStore()
const patchTurn = computed(() => studio.activePatchId
  ? studio.activeTurns.find(turn => turn.patch?.id === studio.activePatchId)
  : undefined)
const stage = useStageStore()
const scratch = useScratchStore()

const currentDir = ref('')
const entries = ref<FileNode[]>([])
const dirOpen = ref(!studio.activeFilePath)
const drawerMenuOpen = ref(false)
const drawerMenuAnchorEl = ref<HTMLElement | null>(null)
const fileContent = ref('')
const hasInlineContent = ref(false)
const fileKind = ref<'text' | 'docx' | 'office' | 'spreadsheet' | 'archive' | 'image' | 'pdf' | 'audio' | 'video' | 'binary'>('text')
const fileRawUrl = ref('')
const filePreviewUrl = ref('')
const fileFormat = ref('')
const fileSize = ref(0)
const docxDoc = ref<any>(null)
const archiveListing = ref<any>(null)
const fileWorkspaceId = ref('')
const targetLine = ref<number | null>(null)
const fileError = ref('')
const { canReload, reloadPage } = usePreviewRecovery(fileError)
const loadingFile = ref(false)
const saving = ref(false)
const creating = ref(false)
let workspaceVersion = 0
let fileVersion = 0
let baseVersion: string | undefined
const draftDirty = ref(false)
let saveVersion = 0
const preferSource = ref(false)
const aiUpdatedBadge = ref(false)
const createMode = ref<null | 'file' | 'dir'>(null)
const newPath = ref('')
const dragOver = ref(false)
const uploadInputEl = ref<HTMLInputElement | null>(null)
const uploading = ref(false)
const uploadWarning = ref('')
const uploadProgress = ref<UploadProgress | null>(null)
const uploadingMeta = ref({ count: 0, firstName: '' })
let uploadAbortCtrl: AbortController | null = null
let loadDirAbortCtrl: AbortController | null = null
let loadDirSeq = 0
let openFileAbortCtrl: AbortController | null = null
let openFileSeq = 0
let aiUpdatedTimer: ReturnType<typeof setTimeout> | null = null
let eventRefreshTimer: ReturnType<typeof setTimeout> | null = null
const reopenNote = ref('')

onErrorCaptured((err) => {
  const msg = err instanceof Error ? err.message : String(err || tr("未知渲染错误"))
  fileError.value = tr("预览组件异常：{0}", [msg])
  return false
})

const isWebArtifact = computed(() => /\.(html|htm|svg)$/i.test(studio.activeFilePath))
const isTextSpreadsheet = computed(
  () => fileKind.value === 'spreadsheet' && hasInlineContent.value && /\.(csv|tsv)$/i.test(studio.activeFilePath),
)
const isReadOnlyExternal = computed(() => studio.activeFilePath.startsWith('/'))
const activeFileName = computed(() => {
  if (!studio.activeFilePath) return ''
  const parts = studio.activeFilePath.split('/').filter(Boolean)
  return parts[parts.length - 1] || studio.activeFilePath
})
const quickFiles = computed(() => entries.value.filter((e) => !e.isDir).slice(0, 4))
const fileDownloadHref = (path: string) => fileDownloadUrl(studio.activeWorkspace?.id || '', path)

const pointing = usePointing(
  () => studio.activeFilePath,
  () => fileContent.value,
)

const webPreview = ref<{ reloadPreview(): void } | null>(null)
const inspect = ref(false)
const before = ref(false)
const showingWeb = computed(() => stage.canvasLens === 'files' && fileKind.value === 'text' && isWebArtifact.value && !preferSource.value)
watch([showingWeb, () => studio.activeFilePath], () => {
  inspect.value = false
  before.value = false
})
watch(pointing.beforeContent, content => {
  if (content === null) before.value = false
})
function compareWeb() {
  inspect.value = false
  before.value = !before.value
}

const focusedAnchor = computed(
  () => pointing.fileAnchors.value.find((a) => a.id === pointing.focusedAnchorId.value) || null,
)

async function loadDir(dir = currentDir.value) {
  const wsId = studio.activeWorkspace?.id
  loadDirAbortCtrl?.abort()
  const reqSeq = ++loadDirSeq
  if (!wsId) {
    loadDirAbortCtrl = null
    currentDir.value = ''
    entries.value = []
    return
  }
  const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null
  loadDirAbortCtrl = ctrl
  try {
    const res = await apiGet<{ entries: FileNode[] }>(
      `/api/query/files?workspaceId=${encodeURIComponent(wsId)}&path=${encodeURIComponent(dir)}`,
      ctrl ? { signal: ctrl.signal } : undefined,
    )
    if (reqSeq !== loadDirSeq || studio.activeWorkspace?.id !== wsId) return
    currentDir.value = dir
    entries.value = res.entries || []
  } catch (e: unknown) {
    if (isAbortError(e) || reqSeq !== loadDirSeq) return
    throw e
  } finally {
    if (loadDirAbortCtrl === ctrl) loadDirAbortCtrl = null
  }
}

async function openFileInternal(path: string, isAutoRefresh = false, line?: number, explicitWsId?: string) {
  const wsId = explicitWsId || studio.activeWorkspace?.id
  if (!wsId || !path) return
  openFileAbortCtrl?.abort()
  const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null
  openFileAbortCtrl = ctrl
  const reqSeq = ++openFileSeq
  if (!isAutoRefresh) {
    fileVersion++
    draftDirty.value = false
    saving.value = false
    pointing.activePick.value = null
    studio.activeFilePath = ''
    fileWorkspaceId.value = ''
    aiUpdatedBadge.value = false
    loadingFile.value = true
    fileError.value = ''
  }
  try {
    const res = await apiGet<any>(
      `/api/query/file?workspaceId=${encodeURIComponent(wsId)}&path=${encodeURIComponent(path)}`,
      ctrl ? { signal: ctrl.signal } : undefined,
    )
    if (reqSeq !== openFileSeq || wsId !== studio.activeWorkspace?.id) return
    if (isAutoRefresh && draftDirty.value) return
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
    const changed = isAutoRefresh && (res.kind === 'text' || res.kind === 'spreadsheet') && typeof res.content === 'string' && res.content !== fileContent.value
    studio.activeFilePath = resolvedPath
    fileWorkspaceId.value = wsId
    baseVersion = res.version
    fileKind.value = res.kind || 'text'
    fileRawUrl.value = res.rawUrl || ''
    filePreviewUrl.value = res.previewUrl || ''
    fileFormat.value = res.format || ''
    fileSize.value = Number(res.size || 0)
    archiveListing.value = res.archive || null
    const inlineContent = typeof res.content === 'string'
    if (res.kind === 'docx') {
      docxDoc.value = res.document || null
      fileContent.value = ''
      hasInlineContent.value = false
    } else if (res.kind === 'text') {
      docxDoc.value = null
      fileContent.value = inlineContent ? res.content : ''
      hasInlineContent.value = inlineContent
    } else if (res.kind === 'spreadsheet') {
      docxDoc.value = null
      fileContent.value = inlineContent ? res.content : ''
      hasInlineContent.value = inlineContent
      if (!inlineContent) preferSource.value = false
    } else {
      docxDoc.value = null
      fileContent.value = ''
      hasInlineContent.value = false
    }
    if (!isAutoRefresh) {
      dirOpen.value = false
      preferSource.value = false
      targetLine.value = line && line > 0 ? line : null
      if (!resolvedPath.startsWith('/') && wsId === studio.activeWorkspace?.id) {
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
  } catch (e: any) {
    if (isAbortError(e) || reqSeq !== openFileSeq) return
    if (isAutoRefresh) {
      studio.setError(e?.message || tr("无法加载文件"))
      return
    }
    fileError.value = tr("无法打开 {0}：{1}", [path, e?.message || tr("文件不存在或无权限")])
  } finally {
    if (reqSeq === openFileSeq) {
      loadingFile.value = false
    }
  }
}

async function handleDirectEdit(nextContent: string) {
  const wsId = fileWorkspaceId.value || studio.activeWorkspace?.id
  if (!wsId || !studio.activeFilePath || isReadOnlyExternal.value) return
  if (saving.value || loadingFile.value || !hasInlineContent.value) return
  const version = fileVersion
  const save = ++saveVersion
  // A refresh started before this write has an obsolete copy of the file.
  openFileAbortCtrl?.abort()
  openFileSeq++
  saving.value = true
  try {
    const saved = await dispatchCommand<{ version: string }>('workspace.file.write', {
      workspaceId: wsId,
      path: studio.activeFilePath,
      content: nextContent,
      version: baseVersion,
    })
    if (fileVersion === version) {
      baseVersion = saved.version
      fileContent.value = nextContent
    }
  } catch (e: any) {
    if (fileVersion === version) studio.setError(e?.message || tr("保存失败"))
  } finally {
    if (saveVersion === save) saving.value = false
  }
}

async function handleDirectDelete() {
  const pick = pointing.activePick.value
  if (!pick || pick.target.kind !== 'text' || isReadOnlyExternal.value) return
  const next = deleteDirectTextTarget(fileContent.value, pick.target)
  if (next === null) return
  pointing.activePick.value = null
  await handleDirectEdit(next)
}

async function handlePickCommit(payload: { intent: PointIntent; note: string; applyNow?: boolean }) {
  const pick = pointing.activePick.value
  if (!pick) return
  const created = await pointing.createAnchorFromPick(pick, payload.intent, payload.note)
  if (payload.applyNow && created) {
    await pointing.applyOpenBatch([created])
  }
}

function handleSendWhiteboard() {
  const pick = pointing.activePick.value
  if (!pick || pick.target.kind !== 'text') return
  const quote = pick.target.quote
  const ctx = pick.surroundingContext
  pointing.activePick.value = null
  studio.openWhiteboardExplain(quote, ctx)
}

async function handleSaveScratch() {
  const pick = pointing.activePick.value
  if (!pick) return
  const content =
    pick.target.kind === 'text'
      ? pick.target.quote
      : pick.target.kind === 'dom'
        ? `${pick.target.css}: ${pick.target.text || pick.target.html}`
        : tr("图片区域 ({0}%, {1}%)", [Math.round(pick.target.x * 100), Math.round(pick.target.y * 100)])
  pointing.activePick.value = null
  await scratch.addScratch({
    title: studio.activeFilePath ? tr("摘自 {0}", [studio.activeFilePath.split('/').pop()]) : tr("画板摘录"),
    content,
    sourceKind: 'file',
    sourceRef: studio.activeFilePath,
  })
}

async function handleReopenFocused() {
  const anc = focusedAnchor.value
  if (!anc) return
  await pointing.reopenAnchor(anc.id, reopenNote.value.trim() || undefined)
  reopenNote.value = ''
}

function goUp() {
  const parts = currentDir.value.split('/').filter(Boolean)
  parts.pop()
  void loadDir(parts.join('/')).catch(() => {})
}

async function submitCreate() {
  const wsId = studio.activeWorkspace?.id
  const mode = createMode.value
  const raw = newPath.value.trim().replace(/^\/+/, '').replace(/^\.\//, '').replace(/\/{2,}/g, '/').replace(/\/+$/, '')
  if (!wsId || !mode || !raw || creating.value) return
  const version = workspaceVersion
  const file = fileVersion
  const dir = currentDir.value
  const current = () => version === workspaceVersion && dir === currentDir.value &&
    file === fileVersion && mode === createMode.value
  creating.value = true
  try {
    const target = dir ? `${dir}/${raw}` : raw
    fileError.value = ''
    if (mode === 'dir') {
      await dispatchCommand('workspace.dir.create', { workspaceId: wsId, path: target })
      if (!current()) return
      await loadDir(dir)
    } else {
      const existsLocally = entries.value.some((e) => e.path.replace(/^\/+/, '') === target)
      if (existsLocally) {
        fileError.value = tr("文件已存在，请更换名称：{0}", [target])
        return
      }
      let existsRemotely = false
      try {
        await apiGet(`/api/query/file?workspaceId=${encodeURIComponent(wsId)}&path=${encodeURIComponent(target)}`)
        existsRemotely = true
      } catch (e) {
        // The API returns the OS stat error in its JSON response.
        if (!(e instanceof Error) || !/(?:^HTTP 404$|: no such file or directory$)/.test(e.message)) throw e
      }
      if (!current()) return
      if (existsRemotely) {
        fileError.value = tr("文件已存在，请更换名称：{0}", [target])
        return
      }
      await dispatchCommand('workspace.file.write', { workspaceId: wsId, path: target, content: '' })
      if (!current()) return
      await loadDir(dir)
      if (!current()) return
      await openFileInternal(target)
      if (workspaceVersion !== version) return
    }
    createMode.value = null
    newPath.value = ''
  } catch (e: any) {
    if (current()) fileError.value = e?.message || tr("新建文件失败")
  } finally {
    if (workspaceVersion === version) creating.value = false
  }
}

async function uploadFiles(fileList: FileList | File[] | null) {
  const wsId = studio.activeWorkspace?.id
  const files = fileList ? Array.from(fileList) : []
  if (!wsId || !files.length || uploading.value) return
  uploadWarning.value = ''
  uploading.value = true
  const totalBytesHint = files.reduce((s, f) => s + (f.size || 0), 0)
  uploadingMeta.value = { count: files.length, firstName: files[0]?.name || '' }
  uploadProgress.value = { loaded: 0, total: totalBytesHint, percent: 0, speedBps: 0, phase: 'uploading' }
  const ctrl = new AbortController()
  uploadAbortCtrl = ctrl
  try {
    const form = new FormData()
    form.append('workspaceId', wsId)
    if (currentDir.value) form.append('dir', currentDir.value)
    for (const f of files) form.append('files', f, f.name)
    const q = new URLSearchParams({ workspaceId: wsId })
    if (currentDir.value) q.set('dir', currentDir.value)
    await apiPostForm(`/api/workspace/upload?${q.toString()}`, form, {
      totalBytesHint,
      signal: ctrl.signal,
      onProgress: (p) => { if (uploadAbortCtrl === ctrl) uploadProgress.value = p },
    })
  } catch (e: any) {
    if (uploadAbortCtrl !== ctrl || ctrl.signal.aborted || isAbortError(e)) return
    if (!(e instanceof PartialUploadError)) {
      uploadWarning.value = tr("上传失败：{0}", [e?.message || tr("请重试")])
      return
    }
    uploadWarning.value = e.describe(files.length)
  } finally {
    if (uploadAbortCtrl === ctrl) {
      uploading.value = false
      uploadProgress.value = null
      uploadAbortCtrl = null
      if (uploadInputEl.value) uploadInputEl.value.value = ''
    }
  }
  if (ctrl.signal.aborted || studio.activeWorkspace?.id !== wsId) return
  // Committed files need a refresh even when the journal could not notify us.
  try {
    await loadDir(currentDir.value)
  } catch {
    if (!uploadWarning.value) uploadWarning.value = tr("文件已保存，目录刷新失败")
  }
}

async function removeFile(item: FileNode) {
  const wsId = studio.activeWorkspace?.id
  if (!wsId) return
  if (!window.confirm(tr("删除「{0}」？删除后可短时撤销。", [item.name]))) return
  const version = workspaceVersion
  const epoch = studio.sessionEpoch
  const input = { workspaceId: wsId, path: item.path }
  try {
    const result = await dispatchCommand<{token: string; journalFailed: boolean}>('workspace.file.trash', input)
    if (epoch !== studio.sessionEpoch) return
    if (result.journalFailed) studio.setError(tr('文件变更记录失败'))
    scratch.flash(tr('已删除 {0}', [item.name]), async () => {
      await dispatchCommand('workspace.file.restore', { ...input, token: result.token })
      if (workspaceVersion === version) await loadDir(currentDir.value)
    })
  } catch {
    studio.setError(tr('无法安全移入回收区，删除已取消'))
    return
  }
  if (workspaceVersion !== version) return
  if (studio.activeFilePath === item.path || (item.isDir && studio.activeFilePath.startsWith(item.path + '/'))) {
    openFileAbortCtrl?.abort()
    openFileSeq++
    fileVersion++
    studio.activeFilePath = ''
  }
  await loadDir(currentDir.value)
}

watch(
  [() => studio.activeWorkspace?.id, () => studio.sessionEpoch],
  () => {
    workspaceVersion++
    fileVersion++
    openFileSeq++
    openFileAbortCtrl?.abort()
    uploadAbortCtrl?.abort()
    uploadAbortCtrl = null
    uploadWarning.value = ''
    if (uploadInputEl.value) uploadInputEl.value.value = ''
    uploading.value = false
    uploadProgress.value = null
    loadingFile.value = false
    saving.value = false
    creating.value = false
    createMode.value = null
    newPath.value = ''
    fileContent.value = ''
    fileError.value = ''
    if (eventRefreshTimer) clearTimeout(eventRefreshTimer)
    fileWorkspaceId.value = ''
    studio.activeFilePath = ''
    hasInlineContent.value = false
    preferSource.value = false
    currentDir.value = ''
    entries.value = []
    dirOpen.value = true
    if (stage.activeSpoke === 'canvas') {
      void loadDir('').catch(() => {})
    }
  },
  { flush: 'sync' },
)

watch(
  () => studio.fileOpenRequest,
  (req) => {
    if (!req?.path) return
    // Consume once. Re-entering the canvas must not replay an older link.
    studio.fileOpenRequest = null
    if (req.workspaceId && req.workspaceId !== studio.activeWorkspace?.id) {
      if (!studio.workspaceById[req.workspaceId]) {
        studio.activeFilePath = ''
        fileError.value = tr("工作区不存在")
        return
      }
      // Keep the directory, annotation queue and editing thread in the same workspace.
      void studio.selectWorkspace(req.workspaceId, { preserveSpoke: 'canvas' })
    }
    void openFileInternal(req.path, false, req.line, req.workspaceId)
  },
  { immediate: true },
)

function scheduleSurfaceEventRefresh() {
  if (eventRefreshTimer) clearTimeout(eventRefreshTimer)
  eventRefreshTimer = setTimeout(() => {
    eventRefreshTimer = null
    if (stage.canvasLens !== 'files') return
    void loadDir(currentDir.value).catch(() => {})
    if (studio.activeFilePath && !loadingFile.value && !saving.value && !draftDirty.value) void openFileInternal(studio.activeFilePath, true).catch(() => {})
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
  () => lastFileChange(studio.projected.recentEvents, fileWorkspaceId.value || studio.activeWorkspace?.id),
  event => {
    if (event && stage.canvasLens === 'files') scheduleSurfaceEventRefresh()
  },
)

let drawerDismissBound = false

function onDocPointerDown(ev: Event) {
  if (drawerMenuOpen.value && drawerMenuAnchorEl.value && !drawerMenuAnchorEl.value.contains(ev.target as Node)) {
    drawerMenuOpen.value = false
  }
}

function setDrawerDismissListener(active: boolean) {
  if (active === drawerDismissBound || typeof document === 'undefined') return
  drawerDismissBound = active
  if (active) document.addEventListener('pointerdown', onDocPointerDown)
  else document.removeEventListener('pointerdown', onDocPointerDown)
}

watch(drawerMenuOpen, (open) => {
  setDrawerDismissListener(open)
})

function startCreateFromMenu(mode: 'file' | 'dir') {
  drawerMenuOpen.value = false
  createMode.value = createMode.value === mode ? null : mode
}

function triggerUploadFromMenu() {
  drawerMenuOpen.value = false
  uploadInputEl.value?.click()
}

function refreshDirFromMenu() {
  drawerMenuOpen.value = false
  void loadDir(currentDir.value).catch(() => {})
}

let unregisterSurfaceCloser: (() => void) | null = null
let unregisterApplyShortcut: (() => void) | null = null

onMounted(() => {
  unregisterApplyShortcut = registerCommand('canvas.apply', () => {
    if (stage.activeSpoke === 'canvas' && stage.canvasLens === 'files'
      && pointing.openAnchors.value.length && !pointing.activePick.value) {
      void pointing.applyOpenBatch()
    }
  })
  unregisterSurfaceCloser = registerNativeOverlayCloser(() => {
    if (drawerMenuOpen.value) {
      drawerMenuOpen.value = false
      return true
    }
    if (pointing.activePick.value) {
      pointing.activePick.value = null
      return true
    }
    if (pointing.focusedAnchorId.value) {
      pointing.focusedAnchorId.value = ''
      return true
    }
    return false
  })
  if (!loadDirSeq) void loadDir('').catch(() => {})
  if (!loadingFile.value && studio.activeFilePath) void openFileInternal(studio.activeFilePath)
})

onBeforeUnmount(() => {
  workspaceVersion++
  fileVersion++
  uploadAbortCtrl?.abort()
  uploadAbortCtrl = null
  unregisterApplyShortcut?.()
  unregisterApplyShortcut = null
  setDrawerDismissListener(false)
  if (unregisterSurfaceCloser) {
    unregisterSurfaceCloser()
    unregisterSurfaceCloser = null
  }
  loadDirAbortCtrl?.abort()
  loadDirSeq++
  openFileAbortCtrl?.abort()
  openFileSeq++
  if (aiUpdatedTimer) clearTimeout(aiUpdatedTimer)
  if (eventRefreshTimer) clearTimeout(eventRefreshTimer)
})
</script>

<template>
  <!-- Preserve .live-canvas & .canvas-ops button[title="关闭画布"] for macOS & Android native client contracts -->
  <section class="live-canvas surface-host" @pointerdown="pointing.activePick.value = null" @keydown="runLocalShortcut($event)">
    <div class="canvas-header">
      <div class="header-left">
        <button v-if="stage.canvasLens === 'files'" type="button"
          class="file-crumb-trigger drawer-toggle-btn"
          :title="studio.activeFilePath || tr('文件')" :aria-expanded="dirOpen || !studio.activeFilePath"
          :disabled="!studio.activeFilePath" @click="dirOpen = !dirOpen">
          <Folder :size="15" />
          <span class="file-crumb-name">{{ activeFileName || tr('文件') }}</span>
          <ChevronDown v-if="studio.activeFilePath" :size="13" />
          <span v-if="aiUpdatedBadge" class="pill pill-success synced-pill">{{ tr("已同步") }}</span>
        </button>
        <span v-else-if="stage.canvasLens === 'diff'" class="stage-heading">
          <GitCompare :size="15" />{{ tr('变更') }}
        </span>
        <template v-else-if="stage.canvasLens === 'terminal'">
          <span class="stage-heading">
            <TerminalSquare :size="14" class="stage-heading-ic" />
            <span>{{ tr("终端") }}</span>
            <span v-if="studio.activeWorkspace?.name" class="stage-heading-sub">{{ studio.activeWorkspace.name }}</span>
          </span>
        </template>

        <template v-else-if="stage.canvasLens === 'monitor'">
          <span class="stage-heading">
            <Activity :size="14" class="stage-heading-ic" />
            <span>{{ tr("服务器监测") }}</span>
          </span>
        </template>
      </div>

      <div class="canvas-ops">
        <span v-if="pointing.notice.value" class="host-toast">{{ pointing.notice.value }}</span>
        <span v-if="pointing.batchError.value" class="host-toast err">{{ pointing.batchError.value }}</span>

        <button v-if="showingWeb" type="button" class="inspect-toggle"
          :aria-pressed="inspect" :class="{ active: inspect || before }"
          :title="before ? tr('预览') : tr('正常浏览交互（按住 Alt 可临时点选元素）')"
          @click="before ? compareWeb() : inspect = !inspect">
          <Crosshair v-if="!before" :size="15" />
          {{ before ? tr('改前效果') : tr('指点') }}
        </button>
        <CanvasMore :web="isWebArtifact" :spreadsheet="isTextSpreadsheet" :source="preferSource"
          :compare="pointing.beforeContent.value !== null" :before="before"
          @files="stage.canvasLens === 'files' ? dirOpen = true : stage.canvasLens = 'files'"
          @source="preferSource = !preferSource" @compare="compareWeb" @reload="webPreview?.reloadPreview()"
          @external="studio.openFileInNewTab(studio.activeFilePath, targetLine || undefined)" />
        <button type="button" class="icon-btn" :title="tr('关闭画布')" @click="stage.closeSpoke()">
          <X :size="15" />
        </button>
      </div>
    </div>

    <div v-if="uploadWarning && stage.canvasLens === 'files'" class="upload-warning" role="alert">
      <span>{{ uploadWarning }}</span>
      <button type="button" class="icon-btn" :aria-label="tr('关闭')" @click="uploadWarning = ''"><X :size="13" /></button>
    </div>
    <div class="canvas-body">
      <div class="canvas-glass-fade" aria-hidden="true">
        <span class="veil-blur veil-blur-soft" />
        <span class="veil-tint" />
      </div>

      <div
        v-if="stage.canvasLens === 'files'"
        class="files-stage-wrap"
        :class="{ 'drag-over': dragOver }"
        @dragover.prevent="dragOver = true"
        @dragleave="dragOver = false"
        @drop.prevent="(e) => { dragOver = false; uploadFiles(e.dataTransfer?.files || null) }"
      >
        <aside v-if="dirOpen || !studio.activeFilePath" class="file-drawer">
          <div class="drawer-bar">
            <button v-if="currentDir" type="button" class="icon-btn drawer-back-btn" :title="tr('上一级')" @click="goUp">
              <ArrowLeft :size="13" />
            </button>
            <span class="mono crumb" :title="`/${currentDir || studio.activeWorkspace?.name || 'root'}`">
              {{ currentDir || studio.activeWorkspace?.name || tr("工作区") }}
            </span>

            <div ref="drawerMenuAnchorEl" class="drawer-menu-anchor">
              <button
                type="button"
                class="icon-btn"
                :class="{ active: drawerMenuOpen || Boolean(createMode) }"
                :title="tr('新建、上传或刷新')"
                @click="drawerMenuOpen = !drawerMenuOpen"
              >
                <Loader2 v-if="uploading" :size="13" class="spin" />
                <Plus v-else :size="14" />
              </button>
              <div v-if="drawerMenuOpen" class="popover-menu drawer-ops-menu">
                <button type="button" class="popover-item" @click="startCreateFromMenu('file')">
                  <FilePlus2 :size="13" />
                  <span>{{ tr("新建文件") }}</span>
                </button>
                <button type="button" class="popover-item" @click="startCreateFromMenu('dir')">
                  <FolderPlus :size="13" />
                  <span>{{ tr("新建文件夹") }}</span>
                </button>
                <button type="button" class="popover-item" :disabled="uploading" @click="triggerUploadFromMenu">
                  <Upload :size="13" />
                  <span>{{ tr("上传文件…") }}</span>
                </button>
                <div class="popover-sep" />
                <button type="button" class="popover-item" @click="refreshDirFromMenu">
                  <RefreshCw :size="13" />
                  <span>{{ tr("刷新目录") }}</span>
                </button>
              </div>
            </div>
            <input ref="uploadInputEl" type="file" multiple class="sr-only" @change="(e) => uploadFiles((e.target as HTMLInputElement).files)" />
          </div>

          <div v-if="createMode" class="create-row">
            <input
              v-model="newPath"
              class="field create-field"
              :placeholder="createMode === 'dir' ? tr('文件夹名…') : tr('文件名，如 draft.md…')"
              @keydown.enter="handleEnterKey($event, submitCreate)"
              @keydown.esc="createMode = null"
            />
            <button type="button" class="btn btn-primary btn-sm" @click="submitCreate">{{ tr("建") }}</button>
          </div>

          <UploadProgressBar
            v-if="uploading && uploadProgress"
            :progress="uploadProgress"
            :file-count="uploadingMeta.count"
            :file-name="uploadingMeta.firstName"
            compact
            @cancel="uploadAbortCtrl?.abort()"
          />

          <div class="drawer-entries">
            <div
              v-for="item in entries"
              :key="item.path"
              class="entry-row"
              :class="{ active: item.path === studio.activeFilePath }"
              role="button"
              tabindex="0"
              @click="item.isDir ? loadDir(item.path) : openFileInternal(item.path)"
              @keydown.enter.self.prevent="item.isDir ? loadDir(item.path) : openFileInternal(item.path)"
              @keydown.space.self.prevent="item.isDir ? loadDir(item.path) : openFileInternal(item.path)"
            >
              <Folder v-if="item.isDir" :size="13.5" class="ic-dir" />
              <FileText v-else :size="13.5" class="ic-file" />
              <span class="entry-name">{{ item.name }}</span>
              <a
                v-if="!item.isDir"
                :href="fileDownloadHref(item.path)"
                class="entry-download"
                :title="tr('下载')"
                :aria-label="tr('下载 {0}', [item.name])"
                download
                @click.stop
              >
                <Download :size="12" />
              </a>
              <button type="button" class="entry-del" :title="tr('删除')" :aria-label="tr('删除')" @click.stop="removeFile(item)">
                <Trash2 :size="11.5" />
              </button>
            </div>
            <div v-if="!entries.length" class="empty-tip">{{ tr("目录为空") }}</div>
          </div>
        </aside>

        <div class="active-surface">
          <div v-if="fileError" class="surface-msg err">{{ fileError }} <button v-if="canReload" type="button" @click="reloadPage">{{ tr("刷新") }}</button></div>
          <div v-else-if="loadingFile" class="surface-msg">
            <Loader2 :size="15" class="spin" />
            <span>{{ tr("正在打开…") }}</span>
          </div>
          <div v-else-if="!studio.activeFilePath" class="surface-empty-stage">
            <div class="surface-welcome-card">
              <div class="surface-welcome-icon">
                <FolderOpen :size="20" />
              </div>
              <div class="surface-welcome-info">
                <div class="surface-welcome-title">{{ studio.activeWorkspace?.name || tr("工作区文件") }}</div>
                <div class="surface-welcome-sub">{{ tr("从左侧点选文档、代码或网页，即可阅读、划选批注与精修") }}</div>
              </div>
            </div>
            <div v-if="quickFiles.length" class="quick-file-row">
              <button
                v-for="f in quickFiles"
                :key="f.path"
                type="button"
                class="quick-file-chip"
                @click="openFileInternal(f.path)"
              >
                <FileText :size="12.5" class="qf-ic" />
                <span class="qf-name">{{ f.name }}</span>
                <ArrowUpRight :size="11.5" class="qf-arr" />
              </button>
            </div>
          </div>

          <WebSurface
            v-else-if="showingWeb"
            ref="webPreview"
            embedded
            :inspect="inspect"
            :before="before"
            :file-path="studio.activeFilePath"
            :content="fileContent"
            :anchors="pointing.fileAnchors.value"
            :before-content="pointing.beforeContent.value"
            @pick="(p) => { pointing.focusedAnchorId.value = ''; pointing.activePick.value = p }"
            @focus-anchor="(id) => (pointing.focusedAnchorId.value = id)"
          />

          <SpreadsheetSurface
            v-else-if="fileKind === 'spreadsheet' && !(isTextSpreadsheet && preferSource)"
            :file-path="studio.activeFilePath"
            :format="fileFormat"
            :raw-url="fileRawUrl"
            :preview-url="filePreviewUrl"
            :content="fileContent"
            :allow-source-toggle="isTextSpreadsheet"
            @toggle-source="preferSource = true"
          />

          <DocSurface
            v-else-if="fileKind === 'text' || (fileKind === 'spreadsheet' && isTextSpreadsheet && preferSource)"
            :file-path="studio.activeFilePath"
            :content="fileContent"
            :anchors="pointing.fileAnchors.value"
            :before-content="pointing.beforeContent.value"
            :show-inline-diff="pointing.showInlineDiff.value"
            :target-line="targetLine"
            :read-only="isReadOnlyExternal"
            :saving="saving"
            @pick="(p) => { pointing.focusedAnchorId.value = ''; pointing.activePick.value = p }"
            @direct-edit="handleDirectEdit"
            @dirty="draftDirty = $event"
            @focus-anchor="(id) => (pointing.focusedAnchorId.value = id)"
            @open-file-ref="({ path, line }) => studio.openFile(path, line)"
            @toggle-diff="pointing.showInlineDiff.value = !pointing.showInlineDiff.value"
          />

          <DocxSurface
            v-else-if="fileKind === 'docx'"
            :workspace-id="fileWorkspaceId || studio.activeWorkspace?.id || ''"
            :file-path="studio.activeFilePath"
            :document-model="docxDoc"
            :raw-url="fileRawUrl"
            :preview-url="filePreviewUrl"
            :read-only="isReadOnlyExternal"
            @pick="(p) => { pointing.focusedAnchorId.value = ''; pointing.activePick.value = p }"
            @dirty="draftDirty = $event"
            @updated="(doc) => { docxDoc = doc }"
          />

          <ArchiveSurface
            v-else-if="fileKind === 'archive'"
            :file-path="studio.activeFilePath"
            :file-size="fileSize"
            :raw-url="fileRawUrl"
            :archive="archiveListing"
          />

          <MediaSurface
            v-else
            :file-path="studio.activeFilePath"
            :kind="fileKind === 'pdf' || fileKind === 'office' || fileKind === 'image' || fileKind === 'audio' || fileKind === 'video' ? fileKind : 'binary'"
            :raw-url="fileRawUrl"
            :preview-url="filePreviewUrl"
            :format="fileFormat"
            :file-size="fileSize"
            :anchors="pointing.fileAnchors.value"
            @pick="(p) => { pointing.focusedAnchorId.value = ''; pointing.activePick.value = p }"
            @focus-anchor="(id) => (pointing.focusedAnchorId.value = id)"
          />

          <!-- Green-Check Verification / Inspection Card -->
          <div v-if="focusedAnchor" class="anchor-verify-card" @pointerdown.stop>
            <div class="av-head">
              <span class="av-badge" :class="focusedAnchor.status">
                {{ focusedAnchor.status === 'resolved' ? tr("✓ 待验收") : focusedAnchor.intent === 'delete' ? tr("✂ 标删") : tr("✎ 待改") }}
              </span>
              <span class="mono av-loc">{{ describeAnchorTarget(focusedAnchor) }}</span>
              <button type="button" class="icon-btn" @click="pointing.focusedAnchorId.value = ''">
                <X :size="12" />
              </button>
            </div>
            <div class="av-quote">{{ focusedAnchor.quote }}</div>
            <div class="av-note">{{ focusedAnchor.note }}</div>
            <div v-if="focusedAnchor.status === 'resolved'" class="av-ops">
              <button type="button" class="btn btn-primary btn-sm" @click="pointing.acceptAnchor(focusedAnchor.id)">
                <Check :size="12" />
                <span>{{ tr("接受") }}</span>
              </button>
              <button type="button" class="btn btn-outline btn-sm" :disabled="!focusedAnchor.snapshotId || pointing.running.value" @click="pointing.rollbackSnapshot(focusedAnchor.snapshotId)">
                <RotateCcw :size="12" />
                <span>{{ tr("撤回本批") }}</span>
              </button>
              <input
                v-model="reopenNote"
                class="av-input"
                :placeholder="tr('不满意？补充要求回车再指…')"
                @keydown.enter="handleEnterKey($event, handleReopenFocused)"
              />
            </div>
            <div v-else class="av-ops">
              <button
                type="button"
                class="btn btn-primary btn-sm"
                :disabled="pointing.running.value"
                @click="pointing.applyOpenBatch([focusedAnchor])"
              >
                <Send :size="12" />
                <span>{{ tr("立刻改这处") }}</span>
              </button>
              <button type="button" class="btn btn-ghost btn-sm" @click="pointing.deleteAnchor(focusedAnchor.id)">
                <Trash2 :size="12" />
                <span>{{ tr("移除") }}</span>
              </button>
            </div>
          </div>

          <ExecutionDock
            v-if="pointing.fileAnchors.value.length || pointing.beforeContent.value !== null"
            :anchors="pointing.fileAnchors.value"
            :open-count="pointing.openAnchors.value.length"
            :resolved-count="pointing.resolvedAnchors.value.length"
            :focused-id="pointing.focusedAnchorId.value"
            :pending-ids="pointing.pendingBatchIds.value"
            :running="pointing.running.value"
            :has-inline-diff="pointing.beforeContent.value !== null"
            :show-inline-diff="pointing.showInlineDiff.value"
            @focus="(id) => (pointing.focusedAnchorId.value = id)"
            @apply-all="pointing.applyOpenBatch()"
            @accept-all="pointing.acceptAllResolved()"
            @toggle-diff="pointing.showInlineDiff.value = !pointing.showInlineDiff.value"
            @rollback="pointing.rollbackSnapshot()"
          />
        </div>
      </div>

      <PatchSurface
        v-else-if="stage.canvasLens === 'diff' && patchTurn?.patch && studio.activeWorkspace"
        :key="patchTurn.patch.id"
        :review="patchTurn.patch"
        :turn-id="patchTurn.id"
        :thread-id="patchTurn.threadId"
        :workspace-id="studio.activeWorkspace.id"
        @close="studio.activePatchId = ''"
      />
      <DiffSurface v-else-if="stage.canvasLens === 'diff'" />
      <TerminalSurface v-else-if="stage.canvasLens === 'terminal'" />
      <MonitorSurface v-else-if="stage.canvasLens === 'monitor'" />
    </div>

    <SymbolActionBar
      v-if="pointing.activePick.value"
      :pick="pointing.activePick.value"
      :busy="pointing.running.value"
      @close="pointing.activePick.value = null"
      @commit="handlePickCommit"
      @direct-delete="handleDirectDelete"
      @send-whiteboard="handleSendWhiteboard"
      @save-scratch="handleSaveScratch"
    />
  </section>
</template>

<style scoped>
/* Calm, high-translucency Liquid Glass Canvas Stage — lets AmbientBackdrop breathe seamlessly */
.live-canvas {
  position: relative;
  flex: 1;
  min-width: 0;
  height: 100%;
  --canvas-hit: 34px;
  display: flex;
  flex-direction: column;
  background: color-mix(in srgb, var(--glass-tint) 10%, transparent);
  border-left: none;
}
.live-canvas::before {
  content: '';
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  height: var(--topbar-height);
  background: transparent;
  pointer-events: none;
}
.canvas-header {
  position: relative;
  z-index: 12;
  height: calc(var(--topbar-height) + var(--safe-top));
  padding: var(--safe-top) 12px 0 10px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  background: transparent;
  border-bottom: none;
  flex-shrink: 0;
}
.header-left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex: 1;
}
.file-crumb-trigger svg { flex-shrink: 0; }
.stage-heading-sub { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.stage-heading {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-size: 13.5px;
  font-weight: 600;
  letter-spacing: -0.01em;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  text-shadow: var(--vibrancy-text-etch);
}
.stage-heading-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.stage-heading-sub {
  font-size: 11.5px;
  font-weight: 500;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.stage-heading { min-width: 0; white-space: nowrap; }
.canvas-ops > .icon-btn { width: var(--canvas-hit); height: var(--canvas-hit); }
.inspect-toggle {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 0 10px;
  height: var(--canvas-hit);
  border-radius: var(--radius-pill);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  font-size: var(--ui-font-control);
  transition: background 150ms var(--ease-out), color 150ms var(--ease-out);
}
.inspect-toggle:hover { background: var(--accent-soft); }
.inspect-toggle.active {
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  color: var(--accent-color);
}
@media (pointer: coarse), (max-width: 960px) {
  .live-canvas { --canvas-hit: 44px; }
}
/* Quiet Breadcrumb Trigger (matches ComposerBar .quiet-trigger) */
.file-crumb-trigger {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: var(--canvas-hit);
  padding: 0 8px;
  border-radius: var(--radius-sm);
  min-width: 0;
  max-width: 300px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: transparent;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
}
.file-crumb-trigger:hover {
  background: color-mix(in srgb, var(--glass-tint) 32%, transparent);
}
.file-crumb-name {
  font-size: 12px;
  font-weight: 500;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.synced-pill {
  height: 18px;
  padding: 0 6px;
  font-size: 10px;
}

.canvas-ops {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}
.host-toast {
  position: absolute;
  top: 100%;
  right: 12px;
  max-width: 90%;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: 11.5px;
  padding: 2px 9px;
  border-radius: var(--radius-pill);
  background: var(--success-soft);
  color: var(--success);
  white-space: nowrap;
}
.host-toast.err {
  background: var(--danger-soft);
  color: var(--danger);
}
.upload-warning {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 5px 12px;
  font-size: 12px;
  overflow-wrap: anywhere;
  color: var(--danger, #c04337);
}
.canvas-body {
  position: relative;
  flex: 1;
  min-height: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}
.canvas-glass-fade {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  height: 16px;
  z-index: 6;
  pointer-events: none;
  overflow: hidden;
}
.canvas-glass-fade .veil-blur,
.canvas-glass-fade .veil-tint {
  position: absolute;
  inset: 0;
  display: block;
}
.canvas-glass-fade .veil-blur-soft {
  backdrop-filter: none;
  -webkit-backdrop-filter: none;
}
.canvas-glass-fade .veil-tint {
  background: transparent;
}
.files-stage-wrap {
  flex: 1;
  min-height: 0;
  display: flex;
}
.files-stage-wrap.drag-over {
  box-shadow: inset 0 0 0 2px color-mix(in srgb, var(--accent-color) 50%, transparent);
}

/* LeftRail-aligned Calm Translucent File Drawer (zero desktop backdrop-filter readback) */
.file-drawer {
  width: 226px;
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  background: var(--glass-rail-bg);
  border-right: 1px solid color-mix(in srgb, var(--glass-border) 50%, transparent);
}
.drawer-bar {
  display: flex;
  align-items: center;
  gap: 4px;
  height: 36px;
  padding: 0 8px 0 10px;
  flex-shrink: 0;
}
.drawer-back-btn {
  width: 24px;
  height: 24px;
}
.crumb {
  flex: 1;
  font-size: 11.5px;
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.drawer-menu-anchor {
  position: relative;
  flex-shrink: 0;
}
.drawer-ops-menu {
  position: absolute;
  top: calc(100% + 4px);
  right: 0;
  width: 164px;
  z-index: 40;
}
.create-row {
  display: flex;
  gap: 5px;
  padding: 2px 8px 8px;
}
.create-field {
  height: 28px;
  font-size: 12px;
}
.drawer-entries {
  flex: 1;
  overflow-y: auto;
  padding: 4px 8px 28px;
  display: flex;
  flex-direction: column;
  gap: 1.5px;
  -webkit-mask-image: linear-gradient(
    to bottom,
    transparent 0px,
    rgba(0, 0, 0, 0.78) 5px,
    #000 12px,
    #000 calc(100% - 24px),
    transparent 100%
  );
  mask-image: linear-gradient(
    to bottom,
    transparent 0px,
    rgba(0, 0, 0, 0.78) 5px,
    #000 12px,
    #000 calc(100% - 24px),
    transparent 100%
  );
}
.entry-row {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 6px 8px;
  border-radius: 9px;
  font-size: 12.5px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  cursor: pointer;
  transition: background-color 140ms var(--ease-out), color 140ms var(--ease-out);
}
.entry-row:not(.active):hover {
  background-color: color-mix(in srgb, var(--glass-tint) 24%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.entry-row.active {
  background-color: color-mix(in srgb, var(--accent-color) 10%, color-mix(in srgb, var(--glass-tint) 28%, transparent));
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-weight: 600;
  box-shadow: inset 2.5px 0 0 var(--accent-color);
}
.ic-dir {
  color: var(--accent-color);
  flex-shrink: 0;
}
.ic-file {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
}
.entry-row.active .ic-file {
  color: var(--accent-color);
}
.entry-name {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.entry-del {
  opacity: 0;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  width: 22px;
  height: 22px;
  border-radius: var(--radius-xs);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  transition: opacity 120ms ease, color 120ms ease, background 120ms ease;
}
.entry-row:hover .entry-del,
.entry-row:focus-within .entry-del,
.entry-row:hover .entry-download,
.entry-row:focus-within .entry-download {
  opacity: 0.78;
}
.entry-download {
  opacity: 0;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  width: 22px;
  height: 22px;
  border-radius: var(--radius-xs);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  transition: opacity 120ms ease, color 120ms ease, background 120ms ease;
}
.entry-download:hover {
  opacity: 1 !important;
  color: var(--accent-color);
  background: var(--accent-soft);
}
.entry-del:hover {
  opacity: 1 !important;
  color: var(--danger);
  background: var(--danger-soft);
}
.active-surface {
  flex: 1;
  min-width: 0;
  position: relative;
  display: flex;
  flex-direction: column;
}
.surface-msg {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 24px;
  font-size: 13px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.surface-msg.err {
  color: var(--danger);
}

/* Dialogue-aligned Frosted Glass Empty Welcome Card */
.surface-empty-stage {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 18px;
  padding: 28px 20px 64px;
}
.surface-welcome-card {
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 16px 20px;
  max-width: 420px;
  width: 100%;
  border-radius: 18px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
}
.surface-welcome-icon {
  width: 42px;
  height: 42px;
  border-radius: 12px;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--accent-color);
  background: var(--glass-pill-bg);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-pill-shadow);
}
.surface-welcome-info {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.surface-welcome-title {
  font-size: 15px;
  font-weight: 600;
  letter-spacing: -0.015em;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  text-shadow: var(--vibrancy-text-etch);
}
.surface-welcome-sub {
  font-size: 12px;
  line-height: 1.5;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.quick-file-row {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 8px;
  max-width: 480px;
}
.quick-file-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 32px;
  max-width: 220px;
  padding: 0 13px;
  border-radius: var(--radius-pill);
  background: var(--glass-pill-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-pill-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  font-size: 12px;
  font-weight: 500;
  transition: border-color 150ms var(--ease-out), color 150ms var(--ease-out), box-shadow 150ms var(--ease-out), transform 130ms var(--ease-out);
}
.quick-file-chip:hover {
  border-color: color-mix(in srgb, var(--accent-color) 40%, var(--glass-rim-border-side));
  box-shadow: var(--glass-command-shadow-hover);
  color: var(--accent-color);
  transform: translateY(-1px);
}
.qf-ic {
  color: var(--accent-color);
  opacity: 0.85;
  flex-shrink: 0;
}
.qf-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.qf-arr {
  opacity: 0;
  margin-left: -2px;
  flex-shrink: 0;
  transition: opacity 140ms var(--ease-out);
}
.quick-file-chip:hover .qf-arr {
  opacity: 0.9;
}

.anchor-verify-card {
  position: absolute;
  left: 50%;
  bottom: calc(68px + var(--safe-bottom));
  transform: translateX(-50%);
  width: min(540px, calc(100% - 28px));
  z-index: 40;
  padding: 12px 14px;
  border-radius: 16px;
  background: var(--glass-bg-dialog);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-shadow-lg);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
  display: flex;
  flex-direction: column;
  gap: 7px;
  animation: popIn 140ms var(--ease-out);
}
.av-head {
  display: flex;
  align-items: center;
  gap: 7px;
}
.av-badge {
  font-size: 11px;
  font-weight: 600;
  padding: 2px 7px;
  border-radius: var(--radius-pill);
  background: var(--warn-soft);
  color: var(--warn);
}
.av-badge.resolved {
  background: var(--success-soft);
  color: var(--success);
}
.av-loc {
  flex: 1;
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.av-quote {
  font-size: 12px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  border-left: 2px solid var(--accent-color);
  padding-left: 8px;
  max-height: 44px;
  overflow: hidden;
}
.av-note {
  font-size: 13px;
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.av-ops {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
.av-input {
  flex: 1;
  min-width: 150px;
  height: 28px;
  padding: 0 9px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border-strong);
  background: var(--glass-bg-subtle);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: 12px;
  outline: none;
}
.av-input:focus {
  border-color: color-mix(in srgb, var(--accent-color) 55%, var(--glass-border-strong));
}
.sr-only {
  display: none;
}
.empty-tip {
  padding: 24px 12px;
  text-align: center;
  font-size: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to { transform: rotate(360deg); }
}
@media (max-width: 960px) {
  .live-canvas::before {
    display: none;
  }
  .live-canvas {
    position: fixed;
    inset: 0;
    z-index: 45;
    padding-top: 0;
    background-color: var(--glass-ambient-base);
    background-image: var(--glass-stage-reflection), var(--glass-ambient);
  }
  .canvas-header {
    z-index: 22;
    height: calc(var(--topbar-height) + var(--safe-top));
    padding: var(--safe-top) max(10px, var(--safe-right)) 0 max(10px, var(--safe-left));
  }
  .file-drawer {
    position: absolute;
    inset: 0;
    width: 100%;
    z-index: 20;
    border-right: none;
  }
}
@media (hover: none) {
  .entry-del {
    opacity: 0.72;
  }
  .quick-file-chip:hover {
    transform: none;
  }
}
</style>
