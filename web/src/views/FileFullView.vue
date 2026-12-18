<script setup lang="ts">
import { t as tr } from '@/i18n'
import { usePreviewRecovery } from '@/surfaces/usePreviewRecovery'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import {
  ArrowLeft,
  Check,
  Code2,
  Copy,
  Download,
  Eye,
  FileText,
  Folder,
  Moon,
  RefreshCw,
  Save,
  Sun,
} from 'lucide-vue-next'
import { apiGet, dispatchCommand, isAbortError } from '@/kernel/protocol'
import { renderMarkdown } from '@/kernel/markdown'
import type { FileNode } from '@/kernel/types'
import { useAuthStore } from '@/stores/auth'
import { fileDownloadUrl, formatFileBytes } from '@/utils/fileRenderers'
import { highlightCodeToLinesAsync } from '@/utils/codeHighlight'
import { registerCommand, runLocalShortcut } from '@/shortcuts/registry'
import { useShortcutPreferences } from '@/shortcuts/preferences'

const ArchiveSurface = defineAsyncComponent(() => import('@/surfaces/ArchiveSurface.vue'))
const DocxSurface = defineAsyncComponent(() => import('@/surfaces/DocxSurface.vue'))
const MediaSurface = defineAsyncComponent(() => import('@/surfaces/MediaSurface.vue'))
const SpreadsheetSurface = defineAsyncComponent(() => import('@/surfaces/SpreadsheetSurface.vue'))
const WebSurface = defineAsyncComponent(() => import('@/surfaces/WebSurface.vue'))

const auth = useAuthStore()
const stopShortcutPrefs = useShortcutPreferences(() => auth.user?.username)
const pageEl = ref<HTMLElement | null>(null)
let unregisterSaveShortcut: (() => void) | null = null

const params = new URLSearchParams(window.location.search)
const workspaceId = ref(params.get('workspaceId') || '')
const currentPath = ref(params.get('path') || '')
const parsedLine = Number(params.get('line'))
const targetLine = ref<number | null>(Number.isFinite(parsedLine) && parsedLine > 0 ? parsedLine : null)

const loading = ref(true)
const error = ref('')
const { canReload, reloadPage } = usePreviewRecovery(error)
const kind = ref<'text' | 'docx' | 'office' | 'spreadsheet' | 'archive' | 'image' | 'pdf' | 'audio' | 'video' | 'binary' | 'dir'>('text')
const fileSize = ref(0)
const content = ref('')
const hasInlineContent = ref(false)
const rawUrl = ref('')
const previewUrl = ref('')
const fileFormat = ref('')
const docxDoc = ref<any>(null)
const archiveListing = ref<any>(null)
const dirEntries = ref<FileNode[]>([])
const showSource = ref(Boolean(targetLine.value))
const editMode = ref(false)
const dirty = ref(false)
const saving = ref(false)
const copied = ref(false)
const readerEl = ref<HTMLElement | null>(null)

const LINE_CHUNK_SIZE = 50
const isMarkdown = computed(() => /\.(md|markdown)$/i.test(currentPath.value))
const isWebArtifact = computed(() => /\.(html|htm|svg)$/i.test(currentPath.value))
const isTextSpreadsheet = computed(
  () => kind.value === 'spreadsheet' && hasInlineContent.value && /\.(csv|tsv)$/i.test(currentPath.value),
)
const isReadOnlyExternal = computed(() => currentPath.value.startsWith('/'))
const lines = computed(() => content.value.split('\n'))
const lineChunks = computed(() => {
  const list = lines.value
  const chunks: { start: number; items: string[] }[] = []
  for (let i = 0; i < list.length; i += LINE_CHUNK_SIZE) {
    chunks.push({ start: i, items: list.slice(i, i + LINE_CHUNK_SIZE) })
  }
  return chunks
})
const highlightedLines = shallowRef<string[] | null>(null)
let highlightSeq = 0
let loadSeq = 0
let baseVersion: string | undefined
let copiedTimer: ReturnType<typeof setTimeout> | undefined
const saveError = ref('')
let loadAbortCtrl: AbortController | null = null

