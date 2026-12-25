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
  gap: 6px;
  padding: 2px 10px 9px;
  border-bottom: 1px solid color-mix(in srgb, var(--glass-border) 54%, transparent);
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
  border-radius: 10px;
  border: 1px solid color-mix(in srgb, var(--glass-border-strong) 56%, transparent);
  background: color-mix(in srgb, var(--glass-tint) 28%, transparent);
  box-shadow: inset 0 1px 0 color-mix(in srgb, var(--glass-light-specular) 52%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: var(--ui-font-control);
  font-weight: 500;
  white-space: nowrap;
  transition:
    background 150ms var(--ease-out),
    border-color 150ms var(--ease-out),
    color 150ms var(--ease-out),
    box-shadow 160ms var(--ease-liquid),
    transform 140ms var(--ease-liquid);
}
.tool-ic {
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex-shrink: 0;
  transition: color 150ms var(--ease-out);
}
button:hover {
  background: color-mix(in srgb, var(--glass-tint) 46%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 32%, var(--glass-border-strong));
  color: var(--accent-color);
}
button:hover .tool-ic,
button[aria-pressed='true'] .tool-ic {
  color: var(--accent-color);
}
button:active {
  transform: scale(0.985);
}
button[aria-pressed='true'] {
  background: color-mix(in srgb, var(--accent-color) 14%, var(--glass-tint) 26%);
  border-color: color-mix(in srgb, var(--accent-color) 42%, var(--glass-border-strong));
  color: var(--accent-color);
  font-weight: 600;
  box-shadow:
    inset 0 1px 0 color-mix(in srgb, var(--glass-light-specular) 60%, transparent),
    0 1px 4px color-mix(in srgb, var(--accent-color) 14%, transparent);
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
  font-weight: 700;
  line-height: 1;
  color: #ffffff;
  background: var(--accent-solid);
  box-shadow: 0 1px 3px color-mix(in srgb, var(--accent-solid) 32%, transparent);
  flex-shrink: 0;
}
strong.is-waiting {
  background: var(--warn);
  box-shadow: 0 1px 3px color-mix(in srgb, var(--warn) 34%, transparent);
}
@media (max-width: 768px) {
  .personal-tools {
    padding: 4px 10px 10px;
    gap: 8px;
  }
  button {
    height: calc(38px * var(--ui-scale));
    font-size: var(--ui-font-menu);
  }
}
</style>
