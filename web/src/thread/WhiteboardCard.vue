<script lang="ts">
// Single shared theme MutationObserver across all interactive WhiteboardCard instances
// (observes only data-theme/data-theme-base, avoiding per-card observers & class-attr churn).
const wbThemeSubscribers = new Set<() => void>()
let wbSharedThemeObserver: MutationObserver | null = null

function subscribeWbTheme(cb: () => void): () => void {
  wbThemeSubscribers.add(cb)
  if (
    !wbSharedThemeObserver &&
    typeof MutationObserver !== 'undefined' &&
    typeof document !== 'undefined'
  ) {
    wbSharedThemeObserver = new MutationObserver(() => {
      for (const fn of wbThemeSubscribers) fn()
    })
    wbSharedThemeObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme', 'data-theme-base'],
    })
  }
  return () => {
    wbThemeSubscribers.delete(cb)
    if (wbThemeSubscribers.size === 0 && wbSharedThemeObserver) {
      wbSharedThemeObserver.disconnect()
      wbSharedThemeObserver = null
    }
  }
}
</script>

<script setup lang="ts">
import GraphBoard from '@/learning/GraphBoard.vue'
import { t as tr } from '@/i18n'
import { computed, inject, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  AlertTriangle,
  ArrowDown,
  ChevronLeft,
  ChevronRight,
  Eye,
  GitBranch,
  HelpCircle,
  Layers,
  Lightbulb,
  Loader2,
  Maximize2,
  MessageSquarePlus,
  Pause,
  Play,
  RotateCcw,
  Scale,
  Sigma,
  SlidersHorizontal,
  Sparkles,
  Terminal,
  ZoomIn,
  ZoomOut,
  X,
} from 'lucide-vue-next'
import { hasMathDelimiters, renderMarkdown, renderMathText, renderTexBlock, sanitizeSVG } from '@/kernel/markdown'
import {
  MAX_WHITEBOARD_HTML_CHARS,
  MAX_WHITEBOARD_SVG_CHARS,
  applySvgStepState,
  stampSvgStepClasses,
  type WhiteboardCompareRow,
  type WhiteboardData,
  type WhiteboardInstanceRow,
} from '@/kernel/whiteboard'
import { whiteboardReflection } from '@/kernel/whiteboardReflection'
import WhiteboardPath from './WhiteboardPath.vue'
import WhiteboardStepActions from './WhiteboardStepActions.vue'
import WhiteboardStepCaption from './WhiteboardStepCaption.vue'
import { drillQuestion, lessonKey, type Drill } from '@/kernel/whiteboardLesson'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'
import { registerCommand, runLocalShortcut } from '@/shortcuts/registry'

const props = defineProps<{
  data: WhiteboardData
  cardKey?: string
  askHandler?: (prompt: string) => void
}>()
const emit = defineEmits<{ ask: [prompt: string] }>()
const studio = useStudioStore()
const stage = useStageStore()
const lesson = inject(lessonKey, null)
const selectedLabel = ref('')
const drillDisabled = computed(() => Boolean(props.data.streaming || lesson?.disabled.value))

const cardEl = ref<HTMLElement | null>(null)
const graphBoard = ref<InstanceType<typeof GraphBoard> | null>(null)
const stageEl = ref<HTMLElement | null>(null)
const zoomStageEl = ref<HTMLElement | null>(null)
const sandboxFrameEl = ref<HTMLIFrameElement | null>(null)
const zoomSandboxFrameEl = ref<HTMLIFrameElement | null>(null)

// Interactive sandbox state
const sandboxKey = ref(0)
const zoomSandboxKey = ref(0)
const sandboxHeight = ref(props.data.height || 440)
const sandboxReady = ref(false)
const sandboxError = ref('')
const iframeMounted = ref(typeof IntersectionObserver === 'undefined')
const inlineNonce = `wb-in-${Math.random().toString(36).slice(2, 10)}`
const zoomNonce = `wb-zm-${Math.random().toString(36).slice(2, 10)}`
let lastSandboxState: Record<string, unknown> | null = null
let unsubscribeTheme: (() => void) | null = null
let visibilityObserver: IntersectionObserver | null = null
let sandboxBound = false
let unregisterZoomCloser: (() => void) | null = null
let unregisterStepShortcuts: (() => void)[] = []

const WB_THEME_VARS = [
  '--ink',
  '--ink-2',
  '--ink-3',
  '--rule',
  '--sheet',
  '--paper',
  '--code-bg',
  '--accent',
  '--accent-solid',
  '--accent-soft',
  '--marker',
  '--ok',
  '--r-causes',
  '--r-contrast',
  '--font-sans',
  '--font-mono',
]

function readThemePayload(): { themeVars: Record<string, string>; dark: boolean } {
  const root = document.documentElement
  const dark =
    root.getAttribute('data-theme') === 'dark' ||
    root.getAttribute('data-theme-base') === 'dark'
  const themeVars: Record<string, string> = {}
  const target = cardEl.value || root
  const cs = window.getComputedStyle(target)
  for (const name of WB_THEME_VARS) {
    const val = cs.getPropertyValue(name).trim()
    if (val) themeVars[name] = val
  }
  return { themeVars, dark }
}

const isHtmlOversized = computed(
  () => props.data.kind === 'interactive' && (props.data.html?.length || 0) > MAX_WHITEBOARD_HTML_CHARS,
)

function sendRenderToSandbox(frame: HTMLIFrameElement | null, nonce: string) {
  if (!frame?.contentWindow || props.data.kind !== 'interactive' || !props.data.html || isHtmlOversized.value) return
  const { themeVars, dark } = readThemePayload()
  frame.contentWindow.postMessage(
    {
      type: 'wb:render',
      nonce,
      html: props.data.html,
      themeVars,
      dark,
      initialState: lastSandboxState,
    },
    '*',
  )
}

function broadcastThemeToSandboxes() {
  if (props.data.kind !== 'interactive') return
  const { themeVars, dark } = readThemePayload()
  if (sandboxFrameEl.value?.contentWindow) {
    sandboxFrameEl.value.contentWindow.postMessage(
      { type: 'wb:theme', nonce: inlineNonce, themeVars, dark },
      '*',
    )
  }
  if (zoomSandboxFrameEl.value?.contentWindow) {
    zoomSandboxFrameEl.value.contentWindow.postMessage(
      { type: 'wb:theme', nonce: zoomNonce, themeVars, dark },
      '*',
    )
  }
}

function onSandboxMessage(ev: MessageEvent) {
  if (props.data.kind !== 'interactive') return
  const d = ev.data
  if (!d || typeof d !== 'object') return

  const isInline = Boolean(sandboxFrameEl.value && ev.source === sandboxFrameEl.value.contentWindow)
  const isZoom = Boolean(zoomSandboxFrameEl.value && ev.source === zoomSandboxFrameEl.value.contentWindow)
  if (!isInline && !isZoom) return

  if (d.type === 'wb:ready') {
    if (isInline) {
      sandboxReady.value = true
      sendRenderToSandbox(sandboxFrameEl.value, inlineNonce)
    } else if (isZoom) {
      sendRenderToSandbox(zoomSandboxFrameEl.value, zoomNonce)
    }
    return
  }

  const expectedNonce = isInline ? inlineNonce : zoomNonce
  if (d.nonce !== expectedNonce) return

  if (d.type === 'wb:resize' && isInline) {
    const h = Number(d.height)
    if (Number.isFinite(h) && h >= 180) {
      sandboxHeight.value = Math.max(220, Math.min(920, Math.round(h)))
    }
  } else if (d.type === 'wb:state' && d.state && typeof d.state === 'object') {
    lastSandboxState = d.state as Record<string, unknown>
  } else if (d.type === 'wb:error') {
    sandboxError.value = String(d.message || tr("交互实验脚本运行出错")).slice(0, 260)
  } else if (d.type === 'wb:ask' && typeof d.prompt === 'string' && d.prompt.trim()) {
    askFollowUp(d.prompt.trim().slice(0, 600))
  }
}