watch(
  () => [content.value, currentPath.value, isMarkdown.value && !showSource.value] as const,
  ([src, filePath, skipCode]) => {
    const seq = ++highlightSeq
    if (skipCode || !src) {
      highlightedLines.value = null
      return
    }
    void highlightCodeToLinesAsync(src, filePath).then((res) => {
      if (seq === highlightSeq) highlightedLines.value = res
    })
  },
  { immediate: true },
)

const downloadHref = computed(() => {
  if (!rawUrl.value) return ''
  return `${rawUrl.value}${rawUrl.value.includes('?') ? '&' : '?'}download=1`
})
const renderedMarkdown = computed(() => (isMarkdown.value ? renderMarkdown(content.value) : ''))
const isFullHeightSurface = computed(
  () =>
    kind.value === 'pdf' ||
    kind.value === 'office' ||
    kind.value === 'docx' ||
    kind.value === 'archive' ||
    kind.value === 'image' ||
    kind.value === 'audio' ||
    kind.value === 'video' ||
    kind.value === 'binary' ||
    (kind.value === 'spreadsheet' && !(isTextSpreadsheet.value && (showSource.value || editMode.value))) ||
    (kind.value === 'text' && isWebArtifact.value && !showSource.value && !editMode.value),
)
const displayName = computed(() => {
  const parts = currentPath.value.split('/').filter(Boolean)
  return parts[parts.length - 1] || currentPath.value || tr("文件")
})

function updatePageMeta() {
  document.title = tr("{0} · im 小明", [displayName.value])
  const next = new URLSearchParams({ view: 'file', path: currentPath.value })
  if (workspaceId.value) next.set('workspaceId', workspaceId.value)
  if (targetLine.value) next.set('line', String(targetLine.value))
  window.history.replaceState(null, '', `/?${next.toString()}`)
}

async function loadPath(pathToLoad = currentPath.value, lineToJump = targetLine.value) {
  if (saving.value || (dirty.value && !window.confirm(tr("刷新会丢弃未保存的修改，继续吗？")))) return
  saveError.value = ''
  loadAbortCtrl?.abort()
  const seq = ++loadSeq
  if (!pathToLoad) {
    loadAbortCtrl = null
    error.value = tr("缺少文件路径")
    loading.value = false
    return
  }
  const ctrl = typeof AbortController !== 'undefined' ? new AbortController() : null
  loadAbortCtrl = ctrl
  loading.value = true
  error.value = ''
  try {
    const res = await apiGet<any>(
      `/api/query/file?workspaceId=${encodeURIComponent(workspaceId.value)}&path=${encodeURIComponent(pathToLoad)}`,
      ctrl ? { signal: ctrl.signal } : undefined,
    )
    if (seq !== loadSeq) return
    const resolvedPath = res.path || pathToLoad
    const resolvedKind = res.kind || 'text'

    if (resolvedKind === 'dir') {
      const dirParam = resolvedPath === '.' ? '' : resolvedPath
      const listRes = await apiGet<{ entries: FileNode[] }>(
        `/api/query/files?workspaceId=${encodeURIComponent(workspaceId.value)}&path=${encodeURIComponent(dirParam)}`,
        ctrl ? { signal: ctrl.signal } : undefined,
      )
      if (seq !== loadSeq) return
      currentPath.value = resolvedPath
      targetLine.value = lineToJump
      kind.value = 'dir'
      fileSize.value = Number(res.size || 0)
      rawUrl.value = ''
      previewUrl.value = ''
      fileFormat.value = ''
      archiveListing.value = null
      hasInlineContent.value = false
      dirEntries.value = listRes.entries || []
      content.value = ''
      docxDoc.value = null
      editMode.value = false
      dirty.value = false
      updatePageMeta()
    } else {
      baseVersion = res.version
      const inlineContent = typeof res.content === 'string'
      currentPath.value = resolvedPath
      targetLine.value = lineToJump
      kind.value = resolvedKind
      fileSize.value = Number(res.size || 0)
      rawUrl.value = res.rawUrl || ''
      previewUrl.value = res.previewUrl || ''
      fileFormat.value = res.format || ''
      archiveListing.value = res.archive || null
      updatePageMeta()

      if (kind.value === 'docx') {
        docxDoc.value = res.document || null
        content.value = ''
        hasInlineContent.value = false
        editMode.value = false
        dirty.value = false
      } else if (kind.value === 'spreadsheet') {
        docxDoc.value = null
        hasInlineContent.value = inlineContent
        content.value = inlineContent ? res.content : ''
        editMode.value = false
        dirty.value = false
        showSource.value = Boolean(lineToJump && lineToJump > 0 && inlineContent && content.value)
      } else if (kind.value === 'text') {
        hasInlineContent.value = inlineContent
        content.value = inlineContent ? res.content : ''
        docxDoc.value = null
        editMode.value = false
        dirty.value = false
        if (lineToJump && lineToJump > 0) {
          showSource.value = true
          void nextTick(() => {
            if (seq !== loadSeq) return
            const row = readerEl.value?.querySelector(`[data-line="${lineToJump}"]`) as HTMLElement | null
            row?.scrollIntoView({ behavior: 'smooth', block: 'center' })
          })
        }
      } else {
        content.value = ''
        docxDoc.value = null
        hasInlineContent.value = false
        editMode.value = false
        dirty.value = false
      }
    }
  } catch (e: any) {
    if (isAbortError(e) || seq !== loadSeq) return
    error.value = e?.message || tr("无法加载文件")
  } finally {
    if (loadAbortCtrl === ctrl) loadAbortCtrl = null
    if (seq === loadSeq) {
      loading.value = false
    }
  }
}

