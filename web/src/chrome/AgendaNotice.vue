<script setup lang="ts">
import { onUnmounted, watch } from 'vue'
import { CalendarClock, CircleAlert, X } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore, type AgendaNotice } from '@/stores/studio'
import { useStageStore } from '@/stores/stageStore'
import { playCompletionSound } from '@/utils/completionSound'
import { loadUserPrefs } from '@/utils/userPrefs'

const auth = useAuthStore()
const studio = useStudioStore()
const stage = useStageStore()
let timer: ReturnType<typeof setTimeout> | undefined
const notifications = new Map<string, Notification>()

function noticeKey(notice: AgendaNotice) {
  return `${notice.runId}:${notice.approval ? 'approval' : 'done'}`
}

function noticeHeading(notice: AgendaNotice) {
  if (notice.approval) return tr('日程待审批')
  if (notice.failed) return tr('日程执行失败')
  return tr('日程提醒')
}

function clearTimer() {
  if (timer !== undefined) clearTimeout(timer)
  timer = undefined
}

function closeNotification(key: string) {
  const n = notifications.get(key)
  if (!n) return
  notifications.delete(key)
  n.onclick = null
  n.onclose = n.onerror = null
  try { n.close() } catch { /* Closing is optional in embedded clients. */ }
}

function closeAllNotifications() {
  for (const key of notifications.keys()) closeNotification(key)
}

function open(target = studio.agendaNotice) {
  if (!target) return
  closeNotification(noticeKey(target))
  stage.openSchedule({ itemId: target.itemId }, studio.isMobile)
  if (studio.agendaNotice?.runId === target.runId && studio.agendaNotice?.approval === target.approval) {
    studio.dismissAgendaNotice()
  }
}

function validNotice(notice = studio.agendaNotice) {
  if (!notice) return false
  const item = studio.projected.agenda?.items?.[notice.itemId]
  if (!item || item.deleted) return false
  if (!notice.approval) return true
  if (item.done) return false
  return Boolean(studio.projected.agenda?.runs?.[notice.itemId]?.some(run =>
    run.id === notice.runId && run.status === 'running' && Object.keys(run.approvals || {}).length))
}

watch(() => studio.agendaNotice, notice => {
  clearTimer()
  if (!notice) return
  if (!validNotice(notice)) {
    studio.dismissAgendaNotice()
    return
  }
  timer = setTimeout(() => { studio.dismissAgendaNotice() }, notice.approval ? 30000 : 12000)
  const prefs = loadUserPrefs(auth.user?.username || 'default')
  if (prefs.completionSound !== false) playCompletionSound(!notice.failed)
  const shouldNotifyOS = typeof document === 'undefined' || document.hidden || !document.hasFocus()
  if (
    shouldNotifyOS &&
    prefs.completionNotifications !== false &&
    typeof Notification !== 'undefined' &&
    Notification.permission === 'granted'
  ) {
    const key = noticeKey(notice)
    closeNotification(key)
    try {
      const body = notice.detail ? `${notice.title}\n${notice.detail}` : notice.title
      const notification = new Notification(noticeHeading(notice), {
        body,
        silent: prefs.completionSound === false,
        tag: 'agenda-' + notice.runId,
      })
      notifications.set(key, notification)
      notification.onclick = () => {
        window.focus()
        open(notice)
      }
      notification.onclose = notification.onerror = () => {
        notifications.delete(key)
      }
    } catch { /* Embedded WebViews may not expose Notification constructor. */ }
  }
}, { immediate: true })

watch(() => studio.projected.agenda?.seq, () => {
  if (studio.agendaNotice && !validNotice()) studio.dismissAgendaNotice()
})

watch(() => studio.sessionEpoch, () => {
  clearTimer()
  closeAllNotifications()
})

onUnmounted(() => {
  clearTimer()
  closeAllNotifications()
})
</script>

<template>
  <aside v-if="studio.agendaNotice" class="agenda-notice" :class="{ failed: studio.agendaNotice.failed }" role="status">
    <button class="agenda-notice-main" @click="open()">
      <CircleAlert v-if="studio.agendaNotice.failed" :size="16" class="ic-fail" />
      <CalendarClock v-else :size="16" />
      <span class="agenda-notice-copy">
        <strong>{{ noticeHeading(studio.agendaNotice) }} · {{ studio.agendaNotice.title }}</strong>
        <small v-if="studio.agendaNotice.detail">{{ studio.agendaNotice.detail }}</small>
      </span>
    </button>
    <button :aria-label="tr('关闭')" @click="studio.dismissAgendaNotice()"><X :size="16" /></button>
  </aside>
</template>

<style scoped>
.agenda-notice { position: fixed; top: calc(var(--safe-top, 0px) + var(--topbar-height) + 10px); right: 12px; max-width: min(440px, 90vw); display: flex; z-index: 98; border: 1px solid var(--glass-border); border-radius: 18px; box-shadow: var(--glass-shadow-lg); background: var(--glass-bg-dialog); backdrop-filter: var(--glass-blur-lg); }
.agenda-notice.failed { border-color: color-mix(in srgb, var(--danger) 48%, var(--glass-border)); }
button { display: flex; align-items: center; gap: 8px; min-width: 44px; min-height: 44px; padding: 8px 12px; color: var(--ink-primary); text-align: start; }
.agenda-notice-main { min-width: 0; flex: 1; }
svg { flex-shrink: 0; color: var(--accent-color); }
.ic-fail { color: var(--danger); }
.agenda-notice-copy { display: grid; min-width: 0; gap: 2px; }
strong, small { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
strong { font-size: var(--ui-font-control); font-weight: 600; }
small { font-size: var(--ui-font-meta); color: var(--ink-secondary); }
</style>
