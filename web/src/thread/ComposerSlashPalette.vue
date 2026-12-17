<script setup lang="ts">
import { t as tr } from '@/i18n'
import { nextTick, ref, watch } from 'vue'
import { CornerDownLeft } from 'lucide-vue-next'
import type { SlashCommand } from '@/kernel/types'

const props = defineProps<{
  commands: SlashCommand[]
  agentName?: string
  query: string
  activeIdx: number
}>()

const emit = defineEmits<{
  'update:activeIdx': [idx: number]
  pick: [name: string]
}>()

const listEl = ref<HTMLElement | null>(null)

function splitSlashHighlight(text: string): { text: string; hit: boolean }[] {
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
      const el = listEl.value?.querySelector(`[data-slash-idx="${idx}"]`) as HTMLElement | null
      el?.scrollIntoView?.({ block: 'nearest' })
    })
  },
)
</script>

<template>
  <div class="slash-crystal" role="listbox" :aria-label="tr('快捷命令')">
    <div class="slash-head">
      <span class="slash-head-title">{{ agentName }} {{ tr("命令") }}</span>
      <span class="slash-head-count">{{ commands.length }}</span>
    </div>
    <div ref="listEl" class="slash-list">
      <button
        v-for="(item, idx) in commands"
        :key="item.name"
        type="button"
        role="option"
        :aria-selected="idx === activeIdx"
        :data-slash-idx="idx"
        :title="[item.description, item.inputHint].filter(Boolean).join(' · ')"
        class="slash-row"
        :class="{ active: idx === activeIdx }"
        @mouseenter="emit('update:activeIdx', idx)"
        @mousedown.prevent
        @click.stop="emit('pick', item.name)"
      >
        <span class="slash-cmd">
          <span class="slash-prefix">/</span><template v-for="(part, pIdx) in splitSlashHighlight(item.name)" :key="pIdx">
            <span v-if="part.hit" class="slash-hit">{{ part.text }}</span>
            <span v-else>{{ part.text }}</span>
          </template>
        </span>
        <span class="slash-desc">
          <span v-if="item.inputHint" class="slash-hint">{{ item.inputHint }}</span>
          <template v-for="(part, pIdx) in splitSlashHighlight(item.description || '')" :key="pIdx">
            <span v-if="part.hit" class="slash-hit">{{ part.text }}</span>
            <span v-else>{{ part.text }}</span>
          </template>
        </span>
        <CornerDownLeft v-if="idx === activeIdx" :size="12.5" class="slash-enter" aria-hidden="true" />
      </button>
    </div>
  </div>
</template>

<style scoped>
/* Kyant Liquid Glass Slash Command Palette */
.slash-crystal {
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
.slash-head {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 11px 16px 4px;
  flex-shrink: 0;
}
.slash-head-title {
  font-size: var(--ui-font-meta);
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  letter-spacing: 0.015em;
}
.slash-head-count {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  opacity: 0.8;
}
.slash-list {
  max-height: min(264px, 36vh);
  overflow-y: auto;
  padding: 3px 9px 12px;
  display: flex;
  flex-direction: column;
  gap: 2px;
  -webkit-mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 18px), transparent 100%);
  mask-image: linear-gradient(to bottom, #000 0%, #000 calc(100% - 18px), transparent 100%);
}
.slash-row {
  flex-shrink: 0;
  width: 100%;
  min-height: var(--ui-menu-item-h);
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 9px 12px;
  border-radius: 12px;
  text-align: left;
  background: transparent;
  transition: background 110ms ease;
}
.slash-row.active {
  background: var(--glass-search-row-active);
}
.slash-cmd {
  font-family: var(--font-mono);
  font-size: var(--ui-font-menu);
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  min-width: 104px;
  flex-shrink: 0;
  white-space: nowrap;
}
.slash-prefix {
  color: var(--accent-color);
  opacity: 0.85;
  margin-right: 1px;
}
.slash-row.active .slash-cmd {
  color: var(--accent-color);
}
.slash-desc {
  flex: 1;
  min-width: 0;
  font-size: var(--ui-font-sub);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.slash-hint {
  color: var(--accent-color);
  margin-right: 8px;
}
.slash-hit {
  color: var(--accent-color);
  font-weight: 650;
}
.slash-enter {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.72;
  flex-shrink: 0;
}

@media (max-width: 768px) {
  .slash-crystal {
    left: 10px;
    right: 10px;
  }
}
</style>
