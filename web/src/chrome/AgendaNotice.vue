<script setup lang="ts">
import { onUnmounted, watch } from 'vue'
import { CalendarClock, X } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import { useStudioStore } from '@/stores/studio'
import { useStageStore } from '@/stores/stageStore'

const studio = useStudioStore()
const stage = useStageStore()
let timer: ReturnType<typeof setTimeout>
let notification: Notification | undefined

function clear() {
  clearTimeout(timer)
  notification?.close()
  notification = undefined
}
function open() {
  if (studio.agendaNotice) stage.openSchedule({ itemId: studio.agendaNotice.itemId }, studio.isMobile)
  studio.dismissAgendaNotice()
}
watch(() => studio.agendaNotice, notice => {
  clear()
  if (!notice) return
  if (!validNotice()) {
    studio.dismissAgendaNotice()
    return
  }
  timer = setTimeout(() => { studio.dismissAgendaNotice() }, notice.approval ? 30000 : 12000)
  if (document.hidden && typeof Notification !== 'undefined' && Notification.permission === 'granted') {
    try {
      notification = new Notification(tr(notice.approval ? '日程待审批' : '日程提醒'), {
        body: notice.title, tag: 'agenda-' + notice.runId,
      })
      notification.onclick = () => {
        if (studio.agendaNotice === notice) { window.focus(); open() }
      }
    } catch { notification = undefined }
  }
}, { immediate: true })
function validNotice() {
  const notice = studio.agendaNotice
  if (!notice) return false
  const item = studio.projected.agenda.items[notice.itemId]
  if (!item || item.deleted || item.done) return false
  return !notice.approval || studio.projected.agenda.runs[notice.itemId]?.some(run =>
    run.id === notice.runId && run.status === 'running' && Object.keys(run.approvals || {}).length)
}
watch(() => studio.projected.agenda.seq, () => {
  if (studio.agendaNotice && !validNotice()) studio.dismissAgendaNotice()
})
onUnmounted(clear)
</script>

<template>
  <aside v-if="studio.agendaNotice" class="agenda-notice" role="status">
    <button @click="open"><CalendarClock :size="16" />
      <span>{{ tr(studio.agendaNotice.approval ? '日程待审批' : '日程提醒') }} · {{ studio.agendaNotice.title }}</span>
    </button>
    <button :aria-label="tr('关闭')" @click="studio.dismissAgendaNotice()"><X :size="16" /></button>
  </aside>
</template>

<style scoped>
.agenda-notice { position: fixed; top: calc(var(--safe-top, 0px) + var(--topbar-height) + 10px); right: 12px; max-width: min(420px, 90vw); display: flex; z-index: 85; border: 1px solid var(--glass-border); border-radius: 18px; box-shadow: var(--glass-shadow-lg); background: var(--glass-bg-dialog); backdrop-filter: var(--glass-blur-lg); }
button { display: flex; align-items: center; gap: 8px; min-width: 44px; min-height: 44px; padding: 8px 12px; color: var(--ink-primary); text-align: start; }
svg { flex-shrink: 0; color: var(--accent-color); }
span { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
</style>