async function saveFile() {
  if (!workspaceId.value || !currentPath.value || isReadOnlyExternal.value || saving.value) return
  if (kind.value === 'spreadsheet' && !hasInlineContent.value) return
  if (loading.value || !hasInlineContent.value) return
  const submitted = content.value
  const seq = loadSeq
  saveError.value = ''
  saving.value = true
  try {
    const saved = await dispatchCommand<{ version: string }>('workspace.file.write', {
      workspaceId: workspaceId.value,
      path: currentPath.value,
      content: submitted,
      version: baseVersion,
    })
    if (seq !== loadSeq) return
    baseVersion = saved.version
    dirty.value = content.value !== submitted
  } catch (e: any) {
    if (seq === loadSeq) saveError.value = e?.message || tr("保存失败")
  } finally {
    saving.value = false
  }
}

async function copyPath() {
  const loc = targetLine.value ? `${currentPath.value}:${targetLine.value}` : currentPath.value
  const seq = loadSeq
  await navigator.clipboard?.writeText(loc).catch(() => {})
  if (seq !== loadSeq) return
  copied.value = true
  clearTimeout(copiedTimer)
  copiedTimer = setTimeout(() => { copied.value = false }, 1500)
}

function goUpDir() {
  const parts = currentPath.value.split('/').filter(Boolean)
  parts.pop()
  void loadPath(parts.join('/') || '.', null)
}

function openDirItem(item: FileNode) {
  if (item.isDir) {
    void loadPath(item.path, null)
  } else {
    const q = new URLSearchParams({ view: 'file', path: item.path })
    if (workspaceId.value) q.set('workspaceId', workspaceId.value)
    window.open(`${window.location.origin}/?${q.toString()}`, '_blank')
  }
}

function downloadHrefFor(path: string) {
  return fileDownloadUrl(workspaceId.value, path)
}

function onMarkdownClick(e: MouseEvent) {
  const refEl = (e.target as HTMLElement | null)?.closest('[data-file-path]') as HTMLElement | null
  if (!refEl) return
  e.preventDefault()
  const p = refEl.getAttribute('data-file-path') || ''
  const l = refEl.getAttribute('data-file-line')
  if (!p) return
  const q = new URLSearchParams({ view: 'file', path: p })
  if (workspaceId.value) q.set('workspaceId', workspaceId.value)
  if (l) q.set('line', l)
  window.open(`${window.location.origin}/?${q.toString()}`, '_blank')
}

function onCodeWrapClick(e: MouseEvent) {
  const row = (e.target as HTMLElement | null)?.closest<HTMLElement>('[data-line]')
  if (!row) return
  const line = Number(row.dataset.line)
  if (Number.isFinite(line) && line > 0) targetLine.value = line
}

