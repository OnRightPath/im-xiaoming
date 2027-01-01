<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Code2, Eye, GitCompare, Save } from 'lucide-vue-next'
import { renderMarkdown } from '@/kernel/markdown'
import type { AnchorView } from '@/kernel/types'
import { extractCleanSelectionText, extractSurroundingContext } from '@/utils/selectionText'
import { createSelectionCapture } from '@/utils/selectionCapture'
import { highlightHtmlAnchors } from '@/utils/highlightHtmlAnchors'
import { chunkLines, useCodeLines } from './useFilePreview'
import { computeLineDiff } from '@/pointing/inlineDiff'
import type { PointPick, SymbolAction } from '@/pointing/types'
import { registerCommand, runLocalShortcut } from '@/shortcuts/registry'

const props = defineProps<{
  filePath: string
  content: string
  draftText?: string
  anchors: AnchorView[]
  beforeContent: string | null
  showInlineDiff: boolean
  targetLine?: number | null
  readOnly?: boolean
  saving?: boolean
  saveBlocked?: boolean
}>()

const emit = defineEmits<{
  pick: [p: PointPick]
  directEdit: [content: string]
  dirty: [value: boolean]
  draft: [text: string]
  focusAnchor: [id: string]
  openFileRef: [payload: { path: string; line?: number }]
  toggleDiff: []
}>()

const editMode = ref(!props.readOnly && (!props.targetLine || props.draftText !== undefined))
const showCode = ref(false)
const draft = ref(props.draftText ?? props.content)
const editorText = computed({
  get: () => draft.value,
  set(text: string) {
    draft.value = text
    emit('draft', text)
  },
})
const readerEl = ref<HTMLElement | null>(null)
const surfaceEl = ref<HTMLElement | null>(null)
let unregisterSaveShortcut: (() => void) | null = null

watch(
  [() => props.filePath, () => props.content, () => props.readOnly],
  ([path, content, readOnly], [oldPath, oldContent]) => {
    const clean = props.draftText === undefined && draft.value === oldContent
    if (path !== oldPath || readOnly || clean) draft.value = content
    if (path !== oldPath || readOnly) editMode.value = !readOnly && !props.targetLine
  },
)

watch(
  () => props.targetLine,
  (line) => {
    if (line && line > 0) {
      editMode.value = false
      showCode.value = true
      void nextTick(() => {
        const row = readerEl.value?.querySelector(`[data-line="${line}"]`) as HTMLElement | null
        row?.scrollIntoView({ behavior: 'smooth', block: 'center' })
      })
    }
  },
  { immediate: true },
)

const isMarkdown = computed(() => /\.(md|markdown)$/i.test(props.filePath))
const dirty = computed(() => draft.value !== props.content)
watch(dirty, value => emit('dirty', value), { flush: 'sync' })
const { lines, lineChunks, highlightedLines } = useCodeLines(
  () => props.content, () => props.filePath, () => isMarkdown.value && !showCode.value,
)
let touchSelTimer: ReturnType<typeof setTimeout> | null = null
let touchMoved = false
const selectionCapture = createSelectionCapture()

onBeforeUnmount(() => {
  unregisterSaveShortcut?.()
  selectionCapture.cancel()
  if (touchSelTimer !== null) {
    clearTimeout(touchSelTimer)
    touchSelTimer = null
  }
})

onMounted(() => {
  unregisterSaveShortcut = registerCommand('file.save', saveDirect, surfaceEl.value)
})

const inlineDiff = computed(() => {
  if (props.beforeContent === null) return null
  return computeLineDiff(props.beforeContent, props.content)
})

const diffChunks = computed(() => chunkLines(inlineDiff.value?.lines ?? []))

const symbolActions = computed<SymbolAction[]>(() =>
  isMarkdown.value
    ? [
        { id: 'shrink', glyph: 'shrink', tooltip: tr("→← 精简表述，去掉冗余词句"), intent: 'edit', prompt: tr("精简这段表述，保留核心信息，去掉冗余词句") },
        { id: 'expand', glyph: 'expand', tooltip: tr("←→ 展开讲透，补充逻辑或例子"), intent: 'edit', prompt: tr("展开这段内容，补充具体逻辑或例子使其更清楚") },
      ]
    : [
        { id: 'shrink', glyph: 'shrink', tooltip: tr("→← 精简重构这段实现"), intent: 'edit', prompt: tr("优化精简此处代码实现，保持行为不变但更清晰简洁") },
        { id: 'expand', glyph: 'expand', tooltip: tr("←→ 补全边界检查与错误处理"), intent: 'edit', prompt: tr("检查此处边界条件与潜在异常并完善实现") },
      ],
)

