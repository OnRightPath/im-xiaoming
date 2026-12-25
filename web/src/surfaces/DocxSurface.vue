<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  CheckCheck,
  Download,
  Eye,
  FileText,
  Image as ImageIcon,
  Loader2,
  Pencil,
  Printer,
  RefreshCw,
  Save,
  X,
  ZoomIn,
  ZoomOut,
} from 'lucide-vue-next'
import { dispatchCommand, isAbortError } from '@/kernel/protocol'
import { extractErrorMessage } from '@/utils/errorMessage'
import { extractCleanSelectionText } from '@/utils/selectionText'
import { createSelectionCapture } from '@/utils/selectionCapture'
import { groupDocxBlocks, type DocxBlock } from '@/utils/fileRenderers'
import type { PointPick, SymbolAction } from '@/pointing/types'
const PdfSurface = defineAsyncComponent(() => import('./PdfSurface.vue'))

type ViewMode = 'render' | 'pdf' | 'edit'

const props = withDefaults(
  defineProps<{
    workspaceId: string
    filePath: string
    documentModel?: any
    rawUrl?: string
    previewUrl?: string
    readOnly?: boolean
    ownerUserId?: number
  }>(),
  {
    documentModel: null,
    rawUrl: '',
    previewUrl: '',
    readOnly: false,
    ownerUserId: undefined,
  },
)

const emit = defineEmits<{
  pick: [p: PointPick]
  updated: [doc: any]
  dirty: [value: boolean]
}>()

const mode = ref<ViewMode>(props.rawUrl ? 'render' : props.previewUrl ? 'pdf' : 'edit')
const editingBlockId = ref('')
const editDraft = ref('')
let editVersion = ''
let documentGeneration = 0
const redlineMode = ref(true)
const busy = ref(false)
const statusMsg = ref('')
watch(() => !!editingBlockId.value || busy.value, value => emit('dirty', value), { flush: 'sync' })

// High-fidelity docx-preview state
const renderScrollEl = ref<HTMLElement | null>(null)
const renderHostEl = ref<HTMLElement | null>(null)
const renderStyleEl = ref<HTMLElement | null>(null)
const renderLoading = ref(false)
const renderError = ref('')
const rawVersion = ref(0)
const fitWidth = ref(true)
const manualZoom = ref(1)
const naturalPageWidth = ref(794)
const viewportWidth = ref(820)

let renderAbort: AbortController | null = null
let renderSeq = 0
let resizeObserver: ResizeObserver | null = null

const blocks = computed<DocxBlock[]>(() => props.documentModel?.blocks || [])
const groupedItems = computed(() => groupDocxBlocks(blocks.value))
const revisionCount = computed(() => {
  const rev = props.documentModel?.revisions
  if (Array.isArray(rev)) return rev.length
  return Number(rev?.count || 0)
})
const hasEditModel = computed(() => Boolean(props.documentModel && Array.isArray(props.documentModel.blocks)))

const effectiveRawUrl = computed(() => {
  if (!props.rawUrl) return ''
  if (!rawVersion.value) return props.rawUrl
  return `${props.rawUrl}${props.rawUrl.includes('?') ? '&' : '?'}v=${rawVersion.value}`
})

const effectivePreviewUrl = computed(() => {
  if (!props.previewUrl) return ''
  if (!rawVersion.value) return props.previewUrl
  return `${props.previewUrl}${props.previewUrl.includes('?') ? '&' : '?'}v=${rawVersion.value}`
})

const downloadHref = computed(() => {
  if (!props.rawUrl) return ''
  return `${props.rawUrl}${props.rawUrl.includes('?') ? '&' : '?'}download=1`
})

const effectiveZoom = computed(() => {
  if (!fitWidth.value) return manualZoom.value
  const avail = Math.max(280, viewportWidth.value - 44)
  const base = Math.max(320, naturalPageWidth.value)
  return Math.max(0.45, Math.min(1.25, avail / base))
})

