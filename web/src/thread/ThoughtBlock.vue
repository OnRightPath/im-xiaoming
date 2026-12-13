<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref } from 'vue'
import { ChevronRight, Loader2, Sparkles } from 'lucide-vue-next'
import { hasMathDelimiters, renderMathText } from '@/kernel/markdown'
import { apiGet } from '@/kernel/protocol'
import type { TurnView } from '@/kernel/types'

const props = defineProps<{
  text?: string
  turn?: TurnView
  streaming?: boolean
}>()
const open = ref(false)
const loading = ref(false)
const loadError = ref('')

// Short-circuit on `turn.hasThinking` so collapsed ThoughtBlocks do not subscribe
// to `turn.thinking` mutations on every 60Hz thought_delta chunk.
const hasContent = computed(() =>
  Boolean(props.turn ? (props.turn.hasThinking ?? props.turn.thinkingOmitted ?? props.turn.thinking) : props.text),
)

const rawThinkingText = computed(() => (open.value ? (props.turn ? props.turn.thinking || '' : props.text || '') : ''))
const thinkingHasMath = computed(() => open.value && hasMathDelimiters(rawThinkingText.value))
const renderedThinkingHtml = computed(() =>
  thinkingHasMath.value ? renderMathText(rawThinkingText.value) : '',
)

async function loadFullThinking() {
  const t = props.turn
  if (!t || loading.value) return
  loading.value = true
  loadError.value = ''
  try {
    const params = new URLSearchParams({ turnId: t.id })
    if (t.threadId) params.set('threadId', t.threadId)
    const res = await apiGet<{ thinking?: string; thoughtBlocks?: string[] }>(`/api/query/thread/thinking?${params.toString()}`)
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
    loadError.value = (e instanceof Error && e.message) || tr("加载推理过程失败")
  } finally {
    loading.value = false
  }
}

function toggleOpen() {
  open.value = !open.value
  if (open.value && props.turn?.thinkingOmitted && !props.turn.thinking) {
    void loadFullThinking()
  }
}
</script>

<template>
  <div v-if="hasContent" class="chat-thinking" :class="{ 'thinking-open': open }">
    <button type="button" class="thinking-header" @click="toggleOpen">
      <ChevronRight :size="12" class="chev" :class="{ open }" />
      <Sparkles :size="12" class="thinking-icon" />
      <span class="thinking-label">{{ streaming ? tr("正在推理") : tr("推理过程") }}</span>
    </button>
    <div v-if="open" class="thinking-body">
      <div v-if="loading" class="thinking-state">
        <Loader2 :size="12" class="spin" />
        <span>{{ tr("正在加载推理过程…") }}</span>
      </div>
      <div v-else-if="loadError" class="thinking-state is-err">
        <span>{{ loadError }}</span>
        <button type="button" class="thinking-retry" @click="loadFullThinking">{{ tr("重试") }}</button>
      </div>
      <div v-else-if="thinkingHasMath" class="math-text" v-html="renderedThinkingHtml" />
      <template v-else>{{ rawThinkingText }}</template>
    </div>
  </div>
</template>

<style scoped>
/* Grounded flat callout inside the assistant sheet — no nested drop shadow */
.chat-thinking {
  margin: 0 0 8px;
  background: var(--thinking-bg);
  border: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
  border-left: 2.5px solid color-mix(in srgb, var(--thinking-accent) 55%, transparent);
  border-radius: var(--radius-sm);
  box-shadow: none;
  overflow: hidden;
  transition: background 150ms ease, border-color 150ms ease;
}
.chat-thinking:hover {
  background: color-mix(in srgb, var(--thinking-accent) 8%, transparent);
  border-color: color-mix(in srgb, var(--thinking-accent) 26%, var(--glass-border));
}
.thinking-header {
  width: 100%;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 5px 10px;
  font-size: 12px;
  text-align: left;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.thinking-icon {
  color: color-mix(in srgb, var(--thinking-accent) 84%, transparent);
  flex-shrink: 0;
}
.thinking-label {
  font-weight: 600;
  color: var(--thinking-accent);
  font-size: 11.5px;
  letter-spacing: 0.02em;
}
.chev {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: transform 150ms ease;
  flex-shrink: 0;
}
.chev.open {
  transform: rotate(90deg);
}
.thinking-body {
  padding: 4px 12px 10px;
  border-top: 1px solid var(--glass-border);
  font-size: 12.5px;
  line-height: 1.68;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: pre-wrap;
  max-height: 300px;
  overflow-y: auto;
}
.thinking-state {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.thinking-state.is-err {
  color: var(--danger);
}
.thinking-retry {
  padding: 1px 7px;
  border-radius: 5px;
  border: 1px solid color-mix(in srgb, var(--danger) 30%, transparent);
  color: var(--danger);
  font-size: 11px;
}
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to { transform: rotate(360deg); }
}
</style>
