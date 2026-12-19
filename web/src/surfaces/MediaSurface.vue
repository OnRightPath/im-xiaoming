<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, defineAsyncComponent, ref, watch } from 'vue'
import { Download, FileText, Maximize2, ZoomIn, ZoomOut } from 'lucide-vue-next'
import type { AnchorView } from '@/kernel/types'
import { parsePointTarget, type PointPick, type SymbolAction } from '@/pointing/types'
import { formatFileBytes } from '@/utils/fileRenderers'
const PdfSurface = defineAsyncComponent(() => import('./PdfSurface.vue'))

const props = withDefaults(
  defineProps<{
    filePath: string
    kind: 'image' | 'pdf' | 'office' | 'audio' | 'video' | 'binary'
    rawUrl: string
    targetPage?: number | null
    previewUrl?: string
    format?: string
    fileSize?: number
    anchors?: AnchorView[]
    enablePointing?: boolean
  }>(),
  {
    previewUrl: '',
    format: '',
    fileSize: 0,
    anchors: () => [],
    enablePointing: true,
  },
)

const emit = defineEmits<{
  pick: [p: PointPick]
  focusAnchor: [id: string]
}>()

const imgWrapEl = ref<HTMLElement | null>(null)
const dragStart = ref<{ x: number; y: number } | null>(null)
const dragCur = ref<{ x: number; y: number } | null>(null)
const imgZoom = ref(1)
const imgFit = ref(true)
const imgNatural = ref<{ w: number; h: number } | null>(null)
const mediaError = ref('')

const imgActions = computed<SymbolAction[]>(() => [
  { id: 'palette', glyph: 'palette', tooltip: tr("🎨 调整此区域配色/风格"), intent: 'edit', prompt: tr("调整图像该区域的配色与视觉表现") },
  { id: 'spacing', glyph: 'spacing', tooltip: tr("↔ 调整该区域构图与留白"), intent: 'edit', prompt: tr("调整图像该区域的构图、比例与留白") },
])

const downloadHref = computed(() => {
  if (!props.rawUrl) return ''
  return `${props.rawUrl}${props.rawUrl.includes('?') ? '&' : '?'}download=1`
})

const imagePins = computed(() =>
  (props.anchors || [])
    .map((a, idx) => {
      const sel = parsePointTarget(a)
      if (sel?.kind !== 'bbox') return null
      return {
        id: a.id,
        index: idx + 1,
        status: a.status,
        intent: a.intent,
        note: a.note,
        style: {
          left: `${sel.x * 100}%`,
          top: `${sel.y * 100}%`,
          width: `${Math.max(sel.w * 100, 3)}%`,
          height: `${Math.max(sel.h * 100, 3)}%`,
        },
      }
    })
    .filter(Boolean) as { id: string; index: number; status: string; intent?: string; note?: string; style: Record<string, string> }[],
)

const draftBoxStyle = computed(() => {
  if (!dragStart.value || !dragCur.value) return null
  const x = Math.min(dragStart.value.x, dragCur.value.x)
  const y = Math.min(dragStart.value.y, dragCur.value.y)
  const w = Math.abs(dragCur.value.x - dragStart.value.x)
  const h = Math.abs(dragCur.value.y - dragStart.value.y)
  return { left: `${x * 100}%`, top: `${y * 100}%`, width: `${w * 100}%`, height: `${h * 100}%` }
})

const imgStyle = computed(() => {
  if (imgFit.value) return {}
  if (imgNatural.value?.w) {
    return {
      width: `${Math.round(imgNatural.value.w * imgZoom.value)}px`,
      maxWidth: 'none',
      maxHeight: 'none',
    }
  }
  return { zoom: imgZoom.value }
})

function zoomImg(delta: number) {
  imgFit.value = false
  imgZoom.value = Math.max(0.25, Math.min(4, Math.round((imgZoom.value + delta) * 100) / 100))
}

function resetImgFit() {
  imgFit.value = true
  imgZoom.value = 1
}

function onImgLoad(ev: Event) {
  const el = ev.target as HTMLImageElement | null
  if (el && el.naturalWidth && el.naturalHeight) {
    imgNatural.value = { w: el.naturalWidth, h: el.naturalHeight }
  }
  mediaError.value = ''
}

function normPoint(ev: PointerEvent): { x: number; y: number } | null {
  const r = imgWrapEl.value?.getBoundingClientRect()
  if (!r || !r.width || !r.height) return null
  return {
    x: Math.max(0, Math.min(1, (ev.clientX - r.left) / r.width)),
    y: Math.max(0, Math.min(1, (ev.clientY - r.top) / r.height)),
  }
}

function onImgDown(ev: PointerEvent) {
  if (!props.enablePointing || ev.button !== 0) return
  const pt = normPoint(ev)
  if (!pt) return
  dragStart.value = pt
  dragCur.value = pt
}

