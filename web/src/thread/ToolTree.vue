<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, markRaw, ref } from 'vue'
import { AlertCircle, CheckCircle2, ChevronRight, Loader2, Wrench } from 'lucide-vue-next'
import { apiGet } from '@/kernel/protocol'
import type { ToolView } from '@/kernel/types'

const props = defineProps<{
  tools: ToolView[]
  threadId?: string
  turnId?: string
}>()
const chainOpen = ref(false)
const expanded = ref<Record<string, boolean>>({})
const loadingDetail = ref<Record<string, boolean>>({})
const detailError = ref<Record<string, string>>({})
const loadedTitle = ref<Record<string, string>>({})

const runningTool = computed(() =>
  [...(props.tools || [])].reverse().find((t) => t.status !== 'completed' && t.status !== 'failed' && t.status !== 'error') || null,
)

const failedCount = computed(() =>
  (props.tools || []).filter((t) => t.status === 'failed' || t.status === 'error').length,
)

const completedCount = computed(() =>
  (props.tools || []).filter((t) => t.status === 'completed').length,
)

const focusTool = computed(() => runningTool.value || props.tools?.[props.tools.length - 1] || null)

function oneLine(raw?: string): string {
  return (raw || '').replace(/\s+/g, ' ').trim()
}

const summaryCountLabel = computed(() => {
  const total = props.tools?.length || 0
  if (runningTool.value) {
    return total > 1 ? tr("执行中 {0}/{1}", [completedCount.value, total]) : tr("执行工具")
  }
  return tr("工具调用 ({0})", [total])
})

const focusTitle = computed(() => {
  const t = focusTool.value
  return t ? oneLine(t.title || t.toolCallId) : ''
})

function markRawSafe<T>(val: T): T {
  if (val !== null && typeof val === 'object') {
    return markRaw(val as object) as T
  }
  return val
}

function needsDetailFetch(t: ToolView): boolean {
  return Boolean(t.hasDetails && t.rawInput === undefined && t.rawOutput === undefined && !loadedTitle.value[t.toolCallId])
}

async function fetchToolDetail(t: ToolView) {
  const id = t.toolCallId
  if (!id || (!props.turnId && !props.threadId) || loadingDetail.value[id]) return
  loadingDetail.value[id] = true
  detailError.value[id] = ''
  try {
    const params = new URLSearchParams({ toolCallId: id })
    if (props.threadId) params.set('threadId', props.threadId)
    if (props.turnId) params.set('turnId', props.turnId)
    const res = await apiGet<{ tool?: ToolView }>(`/api/query/thread/tool?${params.toString()}`)
    const full = res.tool
    if (full) {
      if (full.title) {
        loadedTitle.value[id] = full.title
        if (full.title.length > t.title.length) {
          t.title = full.title
        }
      }
      if (full.rawInput !== undefined) t.rawInput = markRawSafe(full.rawInput)
      if (full.rawOutput !== undefined) t.rawOutput = markRawSafe(full.rawOutput)
      t.hasDetails = false
    }
  } catch (e: unknown) {
    detailError.value[id] = (e instanceof Error && e.message) || tr("加载工具详情失败")
  } finally {
    loadingDetail.value[id] = false
  }
}

function toggleItem(t: ToolView) {
  const id = t.toolCallId
  const next = !expanded.value[id]
  expanded.value[id] = next
  if (next && needsDetailFetch(t)) {
    void fetchToolDetail(t)
  }
}

function pretty(val: unknown): string {
  if (typeof val === 'string') return val
  try {
    return JSON.stringify(val, null, 2)
  } catch {
    return String(val)
  }
}
</script>

