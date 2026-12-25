<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  ArrowUp,
  BookmarkPlus,
  Check,
  Copy,
  EyeOff,
  Loader2,
  Maximize2,
  Minus,
  RotateCcw,
  Square,
  X,
} from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import { renderStreamingMarkdownBlocks } from '@/kernel/markdown'
import { useBtwStore } from '@/stores/btwStore'
import { useScratchStore } from '@/stores/scratchStore'
import { useStudioStore } from '@/stores/studio'
import { isImeComposingEvent } from '@/utils/imeGuard'
import { registerNativeOverlayCloser } from '@/utils/nativeBridge'

const btw = useBtwStore()
const studio = useStudioStore()
const scratch = useScratchStore()

const inputEl = ref<HTMLTextAreaElement | null>(null)
const listEl = ref<HTMLElement | null>(null)
const copiedId = ref('')
let copiedTimer: ReturnType<typeof setTimeout> | null = null
let unregisterOverlay: (() => void) | null = null

const contextLabel = computed(
  () => studio.activeThread?.title || studio.activeWorkspace?.name || tr('当前工作区'),
)

const activeAgentId = computed({
  get: () => btw.selectedAgentId || btw.effectiveAgent?.id || '',
  set: (val: string) => {
    btw.selectedAgentId = val
  },
})

watch(
  () => [btw.isOpen, btw.minimized],
  ([open, minimized]) => {
    if (open && !minimized) {
      void nextTick(() => inputEl.value?.focus({ preventScroll: true }))
    }
  },
)

watch(
  () => btw.messages.length > 0 ? btw.messages[btw.messages.length - 1].content.length : 0,
  () => {
    void nextTick(() => {
      if (listEl.value) {
        listEl.value.scrollTop = listEl.value.scrollHeight
      }
    })
  },
)

function onKeydown(e: KeyboardEvent) {
  if (isImeComposingEvent(e)) return
  if (e.key === 'Escape') {
    e.stopPropagation()
    btw.close()
    return
  }
  if (e.key === 'Enter' && !e.shiftKey) {
    e.preventDefault()
    void btw.ask()
  }
}

async function copyMessage(id: string, text: string) {
  if (!text) return
  try {
    await navigator.clipboard.writeText(text)
    copiedId.value = id
    if (copiedTimer) clearTimeout(copiedTimer)
    copiedTimer = setTimeout(() => {
      if (copiedId.value === id) copiedId.value = ''
    }, 1400)
  } catch {
    // Clipboard unavailable in restricted WebView.
  }
}

async function saveToScratch(text: string) {
  if (!text.trim()) return
  await scratch.addScratch({
    title: tr('私密旁路 · {0}', [contextLabel.value.slice(0, 24)]),
    content: text.trim(),
    sourceKind: 'thread',
    sourceRef: studio.activeThreadId || undefined,
  })
}

function renderBlocks(content: string, isLast: boolean) {
  return renderStreamingMarkdownBlocks(content, false, !(isLast && btw.streaming))
}

onMounted(() => {
  unregisterOverlay = registerNativeOverlayCloser(() => {
    if (!btw.isOpen) return false
    btw.close()
    return true
  })
})

onBeforeUnmount(() => {
  if (copiedTimer) clearTimeout(copiedTimer)
  unregisterOverlay?.()
  unregisterOverlay = null
})
</script>

