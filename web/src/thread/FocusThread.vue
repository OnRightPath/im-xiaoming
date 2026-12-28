<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { AlertCircle, ArrowUpRight, ChevronUp, FileCode2, GitCompare, Loader2, RotateCw, SearchCode, TerminalSquare, X } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import { isAskQuestionTool } from '@/kernel/askQuestion'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { useThreadScroll } from '@/utils/useThreadScroll'
import EventTurn from './EventTurn.vue'
import ComposerBar from './ComposerBar.vue'
import SharedReadonlyBar from './SharedReadonlyBar.vue'
import ShareSummaryCard from './ShareSummaryCard.vue'
import ThreadScrollControls from './ThreadScrollControls.vue'
import ThreadGuide from './ThreadGuide.vue'
import { registerCommand, runLocalShortcut } from '@/shortcuts/registry'

const EMPTY_ASK_TOOL_IDS = new Set<string>()

interface CachedTurnAskMeta {
  sig: string
  priorAskToolIds: Set<string>
  askAnswered: boolean
}

const auth = useAuthStore()
const studio = useStudioStore()
const scrollEl = ref<HTMLElement | null>(null)
const contentEl = ref<HTMLElement | null>(null)
const composer = ref<InstanceType<typeof ComposerBar> | null>(null)
let unregisterLatestShortcut: (() => void) | null = null

onMounted(() => {
  unregisterLatestShortcut = registerCommand('dialogue.latest', scrollToBottom, scrollEl.value)
})
onBeforeUnmount(() => unregisterLatestShortcut?.())

// Fade only the message layer behind the glass, including during expansion and wrapping.
watch([scrollEl, composer], ([scroll, bar], _, onCleanup) => {
  if (!scroll || !bar || typeof ResizeObserver === 'undefined') return
  let lastHeight = -1
  const observer = new ResizeObserver(([entry]) => {
    const nextHeight = Math.round(entry.contentRect.height)
    if (nextHeight === lastHeight) return
    lastHeight = nextHeight
    scroll.style.setProperty('--composer-height', nextHeight + 'px')
  })
  observer.observe(bar.$el)
  onCleanup(() => observer.disconnect())
})

const askMetaCache = new Map<string, CachedTurnAskMeta>()

watch(
  () => studio.activeThreadId,
  () => {
    askMetaCache.clear()
  },
)

const currentAgent = computed(() => {
  const aid = studio.activeThread?.agentId || studio.agents[0]?.id
  return (aid ? studio.agentById.get(aid) : null) || studio.agents[0] || null
})

// Memoize per-turn priorAskToolIds Set references (scoped per actorId so distinct agents
// reusing the same ask_question toolCallId never suppress each other's live cards).
const turnAskMeta = computed(() => {
  const turns = studio.activeTurns
  const seenByActor = new Map<string, { list: string[]; set: Set<string> }>()
  let lastUserIdx = -1
  for (let i = turns.length - 1; i >= 0; i--) {
    if (turns[i].role === 'user') {
      lastUserIdx = i
      break
    }
  }

  return turns.map((turn, idx) => {
    const actorKey = turn.actorId || ''
    let seen = seenByActor.get(actorKey)
    if (!seen) {
      seen = { list: [], set: new Set<string>() }
      seenByActor.set(actorKey, seen)
    }
    const sig = seen.list.length ? `${actorKey}\x1e${seen.list.join('\x1f')}` : ''
    const askAnswered = lastUserIdx > idx
    const prev = askMetaCache.get(turn.id)
    let entry: CachedTurnAskMeta
    if (prev && prev.sig === sig && prev.askAnswered === askAnswered) {
      entry = prev
    } else {
      entry = {
        sig,
        priorAskToolIds: seen.list.length
          ? prev && prev.sig === sig
            ? prev.priorAskToolIds
            : new Set(seen.list)
          : EMPTY_ASK_TOOL_IDS,
        askAnswered,
      }
      askMetaCache.set(turn.id, entry)
    }
    for (const tool of turn.tools || []) {
      if (tool.toolCallId && isAskQuestionTool(tool) && !seen.set.has(tool.toolCallId)) {
        seen.set.add(tool.toolCallId)
        seen.list.push(tool.toolCallId)
      }
    }
    return entry
  })
})