function resetInteractive() {
  lastSandboxState = null
  sandboxError.value = ''
  sandboxReady.value = false
  sandboxHeight.value = props.data.height || 440
  sandboxKey.value++
  if (zoomed.value) {
    zoomSandboxKey.value++
  }
}

function askSimplifyOversized() {
  const kindLabel = props.data.kind === 'interactive' ? tr("交互实验白板") : tr("白板 SVG 图示")
  askFollowUp(
    tr("{0}「{1}」体积超出前端安全渲染上限，请精简节点或代码后重新给出更轻量的版本。", [kindLabel, props.data.title]),
  )
}

function askFixInteractiveError() {
  askFollowUp(
    tr("交互实验白板「{0}」运行时报错：`{1}`。请修复这个交互白板并重新给出可正常交互的版本。", [props.data.title, sandboxError.value]),
  )
}

// Start on Step 1 for genuine Mayer segmented "边讲边画" pacing!
const activeStep = ref(1)
const zoomed = ref(false)
const magnified = ref(false)
const playing = ref(false)
const showHint = ref(false)
const showAnswer = ref(false)
let playTimer: ReturnType<typeof setInterval> | null = null

const isMultiFrameSteps = computed(
  () => props.data.kind === 'steps' && props.data.steps.some((s) => Boolean(s.svg)),
)

const isSharedStepsSvg = computed(
  () =>
    props.data.kind === 'steps' &&
    !(isMultiFrameSteps.value && Boolean(props.data.steps[activeStep.value - 1]?.svg)),
)

const totalSteps = computed(() => {
  if (props.data.kind !== 'steps') return 1
  return Math.max(props.data.steps.length, 1)
})

const currentSvgRaw = computed(() => {
  if (isMultiFrameSteps.value) {
    return props.data.steps[activeStep.value - 1]?.svg || props.data.svg || ''
  }
  return props.data.svg || ''
})

const isSvgOversized = computed(() => currentSvgRaw.value.length > MAX_WHITEBOARD_SVG_CHARS)

const safeSvg = ref('')
const zoomSafeSvg = ref('')
let lastRawSvg = ''
let lastCleanSvg = ''
let svgThrottleTimer: ReturnType<typeof setTimeout> | null = null
let stepSyncRafId: number | null = null
let lastSvgCommitAt = 0
const SVG_STREAM_THROTTLE_MS = 120

function commitSvgRender() {
  if (svgThrottleTimer) {
    clearTimeout(svgThrottleTimer)
    svgThrottleTimer = null
  }
  lastSvgCommitAt = Date.now()

  if (isSvgOversized.value) {
    lastRawSvg = ''
    lastCleanSvg = ''
    safeSvg.value = ''
    zoomSafeSvg.value = ''
    return
  }

  const raw = currentSvgRaw.value
  let clean: string
  if (raw && raw === lastRawSvg && lastCleanSvg) {
    clean = lastCleanSvg
  } else {
    clean = sanitizeSVG(raw)
    if (!clean) {
      // While streaming, keep the last valid SVG frame when a chunk cuts mid-<svg ...> opening tag
      if (!(props.data.streaming && safeSvg.value)) {
        lastRawSvg = ''
        lastCleanSvg = ''
        safeSvg.value = ''
        zoomSafeSvg.value = ''
      }
      return
    }
    lastRawSvg = raw
    lastCleanSvg = clean
  }

  const stamped = isSharedStepsSvg.value
    ? stampSvgStepClasses(clean, activeStep.value)
    : clean
  if (safeSvg.value !== stamped) {
    safeSvg.value = stamped
  }
  if (zoomed.value && zoomSafeSvg.value !== stamped) {
    zoomSafeSvg.value = stamped
  }
  syncAllStages()
}

function scheduleSvgRender() {
  if (!props.data.streaming || !safeSvg.value) {
    commitSvgRender()
    return
  }
  const elapsed = Date.now() - lastSvgCommitAt
  if (elapsed >= SVG_STREAM_THROTTLE_MS) {
    commitSvgRender()
    return
  }
  if (!svgThrottleTimer) {
    svgThrottleTimer = setTimeout(commitSvgRender, SVG_STREAM_THROTTLE_MS - elapsed)
  }
}