const zoomPercent = computed(() => Math.round(effectiveZoom.value * 100))

const docxActions = computed<SymbolAction[]>(() => [
  { id: 'shrink', glyph: 'shrink', tooltip: tr("→← 精简此段表述"), intent: 'edit', prompt: tr("精简这段 DOCX 段落表述，保留要点") },
  { id: 'expand', glyph: 'expand', tooltip: tr("←→ 展开补充论据"), intent: 'edit', prompt: tr("展开补充这段内容的具体逻辑与例证") },
])

function measureViewport() {
  if (!renderScrollEl.value) return
  const w = renderScrollEl.value.clientWidth
  if (w > 100) viewportWidth.value = w
}

function measureNaturalPageWidth() {
  const firstPage = renderHostEl.value?.querySelector('section.docx-pv, .docx-pv-wrapper > section') as HTMLElement | null
  if (firstPage && firstPage.offsetWidth > 200) {
    naturalPageWidth.value = firstPage.offsetWidth
  }
}

async function renderDocxLayout() {
  if (mode.value !== 'render') return
  renderAbort?.abort()
  const seq = ++renderSeq
  renderError.value = ''

  if (!effectiveRawUrl.value) {
    if (props.previewUrl) {
      mode.value = 'pdf'
    } else if (hasEditModel.value) {
      mode.value = 'edit'
    }
    return
  }

  renderLoading.value = true
  const ctrl = new AbortController()
  renderAbort = ctrl

  try {
    const res = await fetch(effectiveRawUrl.value, { credentials: 'include', signal: ctrl.signal })
    if (!res.ok) {
      throw new Error(`HTTP ${res.status}`)
    }
    const buf = await res.arrayBuffer()
    if (seq !== renderSeq) return

    const docxPreview = await import('docx-preview')
    if (seq !== renderSeq) return

    await nextTick()
    if (seq !== renderSeq || !renderHostEl.value) return
    // An obsolete render may still finish after a newer document was opened.
    const host = document.createElement('div')
    const styleHost = document.createElement('div')
    await docxPreview.renderAsync(buf, host, styleHost, {
      className: 'docx-pv',
      inWrapper: true,
      ignoreWidth: false,
      ignoreHeight: false,
      ignoreFonts: false,
      breakPages: true,
      ignoreLastRenderedPageBreak: false,
      experimental: true,
      trimXmlDeclaration: true,
      renderHeaders: true,
      renderFooters: true,
      renderFootnotes: true,
      renderEndnotes: true,
      renderAltChunks: false,
      useBase64URL: true,
    })

    if (seq !== renderSeq || !renderHostEl.value) return
    // Defense-in-depth DOM hardening against unsafe elements/handlers/schemes from untrusted DOCX files.
    for (const bad of Array.from(host.querySelectorAll('script, iframe, object, embed, form, base'))) {
      bad.remove()
    }
    for (const el of Array.from(host.querySelectorAll('*'))) {
      for (const attr of Array.from(el.attributes)) {
        const name = attr.name.toLowerCase()
        if (name.startsWith('on')) {
          el.removeAttribute(attr.name)
        } else if ((name === 'href' || name === 'xlink:href' || name === 'src') && /^\s*(?:javascript:|vbscript:|data:text\/html)/i.test(attr.value.replace(/[\t\r\n]/g, ''))) {
          el.removeAttribute(attr.name)
        }
      }
      if (el.tagName === 'A' && el.hasAttribute('href')) {
        el.setAttribute('rel', 'noopener noreferrer')
        el.setAttribute('target', '_blank')
      }
    }

    renderStyleEl.value?.replaceChildren(...Array.from(styleHost.querySelectorAll('style')))
    renderHostEl.value.replaceChildren(...Array.from(host.childNodes))
    await nextTick()
    if (seq !== renderSeq) return
    measureViewport()
    measureNaturalPageWidth()
  } catch (e: unknown) {
    if (isAbortError(e) || seq !== renderSeq) return
    renderError.value = extractErrorMessage(e, tr("Word 排版渲染失败"))
  } finally {
    if (seq === renderSeq) {
      renderLoading.value = false
    }
  }
}

