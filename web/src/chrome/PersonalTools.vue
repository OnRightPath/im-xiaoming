<script setup lang="ts">
import { computed } from 'vue'
import { Brain, CalendarClock } from 'lucide-vue-next'
import { t } from '@/i18n'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'

const emit = defineEmits<{ open: [] }>()
const studio = useStudioStore()
const stage = useStageStore()
const waitingAgenda = computed(() => studio.waitingAgendaItemIds.size)
const agendaBadgeCount = computed(() => studio.agendaBadgeCount)

function learn() {
  const thread = studio.activeThread
  stage.practiceSeed = {
    graphView: 'auto',
    workspaceId: thread?.workspaceId || studio.railFilterWorkspaceId || studio.activeWorkspaceId,
    threadId: thread?.kind === 'group' ? undefined : thread?.id,
  }
  emit('open')
}

function openAgenda() {
  if (stage.activeSpoke === 'schedule' && !stage.companionOpen && !waitingAgenda.value) {
    stage.closeSchedule()
  } else {
    stage.openSchedule(waitingAgenda.value ? { pending: true } : undefined, studio.isMobile)
  }
  emit('open')
}
</script>

<template>
  <div class="personal-tools">
    <button
      type="button"
      :aria-pressed="Boolean(stage.practiceSeed)"
      :title="t('学习')"
      @click="learn"
    >
      <Brain :size="14.5" class="tool-ic" />
      <span>{{ t('学习') }}</span>
    </button>
    <button
      type="button"
      :aria-pressed="stage.activeSpoke === 'schedule'"
      :title="t('日程')"
      @click="openAgenda"
    >
      <CalendarClock :size="14.5" class="tool-ic" />
      <span>{{ t('日程') }}</span>
      <strong v-if="agendaBadgeCount" :class="{ 'is-waiting': waitingAgenda > 0 }">{{ agendaBadgeCount }}</strong>
    </button>
  </div>
</template>

<style scoped>
.personal-tools {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 4px;
  padding: 2px 8px 8px;
  flex-shrink: 0;
}
button {
  position: relative;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-width: 0;
  height: var(--ui-control-h);
  padding: 0 10px;
  border-radius: 9px;
  border: none;
  background: transparent;
  box-shadow: none;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  font-size: var(--ui-font-control);
  font-weight: 500;
  white-space: nowrap;
  transition:
    background-color 150ms var(--ease-out),
    color 150ms var(--ease-out);
}
.tool-ic {
  color: currentColor;
  opacity: 0.76;
  flex-shrink: 0;
  transition: opacity 150ms var(--ease-out);
}
button:hover {
  background-color: color-mix(in srgb, var(--glass-tint) 26%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
button:hover .tool-ic,
button[aria-pressed='true'] .tool-ic {
  opacity: 1;
}
button:active {
  background-color: var(--touch-press-wash);
  transition-duration: 70ms;
}
button[aria-pressed='true'] {
  background-color: color-mix(in srgb, var(--accent-color) 11%, color-mix(in srgb, var(--glass-tint) 22%, transparent));
  color: var(--accent-color);
  font-weight: 600;
}
strong {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: calc(18px * var(--ui-scale));
  height: calc(18px * var(--ui-scale));
  padding: 0 5px;
  border-radius: 99px;
  font-size: var(--ui-font-meta);
  font-weight: 600;
  line-height: 1;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  flex-shrink: 0;
}
strong.is-waiting {
  color: var(--warn);
  background: var(--warn-soft);
}
@media (max-width: 768px) {
  .personal-tools {
    padding: 4px 8px 8px;
    gap: 6px;
  }
  button {
    height: calc(38px * var(--ui-scale));
    font-size: var(--ui-font-menu);
  }
}
</style>