function onImgMove(ev: PointerEvent) {
  if (!dragStart.value) return
  dragCur.value = normPoint(ev)
}

function onImgUp(ev: PointerEvent) {
  if (!dragStart.value || !dragCur.value) return
  const x = Math.min(dragStart.value.x, dragCur.value.x)
  const y = Math.min(dragStart.value.y, dragCur.value.y)
  const w = Math.max(0.04, Math.abs(dragCur.value.x - dragStart.value.x))
  const h = Math.max(0.04, Math.abs(dragCur.value.y - dragStart.value.y))
  dragStart.value = null
  dragCur.value = null
  emit('pick', {
    target: { kind: 'bbox', file: props.filePath, x, y, w, h },
    rect: { x: ev.clientX, y: ev.clientY },
    symbolActions: imgActions.value,
  })
}

watch(
  () => [props.filePath, props.rawUrl],
  () => {
    imgFit.value = true
    imgZoom.value = 1
    imgNatural.value = null
    mediaError.value = ''
  },
)
</script>

<template>
  <div class="media-surface">
    <PdfSurface
      v-if="kind === 'pdf' && rawUrl"
      :file-path="filePath"
      :src-url="rawUrl"
      :target-page="targetPage"
      :download-url="rawUrl"
      badge="PDF"
      :enable-pointing="enablePointing"
      @pick="(p) => emit('pick', p)"
    />

    <PdfSurface
      v-else-if="kind === 'office' && previewUrl"
      :file-path="filePath"
      :src-url="previewUrl"
      :target-page="targetPage"
      :download-url="rawUrl"
      :badge="`${(format || 'OFFICE').toUpperCase()} → PDF`"
      :loading-text="tr('正在通过 LibreOffice 渲染高保真排版页面…')"
      :enable-pointing="enablePointing"
      @pick="(p) => emit('pick', p)"
    />

    <div v-else-if="kind === 'image' && rawUrl" class="img-shell">
      <div class="media-subbar">
        <div class="sub-group">
          <span v-if="imgNatural" class="dim-badge mono">{{ imgNatural.w }} × {{ imgNatural.h }}</span>
        </div>
        <div class="sub-group">
          <button type="button" class="icon-btn" :title="tr('缩小')" @click="zoomImg(-0.2)">
            <ZoomOut :size="13.5" />
          </button>
          <span class="zoom-readout mono">{{ imgFit ? tr("适应") : `${Math.round(imgZoom * 100)}%` }}</span>
          <button type="button" class="icon-btn" :title="tr('放大')" @click="zoomImg(0.2)">
            <ZoomIn :size="13.5" />
          </button>
          <button type="button" class="btn btn-ghost btn-sm" :class="{ active: imgFit }" :title="tr('适应窗口')" @click="resetImgFit">
            <Maximize2 :size="12" />
            <span>{{ tr("适应") }}</span>
          </button>
          <a v-if="downloadHref" :href="downloadHref" class="btn btn-ghost btn-sm" download>
            <Download :size="12.5" />
            <span>{{ tr("下载") }}</span>
          </a>
        </div>
      </div>

      <div class="img-stage">
        <div
          ref="imgWrapEl"
          class="img-wrap"
          :class="{ 'can-pick': enablePointing }"
          @pointerdown="onImgDown"
          @pointermove="onImgMove"
          @pointerup="onImgUp"
        >
          <img
            :src="rawUrl"
            :alt="filePath"
            class="preview-img"
            :style="imgStyle"
            draggable="false"
            @load="onImgLoad"
            @error="mediaError = tr('图片加载失败或格式不受当前浏览器支持')"
          />
          <div v-if="draftBoxStyle" class="bbox-draft" :style="draftBoxStyle" />
          <button
            v-for="pin in imagePins"
            :key="pin.id"
            type="button"
            class="bbox-pin"
            :class="{ resolved: pin.status === 'resolved', delete: pin.status === 'open' && pin.intent === 'delete' }"
            :style="pin.style"
            :title="pin.note"
            @pointerdown.stop
            @click.stop="emit('focusAnchor', pin.id)"
          >
            <span class="pin-badge">{{ pin.status === 'resolved' ? `✓${pin.index}` : pin.index }}</span>
          </button>
        </div>
        <div v-if="mediaError" class="media-err">{{ mediaError }}</div>
      </div>
    </div>

    <div v-else-if="kind === 'audio' && rawUrl" class="media-card-wrap">
      <div class="media-card">
        <div class="mono media-name">{{ filePath }}</div>
        <div v-if="fileSize" class="media-meta mono">{{ formatFileBytes(fileSize) }}</div>
        <audio :src="rawUrl" controls class="media-audio" @error="mediaError = tr('当前浏览器不支持此音频编码，请下载播放')" />
        <div v-if="mediaError" class="media-err">{{ mediaError }}</div>
        <a v-if="downloadHref" :href="downloadHref" class="btn btn-outline btn-sm" download>
          <Download :size="13" />
          <span>{{ tr("下载音频") }}</span>
        </a>
      </div>
    </div>

    <div v-else-if="kind === 'video' && rawUrl" class="media-card-wrap">
      <div class="video-stage">
        <video :src="rawUrl" controls class="media-video" @error="mediaError = tr('当前浏览器不支持此视频编码，请下载播放')" />
        <div v-if="mediaError" class="media-err">{{ mediaError }}</div>
        <a v-if="downloadHref" :href="downloadHref" class="btn btn-outline btn-sm" download>
          <Download :size="13" />
          <span>{{ tr("下载视频") }}</span>
        </a>
      </div>
    </div>

    <div v-else class="media-card-wrap">
      <div class="media-card">
        <FileText :size="28" class="card-ic" />
        <div class="mono media-name">{{ filePath }}</div>
        <div class="media-meta">
          <span v-if="format" class="mono fmt-chip">{{ format.toUpperCase() }}</span>
          <span class="mono">{{ formatFileBytes(fileSize) }}</span>
        </div>
        <div v-if="kind === 'office'" class="media-tip">{{ tr("当前环境未安装 LibreOffice 转换组件，请下载原文件查看") }}</div>
        <a v-if="downloadHref" :href="downloadHref" class="btn btn-primary btn-sm" download>
          <Download :size="13" />
          <span>{{ tr("下载文件") }}</span>
        </a>
      </div>
    </div>
  </div>
