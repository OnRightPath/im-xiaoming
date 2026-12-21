<script setup lang="ts">
import { computed } from 'vue'
import { Brain, CalendarClock } from 'lucide-vue-next'
import { t } from '@/i18n'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'

const emit = defineEmits<{ open: [] }>()
const studio = useStudioStore()
const stage = useStageStore()
const waitingAgendaIds = computed(() => new Set(
  Object.entries(studio.projected.agenda?.runs || {})
    .filter(([id, history]) => !studio.projected.agenda?.items?.[id]?.deleted && (history || []).some(run =>
      run.status === 'uncertain' || (run.status === 'running' && Object.keys(run.approvals || {}).length)))
    .map(([id]) => id),
))
const waitingAgenda = computed(() => waitingAgendaIds.value.size)
const agendaBadgeCount = computed(() => {
  const ids = new Set(waitingAgendaIds.value)
  for (const id of studio.unreadAgendaItemIds) ids.add(id)
  return ids.size
})

function learn() {
  const thread = studio.activeThread
  stage.practiceSeed = {
    graphView: 'auto',
    workspaceId: thread?.workspaceId || studio.activeWorkspaceId,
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
    <button type="button" @click="learn" :title="t('学习')">
      <Brain :size="15" /><span>{{ t('学习') }}</span>
    </button>
    <button type="button" :aria-pressed="stage.activeSpoke === 'schedule'" :title="t('日程')"
      @click="openAgenda">
      <CalendarClock :size="15" /><span>{{ t('日程') }}</span>
      <strong v-if="agendaBadgeCount">{{ agendaBadgeCount }}</strong>
    </button>
  </div>
</template>

<style scoped>
.personal-tools {
  display: flex;
  flex: none;
  padding: 2px;
  border-radius: var(--radius-pill);
  background: var(--accent-soft);
}
button {
  display: flex;
  flex: 1 0 auto;
  align-items: center;
  justify-content: center;
  gap: 5px;
  height: 28px;
  padding: 0 9px;
  border-radius: inherit;
  color: var(--ink-secondary);
  font-size: var(--ui-font-sub);
  white-space: nowrap;
}
button:hover, button[aria-pressed=true], strong { color: var(--accent-color); }
button:hover, button[aria-pressed=true] { background: var(--accent-soft); }
@media (max-width: 1040px) {
  .bar-right span { display: none; }
}
.mobile-more-menu button { height: 40px; }
.mobile-more-menu .personal-tools { margin-bottom: 8px; }
</style>
