<script setup lang="ts">
import { useStageStore } from '@/stores/stageStore'
import { t as tr } from '@/i18n'
import { registerDirtyGuard } from '@/utils/assetRecovery'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  ArrowUp,
  Brain,
  Check,
  ChevronDown,
  Copy,
  Eye,
  EyeOff,
  HelpCircle,
  Lightbulb,
  Moon,
  SlidersHorizontal,
  Sparkles,
  Square,
  Sun,
  X,
} from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import WhiteboardPath from '@/thread/WhiteboardPath.vue'
import { provideWhiteboardLesson } from '@/kernel/whiteboardLesson'
import EventTurn from '@/thread/EventTurn.vue'
import ThreadScrollControls from '@/thread/ThreadScrollControls.vue'
import { dispatchCommand } from '@/kernel/protocol'
import { renderMarkdown } from '@/kernel/markdown'
import { extractTeachingSummary, extractVisualContinuity } from '@/kernel/whiteboard'
import {
  buildFollowUpWhiteboardPrompt,
  buildInitialWhiteboardPrompt,
  buildRetellWhiteboardPrompt,
} from '@/kernel/whiteboardSpec'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { extractErrorMessage } from '@/utils/errorMessage'
import { isImeComposingEvent } from '@/utils/imeGuard'
import { extractCleanSelectionText } from '@/utils/selectionText'
import { createSelectionCapture, POPOVER_CLICK_GUARD_MS } from '@/utils/selectionCapture'
import { isCoarsePointer, useAutoResizeTextarea } from '@/utils/useAutoResizeTextarea'
import { useCopyFeedback } from '@/utils/useCopyFeedback'
import { loadWhiteboardSeed, type WhiteboardSeed } from '@/utils/userPrefs'
import { useThreadScroll } from '@/utils/useThreadScroll'

const auth = useAuthStore()
const stage = useStageStore()
const studio = useStudioStore()

const params = new URLSearchParams(window.location.search)
const sid = params.get('sid') || ''
const initialThreadId = params.get('threadId') || ''

const seed = ref<WhiteboardSeed | null>(sid ? loadWhiteboardSeed(sid) : null)
const ready = ref(false)
const initError = ref('')
const draft = ref('')
const sending = ref(false)
const scrollEl = ref<HTMLElement | null>(null)
const contentEl = ref<HTMLElement | null>(null)
const inputEl = ref<HTMLTextAreaElement | null>(null)

// 10x Teaching Studio Modes
const retellMode = ref(false)
const peekOriginal = ref(false)
const anchorQuote = ref('')
const modelMenuOpen = ref(false)

// In-whiteboard recursive text selection floating toolbar
const wbSel = ref<{ text: string; x: number; y: number; below: boolean; openedAt: number } | null>(null)
const { copied: wbSelCopied, copy: copyWithFeedback } = useCopyFeedback(550)
const selectionCapture = createSelectionCapture()
let disposed = false
let selectionTimer: ReturnType<typeof setTimeout> | undefined
let dismissSelTimer: ReturnType<typeof setTimeout> | undefined

const activeThread = computed(() => studio.activeThread)
const activeAgent = computed(() => {
  const aid = activeThread.value?.agentId || seed.value?.agentId || studio.agents[0]?.id
  return (aid ? studio.agentById.get(aid) : null) || null
})

const modelOption = computed(() =>
  studio.activeAgentMeta?.configOptions?.find((o) => o.id === 'model' || o.category === 'model') || null,
)
const currentModelValue = computed(() =>
  activeThread.value?.model || modelOption.value?.currentValue || '',
)
const currentModelLabel = computed(() => {
  const val = currentModelValue.value
  const match = modelOption.value?.options?.find((m) => m.value === val)
  return match?.name || val || tr("默认模型")
})

// Hide the initial auto-generated spec turn so the studio opens cleanly with Source Quote + Visual Lesson
const visibleTurns = computed(() => {
  const turns = studio.activeTurns
  if (turns.length > 0 && turns[0].role === 'user') {
    return turns.slice(1)
  }
  return turns
})

const assistantContents = computed(() =>
  studio.activeTurns.filter((t) => t.role === 'assistant' && t.content).map((t) => t.content),
)

const visualContinuity = computed(() => extractVisualContinuity(assistantContents.value))
const renderedSourceQuote = computed(() => renderMarkdown(seed.value?.quote || ''))

