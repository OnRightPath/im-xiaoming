<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed } from 'vue'
import { Check, Circle, Loader2 } from 'lucide-vue-next'
import type { PlanStep } from '@/kernel/types'

const props = defineProps<{ steps: PlanStep[] }>()

const doneCount = computed(() => props.steps.filter((s) => s.status === 'completed').length)
const pct = computed(() => (props.steps.length ? Math.round((doneCount.value / props.steps.length) * 100) : 0))
</script>

<template>
  <div v-if="steps?.length" class="plan-card">
    <div class="plan-head">
      <span class="plan-title">{{ tr("执行计划") }}</span>
      <span class="mono plan-meta">{{ doneCount }}/{{ steps.length }}</span>
    </div>
    <div class="plan-bar">
      <div class="plan-fill" :style="{ width: `${pct}%` }" />
    </div>
    <ul class="plan-list">
      <li v-for="(s, idx) in steps" :key="idx" :class="s.status">
        <Check v-if="s.status === 'completed'" :size="12" class="ic-done" />
        <Loader2 v-else-if="s.status === 'in_progress'" :size="12" class="ic-run" />
        <Circle v-else :size="11" class="ic-wait" />
        <span class="plan-step-text">{{ s.content }}</span>
        <span v-if="s.priority" class="plan-prio" :class="s.priority">{{ s.priority }}</span>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.plan-card {
  margin-bottom: 10px;
  padding: 10px 13px;
  border-radius: var(--radius-md);
  border: 1px solid var(--glass-border-strong);
  border-top-color: var(--glass-command-rim-light);
  border-bottom-color: var(--glass-command-rim-shade);
  background: var(--glass-bg-subtle);
  box-shadow: var(--glass-command-shadow);
}
.plan-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  font-size: 12px;
  margin-bottom: 6px;
}
.plan-title {
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.plan-meta {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.plan-bar {
  height: 4px;
  border-radius: 99px;
  background: var(--glass-border);
  overflow: hidden;
  margin-bottom: 8px;
}
.plan-fill {
  height: 100%;
  background: linear-gradient(90deg, var(--accent-color), var(--success));
  transition: width 220ms ease;
}
.plan-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.plan-list li {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: 12.5px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.plan-list li.completed {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.plan-step-text {
  flex: 1;
}
.plan-prio {
  font-size: 10px;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: var(--radius-pill);
  text-transform: uppercase;
  background: var(--glass-pill-bg);
  color: var(--ink-muted);
}
.plan-prio.high {
  background: var(--danger-soft);
  color: var(--danger);
}
.plan-prio.medium {
  background: var(--warn-soft);
  color: var(--warn);
}
.ic-done { color: var(--success); }
.ic-run { color: var(--accent-color); animation: spin 1s linear infinite; }
.ic-wait { color: var(--ink-muted); }
@keyframes spin { to { transform: rotate(360deg); } }
</style>
