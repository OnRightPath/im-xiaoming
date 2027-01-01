<script setup lang="ts">
import { t as tr } from '@/i18n'
import { extractErrorMessage } from '@/utils/errorMessage'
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
import { dispatchCommand } from '@/kernel/protocol'
import type { FileNode } from '@/kernel/types'
import ExecutionDock from '@/pointing/ExecutionDock.vue'
import SymbolActionBar from '@/pointing/SymbolActionBar.vue'
import { describeAnchorTarget, type PointIntent, type PointPick } from '@/pointing/types'
import { usePointing } from '@/pointing/usePointing'
import { useScratchStore } from '@/stores/scratchStore'
import { COMPACT_SPOKE_BREAKPOINT, useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { handleEnterKey } from '@/utils/imeGuard'
import { registerCommand, runLocalShortcut } from '@/shortcuts/registry'
import { registerDirtyGuard } from '@/utils/assetRecovery'
import { appendDownloadParam, fileDownloadUrl } from '@/utils/fileRenderers'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'
import ArchiveSurface from './ArchiveSurface.vue'
import CanvasMore from './CanvasMore.vue'
import { deleteDirectTextTarget } from './directDelete'
import { useCanvasDirectory } from './useCanvasDirectory'
import { useCanvasFile } from './useCanvasFile'
import { queryFile } from './useFilePreview'

const PatchSurface = defineAsyncComponent(() => import('./PatchSurface.vue'))
const DiffSurface = defineAsyncComponent(() => import('./DiffSurface.vue'))
const DocSurface = defineAsyncComponent(() => import('./DocSurface.vue'))
const DocxSurface = defineAsyncComponent(() => import('./DocxSurface.vue'))
const MediaSurface = defineAsyncComponent(() => import('./MediaSurface.vue'))
const MonitorSurface = defineAsyncComponent(() => import('./MonitorSurface.vue'))
const SpreadsheetSurface = defineAsyncComponent(() => import('./SpreadsheetSurface.vue'))
const TerminalSurface = defineAsyncComponent(() => import('./TerminalSurface.vue'))
const WebSurface = defineAsyncComponent(() => import('./WebSurface.vue'))
const ShareSummaryCard = defineAsyncComponent(() => import('@/thread/ShareSummaryCard.vue'))

const studio = useStudioStore()
const patchTurn = computed(() => studio.activePatchId
  ? studio.activeTurns.find(turn => turn.patch?.id === studio.activePatchId)
  : undefined)
const stage = useStageStore()
const scratch = useScratchStore()

const directory = useCanvasDirectory()
const {
  currentDir, dirLoading, failedDir, entries, dirOpen, dirReadOnly, loadDir, goUp, dragOver, uploadInputEl, uploading, uploadWarning,
  uploadProgress, uploadingMeta, uploadFiles, cancelUpload,
} = directory
const {
  content: fileContent, kind: fileKind, rawUrl: fileRawUrl, previewUrl: filePreviewUrl,
  fileSize, fileFormat, docxDoc, archiveListing, fileWorkspaceId, fileOwnerUserId, targetLine, positionWarning,
  fileError, loadingFile, saving, baseVersion, preferSource, aiUpdatedBadge,
  isWebArtifact, isTextSpreadsheet, isReadOnly, openFileInternal, handleDirectEdit,
  fromDirectory, clearFile, fileGeneration, draftDirty, currentDraft, draftConflict, updateDraft, acceptBaseVersion,
} = useCanvasFile(directory)
const drawerMenuOpen = ref(false)
const drawerMenuAnchorEl = ref<HTMLElement | null>(null)
const { canReload, reloadPage } = usePreviewRecovery(fileError)
const creating = ref(false)
let workspaceVersion = 0
const createMode = ref<null | 'file' | 'dir'>(null)
const newPath = ref('')
const reopenNote = ref('')

const activeScopeOwnerUserId = computed(() => studio.activeWorkspaceOwnerUserId ?? studio.activeOwnerUserId)
const activeScopeThreadId = computed(() => {
  const isThreadOnly = Boolean(
    studio.activeWorkspace?.threadOnlyShare ||
    (studio.activeThread?.shareSource === 'thread' && !studio.activeWorkspaceOwnerUserId),
  )
  return isThreadOnly && studio.activeThread?.id ? studio.activeThread.id : undefined
})
const isDrawerReadOnly = computed(() => Boolean(studio.isActiveCanvasReadOnly || dirReadOnly.value))
const isCanvasReadOnly = computed(() => isReadOnly.value)
const activeWorkspaceOwnerName = computed(() => studio.activeWorkspace?.ownerName || '')
const showWorkspaceSummary = computed(() =>
  Boolean(
    studio.activeWorkspace &&
    !studio.activeWorkspace.threadOnlyShare &&
    (studio.activeWorkspaceSummary || studio.activeWorkspaceOwnerUserId),
  ),
)

onErrorCaptured((err) => {
  const msg = err instanceof Error ? err.message : String(err || tr("未知渲染错误"))
  fileError.value = tr("预览组件异常：{0}", [msg])
  return false
})

const activeFileName = computed(() => {
  if (!studio.activeFilePath) return ''
  const parts = studio.activeFilePath.split('/').filter(Boolean)
  return parts[parts.length - 1] || studio.activeFilePath
})
const quickFiles = computed(() => entries.value.filter((e) => !e.isDir).slice(0, 4))
const fileDownloadHref = (path: string) =>
  fileDownloadUrl(studio.activeWorkspace?.id || '', path, activeScopeOwnerUserId.value, activeScopeThreadId.value)
const activeDownloadHref = computed(() => appendDownloadParam(fileRawUrl.value))
const unregisterSurfaceDirtyGuard = registerDirtyGuard(() =>
  draftDirty.value || creating.value || uploading.value,
)

const pointing = usePointing(
  () => studio.activeFilePath,
  () => fileContent.value,
)

watch(loadingFile, loading => {
  if (loading) pointing.activePick.value = null
})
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

async function handleDirectDelete() {
  const pick = pointing.activePick.value
  if (draftDirty.value || !pick || pick.target.kind !== 'text' || isCanvasReadOnly.value) return
  const next = deleteDirectTextTarget(fileContent.value, pick.target)
  if (next === null) return
  pointing.activePick.value = null
  await handleDirectEdit(next)
}

async function handlePickCommit(payload: { intent: PointIntent; note: string; applyNow?: boolean }) {
  if (isCanvasReadOnly.value) return
  const pick = pointing.activePick.value
  if (!pick) return
  const created = await pointing.createAnchorFromPick(pick, payload.intent, payload.note)
  if (payload.applyNow && created) {
    await pointing.applyOpenBatch([created])
  }
}

function handleSendWhiteboard() {
  const pick = pointing.activePick.value
  if (draftDirty.value || !pick || pick.target.kind !== 'text') return
  const quote = pick.target.quote
  const ctx = pick.surroundingContext
  pointing.activePick.value = null
  const { file, line } = pick.target
  const index = fileContent.value.indexOf(quote)
  const unique = index >= 0 && index === fileContent.value.lastIndexOf(quote)
  const sourceLine = line || (unique ? fileContent.value.slice(0, index).split('\n').length : undefined)
  studio.openWhiteboardExplain(quote, ctx, { path: file, line: sourceLine, version: baseVersion.value })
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
  if (isCanvasReadOnly.value) return
  const anc = focusedAnchor.value
  if (!anc) return
  await pointing.reopenAnchor(anc.id, reopenNote.value.trim() || undefined)
  reopenNote.value = ''
}

async function submitCreate() {
  if (isDrawerReadOnly.value) return
  const wsId = studio.activeWorkspace?.id
  const ownerUserId = activeScopeOwnerUserId.value
  const mode = createMode.value
  const raw = newPath.value.trim().replace(/^\/+/, '').replace(/^\.\//, '').replace(/\/{2,}/g, '/').replace(/\/+$/, '')
  if (!wsId || !mode || !raw || creating.value) return
  const version = workspaceVersion
  const file = fileGeneration()
  const dir = currentDir.value
  const current = () => version === workspaceVersion && dir === currentDir.value &&
    file === fileGeneration() && mode === createMode.value
  creating.value = true
  try {
    const target = dir ? `${dir}/${raw}` : raw
    fileError.value = ''
    if (mode === 'dir') {
      await dispatchCommand('workspace.dir.create', {
        workspaceId: wsId,
        path: target,
        ...(ownerUserId ? { ownerUserId } : {}),
      })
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
        await queryFile(wsId, target, undefined, { ownerUserId })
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
      await dispatchCommand('workspace.file.write', {
        workspaceId: wsId,
        path: target,
        content: '',
        ...(ownerUserId ? { ownerUserId } : {}),
      })
      if (!current()) return
      await loadDir(dir)
      if (!current()) return
      await openFileInternal(target, { fromDirectory: true })
      if (workspaceVersion !== version) return
    }
    createMode.value = null
    newPath.value = ''
  } catch (e: unknown) {
    if (current()) fileError.value = extractErrorMessage(e, tr("新建文件失败"))
  } finally {
    if (workspaceVersion === version) creating.value = false
  }
}

async function removeFile(item: FileNode) {
  if (isDrawerReadOnly.value) return
  const wsId = studio.activeWorkspace?.id
  const ownerUserId = activeScopeOwnerUserId.value
  if (!wsId) return
  if (!window.confirm(tr("删除「{0}」？删除后可短时撤销。", [item.name]))) return
  const version = workspaceVersion
  const epoch = studio.sessionEpoch
  const input = { workspaceId: wsId, path: item.path, ...(ownerUserId ? { ownerUserId } : {}) }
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
    clearFile()
  }
  await loadDir(currentDir.value)
}

watch(
  [() => studio.activeWorkspace?.id, () => studio.sessionEpoch],
  () => {
    workspaceVersion++
    creating.value = false
    createMode.value = null
    newPath.value = ''
  },
  { flush: 'sync' },
)

function onDocPointerDown(ev: Event) {
  if (drawerMenuOpen.value && drawerMenuAnchorEl.value && !drawerMenuAnchorEl.value.contains(ev.target as Node)) {
    drawerMenuOpen.value = false
  }
}

watch(drawerMenuOpen, (open, _, onCleanup) => {
  if (!open) return
  document.addEventListener('pointerdown', onDocPointerDown)
  onCleanup(() => document.removeEventListener('pointerdown', onDocPointerDown))
})

function startCreateFromMenu(mode: 'file' | 'dir') {
  drawerMenuOpen.value = false
  createMode.value = createMode.value === mode ? null : mode
}

function triggerUploadFromMenu() {
  drawerMenuOpen.value = false
  uploadInputEl.value?.click()
}

function closeSurface() {
  if (stage.canvasLens !== 'files') return stage.closeSpoke()
  const backToDirectory = fromDirectory.value
  clearFile()
  if (backToDirectory) dirOpen.value = true
  else stage.closePreview()
}

function openEntry(item: FileNode) {
  if (item.isDir) browseDir(item.path)
  else void openFileInternal(item.path, { fromDirectory: true })
}

function browseDir(path: string) {
  // loadDir records the failed path for the inline retry action.
  void loadDir(path).catch(() => {})
}

function refreshDirFromMenu() {
  drawerMenuOpen.value = false
  void loadDir(currentDir.value).catch(() => {})
}

let unregisterSurfaceCloser: (() => void) | null = null
let unregisterApplyShortcut: (() => void) | null = null

let compact = window.innerWidth <= COMPACT_SPOKE_BREAKPOINT
function resizePreview() {
  const next = window.innerWidth <= COMPACT_SPOKE_BREAKPOINT
  if (next === compact) return
  compact = next
  if (stage.dialoguePreview && !stage.dialoguePinned) stage.dialogueExpanded = !compact
  if (fromDirectory.value && studio.activeFilePath) dirOpen.value = !compact
}

onMounted(() => {
  window.addEventListener('resize', resizePreview)
  unregisterApplyShortcut = registerCommand('canvas.apply', () => {
    if (!isCanvasReadOnly.value && stage.activeSpoke === 'canvas' && stage.canvasLens === 'files'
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
    if (document.querySelector('[role="dialog"], [data-native-overlay="true"]')) return false
    if (stage.canvasLens !== 'files' || stage.autoSlideApproval) return false
    if (compact && dirOpen.value && studio.activeFilePath) {
      dirOpen.value = false
      return true
    }
    if (fromDirectory.value || studio.activeFilePath || loadingFile.value || fileError.value) {
      closeSurface()
      return true
    }
    return false
  })
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', resizePreview)
  unregisterSurfaceDirtyGuard()
  workspaceVersion++
  unregisterApplyShortcut?.()
  unregisterApplyShortcut = null
  if (unregisterSurfaceCloser) {
    unregisterSurfaceCloser()
    unregisterSurfaceCloser = null
  }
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
        <button v-if="showingWeb && !isCanvasReadOnly" type="button" class="inspect-toggle"
          :aria-pressed="inspect" :class="{ active: inspect || before }"
          :title="before ? tr('预览') : tr('正常浏览交互（按住 Alt 可临时点选元素）')"
          @click="before ? compareWeb() : inspect = !inspect">
          <Crosshair v-if="!before" :size="15" />
          {{ before ? tr('改前效果') : tr('指点') }}
        </button>
        <CanvasMore :web="isWebArtifact" :spreadsheet="isTextSpreadsheet" :source="preferSource"
          :compare="pointing.beforeContent.value !== null" :before="before" :download-href="activeDownloadHref"
          @files="stage.canvasLens === 'files' ? dirOpen = true : stage.canvasLens = 'files'"
          @source="preferSource = !preferSource" @compare="compareWeb" @reload="webPreview?.reloadPreview()"
          @external="studio.openFileInNewTab(studio.activeFilePath, targetLine || undefined)" />
        <button type="button" class="icon-btn" :title="tr('关闭画布')" @click="closeSurface">
          <X :size="15" />
        </button>
      </div>
    </div>

    <div v-if="pointing.batchError.value || pointing.notice.value" class="host-toast" role="status" :class="{ err: pointing.batchError.value }">
      {{ pointing.batchError.value || pointing.notice.value }}
    </div>
    <div v-if="draftConflict && stage.canvasLens === 'files'" class="upload-warning" role="alert">
      <details class="disk-comparison" open>
        <summary>{{ tr('磁盘内容已变化。请对照下方草稿合并修改，再确认保存版本。') }}</summary>
        <pre>{{ fileContent }}</pre>
      </details>
      <button type="button" class="btn btn-sm" :disabled="saving" @click="acceptBaseVersion">{{ tr('已核对，继续编辑') }}</button>
    </div>
    <div v-if="positionWarning && stage.canvasLens === 'files' && studio.activeFilePath" class="upload-warning" role="status">
      <span>{{ positionWarning }}</span>
      <button type="button" class="icon-btn" :aria-label="tr('关闭')" @click="positionWarning = ''"><X :size="13" /></button>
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
        :class="{ 'drag-over': dragOver && !isDrawerReadOnly }"
        @dragover.prevent="!isDrawerReadOnly && (dragOver = true)"
        @dragleave="dragOver = false"
        @drop.prevent="(e) => { dragOver = false; if (!isDrawerReadOnly) uploadFiles(e.dataTransfer?.files || null) }"
      >
        <aside v-if="dirOpen || !studio.activeFilePath" class="file-drawer">
          <div class="drawer-bar">
            <button v-if="currentDir" type="button" class="icon-btn drawer-back-btn" :title="tr('上一级')" @click="goUp">
              <ArrowLeft :size="13" />
            </button>
            <span class="mono crumb" :title="`/${currentDir || studio.activeWorkspace?.name || 'root'}`">
              {{ currentDir || studio.activeWorkspace?.name || tr("工作区") }}
            </span>

            <button
              v-if="isDrawerReadOnly"
              type="button"
              class="icon-btn drawer-refresh-btn"
              :title="tr('刷新目录')"
              :aria-label="tr('刷新目录')"
              @click="refreshDirFromMenu"
            >
              <RefreshCw :size="13" />
            </button>
            <div v-else ref="drawerMenuAnchorEl" class="drawer-menu-anchor">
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
            <input v-if="!isDrawerReadOnly" ref="uploadInputEl" type="file" multiple class="sr-only" @change="(e) => uploadFiles((e.target as HTMLInputElement).files)" />
          </div>

          <div v-if="createMode && !isDrawerReadOnly" class="create-row">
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
            @cancel="cancelUpload"
          />

          <div class="drawer-entries">
            <div
              v-for="item in entries"
              :key="item.path"
              class="entry-row"
              :class="{ active: item.path === studio.activeFilePath }"
              role="button"
              tabindex="0"
              @click="openEntry(item)"
              @keydown.enter.self.prevent="openEntry(item)"
              @keydown.space.self.prevent="openEntry(item)"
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
              <button v-if="!isDrawerReadOnly" type="button" class="entry-del" :title="tr('删除')" :aria-label="tr('删除')" @click.stop="removeFile(item)">
                <Trash2 :size="11.5" />
              </button>
            </div>
            <div v-if="dirLoading" class="empty-tip" role="status">{{ tr("正在加载…") }}</div>
            <div v-else-if="failedDir !== null" class="empty-tip" role="alert">
              {{ tr("无法加载目录 {0}", [failedDir || '/']) }}
              <button type="button" class="btn btn-sm" @click="browseDir(failedDir)">{{ tr("重试") }}</button>
            </div>
            <div v-else-if="!entries.length" class="empty-tip">{{ tr("目录为空") }}</div>
          </div>
        </aside>

        <div class="active-surface">
          <div v-if="showWorkspaceSummary && studio.activeWorkspace" class="ws-summary-wrap">
            <ShareSummaryCard
              target-type="workspace"
              :target-id="studio.activeWorkspace.id"
              :owner-user-id="studio.activeWorkspaceOwnerUserId"
              :summary="studio.activeWorkspaceSummary"
              :is-owner="!studio.activeWorkspaceOwnerUserId"
              :owner-name="activeWorkspaceOwnerName"
            />
          </div>
          <div v-if="fileError" class="surface-msg err">
            <span>{{ fileError }}</span>
            <div v-if="activeDownloadHref || canReload" class="surface-msg-actions">
              <a v-if="activeDownloadHref" :href="activeDownloadHref" class="btn btn-primary btn-sm" download>
                <Download :size="13" />
                <span>{{ fileKind === 'archive' ? tr("下载压缩包") : tr("下载文件") }}</span>
              </a>
              <button v-if="canReload" type="button" class="btn btn-outline btn-sm" @click="reloadPage">
                <RefreshCw :size="13" />
                <span>{{ tr("刷新") }}</span>
              </button>
            </div>
          </div>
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
                @click="openEntry(f)"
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
            :inspect="inspect && !isCanvasReadOnly"
            :before="before"
            :read-only="isCanvasReadOnly"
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
            :read-only="isCanvasReadOnly"
            :saving="saving"
            :save-blocked="draftConflict"
            @pick="(p) => { pointing.focusedAnchorId.value = ''; pointing.activePick.value = p }"
            :draft-text="currentDraft?.text"
            @draft="updateDraft"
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
            :read-only="isCanvasReadOnly"
            :owner-user-id="fileOwnerUserId"
            @pick="(p) => { pointing.focusedAnchorId.value = ''; pointing.activePick.value = p }"
            @dirty="draftDirty = $event"
            @updated="(doc) => { docxDoc = doc }"
          />

          <ArchiveSurface
            v-else-if="fileKind === 'archive'"
            :file-size="fileSize"
            :raw-url="fileRawUrl"
            :archive="archiveListing"
          />

          <MediaSurface
            v-else
            :target-page="targetLine"
            :file-path="studio.activeFilePath"
            :kind="fileKind === 'pdf' || fileKind === 'office' || fileKind === 'image' || fileKind === 'audio' || fileKind === 'video' ? fileKind : 'binary'"
            :raw-url="fileRawUrl"
            :preview-url="filePreviewUrl"
            :format="fileFormat"
            :file-size="fileSize"
            :anchors="pointing.fileAnchors.value"
            :enable-pointing="fileKind === 'pdf' || fileKind === 'office' || !isCanvasReadOnly"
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
            <template v-if="!isCanvasReadOnly">
              <div v-if="focusedAnchor.status === 'resolved'" class="av-ops">
                <button type="button" class="btn btn-primary btn-sm" @click="pointing.acceptAnchor(focusedAnchor.id)">
                  <Check :size="12" />
                  <span>{{ tr("接受") }}</span>
                </button>
                <button type="button" class="btn btn-outline btn-sm" v-if="focusedAnchor.snapshotId && focusedAnchor.snapshotId === pointing.rollbackId.value" :disabled="pointing.running.value" @click="pointing.rollbackSnapshot(focusedAnchor.snapshotId)">
                  <RotateCcw :size="12" />
                  <span>{{ tr("撤回本文件") }}</span>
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
            </template>
          </div>

          <ExecutionDock
            v-if="pointing.fileAnchors.value.length || pointing.beforeContent.value !== null"
            :anchors="pointing.fileAnchors.value"
            :open-count="pointing.openAnchors.value.length"
            :resolved-count="pointing.resolvedAnchors.value.length"
            :can-rollback="!!pointing.rollbackId.value"
            :focused-id="pointing.focusedAnchorId.value"
            :pending-ids="pointing.pendingBatchIds.value"
            :running="pointing.running.value"
            :has-inline-diff="pointing.beforeContent.value !== null"
            :show-inline-diff="pointing.showInlineDiff.value"
            :read-only="isCanvasReadOnly"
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
        :read-only="isCanvasReadOnly"
        :owner-user-id="activeScopeOwnerUserId"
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
      :read-only="isCanvasReadOnly"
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
  flex: none;
  align-self: center;
  max-width: 96%;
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
.disk-comparison { min-width: 0; flex: 1; }
.disk-comparison summary { cursor: pointer; }
.disk-comparison pre { max-height: 22vh; overflow: auto; white-space: pre-wrap; overflow-wrap: anywhere; user-select: text; }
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
.ws-summary-wrap {
  padding: 6px 16px 4px;
  flex-shrink: 0;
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
  flex-direction: column;
  text-align: center;
  gap: 12px;
}
.surface-msg-actions {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-wrap: wrap;
  gap: 8px;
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
  translate: -50% 0;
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
  .entry-del,
  .entry-download {
    opacity: 0.72;
  }
  .quick-file-chip:hover {
    transform: none;
  }
}
</style>