// When entering Feynman Retell mode, split turns into "original lesson" (hidden behind veil)
// and "retell turns" (shown live after the learner submits their recall)
const retellStartIdx = ref<number | null>(null)
const preRetellTurns = computed(() => {
  if (!retellMode.value || retellStartIdx.value == null) return visibleTurns.value
  return visibleTurns.value.slice(0, retellStartIdx.value)
})
const retellTurns = computed(() => {
  if (!retellMode.value || retellStartIdx.value == null) return []
  return visibleTurns.value.slice(retellStartIdx.value)
})

const { scheduleResize, resetHeight } = useAutoResizeTextarea(inputEl, 180)

watch(draft, (val) => scheduleResize(val))

function insertWhiteboardPrompt(topic: string) {
  const clean = topic.trim()
  if (!clean) return
  draft.value = draft.value ? `${clean}\n\n${draft.value}` : clean
  void nextTick(() => {
    scheduleResize(draft.value)
    inputEl.value?.focus()
  })
}

watch(
  () => studio.quoteInsert,
  (q) => {
    if (!q) return
    draft.value = q + draft.value
    studio.quoteInsert = ''
    void nextTick(() => {
      scheduleResize(draft.value)
      inputEl.value?.focus()
    })
  },
)

const {
  autoFollow,
  isStreaming,
  canScroll,
  atTop,
  atBottom,
  hasUnreadBelow,
  scrollIntent,
  scrollToTop,
  scrollToBottom,
  setControlHovered,
} = useThreadScroll({
  scrollEl,
  contentEl,
  threadId: computed(() => studio.activeThreadId),
  turns: computed(() => studio.activeTurns),
  isRunning: computed(() => Boolean(activeThread.value?.running)),
})

const lesson = provideWhiteboardLesson(
  computed(() => studio.activeTurns),
  computed(() => Boolean(sending.value || activeThread.value?.running || retellMode.value)),
  async prompt => {
    sending.value = true
    try {
      await studio.sendMessage(prompt, false)
    } finally {
      sending.value = false
    }
  },
  () => { autoFollow.value = false },
)

function enterRetellMode() {
  if (retellMode.value) {
    retellMode.value = false
    peekOriginal.value = false
    retellStartIdx.value = null
    return
  }
  retellStartIdx.value = visibleTurns.value.length
  retellMode.value = true
  peekOriginal.value = false
  anchorQuote.value = ''
  void nextTick(() => inputEl.value?.focus())
}

async function triggerQuickMode(mode: 'quiz' | 'analogy' | 'interactive') {
  if (sending.value || activeThread.value?.running) return
  retellMode.value = false
  retellStartIdx.value = null
  sending.value = true
  try {
    const prompt = buildFollowUpWhiteboardPrompt({
      question: '',
      continuity: visualContinuity.value,
      mode,
    })
    await studio.sendMessage(prompt, false)
  } finally {
    sending.value = false
  }
}

async function submitFollowUp() {
  const text = draft.value.trim()
  if (!text || sending.value) return
  sending.value = true
  draft.value = ''
  const curAnchor = anchorQuote.value
  anchorQuote.value = ''
  resetHeight()
  try {
    let prompt: string
    if (retellMode.value) {
      prompt = buildRetellWhiteboardPrompt({
        learnerRetell: text,
        originalSummary: extractTeachingSummary(assistantContents.value),
        continuity: visualContinuity.value,
      })
    } else {
      prompt = buildFollowUpWhiteboardPrompt({
        question: text,
        currentTopic: lesson.current.value,
        continuity: visualContinuity.value,
        anchorQuote: curAnchor || undefined,
      })
    }
    await studio.sendMessage(prompt, false)
  } catch {
    if (disposed) return
    draft.value = [text, draft.value].filter(Boolean).join('\n')
    if (!anchorQuote.value) anchorQuote.value = curAnchor
    void nextTick(() => scheduleResize(draft.value))
  } finally {
    sending.value = false
  }
}

function onKeydown(e: KeyboardEvent) {
  if (isImeComposingEvent(e)) return
  if (e.key === 'Enter' && !e.shiftKey) {
    if (isCoarsePointer()) return
    e.preventDefault()
    void submitFollowUp()
  }
}

async function cancelTurn() {
  if (!activeThread.value) return
  await dispatchCommand('thread.cancel', { threadId: activeThread.value.id })
}