function zoomBy(delta: number) {
  const cur = effectiveZoom.value
  fitWidth.value = false
  manualZoom.value = Math.max(0.45, Math.min(2.2, Math.round((cur + delta) * 100) / 100))
}

function enableFitWidth() {
  fitWidth.value = true
  measureViewport()
}

const selectionCapture = createSelectionCapture()

function captureRenderedSelection() {
  const sel = window.getSelection()
  const quote = extractCleanSelectionText(sel).trim()
  if (quote.length < 2) return
  const rect = sel?.rangeCount ? sel.getRangeAt(0).getBoundingClientRect() : null
  if (!rect || (rect.width === 0 && rect.height === 0)) return
  emit('pick', {
    target: { kind: 'text', file: props.filePath, quote: quote.slice(0, 1200) },
    rect: { x: rect.left + rect.width / 2, y: rect.top, bottom: rect.bottom + 10 },
    symbolActions: docxActions.value,
  })
}

function onSelectRendered(ev: MouseEvent) {
  selectionCapture.handleMouseUp(ev, captureRenderedSelection, ev.currentTarget as Element | null)
}

function captureBlockSelection(blk: DocxBlock) {
  if (editingBlockId.value) return
  const sel = window.getSelection()
  const raw = extractCleanSelectionText(sel)
  const quote = raw.trim()
  if (quote.length < 2) return
  const rect = sel?.rangeCount ? sel.getRangeAt(0).getBoundingClientRect() : null
  if (!rect || (rect.width === 0 && rect.height === 0)) return
  emit('pick', {
    target: { kind: 'text', file: props.filePath, line: (blk.index ?? 0) + 1, quote: quote.slice(0, 1200) },
    rect: { x: rect.left + rect.width / 2, y: rect.top, bottom: rect.bottom + 10 },
    symbolActions: docxActions.value,
  })
}

function onSelectBlock(ev: MouseEvent, blk: DocxBlock) {
  if (editingBlockId.value) return
  selectionCapture.handleMouseUp(ev, () => captureBlockSelection(blk), ev.currentTarget as Element | null)
}

function startDirectEdit(blk: DocxBlock) {
  if (props.readOnly || busy.value) return
  selectionCapture.cancel()
  editingBlockId.value = blk.id
  editVersion = props.documentModel.version
  editDraft.value = blk.text || ''
}

function saveBlockEdit(blk: DocxBlock) {
  if (!blk.id || editingBlockId.value !== blk.id) return
  return updateDocument('docx.apply_edits', {
    version: editVersion,
    redline: redlineMode.value,
    edits: [{ blockId: blk.id, newText: editDraft.value }],
  }, redlineMode.value ? tr("已写入修订红线") : tr("已直接保存段落"))
}

function resolveAllRevisions(action: 'accept' | 'reject') {
  if (editingBlockId.value) return
  return updateDocument('docx.resolve_revisions', {
    version: props.documentModel.version,
    action,
    all: true,
  }, action === 'accept' ? tr("已接受全部修订") : tr("已拒绝全部修订"))
}

async function updateDocument(command: string, changes: Record<string, unknown>, success: string) {
  if (!props.workspaceId || busy.value || props.readOnly) return
  const generation = documentGeneration
  busy.value = true
  statusMsg.value = ''
  try {
    const res = await dispatchCommand<{ document: any }>(command, {
      workspaceId: props.workspaceId,
      path: props.filePath,
      ...(props.ownerUserId ? { ownerUserId: props.ownerUserId } : {}),
      ...changes,
    })
    if (generation !== documentGeneration) return
    editingBlockId.value = ''
    rawVersion.value++
    if (res.document) emit('updated', res.document)
    statusMsg.value = success
  } catch (err) {
    if (generation === documentGeneration) statusMsg.value = err instanceof Error ? err.message : tr("保存失败")
  } finally {
    if (generation === documentGeneration) busy.value = false
  }
}

