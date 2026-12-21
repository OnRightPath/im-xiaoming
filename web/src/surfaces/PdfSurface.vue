<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  ChevronLeft,
  ChevronRight,
  Download,
  ExternalLink,
  Loader2,
  Maximize2,
  RefreshCw,
  RotateCw,
  ZoomIn,
  ZoomOut,
} from 'lucide-vue-next'
import { isAbortError } from '@/kernel/protocol'
import type { PointPick, SymbolAction } from '@/pointing/types'
import { extractErrorMessage } from '@/utils/errorMessage'
import { extractCleanSelectionText } from '@/utils/selectionText'
import { createSelectionCapture } from '@/utils/selectionCapture'

interface PageSlot {
  num: number
  baseWidth: number
  baseHeight: number
  renderedScale: number
  renderedRotation: number
  rendering: boolean
}

const props = withDefaults(
  defineProps<{
    filePath: string
    srcUrl: string
    targetPage?: number | null
    downloadUrl?: string
    badge?: string
    loadingText?: string
    enablePointing?: boolean
  }>(),
  {
    downloadUrl: '',
    badge: 'PDF',
    loadingText: '',
    enablePointing: true,
  },
)

const emit = defineEmits<{
  pick: [p: PointPick]
}>()

const scrollEl = ref<HTMLElement | null>(null)
const loading = ref(true)
const error = ref('')
const totalPages = ref(0)
const currentPage = ref(1)
const pageInput = ref('1')
const fitWidth = ref(true)
const manualScale = ref(1)
const containerWidth = ref(760)
const rotation = ref(0)
const pages = ref<PageSlot[]>([])

let pdfDoc: any = null
let activeLoadingTask: any = null
let pdfjsLibCache: any = null
let loadAbort: AbortController | null = null
let loadVersion = 0
let observer: IntersectionObserver | null = null
let resizeObserver: ResizeObserver | null = null
let resizeTimer: ReturnType<typeof setTimeout> | null = null

const pageEls = new Map<number, HTMLElement>()
const canvasEls = new Map<number, HTMLCanvasElement>()
const textLayerEls = new Map<number, HTMLElement>()
const renderTasks = new Map<number, any>()
const textTasks = new Map<number, any>()
const renderedPages = new Set<number>()
const visiblePages = new Set<number>()
const EVICT_MARGIN = 3

const pdfActions = computed<SymbolAction[]>(() => [
  { id: 'shrink', glyph: 'shrink', tooltip: tr("→← 提炼此段核心要点"), intent: 'note', prompt: tr("提炼这段 PDF 内容的核心要点") },
  { id: 'expand', glyph: 'expand', tooltip: tr("←→ 深入解释这段内容"), intent: 'note', prompt: tr("结合上下文深入解释这段 PDF 内容") },
])

const effectiveScale = computed(() => {
  if (!fitWidth.value) return manualScale.value
  const first = pages.value[0]
  if (!first) return 1
  const rotated = rotation.value % 180 !== 0
  const baseW = rotated ? first.baseHeight : first.baseWidth
  if (!baseW || baseW <= 0) return 1
  const avail = Math.max(260, containerWidth.value - 48)
  return Math.max(0.45, Math.min(2.4, avail / baseW))
})

const zoomPercent = computed(() => Math.round(effectiveScale.value * 100))

const effectiveDownloadHref = computed(() => {
  const base = props.downloadUrl || props.srcUrl
  if (!base) return ''
  return base.includes('?') ? `${base}&download=1` : `${base}?download=1`
})

function setPageRef(num: number, el: unknown) {
  if (el instanceof HTMLElement) {
    pageEls.set(num, el)
    observer?.observe(el)
  } else {
    const prev = pageEls.get(num)
    if (prev) observer?.unobserve(prev)
    pageEls.delete(num)
  }
}

function setCanvasRef(num: number, el: unknown) {
  if (el instanceof HTMLCanvasElement) {
    canvasEls.set(num, el)
  } else {
    canvasEls.delete(num)
  }
}

function setTextLayerRef(num: number, el: unknown) {
  if (el instanceof HTMLElement) {
    textLayerEls.set(num, el)
  } else {
    textLayerEls.delete(num)
  }
}

function pageDisplayDims(slot: PageSlot): { width: number; height: number } {
  const s = effectiveScale.value
  const rotated = rotation.value % 180 !== 0
  const w = (rotated ? slot.baseHeight : slot.baseWidth) * s
  const h = (rotated ? slot.baseWidth : slot.baseHeight) * s
  return { width: Math.round(w), height: Math.round(h) }
}

