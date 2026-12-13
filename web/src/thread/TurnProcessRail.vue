<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, markRaw, ref } from 'vue'
import {
  AlertCircle,
  CheckCircle2,
  ChevronRight,
  Layers,
  Loader2,
  ShieldCheck,
  ShieldOff,
  Sparkles,
} from 'lucide-vue-next'
import { hasMathDelimiters, katexVersion, renderMarkdown, renderMathText } from '@/kernel/markdown'
import { apiGet } from '@/kernel/protocol'
import type { ProcessRailItem } from '@/kernel/turnLayout'
import type { ToolView, TurnView } from '@/kernel/types'

const props = defineProps<{
  turn: TurnView
  items: ProcessRailItem[]
  streaming?: boolean
  hasDeliverable?: boolean
  hasAskCards?: boolean
  narrationCount: number
  toolCount: number
  thoughtCount: number
}>()

const userToggled = ref(false)
const manualOpen = ref(false)

const isOpen = computed(() => {
  if (userToggled.value) return manualOpen.value
  return Boolean(props.streaming || (!props.hasDeliverable && !props.hasAskCards))
})

function toggleRail() {
  const next = !isOpen.value
  userToggled.value = true
  manualOpen.value = next
}

// Per-tool detail expansion & lazy fetch (mirrors ToolTree.vue)
const expandedTools = ref<Record<string, boolean>>({})
const loadingToolDetail = ref<Record<string, boolean>>({})
const toolDetailError = ref<Record<string, string>>({})
const loadedToolTitle = ref<Record<string, string>>({})

// Per-thought expansion & lazy fetch
const expandedThoughts = ref<Record<number, boolean>>({})
const loadingThinking = ref(false)
const thinkingError = ref('')

const allTools = computed(() => {
  const out: ToolView[] = []
  for (const item of props.items) {
    if (item.kind === 'tool_group') {
      out.push(...item.tools)
    }
  }
  return out
})

const runningTool = computed(
  () =>
    [...allTools.value]
      .reverse()
      .find((t) => t.status !== 'completed' && t.status !== 'failed' && t.status !== 'error') || null,
)

const failedToolCount = computed(
  () => allTools.value.filter((t) => t.status === 'failed' || t.status === 'error').length,
)

const completedToolCount = computed(
  () => allTools.value.filter((t) => t.status === 'completed').length,
)

function oneLine(raw?: string): string {
  return (raw || '').replace(/\s+/g, ' ').trim()
}

