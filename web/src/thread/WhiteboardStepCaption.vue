<script setup lang="ts">
import { renderMarkdown, renderMathText } from '@/kernel/markdown'
import type { WhiteboardStep } from '@/kernel/whiteboard'

defineProps<{ step: WhiteboardStep; index: number; total: number }>()
</script>

<template>
  <div v-if="step.md || step.say" :key="index" class="wb-step-caption">
    <span class="step-num-chip mono">{{ index }}/{{ total }}</span>
    <div v-if="step.md" class="prose step-caption-text" v-html="renderMarkdown(step.md)" />
    <span v-else-if="step.say" class="step-caption-text math-text" v-html="renderMathText(step.say)" />
  </div>
</template>

<style scoped>
.wb-step-caption {
  display: flex;
  align-items: flex-start;
  gap: 9px;
  padding: 10px 16px;
  border-bottom: 1px solid var(--glass-border);
  background: var(--glass-bg-subtle);
}
.step-num-chip {
  font-size: 11px;
  font-weight: 600;
  padding: 1px 7px;
  border-radius: var(--radius-pill);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
  flex-shrink: 0;
  margin-top: 2px;
}
.step-caption-text {
  min-width: 0;
  overflow-wrap: anywhere;
  overflow-x: auto;
  font-size: 13.5px;
  line-height: 1.62;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
@media (max-width: 680px) {
  .wb-step-caption { padding: 8px 11px }
}
</style>