async function selectModel(model: string) {
  modelMenuOpen.value = false
  if (!activeThread.value) return
  await dispatchCommand('thread.update', {
    threadId: activeThread.value.id,
    model,
  })
}

const WB_SEL_TOP_CLEARANCE = 104

function captureStudioSelection() {
  const sel = window.getSelection()
  const raw = extractCleanSelectionText(sel)
  const trimmed = raw.trim()
  if (trimmed.length < 2 || !sel?.rangeCount) {
    wbSel.value = null
    return
  }
  const rect = sel.getRangeAt(0).getBoundingClientRect()
  if (rect.width === 0 && rect.height === 0) return
  const maxW = typeof window !== 'undefined' ? window.innerWidth : 1200
  const maxH = typeof window !== 'undefined' ? window.innerHeight : 800
  const yAbove = rect.top - 10
  const below = yAbove < WB_SEL_TOP_CLEARANCE
  wbSel.value = {
    text: raw,
    x: Math.max(140, Math.min(maxW - 140, rect.left + rect.width / 2)),
    y: below ? Math.max(WB_SEL_TOP_CLEARANCE, Math.min(maxH - 56, rect.bottom + 10)) : yAbove,
    below,
    openedAt: Date.now(),
  }
  clearTimeout(dismissSelTimer)
  wbSelCopied.value = false
}

function onStudioMouseUp(ev: MouseEvent) {
  const sel = window.getSelection()
  if (!sel || sel.isCollapsed) {
    selectionCapture.cancel()
    wbSel.value = null
    return
  }
  selectionCapture.handleMouseUp(ev, captureStudioSelection, scrollEl.value)
}

function isWbSelClickGuarded() {
  return Boolean(wbSel.value && Date.now() - wbSel.value.openedAt < POPOVER_CLICK_GUARD_MS)
}

async function copyWbSelection() {
  if (!wbSel.value?.text || isWbSelClickGuarded()) return
  const selection = wbSel.value
  const ok = await copyWithFeedback(selection.text)
  if (!ok || disposed || selection !== wbSel.value) return
  clearTimeout(dismissSelTimer)
  dismissSelTimer = setTimeout(() => {
    if (selection !== wbSel.value) return
    wbSel.value = null
  }, 550)
}

function drillDownSelection() {
  if (!wbSel.value?.text || isWbSelClickGuarded()) return
  anchorQuote.value = wbSel.value.text.trim().slice(0, 600)
  wbSel.value = null
  window.getSelection()?.removeAllRanges()
  void nextTick(() => inputEl.value?.focus())
}

function onStudioTouchEnd() {
  clearTimeout(selectionTimer)
  selectionTimer = setTimeout(captureStudioSelection, 120)
}

let dismissBound = false

function onDocPointerDown(e: Event) {
  const target = e.target as HTMLElement | null
  if (modelMenuOpen.value && !target?.closest('.wb-model-anchor')) {
    modelMenuOpen.value = false
  }
  if (wbSel.value && !target?.closest('.wb-sel-pop')) {
    wbSel.value = null
  }
}

function setDismissListener(active: boolean) {
  if (active === dismissBound || typeof document === 'undefined') return
  dismissBound = active
  if (active) document.addEventListener('pointerdown', onDocPointerDown)
  else document.removeEventListener('pointerdown', onDocPointerDown)
}

watch(
  () => modelMenuOpen.value || Boolean(wbSel.value),
  (active) => {
    setDismissListener(active)
  },
)