function stripMarkdownPreview(raw: string): string {
  return raw
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
    .replace(/^[#>*\-\d.)\s]+/gm, '')
    .replace(/\s+/g, ' ')
    .trim()
}

const summaryLabel = computed(() => {
  if (props.streaming) {
    if (runningTool.value && allTools.value.length > 1) {
      return tr('执行中 {0}/{1}', [completedToolCount.value, allTools.value.length])
    }
    return tr('正在执行')
  }
  return tr('执行过程')
})

const summaryMeta = computed(() => {
  if (props.streaming) {
    if (runningTool.value) {
      return oneLine(runningTool.value.title || runningTool.value.toolCallId)
    }
    const lastItem = props.items[props.items.length - 1]
    if (!lastItem) return ''
    if (lastItem.kind === 'narration') return stripMarkdownPreview(lastItem.text)
    if (lastItem.kind === 'thought') return tr('正在推理')
    if (lastItem.kind === 'tool_group') {
      const lastTool = lastItem.tools[lastItem.tools.length - 1]
      return lastTool ? oneLine(lastTool.title || lastTool.toolCallId) : ''
    }
    return ''
  }

  const parts: string[] = []
  if (props.narrationCount > 0) {
    parts.push(tr('{0} 个阶段', [props.narrationCount]))
  }
  if (props.toolCount > 0) {
    parts.push(tr('{0} 次工具调用', [props.toolCount]))
  }
  if (props.thoughtCount > 0 && parts.length < 2) {
    parts.push(tr('含推理'))
  }
  return parts.join(' · ')
})

const barTitle = computed(() =>
  summaryMeta.value ? `${summaryLabel.value} · ${summaryMeta.value}` : summaryLabel.value,
)

function markRawSafe<T>(val: T): T {
  if (val !== null && typeof val === 'object') {
    return markRaw(val as object) as T
  }
  return val
}

function needsDetailFetch(t: ToolView): boolean {
  return Boolean(
    t.hasDetails &&
      t.rawInput === undefined &&
      t.rawOutput === undefined &&
      !loadedToolTitle.value[t.toolCallId],
  )
}

async function fetchToolDetail(t: ToolView) {
  const id = t.toolCallId
  if (!id || (!props.turn.id && !props.turn.threadId) || loadingToolDetail.value[id]) return
  loadingToolDetail.value[id] = true
  toolDetailError.value[id] = ''
  try {
    const params = new URLSearchParams({ toolCallId: id })
    if (props.turn.threadId) params.set('threadId', props.turn.threadId)
    if (props.turn.id) params.set('turnId', props.turn.id)
    const res = await apiGet<{ tool?: ToolView }>(`/api/query/thread/tool?${params.toString()}`)
    const full = res.tool
    if (full) {
      if (full.title) {
        loadedToolTitle.value[id] = full.title
        if (full.title.length > t.title.length) {
          t.title = full.title
        }
      }
      if (full.rawInput !== undefined) t.rawInput = markRawSafe(full.rawInput)
      if (full.rawOutput !== undefined) t.rawOutput = markRawSafe(full.rawOutput)
      t.hasDetails = false
    }
  } catch (e: unknown) {
    toolDetailError.value[id] = (e instanceof Error && e.message) || tr('加载工具详情失败')
  } finally {
    loadingToolDetail.value[id] = false
  }
}

function toggleTool(t: ToolView) {
  const id = t.toolCallId
  const next = !expandedTools.value[id]
  expandedTools.value[id] = next
  if (next && needsDetailFetch(t)) {
    void fetchToolDetail(t)
  }
}

async function loadFullThinking() {
  const t = props.turn
  if (!t || loadingThinking.value) return
  loadingThinking.value = true
  thinkingError.value = ''
  try {
    const params = new URLSearchParams({ turnId: t.id })
    if (t.threadId) params.set('threadId', t.threadId)
    const res = await apiGet<{ thinking?: string; thoughtBlocks?: string[] }>(
      `/api/query/thread/thinking?${params.toString()}`,
    )
    t.thinking = res.thinking || ''
    t.thinkingOmitted = false
    t.hasThinking = Boolean(t.thinking)
    if (t.blocks?.length) {
      let thoughtIdx = 0
      const list = res.thoughtBlocks || []
      for (const b of t.blocks) {
        if (b.kind !== 'thought') continue
        if (thoughtIdx < list.length) {
          b.text = list[thoughtIdx]
        } else if (thoughtIdx === 0 && t.thinking) {
          b.text = t.thinking
        }
        b.omitted = false
        thoughtIdx++
      }
    }
  } catch (e: unknown) {
    thinkingError.value = (e instanceof Error && e.message) || tr('加载推理过程失败')
  } finally {
    loadingThinking.value = false
  }
}

function toggleThought(thoughtIndex: number, omitted: boolean, hasText: boolean) {
  const next = !expandedThoughts.value[thoughtIndex]
  expandedThoughts.value[thoughtIndex] = next
  if (next && omitted && !hasText) {
    void loadFullThinking()
  }
}

function renderNarrationHtml(text: string): string {
  return renderMarkdown(text, false, false)
}

function pretty(val: unknown): string {
  if (typeof val === 'string') return val
  try {
    return JSON.stringify(val, null, 2)
  } catch {
    return String(val)
  }
}

function isStepActive(idx: number): boolean {
  return Boolean(props.streaming && idx === props.items.length - 1)
}
</script>

<template>
  <div v-if="items.length" class="process-rail" :class="{ 'has-deliverable': hasDeliverable }">
    <button
      type="button"
      class="rail-bar"
      :class="{ open: isOpen, running: streaming }"
      :title="barTitle"
      @click="toggleRail"
    >
      <ChevronRight :size="12" class="chev" :class="{ open: isOpen }" />
      <Layers :size="11.5" class="rail-lead-ic" />
      <span class="rail-label">{{ summaryLabel }}</span>
      <span v-if="summaryMeta" class="rail-sep">·</span>
      <span v-if="summaryMeta" class="rail-preview" :class="{ mono: Boolean(streaming && runningTool) }">{{ summaryMeta }}</span>
      <Loader2 v-if="streaming || runningTool" :size="12" class="ic-run spin status-end" />
      <AlertCircle v-else-if="failedToolCount > 0" :size="12" class="ic-err status-end" />
      <CheckCircle2 v-else :size="12" class="ic-ok status-end" />
    </button>

    <div v-if="isOpen" class="rail-body">
      <div class="rail-spine">
        <div
          v-for="(item, idx) in items"
          :key="item.key"
          class="rail-step"
          :class="[`is-${item.kind}`, { 'is-active': isStepActive(idx) }]"
        >
          <!-- Thought step -->
          <template v-if="item.kind === 'thought'">
            <div class="step-thought">
              <button
                type="button"
                class="step-thought-head"
                @click="toggleThought(item.thoughtIndex, item.omitted, Boolean(item.text))"
              >
                <ChevronRight :size="11" class="chev" :class="{ open: expandedThoughts[item.thoughtIndex] }" />
                <Sparkles :size="11.5" class="ic-thought" />
                <span class="thought-title">{{ isStepActive(idx) ? tr('正在推理') : tr('推理过程') }}</span>
                <span v-if="!expandedThoughts[item.thoughtIndex] && item.text" class="thought-snippet">{{ oneLine(item.text) }}</span>
              </button>
              <div v-if="expandedThoughts[item.thoughtIndex]" class="step-thought-body">
                <div v-if="loadingThinking" class="io-state">
                  <Loader2 :size="12" class="ic-run spin" />
                  <span>{{ tr('正在加载推理过程…') }}</span>
                </div>
                <div v-else-if="thinkingError" class="io-state is-err">
                  <span>{{ thinkingError }}</span>
                  <button type="button" class="io-retry" @click="loadFullThinking">{{ tr('重试') }}</button>
                </div>
                <div v-else-if="hasMathDelimiters(item.text)" class="math-text" v-html="renderMathText(item.text)" />
                <template v-else>{{ item.text }}</template>
              </div>
            </div>
          </template>

          <!-- Stage narration step -->
          <template v-else-if="item.kind === 'narration'">
            <div
              v-memo="[item.text, katexVersion]"
              class="prose step-narration"
              v-html="renderNarrationHtml(item.text)"
            />
          </template>

          <!-- Tool call group step -->
          <template v-else-if="item.kind === 'tool_group'">
            <div class="step-tools">
              <div v-for="tool in item.tools" :key="tool.toolCallId" class="tool-item">
                <button
                  type="button"
                  class="tool-row"
                  :title="oneLine(tool.title || tool.toolCallId)"
                  @click="toggleTool(tool)"
                >
                  <ChevronRight :size="11" class="chev" :class="{ open: expandedTools[tool.toolCallId] }" />
                  <CheckCircle2 v-if="tool.status === 'completed'" :size="11.5" class="ic-ok" />
                  <AlertCircle v-else-if="tool.status === 'failed' || tool.status === 'error'" :size="11.5" class="ic-err" />
                  <Loader2 v-else :size="11.5" class="ic-run spin" />
                  <span class="tool-title mono">{{ oneLine(tool.title || tool.toolCallId) }}</span>
                  <span v-if="tool.kind" class="tool-kind mono">{{ tool.kind }}</span>
                </button>

                <div v-if="expandedTools[tool.toolCallId]" class="tool-detail">
                  <div v-if="loadingToolDetail[tool.toolCallId]" class="io-state">
                    <Loader2 :size="12" class="ic-run spin" />
                    <span>{{ tr('正在加载工具详情…') }}</span>
                  </div>
                  <div v-else-if="toolDetailError[tool.toolCallId]" class="io-state is-err">
                    <span>{{ toolDetailError[tool.toolCallId] }}</span>
                    <button type="button" class="io-retry" @click="fetchToolDetail(tool)">{{ tr('重试') }}</button>
                  </div>
                  <template v-else>
                    <div v-if="tool.rawInput !== undefined" class="io-block">
                      <div class="io-label">{{ tr('输入') }}</div>
                      <pre class="mono">{{ pretty(tool.rawInput) }}</pre>
                    </div>
                    <div v-if="tool.rawOutput !== undefined" class="io-block">
                      <div class="io-label">{{ tr('输出') }}</div>
                      <pre class="mono">{{ pretty(tool.rawOutput) }}</pre>
                    </div>
                    <div
                      v-if="tool.rawInput === undefined && tool.rawOutput === undefined && (loadedToolTitle[tool.toolCallId] || tool.title)"
                      class="io-block"
                    >
                      <div class="io-label">{{ tr('详情') }}</div>
                      <pre class="mono">{{ loadedToolTitle[tool.toolCallId] || tool.title }}</pre>
                    </div>
                  </template>
                </div>
              </div>
            </div>
          </template>

          <!-- Resolved permission audit row -->
          <template v-else-if="item.kind === 'permission'">
            <div class="step-perm" :class="item.permission.status">
              <ShieldCheck v-if="item.permission.status === 'approved'" :size="12" class="ic-ok" />
              <ShieldOff v-else :size="12" class="ic-err" />
              <span class="perm-row-title">{{ item.permission.title || tr('PolicyGate 权限审批') }}</span>
              <span class="perm-row-badge" :class="item.permission.status">
                {{ item.permission.status === 'approved' ? tr('已放行') : tr('已拦截') }}
              </span>
            </div>
          </template>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.process-rail {
  margin-bottom: 8px;
  max-width: 100%;
  min-width: 0;
}
.process-rail.has-deliverable {
  margin-bottom: 12px;
}

.rail-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  width: 100%;
  max-width: 100%;
  min-width: 0;
  height: 28px;
  padding: 0 10px 0 9px;
  border-radius: var(--radius-sm);
  background: color-mix(in srgb, var(--ink-muted) 5.5%, transparent);
  background-clip: padding-box;
  border: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  box-shadow: none;
  font-size: 12px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  overflow: hidden;
  transition: background 140ms var(--ease-out), border-color 140ms var(--ease-out);
}
.rail-bar.open {
  border-radius: var(--radius-sm) var(--radius-sm) 0 0;
}
.rail-bar:hover {
  background: color-mix(in srgb, var(--ink-muted) 9%, transparent);
  border-color: color-mix(in srgb, var(--glass-border) 82%, transparent);
}
.rail-lead-ic {
  color: color-mix(in srgb, var(--accent-color) 85%, transparent);
  flex-shrink: 0;
}
.rail-label {
  flex-shrink: 0;
  font-weight: 600;
  font-size: 11.5px;
  color: var(--accent-color);
}
.rail-sep {
  flex-shrink: 0;
  color: var(--glass-border-strong);
}
.rail-preview {
  flex: 1 1 auto;
  min-width: 0;
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  text-align: left;
}
.status-end {
  margin-left: auto;
}
.chev {
  flex-shrink: 0;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: transform 140ms var(--ease-out);
}
.chev.open {
  transform: rotate(90deg);
}
.ic-ok {
  flex-shrink: 0;
  color: var(--success);
}
.ic-run {
  flex-shrink: 0;
  color: var(--accent-color);
}
.ic-err {
  flex-shrink: 0;
  color: var(--danger);
}
.ic-thought {
  flex-shrink: 0;
  color: color-mix(in srgb, var(--thinking-accent) 84%, transparent);
}
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}

