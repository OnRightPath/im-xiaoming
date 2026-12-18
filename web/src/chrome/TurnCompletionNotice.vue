<script setup lang="ts">
import { onBeforeUnmount, onMounted, shallowRef, watch } from 'vue'
import { Check, ChevronRight, CircleAlert } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import type { TurnCompletedSignal } from '@/stores/studio'
import { loadUserPrefs } from '@/utils/userPrefs'
import { playCompletionSound, unlockCompletionAudio } from '@/utils/completionSound'
import { useAuthStore } from '@/stores/auth'

const props = defineProps<{
  signal: TurnCompletedSignal | null
  threadTitle?: string
}>()
const emit = defineEmits<{ openThread: [threadId: string] }>()

interface CompletionNotice {
  seq: number
  threadId: string
  threadTitle?: string
  success: boolean
  title: string
}

const auth = useAuthStore()
const notice = shallowRef<CompletionNotice | null>(null)
const notifications = new Map<number, Notification>()
let lastSeq = 0
let hideTimer: ReturnType<typeof setTimeout> | null = null

function hideNotice() {
  if (hideTimer) clearTimeout(hideTimer)
  hideTimer = null
  notice.value = null
}

function closeNotification(seq: number) {
  const notification = notifications.get(seq)
  if (!notification) return
  notifications.delete(seq)
  notification.onclick = null
  notification.onclose = notification.onerror = null
  try { notification.close() } catch { /* Closing is optional in embedded clients. */ }
}

function resetNotices() {
  hideNotice()
  for (const seq of notifications.keys()) closeNotification(seq)
  lastSeq = 0
}

function openNotice(item: CompletionNotice) {
  // An older system notification can outlive its banner.
  if (notice.value?.seq === item.seq) hideNotice()
  closeNotification(item.seq)
  emit('openThread', item.threadId)
}

function notifyWhenHidden(item: CompletionNotice, silent: boolean) {
  if (typeof document === 'undefined' || document.visibilityState === 'visible') return
  if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return
  try {
    const notification = new Notification(item.title, {
      body: item.threadTitle ? tr('对话：{0}', [item.threadTitle]) : '',
      silent,
      tag: `im-xiaoming-turn-${item.seq}`,
      data: { success: item.success, threadId: item.threadId },
    })
    notifications.set(item.seq, notification)
    notification.onclick = () => {
      window.focus()
      openNotice(item)
    }
    notification.onclose = notification.onerror = () => {
      notifications.delete(item.seq)
    }
  } catch {
    // Some embedded WebViews do not expose system notifications.
  }
}

watch(() => props.signal, (signal) => {
  if (!signal) return resetNotices()
  if (signal.seq <= lastSeq) return
  lastSeq = signal.seq
  if (signal.status === 'paused') return
  const success = ['done', 'completed', 'success', 'succeeded'].includes(signal.status || '')
  const title = tr(success ? '小明已完成工作' : '小明未能完成工作')
  const item = { seq: signal.seq, threadId: signal.threadId, threadTitle: props.threadTitle, success, title }
  notice.value = item
  if (hideTimer) clearTimeout(hideTimer)
  hideTimer = setTimeout(hideNotice, 5200)
  const prefs = loadUserPrefs(auth.user?.username || 'default')
  if (prefs.completionSound !== false) playCompletionSound(success)
  if (typeof navigator !== 'undefined' && document.visibilityState === 'visible') {
    try { navigator.vibrate?.(success ? [12, 24, 16] : [28]) } catch { /* Unsupported in some clients. */ }
  }
  if (prefs.completionNotifications === true) {
    notifyWhenHidden(item, prefs.completionSound === false)
  }
})

onMounted(() => {
  document.addEventListener('pointerdown', unlockCompletionAudio, { capture: true, passive: true })
  document.addEventListener('keydown', unlockCompletionAudio, { capture: true })
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', unlockCompletionAudio, true)
  document.removeEventListener('keydown', unlockCompletionAudio, true)
  resetNotices()
})
</script>

<template>
  <Transition name="turn-notice" @before-leave="el => el.setAttribute('inert', '')">
    <section
      v-if="notice"
      class="turn-notice-region"
      role="status"
      aria-live="polite"
    >
      <button
        :key="notice.seq"
        type="button"
        class="turn-notice"
        :class="{ failed: !notice.success }"
        :title="tr('查看对话')"
        @click="openNotice(notice)"
      >
        <span class="turn-notice-icon" aria-hidden="true">
          <Check v-if="notice.success" :size="18" />
          <CircleAlert v-else :size="18" />
        </span>
        <span class="turn-notice-copy">
          <strong>{{ notice.title }}</strong>
          <span v-if="notice.threadTitle" class="turn-notice-thread">{{ notice.threadTitle }}</span>
        </span>
        <ChevronRight :size="16" class="turn-notice-arrow" aria-hidden="true" />
      </button>
    </section>
  </Transition>
</template>

<style scoped>
.turn-notice-region {
  position: fixed;
  z-index: 12000;
  right: max(20px, env(safe-area-inset-right));
  bottom: max(20px, env(safe-area-inset-bottom));
  width: min(360px, calc(100vw - 32px));
}

.turn-notice {
  display: flex;
  align-items: center;
  gap: 12px;
  width: 100%;
  text-align: left;
  padding: 14px 16px;
  color: var(--ink-primary);
  background: color-mix(in srgb, var(--sheet, var(--bg-surface, #fff)) 88%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent, #60a5fa) 28%, var(--glass-border, #fff));
  border-radius: 16px;
  box-shadow: 0 16px 44px rgba(15, 23, 42, 0.2), inset 0 1px rgba(255, 255, 255, 0.5);
  backdrop-filter: blur(18px) saturate(145%);
  -webkit-backdrop-filter: blur(18px) saturate(145%);
}

.turn-notice:focus-visible { outline: 2px solid var(--accent-color, #5b8def); outline-offset: 3px; }
.turn-notice.failed { border-color: color-mix(in srgb, #ef6b68 48%, var(--glass-border, #fff)); }
.turn-notice-icon {
  display: grid;
  width: 34px;
  height: 34px;
  flex: 0 0 auto;
  place-items: center;
  color: #167c55;
  background: color-mix(in srgb, #48c78e 16%, transparent);
  border-radius: 11px;
}
.failed .turn-notice-icon { color: #bd4b48; background: rgba(239, 107, 104, 0.14); }
.turn-notice-copy { display: grid; min-width: 0; gap: 3px; }
.turn-notice-copy strong { font-size: 13px; font-weight: 650; }
.turn-notice-thread { overflow: hidden; color: var(--ink-muted); font-size: 11.5px; text-overflow: ellipsis; white-space: nowrap; }
.turn-notice-arrow { flex: none; margin-left: auto; color: var(--ink-muted); }
.turn-notice:hover .turn-notice-arrow { color: var(--accent-color, #5b8def); }
.turn-notice-enter-active { animation: notice-in 420ms cubic-bezier(.2, .9, .25, 1.2); }
.turn-notice-leave-active { pointer-events: none; transition: opacity 180ms ease, transform 180ms ease; }
.turn-notice-leave-to { opacity: 0; transform: translateY(8px) scale(.98); }

@keyframes notice-in {
  from { opacity: 0; transform: translateY(18px) scale(.94); }
  to { opacity: 1; transform: translateY(0) scale(1); }
}

@media (prefers-reduced-motion: reduce) {
  .turn-notice-enter-active, .turn-notice-leave-active { animation: none; transition: none; }
}
</style>