onMounted(async () => {
  document.title = tr("白板讲解 · im 小明")
  try {
    await studio.boot({ skipRestoreThread: true })
    if (disposed) return

    if (initialThreadId) {
      await studio.selectThread(initialThreadId, { persist: false })
      ready.value = true
      return
    }

    if (!seed.value?.quote) {
      initError.value = tr("未找到白板讲解上下文，请回到对话中重新划选内容。")
      ready.value = true
      return
    }

    if (!seed.value.agentId) throw new Error(tr('请先选择讲解的 Agent'))
    const snippet = seed.value.quote.replace(/\$\$?/g, '').replace(/\s+/g, ' ').trim().slice(0, 22)
    const tid = await studio.createThread({
      workspaceId: seed.value.workspaceId || studio.activeWorkspace?.id || 'ws-default',
      title: tr("白板讲解：{0}", [snippet]),
      agentId: seed.value.agentId || undefined,
      model: seed.value.model || undefined,
      mode: seed.value.mode || undefined,
      autoApprove: seed.value.autoApprove,
      persistSelection: false,
    })
    if (disposed) return
    if (!tid) {
      initError.value = tr("创建白板讲解会话失败")
      ready.value = true
      return
    }

    const next = new URLSearchParams({ view: 'whiteboard', threadId: tid })
    if (sid) next.set('sid', sid)
    window.history.replaceState(null, '', `/?${next.toString()}`)

    ready.value = true
    const prompt = buildInitialWhiteboardPrompt({
      quote: seed.value.quote,
      surroundingContext: seed.value.surroundingContext,
      sourceTitle: seed.value.sourceTitle,
    })
    await studio.sendMessage(prompt, false)
  } catch (e: unknown) {
    initError.value = extractErrorMessage(e, tr("初始化白板讲解失败"))
    ready.value = true
  }
})

const unregisterDirtyGuard = registerDirtyGuard(() => Boolean(draft.value.trim() || sending.value))

onBeforeUnmount(() => {
  unregisterDirtyGuard()
  disposed = true
  selectionCapture.cancel()
  clearTimeout(selectionTimer)
  clearTimeout(dismissSelTimer)
  setDismissListener(false)
  studio.shutdown()
})
</script>