</template>

<style scoped>
.media-surface {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  overflow: hidden;
}
.img-shell {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.media-subbar {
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
.sub-group {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.sub-hint {
  font-size: 12px;
  color: var(--ink-muted);
}
.dim-badge {
  font-size: 11px;
  padding: 1px 7px;
  border-radius: var(--radius-pill);
  background: var(--glass-pill-bg);
  color: var(--ink-secondary);
}
.zoom-readout {
  min-width: 40px;
  text-align: center;
  font-size: 11.5px;
  color: var(--ink-secondary);
}
.btn.active {
  background: var(--accent-soft);
  color: var(--accent-color);
  font-weight: 600;
}
.img-stage {
  flex: 1;
  min-height: 0;
  overflow: auto;
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: 18px 20px 100px;
  gap: 10px;
}
.img-wrap {
  position: relative;
  display: inline-block;
  max-width: 100%;
  user-select: none;
}
.img-wrap.can-pick {
  cursor: crosshair;
}
.preview-img {
  display: block;
  max-width: 100%;
  max-height: 74vh;
  border-radius: var(--radius-md);
  box-shadow: var(--glass-shadow-md);
}
.bbox-draft {
  position: absolute;
  border: 2px solid var(--accent-color);
  background: var(--accent-soft);
  pointer-events: none;
  border-radius: 4px;
}
.bbox-pin {
  position: absolute;
  border: 2px dashed var(--warn);
  background: var(--warn-soft);
  border-radius: 4px;
  cursor: pointer;
}
.bbox-pin.delete {
  border-color: var(--danger);
  background: var(--danger-soft);
}
.bbox-pin.resolved {
  border-color: var(--success);
  background: var(--success-soft);
}
.pin-badge {
  position: absolute;
  top: -10px;
  right: -10px;
  min-width: 20px;
  height: 20px;
  padding: 0 5px;
  border-radius: var(--radius-pill);
  background: var(--warn);
  color: #ffffff;
  font-size: 11px;
  font-weight: 700;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}
.bbox-pin.resolved .pin-badge {
  background: var(--success);
}
.bbox-pin.delete .pin-badge {
  background: var(--danger);
}
.media-card-wrap {
  flex: 1;
  min-height: 0;
  overflow: auto;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
}
.media-card {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  padding: 26px 34px;
  border-radius: 18px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
  max-width: 460px;
  width: 100%;
  text-align: center;
}
.card-ic {
  color: var(--accent-color);
}
.media-name {
  font-size: 13.5px;
  word-break: break-all;
}
.media-meta {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
  color: var(--ink-muted);
}
.fmt-chip {
  padding: 1px 7px;
  border-radius: var(--radius-pill);
  background: var(--accent-soft);
  color: var(--accent-color);
  font-weight: 600;
}
.media-tip {
  font-size: 12px;
  color: var(--ink-muted);
}
.media-err {
  font-size: 12.5px;
  color: var(--danger);
}
.media-audio {
  width: min(360px, 75vw);
}
.video-stage {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 12px;
  max-width: 100%;
}
.media-video {
  max-width: 100%;
  max-height: 75vh;
  border-radius: var(--radius-md);
}
</style>