.rail-body {
  padding: 9px 11px 10px 10px;
  border-left: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  border-right: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  border-bottom: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  border-radius: 0 0 var(--radius-sm) var(--radius-sm);
  background: color-mix(in srgb, var(--ink-muted) 3.5%, transparent);
  min-width: 0;
}

.rail-spine {
  position: relative;
  margin-left: 5px;
  padding-left: 15px;
  border-left: 1.5px solid color-mix(in srgb, var(--ink-muted) 22%, var(--glass-border));
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}

.rail-step {
  position: relative;
  min-width: 0;
}
.rail-step::before {
  content: '';
  position: absolute;
  left: -19.5px;
  top: 7px;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--glass-assistant-bg, var(--sheet, #fff));
  border: 1.5px solid color-mix(in srgb, var(--ink-muted) 58%, transparent);
}
.rail-step.is-thought::before {
  border-color: color-mix(in srgb, var(--thinking-accent) 72%, transparent);
}
.rail-step.is-tool_group::before {
  border-color: color-mix(in srgb, var(--accent-color) 62%, transparent);
}
.rail-step.is-active::before {
  border-color: var(--accent-color);
  background: var(--accent-color);
}

/* Thought sub-node */
.step-thought {
  background: var(--thinking-bg);
  border: 1px solid color-mix(in srgb, var(--glass-border) 50%, transparent);
  border-left: 2px solid color-mix(in srgb, var(--thinking-accent) 52%, transparent);
  border-radius: var(--radius-xs);
  overflow: hidden;
}
.step-thought-head {
  width: 100%;
  min-width: 0;
  height: 25px;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 0 8px;
  font-size: 11.5px;
  text-align: left;
  white-space: nowrap;
  overflow: hidden;
}
.thought-title {
  flex-shrink: 0;
  font-weight: 600;
  font-size: 11px;
  color: var(--thinking-accent);
}
.thought-snippet {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  font-size: 11px;
}
.step-thought-body {
  padding: 5px 10px 8px;
  border-top: 1px solid color-mix(in srgb, var(--glass-border) 60%, transparent);
  font-size: 12px;
  line-height: 1.62;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: pre-wrap;
  max-height: 240px;
  overflow-y: auto;
}

/* Secondary narration typography — deliberately quieter than the final deliverable */
.step-narration {
  font-size: 12.5px;
  line-height: 1.62;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.step-narration :deep(p) {
  margin: 0.2em 0;
}
.step-narration :deep(p:first-child) {
  margin-top: 0;
}
.step-narration :deep(p:last-child) {
  margin-bottom: 0;
}
.step-narration :deep(h1),
.step-narration :deep(h2),
.step-narration :deep(h3),
.step-narration :deep(h4) {
  font-size: 13px;
  margin: 0.35em 0 0.2em;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.step-narration :deep(ul),
.step-narration :deep(ol) {
  margin: 0.25em 0;
  padding-left: 1.25em;
}
.step-narration :deep(code) {
  font-size: 11.5px;
}

/* Grouped tool rows */
.step-tools {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.tool-item {
  min-width: 0;
}
.tool-row {
  width: 100%;
  min-width: 0;
  height: 25px;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 0 7px;
  border-radius: var(--radius-xs);
  font-size: 12px;
  text-align: left;
  white-space: nowrap;
  overflow: hidden;
  transition: background 120ms var(--ease-out);
}
.tool-row:hover {
  background: color-mix(in srgb, var(--accent-color) 8%, transparent);
}
.tool-title {
  flex: 1 1 auto;
  min-width: 0;
  font-size: 11.5px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.tool-kind {
  flex-shrink: 0;
  font-size: 10px;
  padding: 0.5px 5px;
  border-radius: 4px;
  background: var(--glass-inline-code-bg);
  border: 1px solid var(--glass-inline-code-border);
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.tool-detail {
  margin: 4px 0 6px 16px;
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  border: 1px solid var(--glass-border);
  background: color-mix(in srgb, var(--code-bg) 82%, transparent);
  display: grid;
  gap: 8px;
}
.io-label {
  font-size: 10.5px;
  font-weight: 600;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  margin-bottom: 3px;
}
.io-block pre {
  margin: 0;
  max-height: 220px;
  overflow: auto;
  font-size: 11px;
  line-height: 1.5;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: pre-wrap;
  word-break: break-word;
}
.io-state {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.io-state.is-err {
  color: var(--danger);
}
.io-retry {
  padding: 1px 7px;
  border-radius: 5px;
  border: 1px solid color-mix(in srgb, var(--danger) 30%, transparent);
  color: var(--danger);
  font-size: 11px;
}

/* Resolved permission row */
.step-perm {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 24px;
  padding: 0 7px;
  border-radius: var(--radius-xs);
  font-size: 11.5px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.perm-row-title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.perm-row-badge {
  flex-shrink: 0;
  font-size: 10px;
  font-weight: 600;
  padding: 0.5px 6px;
  border-radius: var(--radius-pill);
  background: color-mix(in srgb, var(--ink-muted) 10%, transparent);
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.perm-row-badge.approved {
  background: var(--success-soft);
  color: var(--success);
}
.perm-row-badge.denied {
  background: var(--danger-soft);
  color: var(--danger);
}

@media (max-width: 768px) {
  .rail-bar {
    height: 32px;
  }
  .tool-row,
  .step-thought-head {
    height: 30px;
  }
  .rail-body {
    padding: 8px 8px 9px;
  }
  .tool-detail {
    margin-left: 6px;
    padding: 7px 8px;
  }
}
</style>