async function ensurePdfjs() {
  if (pdfjsLibCache) return pdfjsLibCache
  const mod: any = await import('pdfjs-dist')
  if (mod.GlobalWorkerOptions) {
    mod.GlobalWorkerOptions.workerSrc = '/pdfjs/pdf.worker.min.mjs'
  }
  pdfjsLibCache = mod
  return mod
}

function cancelAllRenderTasks() {
  for (const task of renderTasks.values()) {
    try {
      task?.cancel?.()
    } catch {
      // ignore
    }
  }
  renderTasks.clear()
  for (const tl of textTasks.values()) {
    try {
      tl?.cancel?.()
    } catch {
      // ignore
    }
  }
  textTasks.clear()
}

function evictPage(num: number) {
  const prevTask = renderTasks.get(num)
  if (prevTask) {
    try {
      prevTask.cancel()
    } catch {
      // ignore
    }
    renderTasks.delete(num)
  }
  const prevText = textTasks.get(num)
  if (prevText) {
    try {
      prevText.cancel()
    } catch {
      // ignore
    }
    textTasks.delete(num)
  }
  const canvas = canvasEls.get(num)
  if (canvas) {
    canvas.width = 0
    canvas.height = 0
  }
  const textHost = textLayerEls.get(num)
  if (textHost) {
    textHost.innerHTML = ''
  }
  const slot = pages.value[num - 1]
  if (slot) {
    slot.renderedScale = 0
    slot.renderedRotation = -1
    slot.rendering = false
  }
  renderedPages.delete(num)
  if (pdfDoc) {
    void pdfDoc.getPage(num).then((p: any) => p?.cleanup?.()).catch(() => {})
  }
}

async function destroyDoc() {
  cancelAllRenderTasks()
  for (const num of Array.from(renderedPages)) {
    const canvas = canvasEls.get(num)
    if (canvas) {
      canvas.width = 0
      canvas.height = 0
    }
    const textHost = textLayerEls.get(num)
    if (textHost) textHost.innerHTML = ''
  }
  renderedPages.clear()
  visiblePages.clear()
  const prev = pdfDoc
  pdfDoc = null
  if (activeLoadingTask) {
    const lt = activeLoadingTask
    activeLoadingTask = null
    try {
      await lt.destroy?.()
    } catch {
      // ignore
    }
  }
  if (prev) {
    try {
      await prev.destroy()
    } catch {
      // ignore
    }
  }
}

async function renderPage(num: number, version: number) {
  if (!pdfDoc || version !== loadVersion) return
  const slot = pages.value[num - 1]
  const canvas = canvasEls.get(num)
  if (!slot || !canvas) return

  const scale = effectiveScale.value
  const rot = rotation.value
  if (
    slot.renderedScale > 0 &&
    Math.abs(slot.renderedScale - scale) < 0.01 &&
    slot.renderedRotation === rot
  ) {
    return
  }

  const prevTask = renderTasks.get(num)
  if (prevTask) {
    try {
      prevTask.cancel()
    } catch {
      // ignore
    }
    renderTasks.delete(num)
  }

  slot.rendering = true
  try {
    const page = await pdfDoc.getPage(num)
    if (version !== loadVersion) return

    const baseVp = page.getViewport({ scale: 1 })
    if (Math.abs(slot.baseWidth - baseVp.width) > 0.5 || Math.abs(slot.baseHeight - baseVp.height) > 0.5) {
      slot.baseWidth = baseVp.width
      slot.baseHeight = baseVp.height
    }

    const viewport = page.getViewport({ scale, rotation: rot })
    const dpr = Math.min(window.devicePixelRatio || 1, 2.5)
    const ctx = canvas.getContext('2d', { alpha: false })
    if (!ctx) return

    canvas.width = Math.max(1, Math.floor(viewport.width * dpr))
    canvas.height = Math.max(1, Math.floor(viewport.height * dpr))
    canvas.style.width = `${Math.floor(viewport.width)}px`
    canvas.style.height = `${Math.floor(viewport.height)}px`

    ctx.setTransform(1, 0, 0, 1, 0, 0)
    ctx.fillStyle = '#ffffff'
    ctx.fillRect(0, 0, canvas.width, canvas.height)

    const transform = dpr !== 1 ? [dpr, 0, 0, dpr, 0, 0] : undefined
    const task = page.render({ canvasContext: ctx, viewport, transform })
    renderTasks.set(num, task)
    await task.promise
    if (renderTasks.get(num) === task) {
      renderTasks.delete(num)
    }
    if (version !== loadVersion) return

    slot.renderedScale = scale
    slot.renderedRotation = rot
    renderedPages.add(num)

    // Render aligned transparent text layer for selection & pointing
    const textHost = textLayerEls.get(num)
    if (textHost && pdfjsLibCache?.TextLayer) {
      const prevText = textTasks.get(num)
      if (prevText) {
        try {
          prevText.cancel()
        } catch {
          // ignore
        }
        textTasks.delete(num)
      }
      textHost.innerHTML = ''
      textHost.style.width = `${Math.floor(viewport.width)}px`
      textHost.style.height = `${Math.floor(viewport.height)}px`
      textHost.style.setProperty('--scale-factor', String(viewport.scale))
      try {
        const textContent = await page.getTextContent()
        if (version !== loadVersion) return
        const tl = new pdfjsLibCache.TextLayer({
          textContentSource: textContent,
          container: textHost,
          viewport,
        })
        textTasks.set(num, tl)
        await tl.render()
        if (textTasks.get(num) === tl) {
          textTasks.delete(num)
        }
      } catch {
        // Text layer is an enhancement; keep rendered canvas visible even if text extraction fails.
      }
    }
  } catch (e: unknown) {
    if (!(e instanceof Error && e.name === 'RenderingCancelledException')) {
      // ignore benign race errors on navigation
    }
  } finally {
    if (version === loadVersion) {
      slot.rendering = false
    }
  }
}

