<script setup lang="ts">
import { t as tr } from '@/i18n'
import { nextTick, ref, watch } from 'vue'
import { CornerDownLeft } from 'lucide-vue-next'
import AgentIcon from '@/components/AgentIcon.vue'
import type { Agent } from '@/kernel/types'

const props = defineProps<{
  agents: Agent[]
  query: string
  activeIdx: number
}>()

const emit = defineEmits<{
  'update:activeIdx': [idx: number]
  pick: [agentId: string]
}>()

const listEl = ref<HTMLElement | null>(null)

function splitHighlight(text: string): { text: string; hit: boolean }[] {
  const q = props.query
  if (!q) return [{ text, hit: false }]
  const idx = text.toLowerCase().indexOf(q)
  if (idx < 0) return [{ text, hit: false }]
  const out: { text: string; hit: boolean }[] = []
  if (idx > 0) out.push({ text: text.slice(0, idx), hit: false })
  out.push({ text: text.slice(idx, idx + q.length), hit: true })
  if (idx + q.length < text.length) out.push({ text: text.slice(idx + q.length), hit: false })
  return out
}

watch(
  () => props.activeIdx,
  (idx) => {
    void nextTick(() => {
      const el = listEl.value?.querySelector(`[data-mention-idx="${idx}"]`) as HTMLElement | null
      el?.scrollIntoView({ block: 'nearest' })
    })
  },
)
</script>

<template>
  <div class="mention-crystal" role="listbox" :aria-label="tr('提及代理')">
    <div class="mention-head">
      <span class="mention-head-title">{{ tr("协作点名") }}</span>
      <span class="mention-head-count">{{ agents.length }}</span>
    </div>
    <div ref="listEl" class="mention-list">
      <button
        v-for="(ag, idx) in agents.slice(0, 12)"
        :key="ag.id"
        type="button"
        role="option"
        :aria-selected="idx === activeIdx"
        :data-mention-idx="idx"
        class="mention-row"
        :class="{ active: idx === activeIdx }"
        @mouseenter="emit('update:activeIdx', idx)"
        @mousedown.prevent
        @click.stop="emit('pick', ag.id)"
      >
        <AgentIcon :backend="ag.backend || ag.id" :name="ag.name" :size="16" class="mention-ic" />
        <span class="mention-id">
          <span class="mention-prefix">@</span><template v-for="(part, pIdx) in splitHighlight(ag.id)" :key="pIdx">
            <span v-if="part.hit" class="mention-hit">{{ part.text }}</span>
            <span v-else>{{ part.text }}</span>
          </template>
        </span>
        <span class="mention-meta">
          <template v-for="(part, pIdx) in splitHighlight(ag.name)" :key="pIdx">
            <span v-if="part.hit" class="mention-hit">{{ part.text }}</span>
            <span v-else>{{ part.text }}</span>
          </template>
          <span v-if="ag.specialty" class="mention-spec"> · {{ ag.specialty }}</span>
        </span>
        <CornerDownLeft v-if="idx === activeIdx" :size="12.5" class="mention-enter" aria-hidden="true" />
      </button>
    </div>
  </div>
</template>

<style scoped>
/* Kyant Liquid Glass @Mention Agent Palette */
.mention-crystal {
  position: absolute;
  left: 22px;
  right: 22px;
  bottom: calc(100% + 4px);
  display: flex;
  flex-direction: column;
  border: 1px solid var(--glass-rim-border-side);
  border-top-color: var(--glass-rim-border-top);
  border-bottom-color: var(--glass-rim-border-bottom);
  border-radius: 20px;
  background: var(--glass-popover-frosted-bg);
  background-clip: padding-box;
  backdrop-filter: var(--glass-blur-popover);
  -webkit-backdrop-filter: var(--glass-blur-popover);
  box-shadow: var(--glass-search-island-shadow);
  overflow: hidden;
  z-index: 30;
}
.mention-head {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 11px 16px 4px;
  flex-shrink: 0;
}
.mention-head-title {
  font-size: var(--ui-font-meta);
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  letter-spacing: 0.015em;
}
.mention-head-count {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  opacity: 0.8;
}
.mention-list {
  max-height: 264px;
  overflow-y: auto;
  padding: 3px 9px 12px;
  display: flex;
  flex-direction: column;
  gap: 2px;
  -webkit-mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 18px), transparent 100%);
  mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 18px), transparent 100%);
}
.mention-row {
  width: 100%;
  min-height: var(--ui-menu-item-h);
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 9px 12px;
  border-radius: 12px;
  text-align: left;
  background: transparent;
  transition: background 110ms ease;
}
.mention-row.active {
  background: var(--glass-search-row-active);
}
.mention-ic {
  flex-shrink: 0;
}
.mention-id {
  font-family: var(--font-mono);
  font-size: var(--ui-font-menu);
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  flex-shrink: 0;
  white-space: nowrap;
}
.mention-prefix {
  color: var(--accent-color);
  opacity: 0.85;
}
.mention-row.active .mention-id {
  color: var(--accent-color);
}
.mention-meta {
  flex: 1;
  min-width: 0;
  font-size: var(--ui-font-sub);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.mention-spec {
  opacity: 0.8;
}
.mention-hit {
  color: var(--accent-color);
  font-weight: 650;
}
.mention-enter {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.72;
  flex-shrink: 0;
}

@media (max-width: 768px) {
  .mention-crystal {
    left: 10px;
    right: 10px;
  }
  .mention-list {
    max-height: min(240px, 38dvh);
  }
  .mention-row {
    padding: 10px 12px;
  }
}
</style>