const starters = computed(() => {
  const isThreadOnlyShare = Boolean(studio.activeWorkspace?.threadOnlyShare)
  if (studio.isActiveThreadReadOnly) {
    return isThreadOnlyShare
      ? []
      : [{ icon: FileCode2, title: tr("浏览工作区文件"), action: () => studio.openCanvas('files') }]
  }
  const items: { icon: typeof SearchCode; title: string; prompt?: string; action?: () => void }[] = [
    { icon: SearchCode, title: tr("梳理项目架构与关键边界"), prompt: tr("请浏览当前工作区目录结构，梳理核心模块边界与数据流向，并指出最值得优化的 3 处设计。") },
    { icon: GitCompare, title: tr("审查近期 Git 改动"), prompt: tr("请检查当前仓库最近的 git 状态与提交历史，审查潜在隐患或未闭环的边界条件。") },
  ]
  if (!isThreadOnlyShare) {
    items.push({ icon: FileCode2, title: tr("浏览工作区文件"), action: () => studio.openCanvas('files') })
  }
  if (studio.canOpenTerminal) {
    items.push({ icon: TerminalSquare, title: tr("打开沙箱终端"), action: () => studio.openCanvas('terminal') })
  }
  return items
})

const {
  isStreaming,
  canScroll,
  atTop,
  atBottom,
  hasUnreadBelow,
  scrollIntent,
  scrollToTop,
  scrollToTurn,
  scrollToBottom,
  setControlHovered,
} = useThreadScroll({
  scrollEl,
  contentEl,
  threadId: computed(() => studio.activeThreadId),
  turns: computed(() => studio.activeTurns),
  isRunning: computed(() => Boolean(studio.activeThread?.running)),
})

const runningPlan = computed(() => {
  const turns = studio.activeTurns
  for (let index = turns.length - 1; index >= 0; index--) {
    const turn = turns[index]
    if (turn.status === 'streaming' && turn.role === 'assistant' && turn.plan?.length) return turn
  }
})

function pickCallableSharedAgentId(): string {
  const isAdmin = auth.user?.role === 'admin'
  const allowed = auth.user?.allowedAgents
  const allowAll = !Array.isArray(allowed) || allowed.length === 0 || allowed.includes('*')
  const callable = studio.agents.filter((a) => {
    if (a.enabled === false) return false
    if (a.backend === 'isolated' || a.id.startsWith('isolated-') || Boolean(a.sandboxId)) return false
    if (a.adminOnly && !isAdmin) return false
    if (!isAdmin && !allowAll && !allowed.includes(a.id)) return false
    return true
  })
  const preferredId = studio.activeThread?.agentId || studio.draftAgentId
  if (preferredId && callable.some((a) => a.id === preferredId)) return preferredId
  return callable[0]?.id || ''
}

function runStarter(s: (typeof starters.value)[number]) {
  if (s.action) {
    s.action()
    return
  }
  if (!s.prompt) return
  if (studio.isActiveThreadShared || Boolean(studio.activeWorkspaceOwnerUserId)) {
    const agentId = pickCallableSharedAgentId()
    if (!agentId) {
      studio.setError(tr('暂无可用代理'))
      return
    }
    void studio.sendMessage(`@${agentId} ${s.prompt}`)
    return
  }
  void studio.sendMessage(s.prompt)
}

function retryLoadThread() {
  if (studio.activeThreadId) {
    studio.clearError()
    void studio.selectThread(studio.activeThreadId, { force: true })
  }
}

async function loadEarlier() {
  const el = scrollEl.value
  if (!el) return
  const threadId = studio.activeThreadId
  let anchor: HTMLElement | null = null
  let top = 0
  const loaded = await studio.loadEarlierTurns(() => {
    anchor = el.querySelector<HTMLElement>('[data-turn-id]')
    top = anchor?.getBoundingClientRect().top ?? 0
  })
  if (!loaded) return
  await nextTick()
  const row = anchor as HTMLElement | null
  if (studio.activeThreadId === threadId && scrollEl.value === el && row && el.contains(row)) {
    el.scrollTop += row.getBoundingClientRect().top - top
  }
}
</script>