function scheduleVisibleRenders() {
  const ver = loadVersion
  const queue = new Set<number>()
  let minVis = Infinity
  let maxVis = -Infinity
  for (const n of visiblePages) {
    if (n < minVis) minVis = n
    if (n > maxVis) maxVis = n
    queue.add(n)
    if (n > 1) queue.add(n - 1)
    if (n < totalPages.value) queue.add(n + 1)
  }
  if (!queue.size && totalPages.value > 0) {
    minVis = 1
    maxVis = Math.min(2, totalPages.value)
    queue.add(1)
    if (totalPages.value > 1) queue.add(2)
  }
  // Evict far-offscreen canvas backing stores & text layers so long PDFs never OOM WebViews.
  if (minVis <= maxVis) {
    const keepLo = Math.max(1, minVis - EVICT_MARGIN)
    const keepHi = Math.min(totalPages.value, maxVis + EVICT_MARGIN)
    for (const num of Array.from(renderedPages)) {
      if (num < keepLo || num > keepHi) {
        evictPage(num)
      }
    }
  }
  for (const n of queue) {
    void renderPage(n, ver)
  }
}

function setupObserver() {
  observer?.disconnect()
  if (typeof IntersectionObserver === 'undefined' || !scrollEl.value) return
  observer = new IntersectionObserver(
    (entries) => {
      for (const entry of entries) {
        const num = Number((entry.target as HTMLElement).dataset.page || 0)
        if (!num) continue
        if (entry.isIntersecting) {
          visiblePages.add(num)
        } else {
          visiblePages.delete(num)
        }
      }
      if (visiblePages.size > 0) {
        const sorted = Array.from(visiblePages).sort((a, b) => a - b)
        currentPage.value = sorted[0]
        pageInput.value = String(sorted[0])
      }
      scheduleVisibleRenders()
    },
    { root: scrollEl.value, rootMargin: '600px 0px', threshold: 0.01 },
  )
  for (const el of pageEls.values()) {
    observer.observe(el)
  }
}

function measureContainer() {
  if (!scrollEl.value) return
  const w = scrollEl.value.clientWidth
  if (w > 120) containerWidth.value = w
}