<template>
  <div v-if="tools?.length" class="tool-chain">
    <!-- Single-line frosted glass command capsule (preserves compact 1-line constraint) -->
    <button
      type="button"
      class="chain-bar"
      :class="{ open: chainOpen }"
      :title="focusTitle"
      @click="chainOpen = !chainOpen"
    >
      <ChevronRight :size="12" class="chev" :class="{ open: chainOpen }" />
      <Wrench :size="11.5" class="tool-lead-ic" />
      <span class="chain-label">{{ summaryCountLabel }}</span>
      <span v-if="focusTitle" class="chain-sep">·</span>
      <span v-if="focusTitle" class="chain-preview mono">{{ focusTitle }}</span>
      <Loader2 v-if="runningTool" :size="12" class="ic-run spin status-end" />
      <AlertCircle v-else-if="failedCount > 0" :size="12" class="ic-err status-end" />
      <CheckCircle2 v-else :size="12" class="ic-ok status-end" />
    </button>

    <div v-if="chainOpen" class="chain-body">
      <div v-for="t in tools" :key="t.toolCallId" class="tool-item">
        <button
          type="button"
          class="tool-row"
          :title="oneLine(t.title || t.toolCallId)"
          @click="toggleItem(t)"
        >
          <ChevronRight :size="11" class="chev" :class="{ open: expanded[t.toolCallId] }" />
          <CheckCircle2 v-if="t.status === 'completed'" :size="11.5" class="ic-ok" />
          <AlertCircle v-else-if="t.status === 'failed' || t.status === 'error'" :size="11.5" class="ic-err" />
          <Loader2 v-else :size="11.5" class="ic-run spin" />
          <span class="tool-title mono">{{ oneLine(t.title || t.toolCallId) }}</span>
          <span v-if="t.kind" class="tool-kind mono">{{ t.kind }}</span>
        </button>

        <div v-if="expanded[t.toolCallId]" class="tool-detail">
          <div v-if="loadingDetail[t.toolCallId]" class="io-state">
            <Loader2 :size="12" class="ic-run spin" />
            <span>{{ tr("正在加载工具详情…") }}</span>
          </div>
          <div v-else-if="detailError[t.toolCallId]" class="io-state is-err">
            <span>{{ detailError[t.toolCallId] }}</span>
            <button type="button" class="io-retry" @click="fetchToolDetail(t)">{{ tr("重试") }}</button>
          </div>
          <template v-else>
            <div v-if="t.rawInput !== undefined" class="io-block">
              <div class="io-label">{{ tr("输入") }}</div>
              <pre class="mono">{{ pretty(t.rawInput) }}</pre>
            </div>
            <div v-if="t.rawOutput !== undefined" class="io-block">
              <div class="io-label">{{ tr("输出") }}</div>
              <pre class="mono">{{ pretty(t.rawOutput) }}</pre>
            </div>
            <div v-if="t.rawInput === undefined && t.rawOutput === undefined && (loadedTitle[t.toolCallId] || t.title)" class="io-block">
              <div class="io-label">{{ tr("详情") }}</div>
              <pre class="mono">{{ loadedTitle[t.toolCallId] || t.title }}</pre>
            </div>
          </template>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.tool-chain {
  margin-bottom: 9px;
  max-width: 100%;
  min-width: 0;
}

/* Original im 小明 .chat-tool-call frosted command capsule in strict 1-line layout */
.chain-bar {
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
.chain-bar.open {
  border-radius: var(--radius-sm) var(--radius-sm) 0 0;
}
.chain-bar:hover {
  background: color-mix(in srgb, var(--ink-muted) 9%, transparent);
  border-color: color-mix(in srgb, var(--glass-border) 82%, transparent);
}

.tool-lead-ic {
  color: color-mix(in srgb, var(--accent-color) 85%, transparent);
  flex-shrink: 0;
}
.chain-label {
  flex-shrink: 0;
  font-weight: 600;
  font-size: 11.5px;
  color: var(--accent-color);
}
.chain-sep {
  flex-shrink: 0;
  color: var(--glass-border-strong);
}
.chain-preview {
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
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to { transform: rotate(360deg); }
}

.chain-body {
  padding: 5px 7px;
  border-left: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  border-right: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  border-bottom: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  border-radius: 0 0 var(--radius-sm) var(--radius-sm);
  background: color-mix(in srgb, var(--ink-muted) 3.5%, transparent);
  box-shadow: none;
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
  height: 26px;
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
  margin: 4px 0 6px 18px;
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

@media (max-width: 768px) {
  .chain-bar {
    height: 32px;
  }
  .tool-row {
    height: 32px;
  }
  .tool-detail {
    margin-left: 6px;
    padding: 7px 8px;
  }
}
</style>
