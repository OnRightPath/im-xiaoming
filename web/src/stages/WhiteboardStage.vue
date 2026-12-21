<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import {
  ArrowUp,
  Brain,
  CalendarPlus,
  ChevronDown,
  ExternalLink,
  Eye,
  EyeOff,
  HelpCircle,
  Lightbulb,
  Sliders,
  Sparkles,
  Square,
  X,
} from 'lucide-vue-next'
import { discard, episodeStep, returnToTask, type TaskSession } from '@/learning/episode'
import { dispatchCommand } from '@/kernel/protocol'
import { extractTeachingSummary, extractVisualContinuity } from '@/kernel/whiteboard'
import {
  buildFollowUpWhiteboardPrompt,
  buildInitialWhiteboardPrompt,
  buildRetellWhiteboardPrompt,
} from '@/kernel/whiteboardSpec'
import WhiteboardPath from '@/thread/WhiteboardPath.vue'
import { provideWhiteboardLesson } from '@/kernel/whiteboardLesson'
import EventTurn from '@/thread/EventTurn.vue'
import { dayOf, shiftDay } from './schedule/planning'
import { makeClientId } from '@/stores/threadModule'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { extractErrorMessage } from '@/utils/errorMessage'
import { isImeComposingEvent } from '@/utils/imeGuard'
import { isCoarsePointer, useAutoResizeTextarea } from '@/utils/useAutoResizeTextarea'

const studio = useStudioStore()
const stage = useStageStore()

let pending: { threadId: string; content: string; clientId: string } | undefined
async function sendBoard(threadId: string, content: string, recipient?: { practiceAgent: string; practiceWorkspace: string }) {
  if (pending?.threadId !== threadId || pending.content !== content) pending = { threadId, content, clientId: makeClientId() }
  const message = pending
  await dispatchCommand('thread.send', { ...message, ...recipient, interrupt: false })
  if (pending === message) pending = undefined
}

const wbThreadId = ref('')
const draft = ref('')
const retellMode = ref(false)
const retellStartIdx = ref(0)
const peekOriginal = ref(false)
const quoteExpanded = ref(false)
const modesOpen = ref(false)
const modesAnchorEl = ref<HTMLElement | null>(null)
const inputEl = ref<HTMLTextAreaElement | null>(null)
const busy = ref(false)
const sending = ref(false)
let disposed = false
const session = ref<TaskSession>()
const returning = ref(false)
const taskActions = [
  ['quick', '直接说结论'], ['derive', '让我推一步'], ['clarify', '核对前提'], ['check', '换条件试试'], ['explore', '比较两种解释'],
]


async function requestHelp(intent: string) {
  const seen = session.value
  if (!seen || busy.value || sending.value || returning.value || wbThread.value?.running) return
  sending.value = true
  try {
    const updated = await episodeStep(seen.workspaceId, 'propose', seen.episode, { intent })
    if (disposed || session.value !== seen) return
    session.value = updated
    const question = updated.prompt
    if (!question) return
    const continuity = extractVisualContinuity(wbTurns.value.filter(t => t.role === 'assistant').map(t => t.content || ''))
    await sendBoard(wbThreadId.value, buildFollowUpWhiteboardPrompt({ question, continuity, currentTopic: lesson.current.value }))
  } catch (e: unknown) {
    if (!disposed) studio.setError(extractErrorMessage(e, tr('操作失败')))
  } finally { sending.value = false }
}

async function resumeTask() {
  const seed = stage.whiteboardSeed
  if (!seed?.origin || !seed.workspaceId || returning.value || sending.value) return
  returning.value = true
  const seen = session.value
  try {
    let resumed: TaskSession | undefined
    if (seen) {
      try {
        const last = wbTurns.value.at(-1)
        const reply = last?.role === 'assistant' && last.status === 'done' ? last.id : undefined
        resumed = await episodeStep(seed.workspaceId, 'resume', seen.episode, { topic: lesson.current.value?.slice(0, 60), reply })
      } catch (e: unknown) {
        studio.setError(extractErrorMessage(e, tr('操作失败')))
      }
    }
    if (disposed || seed.nonce !== stage.whiteboardSeed?.nonce) return
    if (resumed) {
      session.value = undefined
      stage.taskSession = resumed
    }
    await returnToTask(studio, stage, seed.workspaceId, seed.origin)
  } finally { returning.value = false }
}