const svgMaxWidth = computed(() => {
  const m = /viewBox=["']\s*[\d.-]+[\s,]+[\d.-]+[\s,]+([\d.]+)/i.exec(currentSvgRaw.value)
  if (m) {
    const w = Number(m[1])
    if (Number.isFinite(w) && w > 120) return `${Math.min(w, 860)}px`
  }
  return props.data.kind === 'steps' ? '640px' : '740px'
})

// SVG data-say labels can be abbreviated or only annotate some pages.
const currentStep = computed(() => props.data.kind === 'steps' ? props.data.steps[activeStep.value - 1] : undefined)

const reflection = computed(() => whiteboardReflection(props.data, activeStep.value))
const graphText = computed(() => props.data.streaming ? '' :
  currentStep.value?.say || currentStep.value?.md || (props.data.kind === 'draw' ? props.data.alt : ''))
function addToGraph() {
  const thread = studio.activeThread
  if (!thread || !graphText.value) return
  stopPlay()
  zoomed.value = false
  const page = currentStep.value ? tr('第 {0} 步', [activeStep.value]) : ''
  stage.practiceSeed = {
    workspaceId: thread.workspaceId, threadId: thread.id, topic: selectedLabel.value || props.data.title,
    graphDraft: { statement: graphText.value, source: [tr('白板'), props.data.title, page, props.cardKey].filter(Boolean).join(' · ') },
  }
}
function practice() {
  const thread = studio.activeThread
  if (!thread || !reflection.value) return
  stopPlay()
  zoomed.value = false
  const topic = [props.data.title, currentStep.value && tr('第 {0} 步', [activeStep.value]), selectedLabel.value].filter(Boolean).join(' · ')
  stage.practiceSeed = {
    workspaceId: thread.workspaceId, threadId: thread.id, topic,
    reflection: { ...reflection.value, source: props.cardKey },
  }
}

const compareRows = computed(() => (props.data.rows || []) as WhiteboardCompareRow[])
const instanceRows = computed(() => (props.data.rows || []) as WhiteboardInstanceRow[])
const codeLines = computed(() => (props.data.code || '').split('\n'))
const markByLine = computed(() => {
  const map = new Map<number, { idx: number; note: string }>()
  ;(props.data.marks || []).forEach((m, i) => {
    if (Number.isInteger(m.line)) map.set(m.line, { idx: i + 1, note: m.note })
  })
  return map
})

const formulaHtml = computed(() => renderTexBlock(props.data.tex || '', true))

function renderFormulaSymbolHtml(sym: string): string {
  const trimmed = (sym || '').trim()
  if (!trimmed) return ''
  if (hasMathDelimiters(trimmed)) return renderMathText(trimmed)
  // Render pure mathematical symbols / TeX expressions (e.g. `E`, `\alpha`, `x_i`, `\frac{\partial L}{\partial w}`)
  // with inline KaTeX while leaving prose labels or acronyms (e.g. `HTTP`, `PID`) untouched.
  const hasCjk = /[\u4e00-\u9fff]/.test(trimmed)
  const looksTex =
    !hasCjk &&
    (/\\[A-Za-z]+|[_^{}]/.test(trimmed) || /^[A-Za-z](?:'|\([A-Za-z0-9,\s]+\))?$/.test(trimmed))
  return looksTex ? renderTexBlock(trimmed, false) : renderMathText(trimmed)
}

const kindBadge = computed(() => {
  switch (props.data.kind) {
    case 'steps': return { label: tr("边讲边画"), icon: Layers }
    case 'graph': return { label: tr("知识图谱"), icon: GitBranch }
    case 'draw': return { label: tr("心智模型图"), icon: Sparkles }
    case 'interactive': return { label: tr("交互实验"), icon: SlidersHorizontal }
    case 'compare': return { label: tr("本质对比"), icon: Scale }
    case 'formula': return { label: tr("公式拆解"), icon: Sigma }
    case 'instance': return { label: tr("代码/实例"), icon: Terminal }
    case 'cause': return { label: tr("因果推演"), icon: GitBranch }
    case 'analogy': return { label: tr("直觉类比"), icon: Lightbulb }
    case 'quiz': return { label: tr("预测检验"), icon: HelpCircle }
  }
})

/**
 * Unified Dynamic SVG Step Engine:
 * - Evaluates combined data-step & data-say rules (including ranges/lists) without clobbering .st-off
 * - Automatically hides earlier-page captions/layers that spatially overlap active-page content
 */
function applyStepState(root: HTMLElement | null): boolean {
  if (!root || !isSharedStepsSvg.value) return true
  return applySvgStepState(root, activeStep.value)
}

function cancelPendingStepRaf() {
  if (stepSyncRafId !== null && typeof cancelAnimationFrame === 'function') {
    cancelAnimationFrame(stepSyncRafId)
  }
  stepSyncRafId = null
}

function applyAllStagesNow() {
  cancelPendingStepRaf()
  const okInline = applyStepState(stageEl.value)
  const okZoom = applyStepState(zoomStageEl.value)
  if ((!okInline || !okZoom) && typeof requestAnimationFrame === 'function') {
    stepSyncRafId = requestAnimationFrame(() => {
      stepSyncRafId = null
      applyStepState(stageEl.value)
      applyStepState(zoomStageEl.value)
    })
  }
}

function syncAllStages() {
  cancelPendingStepRaf()
  void nextTick(applyAllStagesNow)
}

watch(
  [currentSvgRaw, () => props.data.streaming, () => props.data.kind, isMultiFrameSteps],
  scheduleSvgRender,
  { immediate: true },
)

watch([activeStep, zoomed], applyAllStagesNow, { flush: 'post' })

function onZoomKeydown(e: KeyboardEvent) {
  if (!zoomed.value) return
  if (e.key === 'Escape') {
    e.preventDefault()
    zoomed.value = false
    return
  }
  const tag = (e.target as HTMLElement | null)?.tagName?.toLowerCase()
  if (tag === 'input' || tag === 'textarea' || tag === 'select') return
  if (props.data.kind !== 'steps' || totalSteps.value <= 1) return
  if (e.key === 'ArrowLeft') {
    e.preventDefault()
    prevStep()
  } else if (e.key === 'ArrowRight') {
    e.preventDefault()
    nextStep()
  }
}

watch(zoomed, (open, wasOpen) => {
  if (open) magnified.value = false
  if (open && lastCleanSvg) {
    zoomSafeSvg.value = isSharedStepsSvg.value
      ? stampSvgStepClasses(lastCleanSvg, activeStep.value)
      : lastCleanSvg
  }
  if (typeof window !== 'undefined') {
    if (open) {
      window.addEventListener('keydown', onZoomKeydown)
    } else {
      window.removeEventListener('keydown', onZoomKeydown)
    }
  }
  if (wasOpen && !open && props.data.kind === 'interactive' && lastSandboxState) {
    if (sandboxFrameEl.value?.contentWindow) {
      sandboxFrameEl.value.contentWindow.postMessage(
        { type: 'wb:apply-state', nonce: inlineNonce, state: lastSandboxState },
        '*',
      )
    }
  }
})

watch(
  () => props.data.steps.length,
  (len) => {
    if (activeStep.value > Math.max(len, 1)) {
      activeStep.value = Math.max(len, 1)
    }
    syncAllStages()
  },
)

watch(
  () => props.data.html,
  () => {
    if (props.data.kind === 'interactive') {
      resetInteractive()
    }
  },
)

function bindInteractiveListeners() {
  if (sandboxBound || typeof window === 'undefined') return
  sandboxBound = true
  window.addEventListener('message', onSandboxMessage)
  unsubscribeTheme = subscribeWbTheme(() => {
    void nextTick(broadcastThemeToSandboxes)
  })
  if (typeof IntersectionObserver !== 'undefined' && cardEl.value) {
    visibilityObserver = new IntersectionObserver(
      (entries) => {
        const visible = entries.some((e) => e.isIntersecting)
        if (visible && !iframeMounted.value) {
          iframeMounted.value = true
        }
        if (sandboxReady.value && sandboxFrameEl.value?.contentWindow) {
          sandboxFrameEl.value.contentWindow.postMessage(
            { type: 'wb:visibility', nonce: inlineNonce, visible },
            '*',
          )
        }
      },
      { rootMargin: '240px 0px' },
    )
    visibilityObserver.observe(cardEl.value)
  } else {
    iframeMounted.value = true
  }
}

function unbindInteractiveListeners() {
  if (!sandboxBound) return
  sandboxBound = false
  if (typeof window !== 'undefined') {
    window.removeEventListener('message', onSandboxMessage)
  }
  unsubscribeTheme?.()
  unsubscribeTheme = null
  visibilityObserver?.disconnect()
  visibilityObserver = null
}

const quizAnswerHtml = computed(() =>
  showAnswer.value && props.data.answer ? renderMarkdown(props.data.answer) : '',
)

watch(
  () => props.data.kind === 'interactive',
  (isInteractive) => {
    if (isInteractive) bindInteractiveListeners()
    else unbindInteractiveListeners()
  },
)

watch(zoomed, (open) => {
  if (open) {
    if (!unregisterZoomCloser) {
      unregisterZoomCloser = registerNativeOverlayCloser(() => {
        if (!zoomed.value) return false
        zoomed.value = false
        return true
      })
    }
  } else if (unregisterZoomCloser) {
    unregisterZoomCloser()
    unregisterZoomCloser = null
  }
})

onMounted(() => {
  syncAllStages()
  if (props.data.kind === 'steps') {
    unregisterStepShortcuts = [
      registerCommand('board.previous', prevStep, cardEl.value),
      registerCommand('board.next', nextStep, cardEl.value),
    ]
  }
  if (props.data.kind === 'interactive') {
    bindInteractiveListeners()
  }
})

function stopPlay() {
  playing.value = false
  if (playTimer) {
    clearInterval(playTimer)
    playTimer = null
  }
}

onBeforeUnmount(() => {
  unregisterStepShortcuts.forEach(unregister => unregister())
  unregisterStepShortcuts = []
  stopPlay()
  cancelPendingStepRaf()
  if (svgThrottleTimer) {
    clearTimeout(svgThrottleTimer)
    svgThrottleTimer = null
  }
  unbindInteractiveListeners()
  if (unregisterZoomCloser) {
    unregisterZoomCloser()
    unregisterZoomCloser = null
  }
  if (typeof window !== 'undefined') {
    window.removeEventListener('keydown', onZoomKeydown)
  }
})

function prevStep() {
  stopPlay()
  if (activeStep.value > 1) activeStep.value--
}

function nextStep() {
  stopPlay()
  if (activeStep.value < totalSteps.value) activeStep.value++
}

function goToStep(step: number) {
  stopPlay()
  activeStep.value = Math.max(1, Math.min(totalSteps.value, step))
}

function togglePlay() {
  if (playing.value) {
    stopPlay()
    return
  }
  if (activeStep.value >= totalSteps.value) {
    activeStep.value = 1
  }
  playing.value = true
  playTimer = setInterval(() => {
    if (activeStep.value < totalSteps.value) {
      activeStep.value++
    } else {
      stopPlay()
    }
  }, 2600)
}

function onCardKeydown(e: KeyboardEvent) {
  if (props.data.kind === 'steps' && totalSteps.value > 1) runLocalShortcut(e, 'board')
}

function askFollowUp(topic: string) {
  emit('ask', topic)
  if (props.askHandler) {
    props.askHandler(topic)
  } else {
    studio.insertQuote(topic)
  }
}

function selectLabel(event: MouseEvent) {
  if (window.getSelection()?.toString().trim()) return
  const text = (event.target as Element)?.closest('text')?.textContent?.trim().slice(0, 160)
  if (!text) return
  stopPlay()
  selectedLabel.value = selectedLabel.value === text ? '' : text
}

watch(activeStep, () => { selectedLabel.value = '' })

function drill(mode: Drill) {
  if (drillDisabled.value) return
  stopPlay()
  zoomed.value = false
  const question = drillQuestion(props.data, activeStep.value, selectedLabel.value, mode)
  if (lesson && props.cardKey) {
    void lesson.drill({ key: props.cardKey, step: activeStep.value, draw: props.data.kind === 'draw' }, question, props.data, mode)
  } else {
    askFollowUp(question)
  }
}

function reveal(step?: number) {
  stopPlay()
  if (step) goToStep(step)
  void nextTick(() => {
    cardEl.value?.focus({ preventScroll: true })
    cardEl.value?.scrollIntoView?.({ block: 'start' })
  })
}

watch(() => props.cardKey, (key, _, cleanup) => {
  if (!key || !lesson) return
  lesson.cards.set(key, reveal)
  cleanup(() => { if (lesson.cards.get(key) === reveal) lesson.cards.delete(key) })
}, { immediate: true })

function askAboutCurrentStep() {
  if (graphBoard.value) return graphBoard.value.ask()
  if (props.data.kind === 'steps' || props.data.kind === 'draw') {
    stopPlay()
    askFollowUp(drillQuestion(props.data, activeStep.value, selectedLabel.value, 'derive'))
    return
  }
  askFollowUp(tr("关于「{0}」，请进一步画图拆解：", [props.data.title]))
}

function askQuizExplain() {
  askFollowUp(tr("刚才这道预测题「{0}」我没完全想明白，请用边讲边画的白板把推演过程画给我看。", [props.data.question || props.data.title]))
}
</script>

<template>
  <figure
    ref="cardEl"
    class="wb-card wb-svg-scope"
    :class="`wb-kind-${data.kind}`"
    tabindex="0"
    @keydown="onCardKeydown"
  >
    <!-- Frosted Header Bar -->
    <figcaption class="wb-head">
      <div class="wb-title-wrap">
        <span class="wb-badge">
          <component :is="kindBadge.icon" :size="12" />
          <span>{{ kindBadge.label }}</span>
        </span>
        <span class="wb-title">{{ data.title }}</span>
        <span v-if="data.streaming" class="wb-live">
          <Loader2 :size="11" class="spin" />
          <span>{{ tr("绘制中") }}</span>
        </span>
      </div>

      <div class="wb-head-ops">
        <template v-if="data.kind === 'steps' && totalSteps > 1">
          <button
            type="button"
            class="wb-op-btn"
            :title="playing ? tr('暂停自动讲解') : tr('自动分步播放')"
            @click="togglePlay"
          >
            <Pause v-if="playing" :size="12.5" />
            <Play v-else :size="12.5" />
          </button>
          <button
            type="button"
            class="wb-op-btn wb-show-all"
            :title="tr('跳到完整全图')"
            @click="goToStep(totalSteps)"
          >
            <Eye :size="12.5" />
          </button>
        </template>

        <button
          v-if="data.kind === 'interactive'"
          type="button"
          class="wb-op-btn"
          :title="tr('重置交互参数并重新运行')"
          @click="resetInteractive"
        >
          <RotateCcw :size="12.5" />
        </button>

        <button type="button" class="wb-op-btn" :title="tr('围绕此处继续追问')" @click="askAboutCurrentStep">
          <MessageSquarePlus :size="12.5" />
        </button>
        <button
          v-if="safeSvg || (data.kind === 'interactive' && !isHtmlOversized)"
          type="button"
          class="wb-op-btn"
          :title="tr('全屏放大查看')"
          @click="zoomed = true"
        >
          <Maximize2 :size="12.5" />
        </button>
      </div>
    </figcaption>

    <WhiteboardPath v-if="!lesson && data.topics && data.topics.length > 1"
      :inline="data" @ask="askFollowUp" />

    <GraphBoard v-if="data.kind === 'graph' && data.graph" ref="graphBoard" :graph="data.graph" :title="data.title" :source="cardKey" @ask="askFollowUp" />
    <template v-else-if="data.kind === 'draw' || data.kind === 'steps'">
      <WhiteboardStepCaption v-if="currentStep" :step="currentStep" :index="activeStep" :total="totalSteps" />

      <div class="wb-canvas">
        <div
          v-if="safeSvg"
          ref="stageEl"
          class="wb-stage"
          :class="{ 'wb-streaming': data.streaming }"
          :style="{ maxWidth: svgMaxWidth }"
          @click="selectLabel"
          v-html="safeSvg"
        />
        <div v-else-if="isSvgOversized" class="wb-sandbox-err wb-oversized-err">
          <AlertTriangle :size="13" class="cf-ic" />
          <span class="wb-sandbox-err-msg">{{ tr("图示体积超出前端安全上限（") }}{{ Math.round(currentSvgRaw.length / 1024) }}{{ tr("KB），已拦截渲染。") }}</span>
          <button type="button" class="glass-pill-btn" @click="askSimplifyOversized">{{ tr("让 AI 精简重画") }}</button>
        </div>
        <div v-else class="wb-drawing-wait">
          <Loader2 :size="14" class="spin" />
          <span>{{ tr("正在布局矢量模型图…") }}</span>
        </div>
      </div>

      <!-- Segmented Step Scrubber Bar (Vibe Learning 上一步 / 点阵 / 下一步 + Step indicator) -->
      <div v-if="data.kind === 'steps' && totalSteps > 1" class="wb-step-bar">
        <button type="button" class="wb-nav-btn" :disabled="activeStep <= 1" @click="prevStep">
          <ChevronLeft :size="14" />
          <span>{{ tr("上一步") }}</span>
        </button>

        <div class="wb-dots" role="tablist" :aria-label="tr('步骤切换')">
          <button
            v-for="(s, idx) in data.steps"
            :key="idx"
            type="button"
            class="wb-dot"
            :class="{ active: activeStep === idx + 1, passed: activeStep > idx + 1 }"
            :title="s.say || s.md || s.title || tr('第 {0} 步', [idx + 1])"
            @click="goToStep(idx + 1)"
          >
            <span class="wb-dot-core" />
          </button>
          <span class="wb-step-counter mono">{{ activeStep }} / {{ totalSteps }}</span>
        </div>

        <button type="button" class="wb-nav-btn primary" :disabled="activeStep >= totalSteps" @click="nextStep">
          <span>{{ activeStep >= totalSteps ? tr("已看完") : tr("下一步") }}</span>
          <ChevronRight :size="14" />
        </button>
      </div>
      <WhiteboardStepActions
        v-if="safeSvg" :can-collect="Boolean(graphText && studio.activeThread)" @collect="addToGraph" :can-practice="Boolean(reflection && studio.activeThread)" @practice="practice" :is-step="data.kind === 'steps'" :label="selectedLabel" :disabled="drillDisabled"
        @clear="selectedLabel = ''" @drill="drill"
      />
    </template>

    <!-- 2.5 Interactive Sandboxed HTML/Canvas/SVG Simulation Lab -->
    <div v-else-if="data.kind === 'interactive'" class="wb-interactive-wrap">
      <div v-if="isHtmlOversized" class="wb-sandbox-err">
        <AlertTriangle :size="13" class="cf-ic" />
        <span class="wb-sandbox-err-msg">{{ tr("交互白板代码超出安全上限（") }}{{ Math.round((data.html?.length || 0) / 1024) }}{{ tr("KB），已拦截运行。") }}</span>
        <button type="button" class="glass-pill-btn" @click="askSimplifyOversized">{{ tr("让 AI 精简重画") }}</button>
      </div>
      <div v-else class="wb-sandbox-host" :style="{ height: `${sandboxHeight}px` }">
        <iframe
          v-if="iframeMounted"
          :key="sandboxKey"
          ref="sandboxFrameEl"
          class="wb-sandbox-frame"
          src="/whiteboard-sandbox.html"
          sandbox="allow-scripts"
          referrerpolicy="no-referrer"
          loading="lazy"
          :title="data.title"
        />
        <div v-if="!sandboxReady" class="wb-sandbox-loading">
          <Loader2 :size="14" class="spin" />
          <span>{{ tr("正在加载交互实验台…") }}</span>
        </div>
      </div>
      <div v-if="sandboxError && !isHtmlOversized" class="wb-sandbox-err">
        <AlertTriangle :size="13" class="cf-ic" />
        <span class="wb-sandbox-err-msg">{{ tr("实验脚本异常：") }}{{ sandboxError }}</span>
        <button type="button" class="glass-pill-btn" @click="askFixInteractiveError">{{ tr("让 AI 修复") }}</button>
      </div>
    </div>

    <!-- 3. Compare Matrix View -->
    <div v-else-if="data.kind === 'compare'" class="wb-struct-body">
      <div class="wb-table-wrap">
        <table class="wb-compare-table">
          <thead>
            <tr>
              <th class="col-aspect">{{ tr("维度") }}</th>
              <th v-for="(it, i) in data.items || []" :key="i">
                <span v-if="hasMathDelimiters(it.name)" class="math-text" v-html="renderMathText(it.name)" />
                <template v-else>{{ it.name }}</template>
              </th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(row, rIdx) in compareRows" :key="rIdx">
              <td class="col-aspect">
                <span v-if="hasMathDelimiters(row.aspect)" class="math-text" v-html="renderMathText(row.aspect)" />
                <template v-else>{{ row.aspect }}</template>
              </td>
              <td v-for="(val, vIdx) in row.values || []" :key="vIdx">
                <span v-if="hasMathDelimiters(val)" class="math-text" v-html="renderMathText(val)" />
                <template v-else>{{ val }}</template>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-if="data.bottom" class="wb-takeaway">
        <span v-if="hasMathDelimiters(data.bottom)" class="math-text" v-html="renderMathText(data.bottom)" />
        <template v-else>{{ data.bottom }}</template>
      </div>
    </div>

    <!-- 4. Formula Breakdown View -->
    <div v-else-if="data.kind === 'formula'" class="wb-struct-body">
      <div class="wb-formula-tex" v-html="formulaHtml" />
      <dl v-if="data.parts?.length" class="wb-formula-parts">
        <div v-for="(p, i) in data.parts" :key="i" class="wb-part-chip">
          <dt class="mono math-text" v-html="renderFormulaSymbolHtml(p.sym)" />
          <dd v-if="hasMathDelimiters(p.means)" class="math-text" v-html="renderMathText(p.means)" />
          <dd v-else>{{ p.means }}</dd>
        </div>
      </dl>
      <div v-if="data.read" class="wb-takeaway">
        <span v-if="hasMathDelimiters(data.read)" class="math-text" v-html="renderMathText(data.read)" />
        <template v-else>{{ data.read }}</template>
      </div>
    </div>

    <!-- 5. Instance (Annotated Code or Settings Table) -->
    <div v-else-if="data.kind === 'instance'" class="wb-struct-body">
      <template v-if="data.code">
        <div class="wb-code-box mono">
          <div
            v-for="(ln, idx) in codeLines"
            :key="idx"
            class="wb-code-line"
            :class="{ marked: markByLine.has(idx + 1) }"
          >
            <span class="wb-ln">{{ idx + 1 }}</span>
            <span class="wb-lc">{{ ln || ' ' }}</span>
            <span v-if="markByLine.has(idx + 1)" class="wb-mk-badge">
              {{ markByLine.get(idx + 1)?.idx }}
            </span>
          </div>
        </div>
        <ol v-if="data.marks?.length" class="wb-mark-list">
          <li v-for="(m, i) in data.marks" :key="i">
            <span class="wb-mk-inline">{{ i + 1 }}</span>
            <span class="mono wb-mk-line">L{{ m.line }}</span>
            <span>{{ m.note }}</span>
          </li>
        </ol>
      </template>
      <dl v-else-if="instanceRows.length" class="wb-kv-list">
        <div v-for="(r, i) in instanceRows" :key="i" class="wb-kv-row">
          <dt>{{ r.label }}</dt>
          <dd class="mono">{{ r.value }}</dd>
        </div>
      </dl>
    </div>

    <!-- 6. Causal Chain + Counterfactual View -->
    <div v-else-if="data.kind === 'cause'" class="wb-struct-body">
      <div class="wb-cause-chain">
        <template v-for="(node, i) in data.chain || []" :key="i">
          <div class="wb-cause-node">
            <span class="wb-cause-idx mono">{{ i + 1 }}</span>
            <span v-if="hasMathDelimiters(node.text)" class="math-text" v-html="renderMathText(node.text)" />
            <span v-else>{{ node.text }}</span>
          </div>
          <ArrowDown v-if="i < (data.chain?.length || 0) - 1" :size="14" class="wb-cause-arr" />
        </template>
      </div>
      <div v-if="data.flip" class="wb-counterfactual">
        <AlertTriangle :size="13" class="cf-ic" />
        <span v-if="hasMathDelimiters(data.flip)" class="math-text" v-html="renderMathText(data.flip)" />
        <span v-else>{{ data.flip }}</span>
      </div>
    </div>

    <!-- 7. Analogy + Explicit Boundary View -->
    <div v-else-if="data.kind === 'analogy'" class="wb-struct-body">
      <div v-if="data.source" class="wb-analogy-src">{{ tr("类比场景：") }}<strong v-if="hasMathDelimiters(data.source)" class="math-text" v-html="renderMathText(data.source)" /><strong v-else>{{ data.source }}</strong></div>
      <div class="wb-analogy-pairs">
        <div v-for="(p, i) in data.pairs || []" :key="i" class="wb-analogy-row">
          <span v-if="hasMathDelimiters(p.real)" class="an-real math-text" v-html="renderMathText(p.real)" />
          <span v-else class="an-real">{{ p.real }}</span>
          <span class="an-eq">≈</span>
          <span v-if="hasMathDelimiters(p.like)" class="an-like math-text" v-html="renderMathText(p.like)" />
          <span v-else class="an-like">{{ p.like }}</span>
        </div>
      </div>
      <div v-if="data.breaks" class="wb-boundary">
        <AlertTriangle :size="13" class="bd-ic" />
        <span><strong>{{ tr("类比失效边界：") }}</strong><span v-if="hasMathDelimiters(data.breaks)" class="math-text" v-html="renderMathText(data.breaks)" /><template v-else>{{ data.breaks }}</template></span>
      </div>
    </div>

    <!-- 8. 10x Active Retrieval Micro-Quiz Card -->
    <div v-else-if="data.kind === 'quiz'" class="wb-struct-body wb-quiz-body">
      <div v-if="data.question && hasMathDelimiters(data.question)" class="quiz-q math-text" v-html="renderMathText(data.question)" />
      <div v-else class="quiz-q">{{ data.question }}</div>
      <button type="button" v-if="studio.activeThread && reflection && !showAnswer" class="glass-pill-btn"
        @click="practice">{{ tr('写下我的预测') }}</button>
      <div class="quiz-ops">
        <button
          v-if="data.hint && !showAnswer"
          type="button"
          class="glass-pill-btn"
          @click="showHint = !showHint"
        >
          <Lightbulb :size="12" />
          <span>{{ showHint ? tr("收起提示") : tr("看一点提示") }}</span>
        </button>
        <button
          type="button"
          class="btn btn-primary btn-sm"
          @click="showAnswer = !showAnswer"
        >
          <span>{{ showAnswer ? tr("收起结论") : tr("我想好了，揭晓推演结论") }}</span>
        </button>
        <button
          v-if="showAnswer"
          type="button"
          class="glass-pill-btn"
          @click="askQuizExplain"
        >
          <Sparkles :size="12" />
          <span>{{ tr("画图把这道题讲透") }}</span>
        </button>
      </div>
      <div v-if="showHint && data.hint && !showAnswer" class="quiz-hint">
        💡 <span v-if="hasMathDelimiters(data.hint)" class="math-text" v-html="renderMathText(data.hint)" /><template v-else>{{ data.hint }}</template>
      </div>
      <div v-if="showAnswer && quizAnswerHtml" class="quiz-answer">
        <div class="prose" v-html="quizAnswerHtml" />
      </div>
    </div>

    <div v-if="studio.activeThread && reflection && !['draw', 'steps', 'quiz'].includes(data.kind)" class="reflection-action">
      <button type="button" class="glass-pill-btn" @click="practice">{{ tr('我来试') }}</button>
    </div>

    <!-- Full-Screen Zoom Lightbox (with interactive step controls!) -->
    <Teleport to="body">
      <div v-if="zoomed" class="modal-scrim wb-scrim" @click.self="zoomed = false">
        <div class="modal-card wb-zoom-modal wb-svg-scope" role="dialog" aria-modal="true" :aria-label="data.title">
          <div class="wb-head">
            <div class="wb-title-wrap">
              <span class="wb-badge">
                <component :is="kindBadge.icon" :size="12" />
                <span>{{ kindBadge.label }}</span>
              </span>
              <span class="wb-title">{{ data.title }}</span>
            </div>
            <div class="wb-head-ops">
              <button
                v-if="data.kind === 'interactive'"
                type="button"
                class="wb-op-btn"
                :title="tr('重置交互参数并重新运行')"
                @click="resetInteractive"
              >
                <RotateCcw :size="13" />
              </button>
              <button v-if="safeSvg" type="button" class="wb-op-btn" :aria-pressed="magnified"
                :title="magnified ? tr('适应屏幕') : tr('放大后拖动查看')" @click="magnified = !magnified">
                <ZoomOut v-if="magnified" :size="17" /><ZoomIn v-else :size="17" />
              </button>
              <button type="button" class="icon-btn" :title="tr('关闭 (Esc)')" @click="zoomed = false"><X :size="16" /></button>
            </div>
          </div>

          <WhiteboardStepCaption v-if="currentStep" :step="currentStep" :index="activeStep" :total="totalSteps" />
          <div class="wb-zoom-body" :class="{ 'wb-zoom-interactive': data.kind === 'interactive' }">
            <iframe
              v-if="data.kind === 'interactive'"
              :key="zoomSandboxKey"
              ref="zoomSandboxFrameEl"
              class="wb-sandbox-frame wb-sandbox-frame-zoom"
              src="/whiteboard-sandbox.html"
              sandbox="allow-scripts"
              referrerpolicy="no-referrer"
              :title="data.title"
            />
            <div
              v-else
              ref="zoomStageEl"
              class="wb-stage wb-stage-zoom"
              :class="{ 'wb-streaming': data.streaming, magnified }"
              @click="selectLabel"
              v-html="zoomSafeSvg || safeSvg"
            />
          </div>

          <div v-if="data.kind === 'steps' && totalSteps > 1" class="wb-step-bar">
            <button type="button" class="wb-nav-btn" :disabled="activeStep <= 1" @click="prevStep">
              <ChevronLeft :size="14" />
              <span>{{ tr("上一步") }}</span>
            </button>
            <div class="wb-dots">
              <button
                v-for="(s, idx) in data.steps"
                :key="idx"
                type="button"
                class="wb-dot"
                :class="{ active: activeStep === idx + 1, passed: activeStep > idx + 1 }"
                :title="s.say || s.md || s.title || tr('第 {0} 步', [idx + 1])"
                @click="goToStep(idx + 1)"
              >
                <span class="wb-dot-core" />
              </button>
              <span class="wb-step-counter mono">{{ activeStep }} / {{ totalSteps }}</span>
            </div>
            <button type="button" class="wb-nav-btn primary" :disabled="activeStep >= totalSteps" @click="nextStep">
              <span>{{ activeStep >= totalSteps ? tr("已看完") : tr("下一步") }}</span>
              <ChevronRight :size="14" />
            </button>
          </div>
          <WhiteboardStepActions
            v-if="safeSvg" :can-collect="Boolean(graphText && studio.activeThread)" @collect="addToGraph" :can-practice="Boolean(reflection && studio.activeThread)" @practice="practice" :is-step="data.kind === 'steps'" :label="selectedLabel" :disabled="drillDisabled"
            @clear="selectedLabel = ''" @drill="drill"
          />
        </div>
      </div>
    </Teleport>
  </figure>
</template>

<style scoped>
/* Liquid Glass Whiteboard Multi-View Card */
.wb-stage :deep(text) { cursor:pointer }
.wb-stage :deep(text:hover) { text-decoration:underline }
.wb-card {
  container-type:inline-size;
  scroll-margin-top:12px;
  margin: 14px 0;
  border-radius: 16px;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  overflow: hidden;
  box-shadow: var(--glass-frosted-card-shadow);
  outline: none;
}
.wb-card:focus-visible {
  border-color: color-mix(in srgb, var(--accent-color) 55%, var(--glass-rim-border-side));
}

.wb-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 9px 13px;
  border-bottom: 1px solid var(--glass-header-border);
  background: var(--glass-header-bg);
  box-shadow: inset 0 1px 0 var(--glass-light-specular);
}
.wb-title-wrap {
  display: flex;
  align-items: center;
  gap: 7px;
  min-width: 0;
}
.wb-badge {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 21px;
  padding: 0 7px;
  border-radius: var(--radius-pill);
  font-size: 11px;
  font-weight: 600;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent-color) 26%, transparent);
  flex-shrink: 0;
}
.wb-title {
  font-size: 13px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-live {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 11px;
  color: var(--accent-color);
  flex-shrink: 0;
}
.wb-head-ops {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}
.wb-op-btn {
  width: 26px;
  height: 26px;
  border-radius: var(--radius-xs);
  border: 1px solid transparent;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 130ms ease, color 130ms ease, border-color 130ms ease;
}
.wb-op-btn:hover {
  background: var(--glass-pill-bg);
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  color: var(--accent-color);
}

.wb-canvas {
  padding: 18px 16px;
  background: var(--sheet);
  display: flex;
  justify-content: center;
}
.wb-stage {
  width: 100%;
}
.wb-stage-zoom {
  max-width: 960px;
}
.wb-drawing-wait {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 28px 16px;
  font-size: 12.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.spin { animation: spin 1s linear infinite; }
@keyframes spin { to { transform: rotate(360deg); } }

/* Segmented Step Scrubber Footer */
.wb-step-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 9px 14px;
  border-top: 1px solid var(--glass-border);
  background: var(--glass-header-bg);
}
.wb-nav-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 29px;
  padding: 0 11px;
  border-radius: var(--radius-pill);
  font-size: 12px;
  font-weight: 500;
  background: var(--glass-pill-bg);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-pill-shadow);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  transition: border-color 140ms ease, filter 140ms ease, color 140ms ease;
}
.wb-nav-btn:hover:not(:disabled) {
  border-color: color-mix(in srgb, var(--accent-color) 42%, var(--glass-rim-border-side));
  color: var(--accent-color);
}
.wb-nav-btn.primary:not(:disabled) {
  background: linear-gradient(
    180deg,
    color-mix(in srgb, var(--accent-solid) 90%, #ffffff) 0%,
    var(--accent-solid) 100%
  );
  border-color: var(--accent-solid-border);
  color: #ffffff;
  box-shadow: inset 0 1px 0 var(--accent-solid-highlight), 0 2px 8px -2px color-mix(in srgb, var(--accent-solid) 46%, transparent);
}
.wb-nav-btn.primary:hover:not(:disabled) {
  filter: brightness(1.06);
  color: #ffffff;
}
.wb-dots {
  display: flex;
  align-items: center;
  gap: 5px;
}
.wb-dot {
  width: 20px;
  height: 20px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border-radius: 50%;
}
.wb-dot-core {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--glass-border-strong);
  transition: transform 150ms ease, background 150ms ease, width 150ms ease;
}
.wb-dot.passed .wb-dot-core {
  background: color-mix(in srgb, var(--accent-color) 48%, transparent);
}
.wb-dot.active .wb-dot-core {
  width: 18px;
  border-radius: 99px;
  background: var(--accent-color);
}
.wb-step-counter {
  margin-left: 6px;
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

/* Structured Multi-View Bodies */
.wb-struct-body {
  padding: 15px 16px;
  display: flex;
  flex-direction: column;
  gap: 12px;
  background: color-mix(in srgb, var(--sheet) 82%, transparent);
}
.wb-takeaway {
  padding: 9px 12px;
  border-radius: var(--radius-sm);
  border-left: 3px solid var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 9%, transparent);
  font-size: 13px;
  line-height: 1.6;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

/* Compare Table */
.wb-table-wrap {
  overflow-x: auto;
}
.wb-compare-table {
  width: 100%;
  border-collapse: separate;
  border-spacing: 0;
  font-size: 13px;
  border: 1px solid var(--glass-border);
  border-radius: var(--radius-sm);
  overflow: hidden;
}
.wb-compare-table th,
.wb-compare-table td {
  padding: 9px 12px;
  text-align: left;
  border-bottom: 1px solid var(--glass-border);
  border-right: 1px solid var(--glass-border);
  vertical-align: top;
  line-height: 1.55;
}
.wb-compare-table th:last-child,
.wb-compare-table td:last-child {
  border-right: none;
}
.wb-compare-table tr:last-child td {
  border-bottom: none;
}
.wb-compare-table th {
  background: var(--glass-header-bg);
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.wb-compare-table .col-aspect {
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--glass-bg-subtle);
  white-space: nowrap;
}

/* Formula */
.wb-formula-tex {
  padding: 12px;
  border-radius: var(--radius-sm);
  background: var(--glass-bg-subtle);
  border: 1px solid var(--glass-border);
  overflow-x: auto;
  text-align: center;
}
.wb-formula-parts {
  margin: 0;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 8px;
}
.wb-part-chip {
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border);
  background: var(--glass-bg-subtle);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.wb-part-chip dt {
  font-size: 13px;
  font-weight: 700;
  color: var(--accent-color);
}
.wb-part-chip dd {
  margin: 0;
  font-size: 12.5px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  line-height: 1.5;
}

/* Instance */
.wb-code-box {
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border);
  background: var(--code-bg);
  padding: 8px 0;
  overflow-x: auto;
  font-size: 12.5px;
  line-height: 1.6;
}
.wb-code-line {
  display: flex;
  align-items: baseline;
  padding: 1px 12px 1px 0;
}
.wb-code-line.marked {
  background: color-mix(in srgb, var(--marker) 26%, transparent);
}
.wb-ln {
  width: 38px;
  flex-shrink: 0;
  text-align: right;
  padding-right: 12px;
  color: var(--ink-3);
  user-select: none;
  font-size: 11px;
}
.wb-lc {
  flex: 1;
  white-space: pre;
}
.wb-mk-badge,
.wb-mk-inline {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border-radius: 50%;
  background: var(--accent-solid);
  color: #ffffff;
  font-size: 10.5px;
  font-weight: 700;
  flex-shrink: 0;
  margin-left: 8px;
}
.wb-mk-inline {
  margin-left: 0;
}
.wb-mark-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.wb-mark-list li {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: 12.5px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.wb-mk-line {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.wb-kv-list {
  margin: 0;
  display: grid;
  gap: 6px;
}
.wb-kv-row {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  padding: 7px 10px;
  border-radius: var(--radius-xs);
  background: var(--glass-bg-subtle);
  border: 1px solid var(--glass-border);
  font-size: 12.5px;
}
.wb-kv-row dt { font-weight: 600; color: var(--vibrancy-text-secondary, var(--ink-secondary)); }
.wb-kv-row dd { margin: 0; color: var(--vibrancy-text-primary, var(--ink-primary)); }

/* Cause */
.wb-cause-chain {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
}
.wb-cause-node {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 13px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border-strong);
  background: var(--glass-bg-subtle);
  font-size: 13px;
  line-height: 1.55;
}
.wb-cause-idx {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  background: color-mix(in srgb, var(--accent-color) 15%, transparent);
  color: var(--accent-color);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 11.5px;
  font-weight: 700;
  flex-shrink: 0;
}
.wb-cause-arr {
  color: var(--accent-color);
  opacity: 0.75;
}
.wb-counterfactual,
.wb-boundary {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 9px 12px;
  border-radius: var(--radius-sm);
  background: var(--warn-soft);
  border: 1px solid color-mix(in srgb, var(--warn) 30%, transparent);
  font-size: 12.5px;
  line-height: 1.6;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.cf-ic,
.bd-ic {
  color: var(--warn);
  flex-shrink: 0;
  margin-top: 2px;
}

/* Analogy */
.wb-analogy-src {
  font-size: 13px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.wb-analogy-pairs {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.wb-analogy-row {
  display: grid;
  grid-template-columns: minmax(110px, 1fr) 24px minmax(110px, 1.4fr);
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border);
  background: var(--glass-bg-subtle);
  font-size: 13px;
}
.an-real { font-weight: 600; color: var(--accent-color); }
.an-eq { text-align: center; color: var(--vibrancy-text-muted, var(--ink-muted)); font-weight: 600; }
.an-like { color: var(--vibrancy-text-primary, var(--ink-primary)); }

/* Active Retrieval Quiz */
.reflection-action { display: flex; justify-content: center; padding: 0 12px 12px; }
.reflection-action button { min-height: 44px; }
.quiz-q {
  font-size: 14px;
  font-weight: 600;
  line-height: 1.6;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.quiz-ops {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.quiz-hint {
  padding: 8px 12px;
  border-radius: var(--radius-sm);
  background: var(--warn-soft);
  border: 1px solid color-mix(in srgb, var(--warn) 26%, transparent);
  font-size: 12.5px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.quiz-answer {
  padding: 11px 14px;
  border-radius: var(--radius-sm);
  border-left: 3px solid var(--success);
  background: var(--success-soft);
}

/* Interactive Sandbox Whiteboard */
.wb-interactive-wrap {
  background: var(--sheet);
  display: flex;
  flex-direction: column;
}
.wb-sandbox-host {
  position: relative;
  width: 100%;
  min-height: 220px;
  background: var(--sheet);
  transition: height 160ms ease;
}
.wb-sandbox-frame {
  width: 100%;
  height: 100%;
  border: 0;
  display: block;
  background: var(--sheet);
}
.wb-sandbox-loading {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  font-size: 12.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  background: var(--sheet);
  pointer-events: none;
}
.wb-sandbox-err {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 14px;
  border-top: 1px solid color-mix(in srgb, var(--warn) 32%, transparent);
  background: var(--warn-soft);
  font-size: 12px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.wb-sandbox-err-msg {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-oversized-err {
  width: 100%;
  border-top: none;
  border-radius: var(--radius-sm);
}
.wb-zoom-interactive {
  padding: 0;
  height: min(78vh, 760px);
}
.wb-sandbox-frame-zoom {
  height: 100%;
  min-height: 520px;
}

/* Zoom Modal */
.wb-zoom-modal {
  display:flex;
  flex-direction:column;
  max-width: 1040px;
  width: 94vw;
}
.wb-zoom-modal .wb-step-caption {
  flex: none;
  max-height: 28vh;
  overflow: auto;
}
.wb-stage-zoom.magnified {
  flex:none;
  min-width:max(150%, 600px);
}
.wb-zoom-body:has(.magnified) { justify-content:flex-start }
.wb-zoom-body {
  padding: 24px;
  overflow: auto;
  background: var(--sheet);
  display: flex;
  justify-content: center;
}

@media (max-width: 680px) {
  .wb-card {
    margin: 10px 0;
    border-radius: 14px;
  }
  .wb-head {
    padding: 8px 10px;
    gap: 6px;
  }
  .wb-canvas {
    padding: 12px 8px;
    overflow-x: auto;
    -webkit-overflow-scrolling: touch;
  }
  .wb-step-bar {
    padding: 8px 10px;
    gap: 6px;
  }
  .wb-nav-btn {
    height: 44px;
    padding: 0 10px;
  }
  .wb-struct-body {
    padding: 12px;
  }
  .wb-formula-parts {
    grid-template-columns: 1fr;
  }
  .wb-analogy-row {
    grid-template-columns: 1fr;
    gap: 3px;
    padding: 8px 10px;
  }
  .an-eq {
    text-align: left;
    font-size: 11.5px;
  }
  .wb-kv-row {
    flex-direction: column;
    gap: 2px;
  }

}

@container (max-width: 520px) {
  .wb-badge, .wb-dot { display:none }
  .wb-step-bar { padding:4px 6px; gap:4px }
  .wb-nav-btn { padding-inline:7px; white-space:nowrap }
  .wb-head { gap:3px; padding:3px 6px }
  .wb-head-ops { gap:0 }
  .wb-show-all { display:none }
  .wb-step-counter { margin-left:0; white-space:nowrap }
  .wb-title { white-space:normal; overflow-wrap:anywhere; display:-webkit-box; -webkit-line-clamp:2; -webkit-box-orient:vertical }
}
@media (max-width: 520px) {
  .wb-badge { display:none }
  .wb-zoom-modal .wb-head { padding-block:2px }

  .wb-dot {
    display: none;
  }
  .wb-step-counter {
    margin-left: 0;
  }
}
@media (pointer:coarse), (max-width:680px) {
  .wb-scrim { padding:0 }
  .wb-zoom-modal {
    width:100vw; max-width:100vw; height:100dvh; max-height:100dvh;
    border-radius:0;
    padding:var(--safe-top) var(--safe-right) var(--safe-bottom) var(--safe-left);
  }
  .wb-zoom-body { flex:1; min-height:0; padding:8px }
  .wb-zoom-body:not(.wb-zoom-interactive) { justify-content:flex-start; align-items:safe center }
  .wb-zoom-body .wb-stage-zoom:not(.magnified) :deep(svg) {
    max-height:calc(100dvh - 175px - var(--safe-top) - var(--safe-bottom));
  }
  .wb-op-btn, .wb-zoom-modal .icon-btn { width:44px; height:44px }
  .wb-head, .wb-step-bar { padding-block:2px; flex:none }
  .wb-nav-btn { min-height:44px }
  .wb-dots { gap:0 }
  .wb-dot { width:36px; height:44px }
  .wb-zoom-modal .wb-dot { display:none }
}
</style>