interface LineAnchorMeta {
  firstId: string
  hasOpen: boolean
  hasResolved: boolean
  hasDelete: boolean
}

const anchorMetaByLine = computed(() => {
  const map = new Map<number, LineAnchorMeta>()
  for (const a of props.anchors) {
    if (!a.line || a.line <= 0) continue
    const prev = map.get(a.line)
    const isOpen = a.status === 'open'
    const isResolved = a.status === 'resolved'
    const isDelete = isOpen && a.intent === 'delete'
    if (!prev) {
      map.set(a.line, {
        firstId: a.id,
        hasOpen: isOpen,
        hasResolved: isResolved,
        hasDelete: isDelete,
      })
    } else {
      prev.hasOpen = prev.hasOpen || isOpen
      prev.hasResolved = prev.hasResolved && isResolved
      prev.hasDelete = prev.hasDelete || isDelete
    }
  }
  return map
})

const renderedMarkdown = computed(() => (isMarkdown.value ? renderMarkdown(props.content) : ''))

const highlightedMarkdown = computed(() =>
  highlightHtmlAnchors(renderedMarkdown.value, props.anchors),
)

function countOccurrences(haystack: string, needle: string): number {
  if (!needle) return 0
  let count = 0
  let pos = 0
  while ((pos = haystack.indexOf(needle, pos)) !== -1) {
    count++
    pos += needle.length
    if (count > 2) break
  }
  return count
}

function buildContext(quote: string): { prefix?: string; suffix?: string } {
  const idx = props.content.indexOf(quote)
  if (idx < 0) return {}
  return {
    prefix: props.content.slice(Math.max(0, idx - 32), idx),
    suffix: props.content.slice(idx + quote.length, idx + quote.length + 32),
  }
}

function onSelectText(lineNum = 0) {
  const sel = window.getSelection()
  const raw = extractCleanSelectionText(sel)
  const quote = raw.trim()
  if (quote.length < 2 || !props.filePath) return
  const rect = sel?.rangeCount ? sel.getRangeAt(0).getBoundingClientRect() : null
  if (!rect || (rect.width === 0 && rect.height === 0)) return
  const ctx = buildContext(quote)
  const canDirectDelete = !props.readOnly && countOccurrences(props.content, quote) === 1
  emit('pick', {
    target: {
      kind: 'text',
      file: props.filePath,
      line: lineNum || undefined,
      quote: quote.slice(0, 1200),
      ...ctx,
    },
    rect: { x: rect.left + rect.width / 2, y: rect.top, bottom: rect.bottom + 10 },
    symbolActions: symbolActions.value,
    canDirectDelete,
    surroundingContext: extractSurroundingContext(props.content, quote, 1800),
  })
}

function onSelectTextTouch(lineNum = 0) {
  if (touchMoved) return
  if (touchSelTimer !== null) clearTimeout(touchSelTimer)
  touchSelTimer = setTimeout(() => {
    touchSelTimer = null
    onSelectText(lineNum)
  }, 120)
}

function onTouchStartGuard() {
  touchMoved = false
  if (touchSelTimer !== null) {
    clearTimeout(touchSelTimer)
    touchSelTimer = null
  }
}

function onTouchMoveGuard() {
  touchMoved = true
  if (touchSelTimer !== null) {
    clearTimeout(touchSelTimer)
    touchSelTimer = null
  }
}

function resolveLineNumberFromEvent(ev: Event): number {
  const row = (ev.target as HTMLElement | null)?.closest<HTMLElement>('[data-line]')
  if (!row) return 0
  const n = Number(row.dataset.line)
  return Number.isFinite(n) && n > 0 ? n : 0
}

function onMarkdownMouseUp(ev: MouseEvent) {
  selectionCapture.handleMouseUp(ev, () => onSelectText(0), ev.currentTarget as Element | null)
}

function onCodeMouseUp(ev: MouseEvent) {
  const lineNum = resolveLineNumberFromEvent(ev)
  selectionCapture.handleMouseUp(ev, () => onSelectText(lineNum), ev.currentTarget as Element | null)
}

function onCodeTouchEnd(ev: TouchEvent) {
  onSelectTextTouch(resolveLineNumberFromEvent(ev))
}