const wbThread = computed(() =>
  studio.projected.threads.find((t) => t.id === wbThreadId.value) || null,
)
const wbTurns = computed(() =>
  wbThreadId.value ? studio.projected.turnsByThread[wbThreadId.value] || [] : [],
)
const scrollEl = ref<HTMLElement | null>(null)
let followNewTurn = false
const lesson = provideWhiteboardLesson(
  wbTurns,
  computed(() => Boolean(busy.value || sending.value || wbThread.value?.running || retellMode.value)),
  async prompt => {
    const threadId = wbThreadId.value
    sending.value = true
    try {
      await sendBoard(threadId, prompt)
    } finally {
      if (threadId === wbThreadId.value) sending.value = false
    }
  },
  () => { followNewTurn = false },
)
watch(() => wbTurns.value.at(-1)?.id, () => {
  const last = wbTurns.value.at(-1)
  if (last?.role === 'user') followNewTurn = wbTurns.value.length > 1
  if (!followNewTurn || !scrollEl.value) return
  scrollEl.value.scrollTop = scrollEl.value.scrollHeight
  if (last?.role === 'assistant') followNewTurn = false
}, { flush: 'post' })

const visibleTurns = computed(() => wbTurns.value.slice(1))
const preRetellTurns = computed(() => visibleTurns.value.slice(0, retellStartIdx.value))
const retellTurns = computed(() => visibleTurns.value.slice(retellStartIdx.value))

const { scheduleResize, resetHeight } = useAutoResizeTextarea(inputEl, 160)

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

async function launchSeed() {
  const seed = stage.whiteboardSeed
  if (!seed?.quote) return
  const launchNonce = seed.nonce
  if (session.value) discard(session.value)
  session.value = undefined
  returning.value = false
  wbThreadId.value = ''
  sending.value = false
  busy.value = true
  retellMode.value = false
  peekOriginal.value = false
  quoteExpanded.value = false
  try {
    if (seed.threadId) {
      await studio.selectThread(seed.threadId, { persist: false, waitForHistory: true })
      if (!disposed && stage.whiteboardSeed?.nonce === launchNonce) wbThreadId.value = seed.threadId
      return
    }
    const wsId = studio.activeWorkspace?.id || 'ws-default'
    if (seed.workspaceId && seed.workspaceId !== wsId) return
    const agentId = studio.activeThread?.agentId || studio.draftAgentId
    if (seed.practiceAgent && seed.practiceAgent !== agentId) throw new Error(tr('学习资料已变化，请重新核对。'))
    if (!agentId) throw new Error(tr('请先选择讲解的 Agent'))
    const ag = studio.agents.find((a) => a.id === agentId)
    const agPref = agentId ? studio.getAgentPref(agentId) : {}
    const snippet = seed.quote.replace(/\s+/g, ' ').slice(0, 18)
    const createdId = await studio.createThread({
      workspaceId: wsId,
      agentId,
      model: studio.activeThread?.model || ag?.defaultModel || agPref.model || undefined,
      mode: studio.activeThread?.mode || agPref.mode || undefined,
      thinkingEffort: studio.activeThread?.thinkingEffort || ag?.defaultEffort || undefined,
      title: tr("白板讲解：{0}", [snippet]),
      persistSelection: false,
      preserveSpoke: 'whiteboard',
    })
    if (disposed || !createdId || stage.whiteboardSeed?.nonce !== launchNonce) return
    wbThreadId.value = createdId
    if (seed.origin && seed.workspaceId && !stage.taskSession && !seed.origin.path?.startsWith('/')) {
      try {
        const opened = await episodeStep(wsId, 'start', undefined, { board: createdId, origin: seed.origin })
        if (disposed || stage.whiteboardSeed?.nonce !== launchNonce || studio.activeWorkspaceId !== wsId) {
          discard(opened)
          return
        }
        session.value = opened
      } catch (e: unknown) {
        if (disposed || stage.whiteboardSeed?.nonce !== launchNonce || studio.activeWorkspaceId !== wsId) return
        studio.setError(extractErrorMessage(e, tr('操作失败')))
      }
    }
    const prompt = buildInitialWhiteboardPrompt({
      quote: seed.quote,
      surroundingContext: seed.surroundingContext,
      sourceTitle: seed.sourceTitle,
    })
    await sendBoard(createdId, prompt, seed.practiceAgent ? { practiceAgent: seed.practiceAgent, practiceWorkspace: wsId } : undefined)
  } catch (e: unknown) {
    if (!disposed && stage.whiteboardSeed?.nonce === launchNonce) studio.setError(extractErrorMessage(e, tr('操作失败')))
  } finally {
    if (stage.whiteboardSeed?.nonce === launchNonce) {
      busy.value = false
    }
  }
}