<template>
  <section class="focus-stage">
    <!-- Ultra-light top window-bezel feather (zero pre-blur so scrolled content arrives
         razor-sharp underneath floating TopBar Kyant liquid glass islands and visibly refracts!) -->
    <div class="stage-glass-top" aria-hidden="true">
      <span class="veil-tint" />
    </div>

    <div v-if="studio.lastError" class="err-banner">
      <AlertCircle :size="14" />
      <span class="err-text">{{ studio.lastError }}</span>
      <button type="button" class="icon-btn" @click="studio.clearError()">
        <X :size="13" />
      </button>
    </div>

    <div
      ref="scrollEl"
      class="timeline-scroll"
      :class="{ 'with-plan': runningPlan }"
      @keydown="runLocalShortcut($event, 'dialogue')"
    >
      <div ref="contentEl" class="timeline-inner">
        <ShareSummaryCard
          v-if="studio.activeThread && studio.isActiveThreadShared"
          target-type="thread"
          :target-id="studio.activeThread.id"
          :owner-user-id="studio.activeThread.ownerUserId"
          :summary="studio.activeThreadSummary"
          :is-owner="studio.isOwnThread(studio.activeThread)"
          :owner-name="studio.activeThread.ownerName || studio.activeThread.ownerUsername"
        />
        <ShareSummaryCard
          v-else-if="!studio.activeThread && studio.activeWorkspace?.ownerUserId"
          target-type="workspace"
          :target-id="studio.activeWorkspace.id"
          :owner-user-id="studio.activeWorkspace.ownerUserId"
          :summary="studio.activeWorkspaceSummary"
          :is-owner="false"
          :owner-name="studio.activeWorkspace.ownerName || studio.activeWorkspace.ownerUsername"
        />

        <div v-if="studio.hasEarlierTurns" class="history-older-row">
          <button type="button" class="btn btn-sm btn-outline" :disabled="studio.loadingEarlierTurns" @click="loadEarlier">
            <Loader2 v-if="studio.loadingEarlierTurns" :size="13" class="spin" />
            <ChevronUp v-else :size="13" />
            <span>{{ studio.loadingEarlierTurns ? tr("正在加载…") : tr("加载更早的消息") }}</span>
          </button>
        </div>

        <div v-if="!studio.activeTurns.length && studio.loadingThreadId && studio.loadingThreadId === studio.activeThreadId" class="thread-state-stage">
          <div class="thread-state-card">
            <Loader2 :size="16" class="spin state-ic" />
            <span>{{ tr("正在加载会话记录…") }}</span>
          </div>
        </div>

        <div v-else-if="!studio.activeTurns.length && studio.threadLoadError" class="thread-state-stage">
          <div class="thread-state-card is-error">
            <AlertCircle :size="16" class="state-err-ic" />
            <span class="state-err-msg">{{ studio.threadLoadError }}</span>
            <button type="button" class="btn btn-sm btn-outline" @click="retryLoadThread">
              <RotateCw :size="12" />
              <span>{{ tr("重新加载") }}</span>
            </button>
          </div>
        </div>

        <div v-else-if="!studio.activeTurns.length && !studio.hasEarlierTurns" class="welcome-stage">
          <!-- Original im 小明 Frosted Glass Welcome Card -->
          <div class="agent-welcome">
            <div class="agent-welcome-icon">
              <AgentIcon
                v-if="currentAgent"
                :backend="currentAgent.backend || currentAgent.id"
                :name="currentAgent.name"
                :size="24"
              />
            </div>
            <div class="agent-welcome-info">
              <div class="agent-welcome-name">{{ currentAgent?.name || studio.activeWorkspace?.name || 'im 小明' }}</div>
              <div class="agent-welcome-specialty"> {{ tr("工作区：") }}{{ studio.activeWorkspace?.name || tr("默认工作区") }} {{ tr("· 划选任意回复可一键开启「白板讲解」") }} </div>
              <div class="agent-welcome-tags">
                <span v-if="currentAgent?.backend" class="agent-welcome-tag agent-welcome-backend">{{ currentAgent.backend }}</span>
                <span v-if="studio.activeThread?.model || currentAgent?.defaultModel" class="agent-welcome-tag agent-welcome-model mono">
                  {{ studio.activeThread?.model || currentAgent?.defaultModel }}
                </span>
              </div>
            </div>
          </div>

          <div class="starter-row">
            <button
              v-for="s in starters"
              :key="s.title"
              type="button"
              class="starter-chip"
              @click="runStarter(s)"
            >
              <component :is="s.icon" :size="13" class="starter-ic" />
              <span>{{ s.title }}</span>
              <ArrowUpRight :size="12" class="starter-arr" />
            </button>
          </div>
        </div>

        <div v-else class="turn-stack">
          <EventTurn
            v-for="(turn, idx) in studio.activeTurns"
            :key="turn.id"
            v-memo="[turn, idx === studio.activeTurns.length - 1, turnAskMeta[idx]?.priorAskToolIds, turnAskMeta[idx]?.askAnswered]"
            :turn="turn"
            :is-last="idx === studio.activeTurns.length - 1"
            :prior-ask-tool-ids="turnAskMeta[idx]?.priorAskToolIds"
            :ask-answered="turnAskMeta[idx]?.askAnswered"
          />
        </div>
      </div>
    </div>

    <ThreadGuide
      :key="studio.activeThreadId"
      :plan-turn="runningPlan"
      :turns="studio.activeTurns"
      :viewport="scrollEl"
      :browsing="canScroll && (!!scrollIntent || !atBottom)"
      :preview="!!scrollIntent"
      :earlier="studio.hasEarlierTurns"
      :loading="studio.loadingEarlierTurns"
      @jump="scrollToTurn"
      @earlier="loadEarlier"
    />

    <ThreadScrollControls
      :can-scroll="canScroll"
      :at-top="atTop"
      :at-bottom="atBottom"
      :scroll-intent="scrollIntent"
      :is-streaming="isStreaming"
      :has-unread-below="hasUnreadBelow"
      :is-mobile="studio.isMobile"
      mobile-bottom-offset="calc(102px + var(--safe-bottom))"
      @top="scrollToTop"
      @bottom="scrollToBottom"
      @hover-change="setControlHovered"
    />

    <SharedReadonlyBar v-if="studio.isActiveThreadReadOnly" ref="composer" />
    <ComposerBar v-else ref="composer" />
  </section>