<template>
  <div class="wb-page">
    <!-- Frosted Liquid Glass Teaching Studio Header -->
    <header class="wb-bar" data-native-drag="true">
      <div class="wb-bar-left">
        <Sparkles :size="15" class="wb-mark" />
        <span class="wb-heading">{{ tr("白板讲解") }}</span>

        <span v-if="activeAgent" class="wb-agent-tag" data-native-no-drag="true">
          <AgentIcon :backend="activeAgent.backend || activeAgent.id" :name="activeAgent.name" :size="14" />
          <span>{{ activeAgent.name }}</span>
        </span>

        <!-- Model Switcher right inside whiteboard studio -->
        <div v-if="modelOption?.options?.length" class="wb-model-anchor">
          <button
            type="button"
            class="glass-pill-btn wb-model-btn"
            :title="tr('切换推理模型（高推理模型画图更稳）')"
            @click="modelMenuOpen = !modelMenuOpen"
          >
            <span class="mono wb-model-txt">{{ currentModelLabel }}</span>
            <ChevronDown :size="12" />
          </button>
          <div v-if="modelMenuOpen" class="popover-menu wb-model-menu">
            <div class="popover-label">{{ tr("白板推理模型") }}</div>
            <div class="wb-model-scroll">
              <button
                v-for="m in modelOption.options"
                :key="m.value"
                type="button"
                class="popover-item"
                :class="{ selected: m.value === currentModelValue }"
                @click="selectModel(m.value)"
              >
                <span class="item-grow">{{ m.name }}</span>
                <Check v-if="m.value === currentModelValue" :size="13" />
              </button>
            </div>
          </div>
        </div>
      </div>

      <!-- 10x Cognitive Mode Controls -->
      <div class="wb-bar-right" data-native-no-drag="true">
        <button v-if="activeThread && !retellMode" type="button" class="glass-pill-btn" :aria-label="tr('知识图谱')" :title="tr('知识图谱')"
          @click="stage.practiceSeed = {workspaceId: activeThread.workspaceId, threadId: activeThread.id, topic: lesson.current.value, graphView: 'auto'}">
          <Brain :size="13" /><span>{{ tr('知识图谱') }}</span>
        </button>
        <button
          v-if="visibleTurns.length"
          type="button"
          class="glass-pill-btn"
          :class="{ active: retellMode }"
          :title="tr('隐藏原讲解，凭记忆复述，AI 画出「你讲的模型」与「修正模型」')"
          @click="enterRetellMode"
        >
          <Brain :size="13" />
          <span>{{ retellMode ? tr("退出复述") : tr("费曼复述") }}</span>
        </button>

        <button
          v-if="visibleTurns.length"
          type="button"
          class="glass-pill-btn"
          :disabled="sending || activeThread?.running"
          :title="tr('出一道反事实场景题，检验能否用模型预测结果')"
          @click="triggerQuickMode('quiz')"
        >
          <HelpCircle :size="13" />
          <span>{{ tr("考考我") }}</span>
        </button>

        <button
          v-if="visibleTurns.length"
          type="button"
          class="glass-pill-btn"
          :disabled="sending || activeThread?.running"
          :title="tr('生成一个可拖拽参数/旋钮的交互实验白板，亲手感受规律变化')"
          @click="triggerQuickMode('interactive')"
        >
          <SlidersHorizontal :size="13" />
          <span>{{ tr("动手实验") }}</span>
        </button>

        <button
          v-if="visibleTurns.length"
          type="button"
          class="glass-pill-btn"
          :disabled="sending || activeThread?.running"
          :title="tr('换一个日常类比重新讲透，并标明类比失效边界')"
          @click="triggerQuickMode('analogy')"
        >
          <Lightbulb :size="13" />
          <span>{{ tr("换个类比") }}</span>
        </button>

        <button type="button" class="icon-btn" :title="tr('切换主题')" @click="auth.toggleTheme">
          <Sun v-if="auth.theme === 'dark'" :size="14" />
          <Moon v-else :size="14" />
        </button>
      </div>
    </header>

    <WhiteboardPath v-if="ready && !retellMode && !initError" />
    <main ref="scrollEl" class="wb-main" @mouseup="onStudioMouseUp" @touchend="onStudioTouchEnd">
      <div ref="contentEl" class="wb-container">
        <div v-if="seed?.quote" class="source-quote">
          <div class="source-label">
            <span>{{ tr("讲解原文") }}</span>
            <span v-if="seed.sourceTitle" class="source-from">· {{ seed.sourceTitle }}</span>
          </div>
          <div class="source-text prose" v-html="renderedSourceQuote" />
        </div>

        <div v-if="!ready" class="wb-state">{{ tr("正在准备白板讲解…") }}</div>
        <div v-else-if="initError" class="wb-state wb-err">{{ initError }}</div>

        <template v-else>
          <div v-if="!visibleTurns.length" class="wb-state"> {{ tr("正在构建心智模型并边讲边画…") }} </div>

          <!-- Feynman Retell Mode: Hide original explanation behind frosted curtain for real recall -->
          <template v-else-if="retellMode">
            <div class="retell-banner">
              <div class="retell-banner-main">
                <Brain :size="16" class="retell-ic" />
                <div>
                  <div class="retell-title">{{ tr("费曼复述检验（闭卷模式）") }}</div>
                  <div class="retell-desc"> {{ tr("原讲解已收起。请在下方用自己的话复述这个模型，AI 会把你脑子里的模型原样画出来，标红误区、虚线标出漏项，再画出修正版。") }} </div>
                </div>
              </div>
              <button type="button" class="glass-pill-btn" @click="peekOriginal = !peekOriginal">
                <EyeOff v-if="peekOriginal" :size="13" />
                <Eye v-else :size="13" />
                <span>{{ peekOriginal ? tr("重新遮住原讲解") : tr("偷看原讲解") }}</span>
              </button>
            </div>

            <div v-if="peekOriginal" class="wb-turns peek-turns">
              <EventTurn
                v-for="(t, idx) in preRetellTurns"
                :key="t.id"
                v-memo="[t, idx === preRetellTurns.length - 1 && !retellTurns.length]"
                :turn="t"
                :is-last="idx === preRetellTurns.length - 1 && !retellTurns.length"
                :whiteboard-ask-handler="insertWhiteboardPrompt"
              />
            </div>

            <div v-if="retellTurns.length" class="wb-turns">
              <EventTurn
                v-for="(t, idx) in retellTurns"
                :key="t.id"
                v-memo="[t, idx === retellTurns.length - 1]"
                :turn="t"
                :is-last="idx === retellTurns.length - 1"
                :whiteboard-ask-handler="insertWhiteboardPrompt"
              />
            </div>
          </template>

          <!-- Normal Multi-Turn Whiteboard Stream -->
          <div v-else class="wb-turns">
            <EventTurn
              v-for="(t, idx) in visibleTurns"
              :key="t.id"
              v-memo="[t, idx === visibleTurns.length - 1]"
              :turn="t"
              :is-last="idx === visibleTurns.length - 1"
              :whiteboard-ask-handler="insertWhiteboardPrompt"
            />
          </div>
        </template>
      </div>
    </main>

    <!-- Floating In-Whiteboard Recursive Selection Bar -->
    <Teleport to="body">
      <div
        v-if="wbSel"
        class="wb-sel-pop"
        :class="{ below: wbSel.below && !studio.isMobile }"
        :style="studio.isMobile ? {} : { left: `${wbSel.x}px`, top: `${wbSel.y}px` }"
        @pointerdown.stop
        @mousedown.stop
      >
        <button type="button" class="wb-sel-btn" @click="copyWbSelection">
          <Check v-if="wbSelCopied" :size="12.5" />
          <Copy v-else :size="12.5" />
          <span>{{ wbSelCopied ? tr("已复制") : tr("复制") }}</span>
        </button>
        <button type="button" class="wb-sel-btn accent" @click="drillDownSelection">
          <Sparkles :size="12.5" />
          <span>{{ tr("就这段继续画图") }}</span>
        </button>
      </div>
    </Teleport>

    <ThreadScrollControls
      :can-scroll="canScroll"
      :at-top="atTop"
      :at-bottom="atBottom"
      :scroll-intent="scrollIntent"
      :is-streaming="isStreaming"
      :has-unread-below="hasUnreadBelow"
      :is-mobile="studio.isMobile"
      bottom-offset="calc(104px + var(--safe-bottom))"
      mobile-bottom-offset="calc(100px + var(--safe-bottom))"
      @top="scrollToTop"
      @bottom="scrollToBottom"
      @hover-change="setControlHovered"
    />

    <!-- Frosted Follow-Up Composer Island -->
    <footer class="wb-foot">
      <div class="wb-composer-wrap">
        <div v-if="anchorQuote" class="anchor-chip">
          <Sparkles :size="12" class="anchor-ic" />
          <span class="anchor-txt">{{ tr("追问片段：") }}{{ anchorQuote }}</span>
          <button type="button" class="icon-btn" @click="anchorQuote = ''">
            <X :size="12" />
          </button>
        </div>

        <div class="wb-composer">
          <textarea
            ref="inputEl"
            v-model="draft"
            rows="1"
            class="wb-input"
            :placeholder="retellMode ? tr('用自己的话讲一遍你理解的模型（不看原文效果最好）…') : anchorQuote ? tr('针对上面选中的片段继续提问…') : tr('围绕这份白板继续追问，AI 会延续同一套画面继续画…')"
            @keydown="onKeydown"
          />
          <button
            v-if="activeThread?.running"
            type="button"
            class="wb-stop"
            :title="tr('停止生成')"
            @click="cancelTurn"
          >
            <Square :size="11" fill="currentColor" />
          </button>
          <button
            v-if="!activeThread?.running || draft.trim()"
            type="button"
            class="wb-send"
            :class="{ ready: Boolean(draft.trim()) }"
            :disabled="!draft.trim() || sending"
            :title="retellMode ? tr('提交复述并对比画图') : tr('追问 (Enter)')"
            @click="submitFollowUp"
          >
            <ArrowUp :size="15" :stroke-width="2.2" />
          </button>
        </div>
      </div>
    </footer>
  </div>