<template>
  <Transition name="btw-pop">
    <button
      v-if="btw.isOpen && btw.minimized"
      type="button"
      class="btw-mini-pill"
      :aria-label="tr('展开私密旁路')"
      @click="btw.minimized = false"
    >
      <EyeOff :size="13.5" class="btw-ic" />
      <span>{{ tr('私密旁路') }}</span>
      <span class="mono btw-tag">/btw</span>
      <span v-if="btw.streaming" class="status-dot running" />
      <Maximize2 :size="12" class="btw-expand-ic" />
    </button>

    <aside
      v-else-if="btw.isOpen"
      class="btw-card"
      role="region"
      :aria-label="tr('私密旁路')"
      @keydown.esc.stop="btw.close()"
    >
      <header class="btw-head">
        <div class="btw-head-left">
          <EyeOff :size="14" class="btw-ic" />
          <span class="btw-title">{{ tr('私密旁路') }}</span>
          <span class="mono btw-tag">/btw</span>
        </div>

        <div class="btw-head-ops">
          <label v-if="btw.callableAgents.length > 1" class="btw-agent-select-wrap">
            <AgentIcon
              v-if="btw.effectiveAgent"
              :backend="btw.effectiveAgent.backend || btw.effectiveAgent.id"
              :name="btw.effectiveAgent.name"
              :size="13"
            />
            <select
              v-model="activeAgentId"
              class="btw-agent-select"
              :aria-label="tr('选择代理')"
              :disabled="btw.streaming"
            >
              <option v-for="ag in btw.callableAgents" :key="ag.id" :value="ag.id">
                {{ ag.name }}
              </option>
            </select>
          </label>
          <span v-else-if="btw.effectiveAgent" class="btw-agent-pill">
            <AgentIcon
              :backend="btw.effectiveAgent.backend || btw.effectiveAgent.id"
              :name="btw.effectiveAgent.name"
              :size="12.5"
            />
            <span>{{ btw.effectiveAgent.name }}</span>
          </span>

          <button
            v-if="btw.messages.length > 0"
            type="button"
            class="btw-op-btn"
            :title="tr('清空')"
            :aria-label="tr('清空')"
            @click="btw.clear()"
          >
            <RotateCcw :size="12.5" />
          </button>
          <button
            type="button"
            class="btw-op-btn"
            :title="tr('最小化')"
            :aria-label="tr('最小化')"
            @click="btw.minimized = true"
          >
            <Minus :size="13" />
          </button>
          <button
            type="button"
            class="btw-op-btn"
            :title="tr('关闭')"
            :aria-label="tr('关闭')"
            @click="btw.close()"
          >
            <X :size="13.5" />
          </button>
        </div>
      </header>

      <div class="btw-sub-bar">
        <span class="btw-privacy-pill">{{ tr('仅自己可见 · 不写入对话') }}</span>
        <span class="btw-ctx" :title="contextLabel">{{ tr('参考上下文：{0}', [contextLabel]) }}</span>
      </div>

      <div ref="listEl" class="btw-body">
        <div v-if="!btw.messages.length" class="btw-empty">
          {{ tr('在这里随时悄悄问 AI 一个问题，不会打扰他人，也不会污染当前主对话上下文。') }}
        </div>

        <div
          v-for="(m, idx) in btw.messages"
          :key="m.id"
          class="btw-msg"
          :class="[m.role, { err: m.error }]"
        >
          <div v-if="m.role === 'user'" class="btw-user-bubble">{{ m.content }}</div>
          <div v-else class="btw-ai-card">
            <div v-if="m.content" class="btw-prose">
              <div
                v-for="(html, bIdx) in renderBlocks(m.content, idx === btw.messages.length - 1)"
                :key="bIdx"
                class="prose"
                v-html="html"
              />
            </div>
            <div v-else-if="btw.streaming && idx === btw.messages.length - 1" class="btw-thinking">
              <Loader2 :size="12.5" class="spin" />
              <span>{{ tr('正在思考…') }}</span>
            </div>

            <div
              v-if="m.content && !m.error && !(btw.streaming && idx === btw.messages.length - 1)"
              class="btw-msg-ops"
            >
              <button
                type="button"
                class="btw-mini-act"
                :title="tr('复制')"
                @click="copyMessage(m.id, m.content)"
              >
                <Check v-if="copiedId === m.id" :size="11.5" />
                <Copy v-else :size="11.5" />
              </button>
              <button
                type="button"
                class="btw-mini-act"
                :title="tr('存入随记')"
                @click="saveToScratch(m.content)"
              >
                <BookmarkPlus :size="11.5" />
              </button>
              <span v-if="m.durationMs" class="btw-dur mono">{{ (m.durationMs / 1000).toFixed(1) }}s</span>
            </div>
          </div>
        </div>
      </div>

      <div class="btw-foot">
        <textarea
          ref="inputEl"
          v-model="btw.draft"
          rows="1"
          class="btw-input"
          :placeholder="tr('仅问你自己关心的问题，不发给家人也不污染主对话…')"
          :disabled="btw.streaming"
          @keydown="onKeydown"
        />
        <button
          v-if="btw.streaming"
          type="button"
          class="btw-stop-btn"
          :title="tr('停止')"
          :aria-label="tr('停止')"
          @click="btw.cancel()"
        >
          <Square :size="10" fill="currentColor" />
        </button>
        <button
          v-else
          type="button"
          class="btw-send-btn"
          :disabled="!btw.draft.trim() || !btw.effectiveAgent"
          :title="tr('发送')"
          :aria-label="tr('发送')"
          @click="btw.ask()"
        >
          <ArrowUp :size="14" :stroke-width="2.3" />
        </button>
      </div>
    </aside>
  </Transition>
</template>