async function sendFollowUp(question: string, mode: 'normal' | 'quiz' | 'analogy' | 'interactive' = 'normal') {
  modesOpen.value = false
  if (busy.value || sending.value || !wbThreadId.value || !question.trim()) return false
  const threadId = wbThreadId.value
  const assistantContents = wbTurns.value
    .filter((t) => t.role === 'assistant' && t.content)
    .map((t) => t.content)
  const continuity = extractVisualContinuity(assistantContents)
  const prompt = retellMode.value && mode === 'normal'
    ? buildRetellWhiteboardPrompt({
        originalSummary: extractTeachingSummary(assistantContents),
        learnerRetell: question.trim(),
        observe: !!session.value,
        continuity,
      })
    : buildFollowUpWhiteboardPrompt({
        question: question.trim(),
        currentTopic: lesson.current.value,
        continuity,
        mode,
      })
  sending.value = true
  try {
    await sendBoard(threadId, prompt)
    return !disposed && threadId === wbThreadId.value
  } catch (e: unknown) {
    if (!disposed && threadId === wbThreadId.value) studio.setError(extractErrorMessage(e, tr('操作失败')))
    return false
  } finally {
    if (threadId === wbThreadId.value) sending.value = false
  }
}

async function submitDraft() {
  const text = draft.value
  if (await sendFollowUp(text) && draft.value === text) {
    draft.value = ''
    resetHeight()
  }
}

function onInputKeydown(e: KeyboardEvent) {
  if (isImeComposingEvent(e)) return
  if (e.key === 'Enter' && !e.shiftKey) {
    if (isCoarsePointer()) return
    e.preventDefault()
    void submitDraft()
  }
}

function toggleRetell() {
  modesOpen.value = false
  if (!retellMode.value) {
    retellStartIdx.value = visibleTurns.value.length
    retellMode.value = true
    peekOriginal.value = false
    void nextTick(() => inputEl.value?.focus())
  } else {
    retellMode.value = false
  }
}

async function stopWb() {
  if (!wbThreadId.value) return
  await dispatchCommand('thread.cancel', { threadId: wbThreadId.value })
}

function popOutTab() {
  const seed = stage.whiteboardSeed
  if (!seed?.quote && !wbThreadId.value) return
  studio.openWhiteboardInNewTab(
    seed?.quote || '',
    seed?.surroundingContext,
    wbThreadId.value || undefined,
  )
}

let dismissBound = false

function onDocPointerDown(ev: Event) {
  if (modesOpen.value && modesAnchorEl.value && !modesAnchorEl.value.contains(ev.target as Node)) {
    modesOpen.value = false
  }
}