</template>

<style scoped>
/* Full-Screen Liquid Glass Whiteboard Teaching Studio */
.wb-page {
  position: relative;
  height: 100vh;
  height: 100dvh;
  width: 100%;
  display: flex;
  flex-direction: column;
  background-color: var(--glass-ambient-base);
  background-image: var(--glass-stage-reflection), var(--glass-ambient);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.wb-bar {
  height: calc(50px + var(--safe-top));
  padding: var(--safe-top) max(18px, var(--safe-right)) 0 max(18px, var(--safe-left));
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
  position: relative;
  z-index: 10;
}
.wb-bar-left {
  display: flex;
  align-items: center;
  gap: 9px;
  min-width: 0;
}
.wb-mark {
  color: var(--accent-color);
  flex-shrink: 0;
}
.wb-heading {
  font-size: 14px;
  font-weight: 600;
  letter-spacing: -0.01em;
  text-shadow: var(--vibrancy-text-etch);
  white-space: nowrap;
}
.wb-agent-tag {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 25px;
  padding: 0 9px 0 7px;
  border-radius: var(--radius-pill);
  font-size: 11.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--glass-inline-chip-sheen), var(--glass-inline-code-bg);
  border: 1px solid var(--glass-inline-code-border);
  border-top-color: var(--glass-inline-chip-rim-top);
  border-bottom-color: var(--glass-inline-chip-rim-bottom);
  box-shadow: var(--glass-inline-chip-shadow);
  white-space: nowrap;
}
.wb-model-anchor {
  position: relative;
}
.wb-model-btn {
  height: 25px;
  padding: 0 9px;
  font-size: 11px;
}
.wb-model-txt {
  max-width: 170px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-model-menu {
  position: absolute;
  top: calc(100% + 6px);
  left: 0;
  width: 260px;
}
.wb-model-scroll {
  max-height: 260px;
  overflow-y: auto;
}
.item-grow {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wb-bar-right {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.wb-main {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  contain: layout style paint;
}
.wb-container {
  max-width: 960px;
  margin: 0 auto;
  padding: 24px 26px 40px;
}
.source-quote {
  margin-bottom: 20px;
  padding: 13px 16px;
  border-radius: 16px;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  border-left: 3px solid var(--accent-color);
  background: var(--glass-frosted-card-bg);
  box-shadow: var(--glass-shadow-sm);
}
.source-label {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 11px;
  font-weight: 600;
  color: var(--accent-color);
  margin-bottom: 5px;
}
.source-from {
  font-weight: 400;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.source-text {
  font-size: 13.5px;
  line-height: 1.68;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.source-text :deep(p) {
  margin: 0.3em 0;
}
.source-text :deep(p:first-child) {
  margin-top: 0;
}
.source-text :deep(p:last-child) {
  margin-bottom: 0;
}

/* Feynman Retell Closed-Book Banner */
.retell-banner {
  margin-bottom: 18px;
  padding: 14px 16px;
  border-radius: 16px;
  border-width: 1px;
  border-style: solid;
  border-color: color-mix(in srgb, var(--accent-color) 36%, var(--glass-rim-border-side));
  background: var(--glass-frosted-card-bg);
  box-shadow: var(--glass-frosted-card-shadow);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 14px;
}
.retell-banner-main {
  display: flex;
  align-items: flex-start;
  gap: 10px;
}
.retell-ic {
  color: var(--accent-color);
  margin-top: 2px;
  flex-shrink: 0;
}
.retell-title {
  font-size: 13.5px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.retell-desc {
  margin-top: 3px;
  font-size: 12.5px;
  line-height: 1.55;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.peek-turns {
  margin-bottom: 20px;
  opacity: 0.88;
}

.wb-turns {
  display: flex;
  flex-direction: column;
  gap: 20px;
}
.wb-state {
  padding: 52px 16px;
  text-align: center;
  font-size: 13.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.wb-err {
  color: var(--danger);
}

/* Floating in-whiteboard selection popover */
.wb-sel-pop {
  position: fixed;
  translate: -50% -100%;
  z-index: 90;
  display: flex;
  align-items: center;
  gap: 3px;
  padding: 4px;
  border-radius: var(--radius-pill);
  background: var(--glass-bg-dialog);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-shadow-lg);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
  animation: popIn 120ms var(--ease-out);
}
.wb-sel-pop.below {
  translate: -50% 0;
}
.wb-sel-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  padding: 0 11px;
  border-radius: var(--radius-pill);
  font-size: 12px;
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  white-space: nowrap;
}
.wb-sel-btn:hover {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}
.wb-sel-btn.accent {
  font-weight: 600;
  background: linear-gradient(
    180deg,
    color-mix(in srgb, var(--accent-solid) 90%, #ffffff) 0%,
    var(--accent-solid) 100%
  );
  color: #ffffff;
  box-shadow: inset 0 1px 0 var(--accent-solid-highlight);
}
.wb-sel-btn.accent:hover {
  filter: brightness(1.06);
  color: #ffffff;
}

.wb-foot {
  flex-shrink: 0;
  padding: 6px 24px 18px;
  background: transparent;
}
.wb-composer-wrap {
  max-width: 960px;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.anchor-chip {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 5px 8px 5px 12px;
  border-radius: var(--radius-md);
  background: var(--glass-bg-elevated);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-shadow-sm);
  font-size: 12px;
}
.anchor-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.anchor-txt {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.wb-composer {
  display: flex;
  align-items: flex-end;
  gap: 8px;
  padding: 11px 13px 11px 16px;
  border-radius: 20px;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  background: var(--glass-bg-elevated);
  background-clip: padding-box;
  box-shadow: var(--glass-shadow-md);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
  transition: border-color 160ms var(--ease-out), box-shadow 160ms var(--ease-out);
}
.wb-composer:focus-within {
  border-color: color-mix(in srgb, var(--accent-color) 46%, var(--glass-rim-border-side));
  box-shadow: var(--shadow-composer-focus);
}
.wb-input {
  flex: 1;
  min-height: 28px;
  max-height: 180px;
  border: none;
  outline: none;
  resize: none;
  background: transparent;
  font-size: 14px;
  line-height: 1.55;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.wb-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.wb-stop,
.wb-send {
  width: 30px;
  height: 30px;
  border-radius: var(--radius-pill);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out), box-shadow 140ms var(--ease-out);
}
.wb-stop {
  background: var(--danger-soft);
  border: 1px solid color-mix(in srgb, var(--danger) 30%, transparent);
  color: var(--danger);
}
.wb-stop:hover {
  background: var(--danger);
  color: #ffffff;
}
.wb-send {
  background: var(--glass-pill-bg);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-pill-shadow);
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.wb-send.ready {
  background: linear-gradient(
    180deg,
    color-mix(in srgb, var(--accent-solid) 90%, #ffffff) 0%,
    var(--accent-solid) 100%
  );
  border-color: var(--accent-solid-border);
  color: #ffffff;
  box-shadow:
    inset 0 1px 0 var(--accent-solid-highlight),
    0 2px 8px -2px color-mix(in srgb, var(--accent-solid) 50%, transparent);
}
.wb-send.ready:hover:not(:disabled) {
  filter: brightness(1.06);
}

@media (max-width: 780px) {
  .wb-bar {
    padding: var(--safe-top) max(10px, var(--safe-right)) 0 max(10px, var(--safe-left));
    gap: 6px;
  }
  .wb-bar-left {
    flex: 1;
    gap: 6px;
    overflow: hidden;
  }
  .wb-heading {
    font-size: 13.5px;
  }
  .wb-agent-tag {
    padding: 0 6px;
  }
  .wb-model-txt {
    max-width: 88px;
  }
  .wb-model-menu {
    position: fixed;
    top: calc(56px + var(--safe-top));
    left: 12px;
    right: 12px;
    width: auto;
  }
  .wb-bar-right {
    gap: 4px;
  }
  .wb-bar-right .glass-pill-btn {
    width: 34px;
    height: 34px;
    padding: 0;
    justify-content: center;
  }
  .wb-bar-right .glass-pill-btn span,
  .wb-agent-tag span {
    display: none;
  }
  .wb-main {
    -webkit-overflow-scrolling: touch;
  }
  .wb-container {
    padding: 14px 12px 24px;
  }
  .source-quote {
    padding: 11px 13px;
    border-radius: 14px;
    margin-bottom: 14px;
  }
  .retell-banner {
    flex-direction: column;
    align-items: flex-start;
    padding: 12px 13px;
  }
  .wb-foot {
    padding: 6px max(10px, var(--safe-right)) max(12px, var(--safe-bottom)) max(10px, var(--safe-left));
  }
  .wb-composer {
    padding: 9px 11px 9px 13px;
    border-radius: 18px;
  }
  .wb-input {
    font-size: 16px;
  }
  .wb-stop,
  .wb-send {
    width: 34px;
    height: 34px;
  }
  .wb-sel-pop {
    left: 50%;
    top: auto;
    bottom: calc(78px + var(--safe-bottom));
    translate: -50% 0;
    max-width: calc(100vw - 20px);
    padding: 5px 6px;
  }
  .wb-sel-btn {
    height: 32px;
    padding: 0 12px;
  }
}
@media (max-width:520px) {
  .wb-bar { gap:4px; padding-inline:max(6px, var(--safe-left)) max(6px, var(--safe-right)) }
  .wb-bar-left { gap:2px }
  .wb-mark, .wb-agent-tag { display:none }
  .wb-bar-right { gap:0; max-width: 70vw; overflow-x: auto; scrollbar-width: none }
  .wb-bar-right > button { flex-shrink: 0 }
  .wb-bar-right .glass-pill-btn, .wb-bar-right .icon-btn { width:44px; height:44px }
  .wb-model-anchor { min-width:0 }
  .wb-model-btn { max-width:100% }
}
@media (max-width:420px) {
  .wb-bar-left:has(.wb-model-anchor) .wb-heading { display:none }
}
</style>