<style scoped>
.btw-mini-pill {
  position: fixed;
  right: 22px;
  bottom: calc(var(--safe-bottom) + 92px);
  z-index: 75;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 36px;
  padding: 0 13px;
  border-radius: var(--radius-pill);
  background: var(--glass-popover-frosted-bg);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-shadow-md);
  backdrop-filter: var(--glass-blur-popover);
  -webkit-backdrop-filter: var(--glass-blur-popover);
  font-size: 12.5px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.btw-expand-ic {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.btw-card {
  position: fixed;
  right: 22px;
  bottom: calc(var(--safe-bottom) + 92px);
  z-index: 75;
  width: min(440px, calc(100vw - 32px));
  max-height: min(520px, 64dvh);
  display: flex;
  flex-direction: column;
  border-radius: 20px;
  background: var(--glass-popover-frosted-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-shadow-lg);
  backdrop-filter: var(--glass-blur-popover);
  -webkit-backdrop-filter: var(--glass-blur-popover);
  overflow: hidden;
}
.btw-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 10px 11px 7px 14px;
  border-bottom: 1px solid color-mix(in srgb, var(--glass-border) 62%, transparent);
  flex-shrink: 0;
}
.btw-head-left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.btw-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.btw-title {
  font-size: 13px;
  font-weight: 620;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.btw-tag {
  font-size: 10.5px;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 6px;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
}
.btw-head-ops {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  flex-shrink: 0;
}
.btw-agent-select-wrap,
.btw-agent-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 7px;
  border-radius: 8px;
  background: color-mix(in srgb, var(--glass-tint) 32%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 72%, transparent);
  font-size: 11px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.btw-agent-select {
  border: none;
  background: transparent;
  outline: none;
  font-size: 11px;
  max-width: 104px;
  color: inherit;
  cursor: pointer;
}
.btw-op-btn {
  width: 24px;
  height: 24px;
  border-radius: 7px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.btw-op-btn:hover {
  background: var(--bg-hover);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.btw-sub-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 14px;
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  border-bottom: 1px solid color-mix(in srgb, var(--glass-border) 48%, transparent);
  flex-shrink: 0;
}
.btw-privacy-pill {
  font-weight: 560;
  color: var(--accent-color);
  white-space: nowrap;
  flex-shrink: 0;
}
.btw-ctx {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.btw-body {
  flex: 1;
  min-height: 110px;
  overflow-y: auto;
  padding: 10px 12px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.btw-empty {
  padding: 16px 8px;
  font-size: 12.5px;
  line-height: 1.55;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  text-align: center;
}
.btw-msg.user {
  display: flex;
  justify-content: flex-end;
}
.btw-user-bubble {
  max-width: 86%;
  padding: 7px 12px;
  border-radius: 15px 15px 6px 15px;
  background: color-mix(in srgb, var(--accent-color) 13%, var(--glass-bg-elevated));
  border: 1px solid color-mix(in srgb, var(--accent-color) 22%, var(--glass-border));
  font-size: 13px;
  line-height: 1.5;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  white-space: pre-wrap;
  word-break: break-word;
}
.btw-ai-card {
  padding: 9px 12px;
  border-radius: 6px 15px 15px 15px;
  background: color-mix(in srgb, var(--glass-tint) 24%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 62%, transparent);
  font-size: 13px;
}
.btw-msg.err .btw-ai-card {
  border-color: color-mix(in srgb, var(--danger) 36%, transparent);
  background: var(--danger-soft);
  color: var(--danger);
}
.btw-prose :deep(.prose) {
  font-size: 13px;
  line-height: 1.58;
}
.btw-thinking {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.btw-msg-ops {
  display: flex;
  align-items: center;
  gap: 4px;
  margin-top: 6px;
}
.btw-mini-act {
  width: 22px;
  height: 22px;
  border-radius: 6px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.btw-mini-act:hover {
  background: var(--bg-hover);
  color: var(--accent-color);
}
.btw-dur {
  margin-left: auto;
  font-size: 10.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.btw-foot {
  display: flex;
  align-items: flex-end;
  gap: 8px;
  padding: 8px 10px 10px 12px;
  border-top: 1px solid color-mix(in srgb, var(--glass-border) 62%, transparent);
  flex-shrink: 0;
}
.btw-input {
  flex: 1;
  min-width: 0;
  max-height: 96px;
  border: 1px solid var(--glass-border-strong);
  border-radius: 12px;
  background: var(--glass-bg-subtle);
  padding: 7px 10px;
  font-size: 13px;
  line-height: 1.45;
  resize: none;
  outline: none;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.btw-input:focus {
  border-color: color-mix(in srgb, var(--accent-color) 58%, var(--glass-border-strong));
}
.btw-send-btn,
.btw-stop-btn {
  width: 32px;
  height: 32px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}
.btw-send-btn {
  background: var(--accent-solid);
  color: #ffffff;
}
.btw-send-btn:disabled {
  opacity: 0.4;
}
.btw-stop-btn {
  background: var(--danger-soft);
  color: var(--danger);
  border: 1px solid color-mix(in srgb, var(--danger) 30%, transparent);
}
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to { transform: rotate(360deg); }
}

.btw-pop-enter-active,
.btw-pop-leave-active {
  transition: opacity 160ms var(--ease-out), transform 180ms var(--ease-liquid);
}
.btw-pop-enter-from,
.btw-pop-leave-to {
  opacity: 0;
  transform: translateY(10px) scale(0.98);
}

@media (max-width: 768px) {
  .btw-card {
    left: 10px;
    right: 10px;
    width: auto;
    bottom: calc(var(--safe-bottom) + 74px);
    max-height: 62dvh;
  }
  .btw-mini-pill {
    right: 12px;
    bottom: calc(var(--safe-bottom) + 74px);
  }
  .btw-input {
    font-size: 16px;
  }
}
</style>