async function loadDocument() {
  loadAbort?.abort()
  const ver = ++loadVersion
  loading.value = true
  error.value = ''
  pages.value = []
  totalPages.value = 0
  currentPage.value = 1
  pageInput.value = '1'
  await destroyDoc()
  if (ver !== loadVersion) return

  if (!props.srcUrl) {
    loading.value = false
    error.value = tr("缺少文档预览地址")
    return
  }

  const ctrl = new AbortController()
  loadAbort = ctrl
  try {
    const res = await fetch(props.srcUrl, { credentials: 'include', signal: ctrl.signal })
    if (!res.ok) {
      let detail = `HTTP ${res.status}`
      try {
        const data = await res.json()
        if (data?.error) detail = data.error
      } catch {
        // non-json error
      }
      throw new Error(detail)
    }
    const buf = await res.arrayBuffer()
    if (ver !== loadVersion) return

    const pdfjs = await ensurePdfjs()
    if (ver !== loadVersion) return

    const loadingTask = pdfjs.getDocument({
      data: new Uint8Array(buf),
      cMapUrl: '/pdfjs/cmaps/',
      cMapPacked: true,
      standardFontDataUrl: '/pdfjs/standard_fonts/',
      useSystemFonts: true,
      isEvalSupported: false,
    })
    activeLoadingTask = loadingTask
    const doc = await loadingTask.promise
    if (activeLoadingTask === loadingTask) activeLoadingTask = null
    if (ver !== loadVersion) {
      await doc.destroy().catch(() => {})
      return
    }

    pdfDoc = doc
    totalPages.value = doc.numPages

    // Measure first page immediately, then hydrate exact sizes for multi-page docs with mixed orientations.
    const firstPage = await doc.getPage(1)
    if (ver !== loadVersion) return
    const firstVp = firstPage.getViewport({ scale: 1 })
    const initialSlots: PageSlot[] = []
    for (let i = 1; i <= doc.numPages; i++) {
      initialSlots.push({
        num: i,
        baseWidth: firstVp.width,
        baseHeight: firstVp.height,
        renderedScale: 0,
        renderedRotation: -1,
        rendering: false,
      })
    }
    pages.value = initialSlots
    loading.value = false

    await nextTick()
    measureContainer()
    setupObserver()
    if (props.targetPage && ver === loadVersion) goToPage(props.targetPage)
    scheduleVisibleRenders()

    // Hydrate exact dimensions for up to the first 12 pages eagerly; remaining pages update lazily when rendered.
    if (doc.numPages > 1) {
      const limit = Math.min(doc.numPages, 12)
      for (let i = 2; i <= limit; i++) {
        if (ver !== loadVersion) break
        try {
          const p = await doc.getPage(i)
          const vp = p.getViewport({ scale: 1 })
          if (ver === loadVersion && pages.value[i - 1]) {
            pages.value[i - 1].baseWidth = vp.width
            pages.value[i - 1].baseHeight = vp.height
          }
        } catch {
          break
        }
      }
    }
  } catch (e: unknown) {
    if (isAbortError(e) || ver !== loadVersion) return
    error.value = extractErrorMessage(e, tr("PDF 加载失败"))
    loading.value = false
  }
}

function zoomBy(delta: number) {
  const cur = effectiveScale.value
  fitWidth.value = false
  manualScale.value = Math.max(0.4, Math.min(3, Math.round((cur + delta) * 100) / 100))
}

function enableFitWidth() {
  fitWidth.value = true
  measureContainer()
}

function rotateClockwise() {
  rotation.value = (rotation.value + 90) % 360
}

function goToPage(num: number) {
  const clamped = Math.max(1, Math.min(totalPages.value || 1, Math.floor(num)))
  currentPage.value = clamped
  pageInput.value = String(clamped)
  const el = pageEls.get(clamped)
  el?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}

function submitPageInput() {
  const n = Number(pageInput.value)
  if (Number.isFinite(n) && n >= 1) {
    goToPage(n)
  } else {
    pageInput.value = String(currentPage.value)
  }
}

const selectionCapture = createSelectionCapture()

function capturePageText(pageNum: number) {
  if (!props.enablePointing) return
  const sel = window.getSelection()
  const quote = extractCleanSelectionText(sel).trim()
  if (quote.length < 2) return
  const rect = sel?.rangeCount ? sel.getRangeAt(0).getBoundingClientRect() : null
  if (!rect || (rect.width === 0 && rect.height === 0)) return
  emit('pick', {
    target: { kind: 'text', file: props.filePath, line: pageNum, quote: quote.slice(0, 1200) },
    rect: { x: rect.left + rect.width / 2, y: rect.top, bottom: rect.bottom + 10 },
    symbolActions: pdfActions.value,
    canDirectDelete: false,
  })
}

function onSelectPageText(ev: MouseEvent, pageNum: number) {
  if (!props.enablePointing) return
  selectionCapture.handleMouseUp(ev, () => capturePageText(pageNum), ev.currentTarget as Element | null)
}