function onCodeClick(ev: MouseEvent) {
  const btn = (ev.target as HTMLElement | null)?.closest<HTMLElement>('.ln-btn')
  if (!btn) return
  const lineNum = resolveLineNumberFromEvent(ev)
  if (!lineNum) return
  onLineClick(lineNum, lines.value[lineNum - 1] || '', btn)
}

function onLineClick(lineNum: number, lineText: string, anchorEl: HTMLElement) {
  const existing = anchorMetaByLine.value.get(lineNum)
  if (existing) {
    emit('focusAnchor', existing.firstId)
    return
  }
  if (props.readOnly) return
  const rect = anchorEl.getBoundingClientRect()
  const quote = lineText.trim() || tr("第 {0} 行", [lineNum])
  emit('pick', {
    target: {
      kind: 'text',
      file: props.filePath,
      line: lineNum,
      quote,
      ...buildContext(quote),
    },
    rect: { x: rect.left + 140, y: rect.top, bottom: rect.bottom + 10 },
    symbolActions: symbolActions.value,
    canDirectDelete: !props.readOnly && Boolean(lineText.trim()) && countOccurrences(props.content, lineText) === 1,
    surroundingContext: extractSurroundingContext(props.content, quote, 1800),
  })
}

function onMarkdownClick(ev: MouseEvent) {
  const target = ev.target as HTMLElement | null
  const fileRefEl = target?.closest('[data-file-path]') as HTMLElement | null
  if (fileRefEl) {
    ev.preventDefault()
    const p = fileRefEl.getAttribute('data-file-path') || ''
    const lineRaw = fileRefEl.getAttribute('data-file-line')
    const line = lineRaw ? Number(lineRaw) : undefined
    if (p) emit('openFileRef', { path: p, line: Number.isFinite(line) ? line : undefined })
    return
  }
  const mark = target?.closest('[data-anchor-id]') as HTMLElement | null
  if (!mark) return
  const id = mark.getAttribute('data-anchor-id')
  if (id) emit('focusAnchor', id)
}

function saveDirect() {
  if (!dirty.value || props.readOnly || props.saving || props.saveBlocked) return
  emit('directEdit', draft.value)
}

function onEditorSelection(ev: MouseEvent | TouchEvent) {
  const area = ev.currentTarget as HTMLTextAreaElement
  if (dirty.value || area.selectionStart === area.selectionEnd) return
  const quote = area.value.slice(area.selectionStart, area.selectionEnd).trim()
  if (!quote) return
  const rect = area.getBoundingClientRect()
  const point = 'changedTouches' in ev ? ev.changedTouches[0] : ev
  emit('pick', {
    target: { kind: 'text', file: props.filePath, quote: quote.slice(0, 1200),
      line: area.value.slice(0, area.selectionStart).split('\n').length, ...buildContext(quote) },
    rect: { x: point?.clientX ?? rect.left, y: point?.clientY ?? rect.top, bottom: (point?.clientY ?? rect.top) + 12 },
    symbolActions: symbolActions.value,
    canDirectDelete: quote.length <= 1200 && countOccurrences(props.content, quote) === 1,
    surroundingContext: extractSurroundingContext(props.content, quote, 1800),
  })
}

function onTextareaKeydown(ev: KeyboardEvent) {
  runLocalShortcut(ev, 'file')
}
</script>