</template>

<style scoped>
.focus-stage {
  flex: 1;
  min-width: 0;
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100%;
  background: transparent;
}
.err-banner {
  position: absolute;
  top: calc(var(--topbar-height) + var(--safe-top));
  left: 0;
  right: 0;
  z-index: 18;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 7px 14px;
  background: var(--danger-soft);
  backdrop-filter: var(--glass-blur-md);
  -webkit-backdrop-filter: var(--glass-blur-md);
  color: var(--danger);
  font-size: 12.5px;
  border-bottom: 1px solid color-mix(in srgb, var(--danger) 24%, transparent);
}
.err-text { flex: 1; }
/* Razor-sharp top bezel feather (no full-width backdrop-filter veil so TopBar glass
   islands refract sharp underlying messages directly without pre-blur fog) */
.stage-glass-top {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  height: calc(var(--topbar-height) + var(--safe-top));
  z-index: 14;
  pointer-events: none;
  overflow: hidden;
}
.stage-glass-top .veil-tint {
  position: absolute;
  inset: 0;
  display: block;
  background: var(--glass-edge-top-tint);
  -webkit-mask-image: linear-gradient(to bottom, #000 0%, rgba(0, 0, 0, 0.42) 38%, transparent 78%);
  mask-image: linear-gradient(to bottom, #000 0%, rgba(0, 0, 0, 0.42) 38%, transparent 78%);
}

/* The floating controls share the full-height scroll viewport. */
.timeline-scroll {
  flex: 1;
  height: 100%;
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  overscroll-behavior: contain;
  contain: layout style paint;
  will-change: scroll-position;
  padding: calc(var(--topbar-height) + var(--safe-top) + 18px) 22px calc(136px + var(--safe-bottom));
  /* Let the background show through the glass without text under the title or editor. */
  --header-edge: calc(var(--topbar-height) + var(--safe-top));
  --field-edge: calc(100% - var(--composer-height, 70px));
  mask-image: linear-gradient(to bottom,
    transparent calc(var(--header-edge) - 8px),
    #000 calc(var(--header-edge) + 12px),
    #000 calc(var(--field-edge) - 14px),
    transparent calc(var(--field-edge) + 6px)
  );
}
.timeline-scroll.with-plan {
  --header-edge: calc(var(--topbar-height) + var(--safe-top) + 44px);
  padding-top: calc(var(--header-edge) + 14px);
}
.timeline-inner {
  width: 100%;
  max-width: var(--chat-content-max-width, 900px);
  margin: 0 auto;
  transition: max-width 220ms var(--ease-out);
}
.history-older-row {
  display: flex;
  justify-content: center;
  padding: 0 0 18px;
}
.history-older-row .btn {
  min-height: 44px;
}
/* Keep the last reply scrollable above a tall editor or its preview. */
.timeline-inner::after {
  content: '';
  display: block;
  height: max(0px, var(--composer-height, 0px) - 112px - var(--safe-bottom));
}
.turn-stack {
  display: flex;
  flex-direction: column;
  gap: 18px;
}

/* Original im 小明 .agent-welcome Frosted Glass Card */
.thread-state-stage {
  padding: 108px 12px 28px;
  display: flex;
  justify-content: center;
}
.thread-state-card {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  padding: 12px 18px;
  border-radius: var(--radius-pill);
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
  backdrop-filter: var(--glass-blur-md);
  -webkit-backdrop-filter: var(--glass-blur-md);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  font-size: 13px;
}
.thread-state-card.is-error {
  border-radius: 16px;
  gap: 12px;
}
.state-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.state-err-ic {
  color: var(--danger);
  flex-shrink: 0;
}
.state-err-msg {
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to { transform: rotate(360deg); }
}

.welcome-stage {
  padding: 84px 12px 28px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 22px;
}
.agent-welcome {
  display: flex;
  align-items: center;
  gap: 14px;
  padding: 16px 20px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  border-radius: 18px;
  box-shadow: var(--glass-frosted-card-shadow);
  backdrop-filter: var(--glass-blur-lg);
  -webkit-backdrop-filter: var(--glass-blur-lg);
  max-width: 440px;
  width: 100%;
  text-align: left;
}
.agent-welcome-icon {
  flex-shrink: 0;
  width: 44px;
  height: 44px;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--glass-pill-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-pill-shadow);
  border-radius: 13px;
}
.agent-welcome-info {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}
.agent-welcome-name {
  font-size: 16px;
  font-weight: 600;
  letter-spacing: -0.015em;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  text-shadow: var(--vibrancy-text-etch);
}
.agent-welcome-specialty {
  font-size: 12px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  line-height: 1.45;
}
.agent-welcome-tags {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  margin-top: 3px;
}
.agent-welcome-tag {
  font-size: 10.5px;
  padding: 1.5px 7px;
  border-radius: 6px;
  font-weight: 500;
}
.agent-welcome-backend {
  background: color-mix(in srgb, var(--accent-color) 13%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent-color) 26%, transparent);
  box-shadow: inset 0 1px 0 var(--glass-light-diffuse);
  color: var(--accent-color);
}
.agent-welcome-model {
  background: var(--glass-inline-chip-sheen), var(--glass-inline-code-bg);
  background-clip: padding-box;
  border: 1px solid var(--glass-inline-code-border);
  border-top-color: var(--glass-inline-chip-rim-top);
  border-bottom-color: var(--glass-inline-chip-rim-bottom);
  box-shadow: var(--glass-inline-chip-shadow);
  color: var(--vibrancy-text-secondary, var(--ink-muted));
  max-width: 190px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.starter-row {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  gap: 8px;
  max-width: 580px;
}
.starter-chip {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  height: 34px;
  padding: 0 14px;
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
  font-size: 12.5px;
  font-weight: 500;
  transition:
    border-color 150ms var(--ease-out),
    color 150ms var(--ease-out),
    box-shadow 150ms var(--ease-out),
    transform 130ms var(--ease-out);
}
.starter-chip:hover {
  border-color: color-mix(in srgb, var(--accent-color) 40%, var(--glass-rim-border-side));
  box-shadow: var(--glass-command-shadow-hover);
  color: var(--accent-color);
  transform: translateY(-1px);
}
.starter-ic {
  color: var(--accent-color);
  opacity: 0.85;
  flex-shrink: 0;
}
.starter-arr {
  color: var(--accent-color);
  opacity: 0;
  margin-left: -2px;
  transition: opacity 140ms var(--ease-out);
}
.starter-chip:hover .starter-arr {
  opacity: 0.9;
}

@media (max-width: 768px) {
  .stage-glass-top {
    height: calc(var(--topbar-height) + var(--safe-top));
  }
  .timeline-scroll {
    padding: calc(var(--topbar-height) + var(--safe-top) + 10px) 12px calc(104px + var(--safe-bottom));
  }
  .turn-stack {
    gap: 14px;
  }
  .welcome-stage {
    padding: 24px 2px 16px;
    gap: 16px;
  }
  .agent-welcome {
    padding: 14px 15px;
    gap: 12px;
    border-radius: 16px;
  }
  .agent-welcome-icon {
    width: 38px;
    height: 38px;
    border-radius: 11px;
  }
  .agent-welcome-name {
    font-size: 15px;
  }
  .starter-row {
    width: 100%;
    max-width: 440px;
    gap: 7px;
  }
  .starter-chip {
    height: auto;
    min-height: 36px;
    padding: 7px 12px;
    text-align: left;
  }
}

@media (hover: none) {
  .starter-chip:hover {
    transform: none;
  }
  .starter-arr {
    opacity: 0.5;
  }
}
</style>