watch(
  () => [effectiveScale.value, rotation.value],
  () => {
    if (!pdfDoc || !pages.value.length) return
    for (const slot of pages.value) {
      slot.renderedScale = 0
    }
    scheduleVisibleRenders()
  },
)

watch(
  () => props.srcUrl,
  () => {
    void loadDocument()
  },
  { immediate: true },
)

onMounted(() => {
  measureContainer()
  if (typeof ResizeObserver !== 'undefined' && scrollEl.value) {
    resizeObserver = new ResizeObserver(() => {
      if (resizeTimer) clearTimeout(resizeTimer)
      resizeTimer = setTimeout(() => {
        measureContainer()
      }, 90)
    })
    resizeObserver.observe(scrollEl.value)
  }
})

onBeforeUnmount(() => {
  selectionCapture.cancel()
  loadVersion++
  loadAbort?.abort()
  observer?.disconnect()
  resizeObserver?.disconnect()
  if (resizeTimer) clearTimeout(resizeTimer)
  void destroyDoc()
})
</script>

<template>
  <div class="pdf-surface">
    <div class="pdf-toolbar">
      <div class="pdf-tb-group">
        <span class="pdf-badge mono">{{ badge }}</span>
        <template v-if="totalPages > 0">
          <button type="button" class="icon-btn" :title="tr('上一页')" :disabled="currentPage <= 1" @click="goToPage(currentPage - 1)">
            <ChevronLeft :size="14" />
          </button>
          <span class="page-jump">
            <input
              v-model="pageInput"
              class="page-input mono"
              inputmode="numeric"
              :aria-label="tr('页码')"
              @keydown.enter="submitPageInput"
              @blur="submitPageInput"
            />
            <span class="page-total mono">/ {{ totalPages }}</span>
          </span>
          <button type="button" class="icon-btn" :title="tr('下一页')" :disabled="currentPage >= totalPages" @click="goToPage(currentPage + 1)">
            <ChevronRight :size="14" />
          </button>
        </template>
      </div>

      <div class="pdf-tb-group">
        <button type="button" class="icon-btn" :title="tr('缩小')" @click="zoomBy(-0.15)">
          <ZoomOut :size="14" />
        </button>
        <span class="zoom-readout mono">{{ zoomPercent }}%</span>
        <button type="button" class="icon-btn" :title="tr('放大')" @click="zoomBy(0.15)">
          <ZoomIn :size="14" />
        </button>
        <button type="button" class="btn btn-ghost btn-sm" :class="{ active: fitWidth }" :title="tr('适应宽度')" @click="enableFitWidth">
          <Maximize2 :size="12" />
          <span class="hide-xs">{{ tr("适应") }}</span>
        </button>
        <button type="button" class="icon-btn" :title="tr('顺时针旋转 90°')" @click="rotateClockwise">
          <RotateCw :size="13.5" />
        </button>
        <button type="button" class="icon-btn" :title="tr('重新渲染')" @click="loadDocument">
          <RefreshCw :size="13.5" />
        </button>
        <a v-if="srcUrl" :href="srcUrl" target="_blank" rel="noopener noreferrer" class="icon-btn" :title="tr('在浏览器原生窗口打开 PDF')">
          <ExternalLink :size="13.5" />
        </a>
        <a v-if="effectiveDownloadHref" :href="effectiveDownloadHref" class="btn btn-ghost btn-sm" download :title="tr('下载原文件')">
          <Download :size="12.5" />
          <span class="hide-xs">{{ tr("下载") }}</span>
        </a>
      </div>
    </div>

    <div ref="scrollEl" class="pdf-scroll">
      <div v-if="loading" class="pdf-state">
        <Loader2 :size="20" class="spin" />
        <span>{{ loadingText || tr('正在渲染 PDF 页面…') }}</span>
      </div>

      <div v-else-if="error" class="pdf-state pdf-error">
        <div>{{ tr("PDF 渲染失败：") }}{{ error }}</div>
        <div class="pdf-err-ops">
          <button type="button" class="btn btn-outline btn-sm" @click="loadDocument">
            <RefreshCw :size="12.5" />
            <span>{{ tr("重试") }}</span>
          </button>
          <a v-if="srcUrl" :href="srcUrl" target="_blank" rel="noopener noreferrer" class="btn btn-outline btn-sm">
            <ExternalLink :size="12.5" />
            <span>{{ tr("原生打开") }}</span>
          </a>
          <a v-if="effectiveDownloadHref" :href="effectiveDownloadHref" class="btn btn-primary btn-sm" download>
            <Download :size="12.5" />
            <span>{{ tr("下载原文件") }}</span>
          </a>
        </div>
      </div>

      <div v-else class="pdf-pages">
        <div
          v-for="slot in pages"
          :key="slot.num"
          :ref="(el) => setPageRef(slot.num, el)"
          :data-page="slot.num"
          class="pdf-page-sheet"
          :style="{
            width: `${pageDisplayDims(slot).width}px`,
            height: `${pageDisplayDims(slot).height}px`,
          }"
          @mouseup="onSelectPageText($event, slot.num)"
        >
          <canvas :ref="(el) => setCanvasRef(slot.num, el)" class="pdf-canvas" />
          <div :ref="(el) => setTextLayerRef(slot.num, el)" class="pdf-text-layer" />
          <div v-if="slot.rendering && slot.renderedScale === 0" class="pdf-page-loading">
            <Loader2 :size="16" class="spin" />
          </div>
          <span class="pdf-page-tag mono">{{ slot.num }} / {{ totalPages }}</span>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.pdf-surface {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.pdf-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  padding: 4px 18px 8px;
  border-bottom: none;
  background: transparent;
  flex-shrink: 0;
}
.pdf-tb-group {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}
.pdf-badge {
  font-size: 10.5px;
  font-weight: 700;
  padding: 2px 7px;
  border-radius: var(--radius-pill);
  background: var(--accent-soft);
  color: var(--accent-color);
  letter-spacing: 0.02em;
}
.page-jump {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 12px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.page-input {
  width: 44px;
  height: 24px;
  padding: 0 5px;
  border-radius: 6px;
  border: 1px solid color-mix(in srgb, var(--glass-border) 72%, transparent);
  background: color-mix(in srgb, var(--glass-tint) 32%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  text-align: center;
  font-size: 12px;
}
.page-total {
  font-size: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.zoom-readout {
  min-width: 42px;
  text-align: center;
  font-size: 11.5px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.btn.active {
  background: var(--accent-soft);
  color: var(--accent-color);
  font-weight: 600;
}
.pdf-scroll {
  flex: 1;
  min-height: 0;
  overflow: auto;
  -webkit-overflow-scrolling: touch;
  background: transparent;
  padding: 8px 20px 104px;
}
.pdf-state {
  min-height: 240px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  color: var(--ink-muted);
  font-size: 13.5px;
  text-align: center;
}
.pdf-error {
  color: var(--danger);
}
.pdf-err-ops {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 8px;
}
.pdf-pages {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 18px;
}
.pdf-page-sheet {
  position: relative;
  background: #ffffff;
  border-radius: 6px;
  box-shadow: 0 4px 20px rgba(15, 23, 42, 0.14), 0 0 0 1px rgba(15, 23, 42, 0.08);
  overflow: hidden;
  flex-shrink: 0;
}
.pdf-canvas {
  display: block;
}
.pdf-text-layer {
  position: absolute;
  inset: 0;
  overflow: hidden;
  line-height: 1;
  text-size-adjust: none;
  forced-color-adjust: none;
  transform-origin: 0 0;
  z-index: 2;
}
.pdf-text-layer :deep(span),
.pdf-text-layer :deep(br) {
  color: transparent;
  position: absolute;
  white-space: pre;
  cursor: text;
  transform-origin: 0% 0%;
}
.pdf-text-layer :deep(::selection) {
  background: rgba(59, 130, 246, 0.28);
}
.pdf-page-loading {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(255, 255, 255, 0.72);
  color: #64748b;
  z-index: 3;
}
.pdf-page-tag {
  position: absolute;
  right: 10px;
  bottom: 8px;
  padding: 2px 7px;
  border-radius: 999px;
  background: rgba(15, 23, 42, 0.56);
  color: #ffffff;
  font-size: 10.5px;
  pointer-events: none;
  z-index: 4;
  opacity: 0.75;
}
.spin {
  animation: pdf-spin 1s linear infinite;
}
@keyframes pdf-spin {
  from { transform: rotate(0deg); }
  to { transform: rotate(360deg); }
}
@media (max-width: 640px) {
  .hide-xs {
    display: none;
  }
  .pdf-scroll {
    padding: 12px 8px 96px;
  }
}
</style>