function blockStyleClass(style?: string): string {
  switch (style) {
    case 'title':
      return 'blk-title'
    case 'heading1':
      return 'blk-h1'
    case 'heading2':
      return 'blk-h2'
    case 'heading3':
      return 'blk-h3'
    case 'heading4':
    case 'heading5':
    case 'heading6':
      return 'blk-h4'
    case 'list':
      return 'blk-list'
    default:
      return 'blk-normal'
  }
}

function blockAlignStyle(align?: string): Record<string, string> {
  if (align === 'center') return { textAlign: 'center' }
  if (align === 'right') return { textAlign: 'right' }
  if (align === 'both') return { textAlign: 'justify' }
  return {}
}

watch(
  () => [props.workspaceId, props.filePath, props.rawUrl],
  () => {
    documentGeneration++
    busy.value = false
    editingBlockId.value = ''
    statusMsg.value = ''
    rawVersion.value = 0
    if (props.rawUrl) {
      mode.value = 'render'
    } else if (props.previewUrl) {
      mode.value = 'pdf'
    } else {
      mode.value = 'edit'
    }
    void renderDocxLayout()
  },
)

watch(mode, (m) => {
  if (m === 'render') {
    void nextTick(() => renderDocxLayout())
  } else {
    renderSeq++
    renderAbort?.abort()
    renderLoading.value = false
  }
})

let resizeRaf: number | null = null

onMounted(() => {
  measureViewport()
  if (typeof ResizeObserver !== 'undefined' && renderScrollEl.value) {
    resizeObserver = new ResizeObserver(() => {
      if (resizeRaf !== null) return
      resizeRaf = requestAnimationFrame(() => {
        resizeRaf = null
        measureViewport()
      })
    })
    resizeObserver.observe(renderScrollEl.value)
  }
  if (mode.value === 'render') {
    void renderDocxLayout()
  }
})

onBeforeUnmount(() => {
  selectionCapture.cancel()
  renderSeq++
  renderAbort?.abort()
  if (resizeRaf !== null) {
    cancelAnimationFrame(resizeRaf)
    resizeRaf = null
  }
  resizeObserver?.disconnect()
  if (renderHostEl.value) renderHostEl.value.innerHTML = ''
  if (renderStyleEl.value) renderStyleEl.value.innerHTML = ''
})
</script>