onMounted(() => {
  unregisterSaveShortcut = registerCommand('file.save', () => {
    if (editMode.value && dirty.value) void saveFile()
  }, pageEl.value)
  void loadPath(currentPath.value, targetLine.value)
})

onBeforeUnmount(() => {
  loadSeq++
  highlightSeq++
  clearTimeout(copiedTimer)
  loadAbortCtrl?.abort()
  unregisterSaveShortcut?.()
  stopShortcutPrefs()
})
</script>

<template>
  <div ref="pageEl" class="full-file-page" @keydown="runLocalShortcut($event, 'file')">
    <header class="ff-bar" data-native-drag="true">
      <div class="ff-left" data-native-no-drag="true">
        <button v-if="kind === 'dir' && currentPath && currentPath !== '.'" type="button" class="icon-btn" :title="tr('上一级')" @click="goUpDir">
          <ArrowLeft :size="15" />
        </button>
        <Folder v-if="kind === 'dir'" :size="15" class="ff-ic" />
        <FileText v-else :size="15" class="ff-ic" />
        <span class="ff-path mono" :title="currentPath">{{ currentPath }}</span>
        <span v-if="targetLine" class="pill mono">L{{ targetLine }}</span>
        <span v-if="isReadOnlyExternal" class="pill">{{ tr("只读") }}</span>
      </div>

      <div class="ff-ops" data-native-no-drag="true">
        <span v-if="saveError" role="alert" class="ff-error">{{ saveError }}</span>
        <a
          v-if="downloadHref && kind !== 'dir'"
          :href="downloadHref"
          class="btn btn-ghost btn-sm"
          download
        >
          <Download :size="13" />
          <span>{{ tr("下载") }}</span>
        </a>

        <button type="button" class="btn btn-ghost btn-sm" @click="copyPath">
          <Check v-if="copied" :size="13" />
          <Copy v-else :size="13" />
          <span>{{ copied ? tr("已复制") : tr("复制路径") }}</span>
        </button>

        <button
          v-if="((kind === 'text' && (isMarkdown || isWebArtifact)) || isTextSpreadsheet) && !editMode"
          type="button"
          class="btn btn-ghost btn-sm"
          @click="showSource = !showSource"
        >
          <Eye v-if="showSource" :size="13" />
          <Code2 v-else :size="13" />
          <span>{{ showSource ? (isTextSpreadsheet ? tr("表格视图") : isWebArtifact ? tr("预览视图") : tr("阅读视图")) : tr("源码视图") }}</span>
        </button>

        <button
          v-if="(kind === 'text' || isTextSpreadsheet) && !isReadOnlyExternal"
          type="button"
          class="btn btn-ghost btn-sm"
          @click="editMode = !editMode"
        >
          <Eye v-if="editMode" :size="13" />
          <Code2 v-else :size="13" />
          <span>{{ editMode ? tr("退出编辑") : tr("编辑") }}</span>
        </button>

        <button
          v-if="(kind === 'text' || isTextSpreadsheet) && editMode && !isReadOnlyExternal"
          type="button"
          class="btn btn-primary btn-sm"
          :disabled="!dirty || saving"
          @click="saveFile"
        >
          <Save :size="13" />
          <span>{{ saving ? tr("保存中…") : tr("保存") }}</span>
        </button>

        <button type="button" class="icon-btn" :title="tr('刷新')" :aria-label="tr('刷新')" @click="loadPath(currentPath, targetLine)">
          <RefreshCw :size="14" />
        </button>

        <button type="button" class="icon-btn" :title="tr('切换主题')" :aria-label="tr('切换主题')" @click="auth.toggleTheme">
          <Sun v-if="auth.theme === 'dark'" :size="14" />
          <Moon v-else :size="14" />
        </button>
      </div>
    </header>

    <main class="ff-body" :class="{ 'is-surface': isFullHeightSurface && !loading && !error }">
      <div v-if="loading" class="ff-state">{{ tr("正在加载文件…") }}</div>
      <div v-else-if="error" class="ff-state ff-error">{{ error }} <button v-if="canReload" type="button" @click="reloadPage">{{ tr("刷新") }}</button></div>

      <div v-else-if="kind === 'dir'" class="ff-dir-wrap">
        <div
          v-for="item in dirEntries"
          :key="item.path"
          class="ff-dir-row"
          role="button"
          tabindex="0"
          @click="openDirItem(item)"
          @keydown.enter.prevent="openDirItem(item)"
          @keydown.space.prevent="openDirItem(item)"
        >
          <Folder v-if="item.isDir" :size="15" class="ff-ic" />
          <FileText v-else :size="15" class="ff-ic" />
          <span class="ff-dir-name">{{ item.name }}</span>
          <span v-if="!item.isDir && item.size" class="mono ff-dir-size">{{ formatFileBytes(item.size) }}</span>
          <a
            v-if="!item.isDir"
            :href="downloadHrefFor(item.path)"
            class="icon-btn ff-dir-download"
            :title="tr('下载')"
            :aria-label="tr('下载 {0}', [item.name])"
            download
            @click.stop
          >
            <Download :size="13" />
          </a>
        </div>
        <div v-if="!dirEntries.length" class="ff-state">{{ tr("目录为空") }}</div>
      </div>

      <DocxSurface
        v-else-if="kind === 'docx'"
        :workspace-id="workspaceId"
        :file-path="currentPath"
        :document-model="docxDoc"
        :raw-url="rawUrl"
        :preview-url="previewUrl"
        :read-only="isReadOnlyExternal"
        @updated="(doc) => { docxDoc = doc }"
      />

      <SpreadsheetSurface
        v-else-if="kind === 'spreadsheet' && !(isTextSpreadsheet && (showSource || editMode))"
        :file-path="currentPath"
        :format="fileFormat"
        :raw-url="rawUrl"
        :preview-url="previewUrl"
        :content="content"
        :allow-source-toggle="isTextSpreadsheet"
        @toggle-source="showSource = true"
      />

      <ArchiveSurface
        v-else-if="kind === 'archive'"
        :file-path="currentPath"
        :file-size="fileSize"
        :raw-url="rawUrl"
        :archive="archiveListing"
      />

      <MediaSurface
        v-else-if="kind === 'pdf' || kind === 'office' || kind === 'image' || kind === 'audio' || kind === 'video' || kind === 'binary'"
        :file-path="currentPath"
        :kind="kind"
        :raw-url="rawUrl"
        :preview-url="previewUrl"
        :format="fileFormat"
        :file-size="fileSize"
        :enable-pointing="false"
      />

      <textarea
        v-else-if="editMode"
        v-model="content"
        class="ff-editor mono"
        spellcheck="false"
        @input="dirty = true"
      />

      <WebSurface
        v-else-if="isWebArtifact && !showSource"
        :file-path="currentPath"
        :content="content"
        :anchors="[]"
        :before-content="null"
      />

      <article
        v-else-if="isMarkdown && !showSource"
        class="ff-doc-wrap prose"
        @click="onMarkdownClick"
        v-html="renderedMarkdown"
      />

      <div v-else ref="readerEl" class="ff-code-wrap mono" @click="onCodeWrapClick">
        <div v-for="chunk in lineChunks" :key="chunk.start" class="ff-code-chunk">
          <div
            v-for="(line, offset) in chunk.items"
            :key="chunk.start + offset"
            class="ff-code-line"
            :data-line="chunk.start + offset + 1"
            :class="{ jumped: targetLine === chunk.start + offset + 1 }"
          >
            <span class="ff-ln">{{ chunk.start + offset + 1 }}</span>
            <span v-if="highlightedLines" class="ff-code-text hljs-code" v-html="highlightedLines[chunk.start + offset] ?? ' '" />
            <span v-else class="ff-code-text">{{ line || ' ' }}</span>
          </div>
        </div>
      </div>
    </main>
  </div>
