<script setup lang="ts">
import { computed } from 'vue'
import { Check } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import { normalizePriority, PRIORITY_META } from './planning'

const props = defineProps<{
  priority?: number
  completed?: boolean
  disabled?: boolean
  size?: 'sm' | 'md'
}>()

const emit = defineEmits<{ toggle: [event: MouseEvent] }>()

const level = computed(() => normalizePriority(props.priority))
const meta = computed(() => PRIORITY_META[level.value])
</script>

<template>
  <button
    type="button"
    class="prio-check"
    :class="[`p-${level}`, { done: completed, sm: size === 'sm' }]"
    :disabled="disabled"
    :aria-pressed="Boolean(completed)"
    :aria-label="completed ? tr('标记未完成') : tr('标记完成')"
    :title="completed ? tr('点击重开') : `${tr('标记完成')} · ${tr(meta.label)}`"
    @click.stop="emit('toggle', $event)"
  >
    <span class="prio-ring">
      <Check v-if="completed" :size="size === 'sm' ? 11 : 12" :stroke-width="3" />
    </span>
  </button>
</template>