<template>
  <div ref="surfaceEl" class="doc-surface">
    <div v-if="inlineDiff?.changed || isMarkdown || !readOnly || readOnly" class="doc-float-bar">
      <div class="sub-left">
        <span v-if="readOnly" class="pill doc-ro-pill">{{ tr("只读") }}</span>
        <span v-if="inlineDiff?.changed" class="diff-pill">
          <span class="add-cnt">+{{ inlineDiff.added }}</span>
          <span class="del-cnt">-{{ inlineDiff.removed }}</span>
        </span>
        <button
          v-if="inlineDiff?.changed"
          type="button"
          class="doc-quiet-btn"
          :class="{ active: showInlineDiff }"
          :title="tr('切换原位红绿对比')"
          @click="emit('toggleDiff')"
        >
          <GitCompare :size="12.5" />
          <span>{{ showInlineDiff ? tr("隐藏对比") : tr("原位对比") }}</span>
        </button>
      </div>

      <div class="sub-ops">
        <div v-if="isMarkdown && !editMode && !showInlineDiff" class="doc-seg">
          <button type="button" class="doc-seg-btn" :class="{ active: !showCode }" @click="showCode = false">
            <Eye :size="11.5" />
            <span>{{ tr("阅读") }}</span>
          </button>
          <button type="button" class="doc-seg-btn" :class="{ active: showCode }" @click="showCode = true">
            <Code2 :size="11.5" />
            <span>{{ tr("源码") }}</span>
          </button>
        </div>

        <button
          v-if="!readOnly"
          type="button"
          class="doc-quiet-btn"
          :class="{ active: editMode }"
          @click="editMode = !editMode"
        >
          <Eye v-if="editMode" :size="12.5" />
          <Code2 v-else :size="12.5" />
          <span>{{ editMode ? tr("预览") : tr("编辑") }}</span>
        </button>

        <button
          v-if="editMode && !readOnly"
          type="button"
          class="btn btn-primary btn-sm"
          :disabled="!dirty || saving || saveBlocked"
          @click="saveDirect"
        >
          <Save :size="12.5" />
          <span>{{ saving ? tr("保存中…") : tr("保存") }}</span>
        </button>
      </div>
    </div>

    <!-- In-Place Red/Green Diff Verification Layer -->
    <div v-if="showInlineDiff && inlineDiff?.changed" class="doc-scroll">
      <div class="doc-sheet doc-sheet-code inline-diff mono">
        <div v-for="chunk in diffChunks" :key="chunk.start" class="code-chunk">
          <div
            v-for="(dl, offset) in chunk.items"
            :key="chunk.start + offset"
            class="idiff-row"
            :class="dl.kind"
          >
            <span class="idiff-ln">{{ dl.kind === 'del' ? dl.oldLine : dl.newLine }}</span>
            <span class="idiff-sign">{{ dl.kind === 'add' ? '+' : dl.kind === 'del' ? '-' : ' ' }}</span>
            <span class="idiff-text">{{ dl.text || ' ' }}</span>
          </div>
        </div>
      </div>
    </div>

    <div v-else-if="editMode" class="doc-scroll doc-editor-wrap">
      <textarea
        v-model="editorText"
        class="doc-sheet doc-editor mono"
        spellcheck="false"
        @keydown="onTextareaKeydown"
        @mouseup="onEditorSelection"
        @touchend="onEditorSelection"
      />
    </div>

    <div v-else-if="isMarkdown && !showCode" class="doc-scroll">
      <article
        class="doc-sheet doc-md prose"
        @mouseup="onMarkdownMouseUp"
        @touchstart.passive="onTouchStartGuard"
        @touchmove.passive="onTouchMoveGuard"
        @touchend="onSelectTextTouch(0)"
        @click="onMarkdownClick"
        v-html="highlightedMarkdown"
      />
    </div>

    <div v-else ref="readerEl" class="doc-scroll">
      <div
        class="doc-sheet doc-sheet-code doc-code mono"
        @mouseup="onCodeMouseUp"
        @touchstart.passive="onTouchStartGuard"
        @touchmove.passive="onTouchMoveGuard"
        @touchend="onCodeTouchEnd"
        @click="onCodeClick"
      >
        <div v-for="chunk in lineChunks" :key="chunk.start" class="code-chunk">
          <div
            v-for="(line, offset) in chunk.items"
            :key="chunk.start + offset"
            class="code-row"
            :data-line="chunk.start + offset + 1"
            :class="{
              jumped: targetLine === chunk.start + offset + 1,
              'has-open': anchorMetaByLine.get(chunk.start + offset + 1)?.hasOpen,
              'has-resolved': anchorMetaByLine.get(chunk.start + offset + 1)?.hasResolved,
              'has-delete': anchorMetaByLine.get(chunk.start + offset + 1)?.hasDelete,
            }"
          >
            <button type="button" class="ln-btn" :title="tr('点击此行批注或查看绿标')">
              <span>{{ chunk.start + offset + 1 }}</span>
              <span v-if="anchorMetaByLine.has(chunk.start + offset + 1)" class="ln-dot" />
            </button>
            <span v-if="highlightedLines" class="ln-text hljs-code" v-html="highlightedLines[chunk.start + offset] ?? ' '" />
            <span v-else class="ln-text">{{ line || ' ' }}</span>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.doc-surface {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.doc-float-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 18px 8px;
  background: transparent;
  border-bottom: none;
  flex-shrink: 0;
}
.sub-left,
.sub-ops {
  display: flex;
  align-items: center;
  gap: 6px;
}
.doc-seg {
  display: inline-flex;
  align-items: center;
  padding: 2px;
  border-radius: var(--radius-pill);
  background: var(--glass-seg-track-bg);
  box-shadow: var(--glass-seg-track-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
}
.doc-seg-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 9px;
  border-radius: var(--radius-pill);
  font-size: 11.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  transition: color 140ms var(--ease-out), background 140ms var(--ease-out);
}
.doc-seg-btn:hover:not(.active) {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.doc-seg-btn.active {
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  color: var(--accent-color);
  font-weight: 600;
}
.doc-quiet-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 9px;
  border-radius: var(--radius-pill);
  font-size: 12px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: transparent;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
}
.doc-quiet-btn:hover {
  background: color-mix(in srgb, var(--glass-tint) 34%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.doc-quiet-btn.active {
  background: var(--accent-soft);
  color: var(--accent-color);
  font-weight: 600;
}
.diff-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 2px 8px;
  border-radius: var(--radius-pill);
  background: var(--glass-seg-track-bg);
  box-shadow: var(--glass-seg-track-shadow);
  font-family: var(--font-mono);
  font-size: 11px;
  font-weight: 600;
}
.add-cnt {
  color: var(--success);
}
.del-cnt {
  color: var(--danger);
}
.doc-scroll {
  flex: 1;
  min-height: 0;
  overflow: auto;
  -webkit-overflow-scrolling: touch;
  padding: 4px 20px 104px;
}
.doc-editor-wrap {
  display: flex;
  flex-direction: column;
}
.doc-sheet {
  width: 100%;
  max-width: 880px;
  margin: 0 auto;
  border-radius: 18px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
}
.code-chunk {
  content-visibility: auto;
  contain-intrinsic-size: auto 1100px;
}
.doc-md {
  padding: 26px 32px 36px;
}
.doc-editor {
  flex: 1;
  min-height: calc(100vh - 180px);
  outline: none;
  resize: none;
  padding: 22px 26px 36px;
  font-size: 13.5px;
  line-height: 1.65;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.doc-sheet-code {
  max-width: 960px;
  overflow-x: auto;
}
.doc-code,
.inline-diff {
  padding: 14px 0 18px;
  font-size: 13px;
  line-height: 1.64;
}
.code-row,
.idiff-row {
  display: flex;
  align-items: flex-start;
  padding: 0 16px 0 0;
}
.code-row:hover {
  background: var(--bg-hover);
}
.code-row.jumped {
  background: var(--accent-soft);
}
.code-row.has-open {
  background: var(--warn-soft);
}
.code-row.has-delete {
  background: var(--danger-soft);
  text-decoration: line-through;
}
.code-row.has-resolved {
  background: var(--success-soft);
}
.idiff-row.add {
  background: var(--success-soft);
  color: var(--success);
}
.idiff-row.del {
  background: var(--danger-soft);
  color: var(--danger);
  text-decoration: line-through;
}
.idiff-ln {
  width: 48px;
  flex-shrink: 0;
  text-align: right;
  padding-right: 10px;
  font-size: 11.5px;
  color: var(--ink-muted);
  user-select: none;
}
.idiff-sign {
  width: 18px;
  flex-shrink: 0;
  font-weight: 700;
  user-select: none;
}
.idiff-text,
.ln-text {
  white-space: pre-wrap;
  word-break: break-word;
  flex: 1;
}
.ln-btn {
  width: 54px;
  flex-shrink: 0;
  text-align: right;
  padding: 0 12px 0 6px;
  color: var(--ink-muted);
  font-size: 12px;
  user-select: none;
}
.ln-btn:hover {
  color: var(--accent-color);
}
.ln-dot {
  display: inline-block;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  margin-left: 4px;
  vertical-align: middle;
}
:deep(.v4-mark) {
  cursor: pointer;
  border-radius: 4px;
  padding: 1px 3px;
}
:deep(.v4-mark.open) {
  background: var(--warn-soft);
  border-bottom: 2px solid var(--warn);
}
:deep(.v4-mark.delete) {
  background: var(--danger-soft);
  color: var(--danger);
  text-decoration: line-through;
}
:deep(.v4-mark.resolved) {
  background: var(--success-soft);
  border-bottom: 2px solid var(--success);
}
:deep(.v4-sup) {
  margin-left: 2px;
  font-size: 10px;
  font-weight: 700;
  user-select: none;
  -webkit-user-select: none;
}
@media (max-width: 768px) {
  .doc-float-bar {
    padding: 4px 12px 6px;
  }
  .doc-scroll {
    padding: 4px 10px 100px;
  }
  .doc-sheet {
    border-radius: 14px;
  }
  .doc-md {
    padding: 16px 16px 28px;
  }
  .doc-editor {
    font-size: 16px;
    padding: 14px 16px 28px;
  }
}
</style>