function setDismissListener(active: boolean) {
  if (active === dismissBound || typeof document === 'undefined') return
  dismissBound = active
  if (active) document.addEventListener('pointerdown', onDocPointerDown)
  else document.removeEventListener('pointerdown', onDocPointerDown)
}

watch(modesOpen, (open) => {
  setDismissListener(open)
})

onBeforeUnmount(() => {
  disposed = true
  if (session.value) discard(session.value)
  setDismissListener(false)
})

watch(
  () => stage.whiteboardSeed?.nonce,
  (n) => {
    if (n) void launchSeed()
  },
  { immediate: true },
)
</script>

<template>
  <section class="live-canvas wb-stage-shell">
    <div class="canvas-header">
      <div class="wb-head-left">
        <Sparkles :size="14" class="wb-ic" />
        <span class="wb-title">{{ tr("白板讲解") }}</span>

        <button
          v-if="visibleTurns.length"
          type="button"
          class="lens-tab wb-quiet-pill"
          :class="{ active: retellMode }"
          :title="tr('闭卷用自己的话复述，AI 画出你的模型并纠偏')"
          @click="toggleRetell"
        >
          <Brain :size="12.5" />
          <span>{{ retellMode ? tr("退出复述") : tr("费曼复述") }}</span>
        </button>

        <div v-if="visibleTurns.length" ref="modesAnchorEl" class="wb-modes-anchor">
          <button
            type="button"
            class="lens-tab wb-quiet-pill"
            :class="{ active: modesOpen }"
            @click="modesOpen = !modesOpen"
          >
            <span>{{ tr("互动") }}</span>
            <ChevronDown :size="12" class="wb-chev" :class="{ open: modesOpen }" />
          </button>

          <div v-if="modesOpen" class="popover-menu wb-modes-menu">
            <button type="button" class="popover-item" @click="modesOpen = false; stage.practiceSeed = {
              workspaceId: wbThread?.workspaceId || studio.activeWorkspaceId, threadId: wbThreadId, topic: lesson.current.value, graphView: 'auto'
            }"><Brain :size="13" />{{ tr('知识图谱') }}</button>
            <button type="button" class="popover-item" @click="stage.openSchedule({
              text: tr('复习 {0}', [lesson.current.value || stage.whiteboardSeed?.quote || '']),
              due: dayOf(shiftDay(new Date(), 1)),
              source: { kind: 'learn', ref: wbThreadId, workspaceId: studio.activeWorkspaceId }
            }, studio.isMobile)">
              <CalendarPlus :size="13" />{{ tr('安排复习') }}
            </button>
            <button
              type="button"
              class="popover-item"
              :disabled="wbThread?.running"
              @click="sendFollowUp(tr('出一道换条件的预测检验题考考我'), 'quiz')"
            >
              <HelpCircle :size="13" />
              <span>{{ tr("考考我（反事实检验）") }}</span>
            </button>
            <button
              type="button"
              class="popover-item"
              :disabled="wbThread?.running"
              @click="sendFollowUp(tr('画一个带可调滑块的交互实验白板让我动手感受变化'), 'interactive')"
            >
              <Sliders :size="13" />
              <span>{{ tr("动手实验（交互滑块）") }}</span>
            </button>
            <button
              type="button"
              class="popover-item"
              :disabled="wbThread?.running"
              @click="sendFollowUp(tr('换一个更直觉的日常类比重新解释，并标明失效边界'), 'analogy')"
            >
              <Lightbulb :size="13" />
              <span>{{ tr("换个日常类比") }}</span>
            </button>
          </div>
        </div>
      </div>

      <div class="canvas-ops">
        <button type="button" class="icon-btn" :title="tr('在新标签页独立打开白板')" @click="popOutTab">
          <ExternalLink :size="13.5" />
        </button>
        <button type="button" class="icon-btn" :title="tr('关闭画布')" @click="stage.closeSpoke()">
          <X :size="15" />
        </button>
      </div>
    </div>

    <div v-if="stage.whiteboardSeed?.origin" class="wb-task">
      <button class="glass-pill-btn" type="button" :disabled="busy || sending || returning" @click="resumeTask">{{ tr('回到原任务') }}</button>
      <template v-if="session && !retellMode && visibleTurns.length">
        <button v-for="[intent, label] in taskActions" :key="intent" type="button" class="wb-quiet-pill"
          :disabled="busy || sending || returning || wbThread?.running" @click="requestHelp(intent)">{{ tr(label) }}</button>
      </template>
    </div>
    <WhiteboardPath v-if="!retellMode" />
    <div class="wb-body-wrap">
      <div class="wb-glass-top" aria-hidden="true">
        <span class="veil-blur" />
        <span class="veil-tint" />
      </div>

      <div ref="scrollEl" class="wb-scroll">
        <div class="wb-inner">
          <button
            v-if="stage.whiteboardSeed?.quote"
            type="button"
            class="wb-source-card"
            :class="{ expanded: quoteExpanded }"
            :title="tr('点击展开或收起原文')"
            @click="quoteExpanded = !quoteExpanded"
          >
            <div class="wb-source-label">{{ tr("讲解片段") }}</div>
            <div class="wb-source-quote">{{ stage.whiteboardSeed.quote }}</div>
          </button>

          <div v-if="retellMode" class="retell-banner">
            <span>{{ tr("闭卷复述中：原讲解已收起，请用自己的话讲一遍。") }}</span>
            <button type="button" class="glass-pill-btn" @click="peekOriginal = !peekOriginal">
              <EyeOff v-if="peekOriginal" :size="12" />
              <Eye v-else :size="12" />
              <span>{{ peekOriginal ? tr("遮住原讲解") : tr("偷看原讲解") }}</span>
            </button>
          </div>

          <template v-if="retellMode">
            <template v-if="peekOriginal">
              <EventTurn
                v-for="(t, idx) in preRetellTurns"
                :key="t.id"
                v-memo="[t, idx === preRetellTurns.length - 1 && !retellTurns.length]"
                :turn="t"
                :is-last="idx === preRetellTurns.length - 1 && !retellTurns.length"
                :whiteboard-ask-handler="insertWhiteboardPrompt"
              />
            </template>
            <EventTurn
              v-for="(t, idx) in retellTurns"
              :key="t.id"
              v-memo="[t, idx === retellTurns.length - 1]"
              :turn="t"
              :is-last="idx === retellTurns.length - 1"
              :whiteboard-ask-handler="insertWhiteboardPrompt"
            />
          </template>
          <template v-else>
            <EventTurn
              v-for="(t, idx) in visibleTurns"
              :key="t.id"
              v-memo="[t, idx === visibleTurns.length - 1]"
              :turn="t"
              :is-last="idx === visibleTurns.length - 1"
              :whiteboard-ask-handler="insertWhiteboardPrompt"
            />
          </template>

          <div v-if="busy || (!visibleTurns.length && wbThread?.running)" class="wb-loading"> {{ tr("正在构建心智模型并边讲边画…") }} </div>
        </div>
      </div>

      <!-- Floating Dialogue-Grade Follow-up Composer Island -->
      <div class="wb-composer-shell">
        <div class="wb-glass-bottom" aria-hidden="true">
          <span class="veil-tint" />
        </div>
        <div class="wb-composer-inner">
          <div class="wb-composer-card">
            <textarea
              ref="inputEl"
              v-model="draft"
              rows="1"
              class="wb-input"
              :placeholder="retellMode ? tr('用自己的话复述一遍这个模型…') : tr('延续同一套画面继续追问…')"
              @keydown="onInputKeydown"
            />
            <button
              v-if="wbThread?.running"
              type="button"
              class="wb-stop-btn"
              :title="tr('停止生成')"
              @click="stopWb"
            >
              <Square :size="11" fill="currentColor" />
            </button>
            <button
              v-if="!wbThread?.running || draft.trim()"
              type="button"
              class="wb-send-btn"
              :class="{ ready: Boolean(draft.trim()) }"
              :disabled="!draft.trim() || !wbThreadId || busy || sending"
              :title="tr('发送追问 (Enter)')"
              @click="submitDraft"
            >
              <ArrowUp :size="15" :stroke-width="2.2" />
            </button>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.wb-stage-shell {
  position: relative;
  flex: 1;
  min-width: 0;
  height: 100%;
  padding-top: var(--topbar-height);
  display: flex;
  flex-direction: column;
  background: color-mix(in srgb, var(--glass-tint) 10%, transparent);
  border-left: none;
}
.wb-stage-shell::before {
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
  height: 42px;
  padding: 0 12px 0 14px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  background: transparent;
  border-bottom: none;
  flex-shrink: 0;
}
.wb-head-left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.wb-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.wb-title {
  font-size: 13.5px;
  font-weight: 600;
  letter-spacing: -0.01em;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  text-shadow: var(--vibrancy-text-etch);
  margin-right: 4px;
  white-space: nowrap;
}
.wb-quiet-pill {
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
  white-space: nowrap;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
}
.wb-quiet-pill:hover {
  background: color-mix(in srgb, var(--glass-tint) 34%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.wb-quiet-pill.active {
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  color: var(--accent-color);
  font-weight: 600;
}
.wb-modes-anchor {
  position: relative;
}
.wb-chev {
  opacity: 0.72;
  transition: transform 180ms var(--ease-liquid);
}
.wb-chev.open {
  transform: rotate(180deg);
}
.wb-modes-menu {
  position: absolute;
  top: calc(100% + 5px);
  left: 0;
  width: 210px;
  z-index: 40;
}
.canvas-ops {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.wb-task {
  display: flex;
  position: relative;
  align-items: center;
  gap: 4px;
  overflow-x: auto;
  flex: none;
  padding: 2px 12px;
}
.wb-task button { white-space: nowrap; min-height: 36px; flex: none; }
@media (pointer: coarse) { .wb-task button { min-height: 44px; } }
.wb-body-wrap {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.wb-glass-top {
  display: none;
}

.wb-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  contain: layout style paint;
  padding: 12px 24px;
}
.wb-inner {
  max-width: 880px;
  width: 100%;
  margin: 0 auto;
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.wb-source-card {
  width: 100%;
  text-align: left;
  padding: 12px 15px;
  border-radius: 16px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  border-left: 3px solid var(--accent-color);
  box-shadow: var(--glass-shadow-sm);
}
.wb-source-label {
  font-size: 11px;
  font-weight: 600;
  color: var(--accent-color);
  margin-bottom: 4px;
}
.wb-source-quote {
  font-size: 13px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  line-height: 1.58;
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.wb-source-card.expanded .wb-source-quote {
  display: block;
}
.retell-banner {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 10px 14px;
  border-radius: 14px;
  background: var(--glass-frosted-card-bg);
  border-width: 1px;
  border-style: solid;
  border-color: color-mix(in srgb, var(--accent-color) 34%, var(--glass-rim-border-side));
  box-shadow: var(--glass-shadow-sm);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: 12.5px;
}
.wb-loading {
  text-align: center;
  padding: 36px 16px;
  font-size: 13px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

/* Floating Composer Island (matches Dialogue ComposerBar verbatim) */
.wb-composer-shell {
  position: relative;
  flex: none;
  pointer-events: none;
  z-index: 14;
}
.wb-glass-bottom {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: calc(46px + var(--safe-bottom));
  pointer-events: none;
  overflow: hidden;
}
.wb-glass-bottom .veil-tint {
  position: absolute;
  inset: 0;
  display: block;
  background: var(--glass-edge-bottom-tint);
  -webkit-mask-image: linear-gradient(to top, #000 0%, rgba(0, 0, 0, 0.45) 52%, transparent 100%);
  mask-image: linear-gradient(to top, #000 0%, rgba(0, 0, 0, 0.45) 52%, transparent 100%);
}
.wb-composer-inner {
  position: relative;
  z-index: 2;
  max-width: 924px;
  width: 100%;
  margin: 0 auto;
  padding: 4px 22px calc(16px + var(--safe-bottom));
}
.wb-composer-card {
  pointer-events: auto;
  display: flex;
  align-items: flex-end;
  gap: 8px;
  padding: 10px 12px 10px 16px;
  border-radius: 20px;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-composer-rim-top) var(--glass-composer-rim-side) var(--glass-composer-rim-bottom);
  background: var(--glass-composer-bg);
  background-clip: padding-box;
  box-shadow: var(--glass-composer-shadow);
  backdrop-filter: var(--glass-composer-blur);
  -webkit-backdrop-filter: var(--glass-composer-blur);
  transition: border-color 180ms var(--ease-out), box-shadow 200ms var(--ease-tactile), transform 200ms var(--ease-tactile);
}
.wb-composer-card:focus-within {
  transform: translateY(-1px);
  border-color: color-mix(in srgb, var(--accent-color) 46%, var(--glass-composer-rim-side));
  box-shadow: var(--glass-composer-shadow-focus);
}
.wb-input {
  flex: 1;
  min-height: 26px;
  max-height: 160px;
  border: none;
  outline: none;
  resize: none;
  background: transparent;
  font-size: 14px;
  line-height: 1.56;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.wb-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.wb-stop-btn,
.wb-send-btn {
  width: 28px;
  height: 28px;
  border-radius: var(--radius-pill);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  transition: background 150ms var(--ease-out), color 150ms var(--ease-out), filter 150ms var(--ease-out);
}
.wb-stop-btn {
  background: var(--danger-soft);
  border: 1px solid color-mix(in srgb, var(--danger) 32%, transparent);
  color: var(--danger);
}
.wb-stop-btn:hover {
  background: var(--danger);
  color: #ffffff;
}
.wb-send-btn {
  background: color-mix(in srgb, var(--ink-muted) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.wb-send-btn.ready {
  background: linear-gradient(180deg, color-mix(in srgb, var(--accent-solid) 90%, #ffffff) 0%, var(--accent-solid) 100%);
  border-color: var(--accent-solid-border);
  color: #ffffff;
  box-shadow:
    inset 0 1px 0 var(--accent-solid-highlight),
    0 2px 8px -2px color-mix(in srgb, var(--accent-solid) 50%, transparent);
}
.wb-send-btn.ready:hover:not(:disabled) {
  filter: brightness(1.06);
}

@media (max-width: 960px) {
  .wb-stage-shell::before {
    display: none;
  }
  .wb-stage-shell {
    position: fixed;
    inset: 0;
    z-index: 45;
    padding-top: 0;
    background-color: var(--glass-ambient-base);
    background-image: var(--glass-stage-reflection), var(--glass-ambient);
  }
  .canvas-header {
    height: calc(var(--topbar-height) + var(--safe-top));
    padding: var(--safe-top) max(10px, var(--safe-right)) 0 max(10px, var(--safe-left));
  }
}
@media (max-width: 768px) {
  .wb-quiet-pill, .canvas-ops .icon-btn { min-height:44px; min-width:44px }
  .wb-modes-menu { left:auto; right:0 }
  .wb-scroll {
    padding: 10px 12px;
  }
  .wb-composer-inner {
    padding: 4px max(10px, var(--safe-right)) max(10px, var(--safe-bottom)) max(10px, var(--safe-left));
  }
  .wb-input {
    max-height: min(160px, 25dvh);
    font-size: 16px;
  }
}
@media (max-width:380px) {
  .wb-ic, .wb-quiet-pill svg:first-child { display:none }
  .wb-quiet-pill { padding-inline:5px }
  .wb-head-left { gap:2px }
  .wb-modes-menu { position:fixed; right:12px; top:calc(var(--safe-top) + var(--topbar-height)) }
}
</style>