<template>
  <div class="docx-surface">
    <div class="surface-subbar">
      <div class="sub-left">
        <div class="mode-seg">
          <button
            v-if="rawUrl"
            type="button"
            class="seg-btn"
            :class="{ active: mode === 'render' }"
            :title="tr('浏览器原生 Word 排版渲染（支持划选文本）')"
            @click="mode = 'render'"
          >
            <Eye :size="12" />
            <span>{{ tr("排版预览") }}</span>
          </button>
          <button
            v-if="previewUrl"
            type="button"
            class="seg-btn"
            :class="{ active: mode === 'pdf' }"
            :title="tr('LibreOffice 高保真打印分页视图')"
            @click="mode = 'pdf'"
          >
            <Printer :size="12" />
            <span>{{ tr("打印版") }}</span>
          </button>
          <button
            v-if="hasEditModel"
            type="button"
            class="seg-btn"
            :class="{ active: mode === 'edit' }"
            :title="tr('段落结构直改与 Word 修订红线')"
            @click="mode = 'edit'"
          >
            <FileText :size="12" />
            <span>{{ readOnly ? tr("结构文本") : tr("精修 / 红线") }}</span>
            <span v-if="revisionCount > 0" class="rev-dot">{{ revisionCount }}</span>
          </button>
        </div>

        <label v-if="mode === 'edit' && !readOnly" class="redline-toggle" :class="{ active: redlineMode }">
          <input v-model="redlineMode" type="checkbox" class="sr-check" />
          <span>{{ tr("修订红线") }}</span>
        </label>
      </div>

      <div class="sub-ops">
        <template v-if="mode === 'render'">
          <div class="zoom-capsule">
            <button type="button" class="zoom-btn" :title="tr('缩小')" @click="zoomBy(-0.1)">
              <ZoomOut :size="13" />
            </button>
            <button type="button" class="zoom-txt mono" :title="tr('适应宽度')" @click="enableFitWidth">{{ zoomPercent }}%</button>
            <button type="button" class="zoom-btn" :title="tr('放大')" @click="zoomBy(0.1)">
              <ZoomIn :size="13" />
            </button>
          </div>
          <button type="button" class="icon-btn" :title="tr('重新渲染')" @click="renderDocxLayout">
            <RefreshCw :size="13" />
          </button>
          <a v-if="downloadHref" :href="downloadHref" class="icon-btn" download :title="tr('下载原 Word 文件')">
            <Download :size="13.5" />
          </a>
        </template>

        <template v-else-if="mode === 'edit'">
          <span v-if="statusMsg" class="ok-msg">{{ statusMsg }}</span>
          <template v-if="revisionCount > 0 && !readOnly">
            <button type="button" class="btn btn-primary btn-sm" :disabled="busy || !!editingBlockId" @click="resolveAllRevisions('accept')">
              <CheckCheck :size="12.5" />
              <span>{{ tr("接受修订 (") }}{{ revisionCount }})</span>
            </button>
            <button type="button" class="btn btn-outline btn-sm" :disabled="busy || !!editingBlockId" @click="resolveAllRevisions('reject')">
              <X :size="12.5" />
              <span>{{ tr("拒绝") }}</span>
            </button>
          </template>
        </template>
      </div>
    </div>

    <!-- Mode 1: High-Fidelity Word Layout Render (docx-preview) -->
    <div v-show="mode === 'render'" ref="renderScrollEl" class="docx-render-scroll" @mouseup="onSelectRendered">
      <div v-if="renderLoading" class="docx-state">
        <Loader2 :size="20" class="spin" />
        <span>{{ tr("正在渲染 Word 排版视图…") }}</span>
      </div>
      <div v-else-if="renderError" class="docx-state docx-err">
        <div>{{ tr("Word 排版渲染失败：") }}{{ renderError }}</div>
        <div class="docx-err-ops">
          <button type="button" class="btn btn-outline btn-sm" @click="renderDocxLayout">{{ tr("重试") }}</button>
          <button v-if="previewUrl" type="button" class="btn btn-primary btn-sm" @click="mode = 'pdf'">
            <Printer :size="12.5" />
            <span>{{ tr("切换打印版 PDF") }}</span>
          </button>
          <button v-if="hasEditModel" type="button" class="btn btn-outline btn-sm" @click="mode = 'edit'">{{ tr("查看结构文本") }}</button>
        </div>
      </div>
      <div ref="renderStyleEl" class="sr-only-styles" />
      <div
        v-show="!renderLoading && !renderError"
        ref="renderHostEl"
        class="docx-render-host"
        :style="{ zoom: effectiveZoom }"
      />
    </div>

    <!-- Mode 2: Print-Faithful PDF via LibreOffice -->
    <PdfSurface
      v-if="mode === 'pdf' && effectivePreviewUrl"
      :file-path="filePath"
      :src-url="effectivePreviewUrl"
      :download-url="rawUrl"
      badge="WORD → PDF"
      :loading-text="tr('正在通过 LibreOffice 生成高保真 Word 打印版…')"
      @pick="(p) => emit('pick', p)"
    />

    <!-- Mode 3: Structured Edit & Track Changes Redline -->
    <div v-if="mode === 'edit'" class="docx-scroll">
      <div class="docx-paper">
        <template v-for="(item, itemIdx) in groupedItems" :key="itemIdx">
          <div v-if="item.kind === 'table'" class="docx-tbl-wrap">
            <table class="docx-tbl">
              <tbody>
                <tr v-for="(row, rIdx) in item.rows" :key="rIdx">
                  <td v-for="(cellBlocks, cIdx) in row" :key="cIdx">
                    <div
                      v-for="blk in cellBlocks"
                      :key="blk.id"
                      class="docx-cell-blk"
                      @mouseup="onSelectBlock($event, blk)"
                    >
                      <div v-if="editingBlockId === blk.id" class="blk-editor">
                        <textarea v-model="editDraft" :disabled="busy" class="blk-ta" rows="2" />
                        <div class="blk-ops">
                          <button type="button" class="btn btn-primary btn-sm" :disabled="busy" @click="saveBlockEdit(blk)">
                            <Save :size="12" />
                            <span>{{ redlineMode ? tr("写入红线") : tr("保存") }}</span>
                          </button>
                          <button type="button" class="btn btn-ghost btn-sm" @click="editingBlockId = ''">{{ tr("取消") }}</button>
                        </div>
                      </div>
                      <div v-else class="blk-view compact" :style="blockAlignStyle(blk.align)" @dblclick="startDirectEdit(blk)">
                        <span class="blk-text">
                          <template v-if="blk.segments && blk.segments.length">
                            <span
                              v-for="(seg, sIdx) in blk.segments"
                              :key="sIdx"
                              :class="{
                                'seg-ins': seg.kind === 'ins',
                                'seg-del': seg.kind === 'del',
                                'seg-bold': seg.bold,
                                'seg-italic': seg.italic,
                              }"
                              :title="seg.author ? `${seg.kind === 'ins' ? tr('插入') : tr('删除')} · ${seg.author}` : undefined"
                            >{{ seg.text }}</span>
                          </template>
                          <template v-else>{{ blk.text || ' ' }}</template>
                        </span>
                        <button v-if="!readOnly" type="button" class="blk-edit-btn" :title="tr('编辑此单元格')" @click.stop="startDirectEdit(blk)">
                          <Pencil :size="11" />
                        </button>
                      </div>
                    </div>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <div v-else class="docx-blk" @mouseup="onSelectBlock($event, item.block)">
            <div v-if="editingBlockId === item.block.id" class="blk-editor">
              <textarea v-model="editDraft" :disabled="busy" class="blk-ta" rows="3" />
              <div class="blk-ops">
                <button type="button" class="btn btn-primary btn-sm" :disabled="busy" @click="saveBlockEdit(item.block)">
                  <Save :size="12" />
                  <span>{{ redlineMode ? tr("写入红线") : tr("保存") }}</span>
                </button>
                <button type="button" class="btn btn-ghost btn-sm" @click="editingBlockId = ''">{{ tr("取消") }}</button>
              </div>
            </div>
            <div
              v-else
              class="blk-view"
              :class="blockStyleClass(item.block.style)"
              :style="blockAlignStyle(item.block.align)"
              @dblclick="startDirectEdit(item.block)"
            >
              <span class="blk-text">
                <span v-if="item.block.style === 'list'" class="blk-bullet">•</span>
                <template v-if="item.block.segments && item.block.segments.length">
                  <span
                    v-for="(seg, sIdx) in item.block.segments"
                    :key="sIdx"
                    :class="{
                      'seg-ins': seg.kind === 'ins',
                      'seg-del': seg.kind === 'del',
                      'seg-bold': seg.bold,
                      'seg-italic': seg.italic,
                    }"
                    :title="seg.author ? `${seg.kind === 'ins' ? tr('插入') : tr('删除')} · ${seg.author}` : undefined"
                  >{{ seg.text }}</span>
                </template>
                <template v-else>{{ item.block.text }}</template>
                <span v-if="item.block.hasMedia" class="media-chip">
                  <ImageIcon :size="11" />
                  <span>{{ tr("嵌入图形/图片（切换「排版预览」可完整查看）") }}</span>
                </span>
              </span>
              <button v-if="!readOnly" type="button" class="blk-edit-btn" :title="tr('一档直改此段')" @click.stop="startDirectEdit(item.block)">
                <Pencil :size="12" />
              </button>
            </div>
          </div>
        </template>
        <div v-if="!blocks.length" class="docx-empty">{{ tr("文档无可展示段落") }}</div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.docx-surface {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.surface-subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  padding: 4px 18px 8px;
  border-bottom: none;
  background: transparent;
  font-size: 12px;
  flex-shrink: 0;
}
.sub-left,
.sub-ops {
  display: flex;
  align-items: center;
  gap: 6px;
}
.mode-seg {
  display: inline-flex;
  align-items: center;
  padding: 2px;
  border-radius: var(--radius-pill);
  background: var(--glass-seg-track-bg);
  box-shadow: var(--glass-seg-track-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
}
.seg-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 9px;
  border-radius: var(--radius-pill);
  font-size: 11.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  transition: color 140ms var(--ease-out), background 140ms var(--ease-out);
}
.seg-btn:hover:not(.active) {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.seg-btn.active {
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  color: var(--accent-color);
  font-weight: 600;
}
.rev-dot {
  font-size: 10px;
  padding: 0 5px;
  border-radius: 999px;
  background: color-mix(in srgb, var(--accent-color) 18%, transparent);
  color: var(--accent-color);
}
.sr-check {
  position: absolute;
  opacity: 0;
  pointer-events: none;
}
.redline-toggle {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 24px;
  padding: 0 10px;
  border-radius: var(--radius-pill);
  font-size: 11.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: color-mix(in srgb, var(--glass-tint) 24%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 68%, transparent);
  cursor: pointer;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out), border-color 140ms var(--ease-out);
}
.redline-toggle.active {
  background: var(--danger-soft);
  border-color: color-mix(in srgb, var(--danger) 30%, transparent);
  color: var(--danger);
  font-weight: 600;
}
.zoom-capsule {
  display: inline-flex;
  align-items: center;
  padding: 2px;
  border-radius: var(--radius-pill);
  background: var(--glass-seg-track-bg);
  box-shadow: var(--glass-seg-track-shadow);
}
.zoom-btn {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.zoom-btn:hover {
  background: var(--glass-seg-item-hover);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.zoom-txt {
  min-width: 40px;
  height: 22px;
  padding: 0 4px;
  border-radius: var(--radius-pill);
  text-align: center;
  font-size: 11px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.zoom-txt:hover {
  color: var(--accent-color);
}
.btn.active {
  background: var(--accent-soft);
  color: var(--accent-color);
  font-weight: 600;
}
.ok-msg {
  color: var(--success);
  font-weight: 500;
}

/* Rendered Word Layout Stage */
.docx-render-scroll {
  flex: 1;
  min-height: 0;
  overflow: auto;
  -webkit-overflow-scrolling: touch;
  background: transparent;
  padding: 8px 18px 104px;
}
.docx-render-host {
  display: flex;
  flex-direction: column;
  align-items: center;
}
.docx-render-host :deep(.docx-pv-wrapper) {
  background: transparent !important;
  padding: 0 !important;
  display: flex !important;
  flex-direction: column !important;
  align-items: center !important;
  gap: 18px !important;
}
.docx-render-host :deep(section.docx-pv) {
  background: #ffffff !important;
  color: #111827 !important;
  box-shadow: 0 10px 34px -8px rgba(15, 23, 42, 0.16), 0 0 0 1px rgba(15, 23, 42, 0.06) !important;
  border-radius: 8px;
  margin-bottom: 0 !important;
}
.docx-state {
  min-height: 240px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  font-size: 13.5px;
  text-align: center;
}
.docx-err {
  color: var(--danger);
}
.docx-err-ops {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 8px;
}

/* Structured Redline Editor Stage */
.docx-scroll {
  flex: 1;
  min-height: 0;
  overflow: auto;
  -webkit-overflow-scrolling: touch;
  padding: 8px 20px 110px;
}
.docx-paper {
  max-width: 840px;
  margin: 0 auto;
  padding: 28px 34px 38px;
  border-radius: 18px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
}
.docx-blk {
  margin-bottom: 6px;
}
.blk-view {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 6px 10px;
  border-radius: var(--radius-sm);
  line-height: 1.75;
  font-size: 14.5px;
}
.blk-view.compact {
  padding: 4px 6px;
  font-size: 13.5px;
  line-height: 1.55;
}
.blk-view.blk-title {
  font-size: 22px;
  font-weight: 700;
  line-height: 1.38;
  margin-bottom: 6px;
}
.blk-view.blk-h1 {
  font-size: 19px;
  font-weight: 700;
  line-height: 1.42;
  margin-top: 10px;
}
.blk-view.blk-h2 {
  font-size: 16.5px;
  font-weight: 700;
  line-height: 1.48;
  margin-top: 8px;
}
.blk-view.blk-h3 {
  font-size: 15px;
  font-weight: 600;
  margin-top: 6px;
}
.blk-view.blk-h4 {
  font-size: 14.5px;
  font-weight: 600;
}
.blk-view.blk-list {
  padding-left: 18px;
}
.blk-bullet {
  margin-right: 7px;
  color: var(--accent-color);
  font-weight: 700;
}
.blk-view:hover {
  background: var(--bg-hover);
}
.blk-text {
  flex: 1;
  white-space: pre-wrap;
  word-break: break-word;
}
.seg-bold {
  font-weight: 700;
}
.seg-italic {
  font-style: italic;
}
.seg-ins {
  background: var(--success-soft);
  color: var(--success);
  text-decoration: underline;
  border-radius: 3px;
  padding: 0 2px;
}
.seg-del {
  background: var(--danger-soft);
  color: var(--danger);
  text-decoration: line-through;
  border-radius: 3px;
  padding: 0 2px;
}
.media-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-left: 6px;
  padding: 1px 7px;
  border-radius: var(--radius-pill);
  background: var(--accent-soft);
  color: var(--accent-color);
  font-size: 11px;
  vertical-align: middle;
}
.docx-tbl-wrap {
  margin: 12px 0;
  overflow-x: auto;
}
.docx-tbl {
  width: 100%;
  border-collapse: collapse;
  font-size: 13.5px;
}
.docx-tbl td {
  border: 1px solid var(--glass-border-strong);
  padding: 4px 6px;
  vertical-align: top;
  min-width: 64px;
}
.blk-edit-btn {
  opacity: 0;
  width: 24px;
  height: 24px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--ink-muted);
  flex-shrink: 0;
}
.blk-view:hover .blk-edit-btn {
  opacity: 1;
}
.blk-editor {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px;
  border-radius: var(--radius-sm);
  background: var(--glass-bg-subtle);
  border: 1px solid var(--accent-color);
}
.blk-ta {
  width: 100%;
  border: none;
  outline: none;
  background: transparent;
  color: var(--ink-primary);
  font-size: 14px;
  line-height: 1.65;
  resize: vertical;
}
.blk-ops {
  display: flex;
  gap: 6px;
}
.docx-empty {
  padding: 40px;
  text-align: center;
  color: var(--ink-muted);
}
.spin {
  animation: docx-spin 1s linear infinite;
}
@keyframes docx-spin {
  from { transform: rotate(0deg); }
  to { transform: rotate(360deg); }
}
@media (hover: none) {
  .blk-edit-btn {
    opacity: 0.7;
  }
}
@media (max-width: 768px) {
  .hide-xs {
    display: none;
  }
  .docx-paper {
    padding: 18px 16px 26px;
  }
  .blk-ta {
    font-size: 16px;
  }
}
</style>
