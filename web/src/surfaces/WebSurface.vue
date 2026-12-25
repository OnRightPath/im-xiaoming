<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { RefreshCw } from 'lucide-vue-next'
import type { AnchorView } from '@/kernel/types'
import { parsePointTarget, type PointPick, type SymbolAction } from '@/pointing/types'

const props = defineProps<{
  filePath: string
  content: string
  anchors: AnchorView[]
  beforeContent: string | null
  inspect?: boolean
  before?: boolean
  embedded?: boolean
  readOnly?: boolean
}>()

const emit = defineEmits<{
  pick: [p: PointPick]
  focusAnchor: [id: string]
}>()

const iframeEl = ref<HTMLIFrameElement | null>(null)
const inspectMode = computed(() => !props.readOnly && !!props.inspect && !props.before)
defineExpose({ reloadPreview })
const renderKey = ref(0)
const ready = ref(false)
let nonce = makeNonce()
let pinsTimer: ReturnType<typeof setTimeout> | undefined

const isSvg = computed(() => /\.svg$/i.test(props.filePath))
const effectiveHtml = computed(() =>
  props.before && props.beforeContent !== null ? props.beforeContent : props.content,
)

const uiSymbolActions = computed<SymbolAction[]>(() => [
  { id: 'font-up', glyph: 'font-up', tooltip: tr("A↑ 调大字号与视觉权重"), intent: 'edit', prompt: tr("适当增大该元素的字号与视觉权重，保持周围排版协调") },
  { id: 'spacing', glyph: 'spacing', tooltip: tr("↔ 优化内外边距与间距"), intent: 'edit', prompt: tr("优化该元素的内外边距与间距，使页面更舒展耐看") },
  { id: 'palette', glyph: 'palette', tooltip: tr("🎨 优化配色与对比度"), intent: 'edit', prompt: tr("优化该元素的配色方案与文字对比度，使其清晰醒目") },
  { id: 'align', glyph: 'align', tooltip: tr("≡ 居中并规整对齐方式"), intent: 'edit', prompt: tr("调整该元素及其内部内容的对齐方式，使其整体居中规整") },
])

function makeNonce() {
  return `pv-${Date.now()}-${Math.random().toString(36).slice(2, 9)}`
}

function sendToSandbox(payload: Record<string, unknown>) {
  const win = iframeEl.value?.contentWindow
  if (!win) return
  win.postMessage({ nonce, ...payload }, '*')
}

function pushPins() {
  if (!ready.value || props.before) return
  const pins = props.anchors
    .map((a, idx) => {
      const sel = parsePointTarget(a)
      if (sel?.kind !== 'dom') return null
      return {
        id: a.id,
        index: idx + 1,
        css: sel.css,
        status: a.status,
        intent: a.intent || 'edit',
        note: a.note || '',
      }
    })
    .filter(Boolean)
  sendToSandbox({ type: 'pv:pins', pins })
}

function reloadPreview() {
  clearTimeout(pinsTimer)
  ready.value = false
  nonce = makeNonce()
  renderKey.value++
}

function onWindowMessage(ev: MessageEvent) {
  if (ev.source !== iframeEl.value?.contentWindow) return
  const d = ev.data
  if (!d || typeof d !== 'object') return

  if (d.type === 'pv:ready' && !ready.value) {
    ready.value = true
    sendToSandbox({
      type: 'pv:render',
      html: effectiveHtml.value,
      isSvg: isSvg.value,
      inspect: inspectMode.value && !props.before,
    })
    pinsTimer = setTimeout(pushPins, 90)
    return
  }

  if (d.nonce !== nonce) return

  if (d.type === 'pv:pick' && d.target) {
    if (props.readOnly) return
    const frameRect = iframeEl.value?.getBoundingClientRect()
    const rx = (frameRect?.left || 0) + Number(d.rect?.x || 120)
    const ry = (frameRect?.top || 0) + Number(d.rect?.y || 120)
    emit('pick', {
      target: {
        kind: 'dom',
        file: props.filePath,
        css: String(d.target.css || ''),
        html: String(d.target.html || ''),
        text: String(d.target.text || ''),
        styles: d.target.styles || {},
      },
      rect: { x: rx, y: ry },
      symbolActions: uiSymbolActions.value,
      canDirectDelete: false,
    })
  } else if (d.type === 'pv:focusPin' && d.id) {
    emit('focusAnchor', String(d.id))
  }
}

watch(
  () => [props.filePath, effectiveHtml.value],
  () => reloadPreview(),
)

watch(inspectMode, (val) => {
  sendToSandbox({ type: 'pv:mode', inspect: val && !props.before })
})

const anchorsSig = computed(() =>
  props.anchors.map((a) => `${a.id}:${a.status}:${a.intent || ''}:${a.note || ''}`).join('|'),
)

watch(anchorsSig, () => pushPins())

onMounted(() => window.addEventListener('message', onWindowMessage))
onBeforeUnmount(() => {
  clearTimeout(pinsTimer)
  window.removeEventListener('message', onWindowMessage)
})
</script>

<template>
  <div class="web-surface">
    <button v-if="!embedded" type="button" class="icon-btn standalone-reload" :title="tr('重新渲染预览')" @click="reloadPreview">
      <RefreshCw :size="14" />
    </button>
    <div class="preview-frame-wrap">
      <iframe
        :key="renderKey"
        ref="iframeEl"
        src="/preview-sandbox.html"
        sandbox="allow-scripts"
        class="preview-iframe"
        :title="filePath"
      />
    </div>
  </div>
</template>

<style scoped>
.web-surface {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.standalone-reload { align-self: flex-end; margin-right: 18px; }
.preview-frame-wrap {
  flex: 1;
  min-height: 0;
  padding: 4px 16px max(16px, var(--safe-bottom));
  display: flex;
}
.preview-iframe {
  width: 100%;
  height: 100%;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  border-radius: 16px;
  background: #ffffff;
  box-shadow: var(--glass-frosted-card-shadow);
}
</style>