</template>

<style scoped>
.full-file-page {
  height: 100vh;
  height: 100dvh;
  width: 100%;
  display: flex;
  flex-direction: column;
  background-color: var(--glass-ambient-base);
  background-image: var(--glass-stage-reflection), var(--glass-ambient);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ff-bar {
  height: calc(48px + var(--safe-top));
  padding: var(--safe-top) max(16px, var(--safe-right)) 0 max(16px, var(--safe-left));
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  border-bottom: 1px solid var(--glass-header-border);
  background: var(--glass-bg-elevated);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
  box-shadow: var(--glass-header-shadow);
  flex-shrink: 0;
}
.ff-left {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.ff-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.ff-path {
  font-size: 13px;
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ff-ops {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}
.ff-body {
  flex: 1;
  min-height: 0;
  overflow: auto;
  background: transparent;
}
.ff-body.is-surface {
  overflow: hidden;
  display: flex;
  flex-direction: column;
}
.ff-body.is-surface > * {
  flex: 1;
  min-height: 0;
}
.ff-state {
  padding: 64px 20px;
  text-align: center;
  font-size: 13.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.ff-error {
  color: var(--danger);
}
.ff-doc-wrap {
  max-width: 880px;
  margin: 24px auto 48px;
  padding: 32px 36px 48px;
  border-radius: 18px;
  background: var(--glass-frosted-card-bg);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
}
.ff-code-chunk {
  content-visibility: auto;
  contain-intrinsic-size: auto 1100px;
}
.ff-editor {
  width: 100%;
  height: 100%;
  border: none;
  outline: none;
  resize: none;
  padding: 20px 28px;
  background: color-mix(in srgb, var(--bg-surface) 90%, transparent);
  color: var(--ink-primary);
  font-size: 13.5px;
  line-height: 1.65;
}
.ff-code-wrap {
  min-height: 100%;
  padding: 16px 0 64px;
  background: color-mix(in srgb, var(--bg-surface) 84%, transparent);
  font-size: 13px;
  line-height: 1.65;
}
.ff-code-line {
  display: flex;
  align-items: flex-start;
  padding: 0 24px 0 0;
}
.ff-code-line:hover {
  background: color-mix(in srgb, var(--accent-color) 6%, transparent);
}
.ff-code-line.jumped {
  background: var(--accent-soft);
  box-shadow: inset 3px 0 0 var(--accent-color);
}
.ff-ln {
  width: 58px;
  flex-shrink: 0;
  text-align: right;
  padding-right: 16px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  user-select: none;
  font-size: 12px;
}
.ff-code-text {
  flex: 1;
  white-space: pre-wrap;
  word-break: break-word;
}
.ff-dir-wrap {
  max-width: 820px;
  margin: 24px auto;
  padding: 16px 18px;
  border-radius: 16px;
  background: var(--glass-frosted-card-bg);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.ff-dir-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 12px;
  border-radius: var(--radius-sm);
  cursor: pointer;
  font-size: 13.5px;
  transition: background 120ms var(--ease-out);
}
.ff-dir-row:hover {
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}
.ff-dir-name {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ff-dir-size {
  font-size: 11.5px;
  color: var(--ink-muted);
}
.ff-dir-download {
  opacity: 0.55;
  flex-shrink: 0;
}
.ff-dir-download:hover,
.ff-dir-download:focus-visible {
  opacity: 1;
  color: var(--accent-color);
}

@media (max-width: 720px) {
  .ff-bar {
    gap: 6px;
    padding: var(--safe-top) max(10px, var(--safe-right)) 0 max(10px, var(--safe-left));
  }
  .ff-left {
    flex: 1;
    gap: 6px;
  }
  .ff-ops {
    gap: 3px;
  }
  .ff-ops .btn:not(.btn-primary) span {
    display: none;
  }
  .ff-ops .btn:not(.btn-primary) {
    width: 32px;
    padding: 0;
  }
  .ff-body {
    -webkit-overflow-scrolling: touch;
  }
  .ff-doc-wrap {
    margin: 12px 10px calc(28px + var(--safe-bottom));
    padding: 18px 16px 28px;
    border-radius: 14px;
  }
  .ff-dir-wrap {
    margin: 12px 10px calc(24px + var(--safe-bottom));
    padding: 10px;
    border-radius: 14px;
  }
  .ff-editor {
    padding: 14px;
    font-size: 16px;
  }
  .ff-code-wrap {
    padding: 10px 0 calc(40px + var(--safe-bottom));
    font-size: 12px;
  }
  .ff-code-line {
    padding: 0 12px 0 0;
  }
  .ff-ln {
    width: 40px;
    padding-right: 10px;
  }
}
</style>
