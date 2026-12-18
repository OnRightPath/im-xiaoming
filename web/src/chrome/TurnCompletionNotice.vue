<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Check, CircleAlert, Sparkles } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import type { TurnCompletedSignal } from '@/stores/studio'
import { loadUserPrefs } from '@/utils/userPrefs'
import { playCompletionSound, unlockCompletionAudio } from '@/utils/completionSound'
import { useAuthStore } from '@/stores/auth'

const props = defineProps<{
  signal: TurnCompletedSignal | null
  threadTitle?: string
}>()

const auth = useAuthStore()
const notice = ref<{ seq: number; success: boolean; title: string } | null>(null)
let lastSeq = 0
let hideTimer: ReturnType<typeof setTimeout> | null = null

function notifyWhenHidden(success: boolean, title: string) {
  if (typeof document === 'undefined' || document.visibilityState === 'visible') return
  if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return
  try {
    const notification = new Notification(title, {
      body: props.threadTitle ? tr('对话：{0}', [props.threadTitle]) : '',
      silent: loadUserPrefs(auth.user?.username || 'default').completionSound === false,
      tag: `im-xiaoming-turn-${props.signal?.seq}`,
      data: { success },
    })
    notification.onclick = () => window.focus()
  } catch {
    // Some embedded WebViews do not expose system notifications.
  }
}

watch(() => props.signal, (signal) => {
  if (!signal || signal.seq <= lastSeq) return
  lastSeq = signal.seq
  if (signal.status === 'paused') return
  const success = ['done', 'completed', 'success', 'succeeded'].includes(signal.status || '')
  const title = tr(success ? '小明已完成工作' : '小明未能完成工作')
  notice.value = { seq: signal.seq, success, title }
  if (hideTimer) clearTimeout(hideTimer)
  hideTimer = setTimeout(() => {
    notice.value = null
    hideTimer = null
  }, 5200)
  if (loadUserPrefs(auth.user?.username || 'default').completionSound !== false) playCompletionSound(success)
  if (typeof navigator !== 'undefined' && document.visibilityState === 'visible') {
    try { navigator.vibrate?.(success ? [12, 24, 16] : [28]) } catch { /* Unsupported in some clients. */ }
  }
  if (loadUserPrefs(auth.user?.username || 'default').completionNotifications === true) {
    notifyWhenHidden(success, title)
  }
})

onMounted(() => {
  document.addEventListener('pointerdown', unlockCompletionAudio, { capture: true, passive: true })
  document.addEventListener('keydown', unlockCompletionAudio, { capture: true })
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', unlockCompletionAudio, true)
  document.removeEventListener('keydown', unlockCompletionAudio, true)
  if (hideTimer) clearTimeout(hideTimer)
})
</script>

<template>
  <Transition name="turn-notice">
    <section
      v-if="notice"
      :key="notice.seq"
      class="turn-notice"
      :class="{ failed: !notice.success }"
      role="status"
      aria-live="polite"
    >
      <span class="turn-notice-icon" aria-hidden="true">
        <Check v-if="notice.success" :size="18" />
        <CircleAlert v-else :size="18" />
      </span>
      <span class="turn-notice-copy">
        <strong>{{ notice.title }}</strong>
        <span v-if="threadTitle" class="turn-notice-thread">{{ threadTitle }}</span>
      </span>
      <Sparkles v-if="notice.success" :size="15" class="turn-notice-sparkle" aria-hidden="true" />
    </section>
  </Transition>
</template>

<style scoped>
.turn-notice {
  position: fixed;
  z-index: 12000;
  right: max(20px, env(safe-area-inset-right));
  bottom: max(20px, env(safe-area-inset-bottom));
  display: flex;
  align-items: center;
  gap: 12px;
  width: min(360px, calc(100vw - 32px));
  padding: 14px 16px;
  color: var(--ink-primary);
  background: color-mix(in srgb, var(--sheet, var(--bg-surface, #fff)) 88%, transparent);
  border: 1px solid color-mix(in srgb, var(--accent, #60a5fa) 28%, var(--glass-border, #fff));
  border-radius: 16px;
  box-shadow: 0 16px 44px rgba(15, 23, 42, 0.2), inset 0 1px rgba(255, 255, 255, 0.5);
  backdrop-filter: blur(18px) saturate(145%);
  -webkit-backdrop-filter: blur(18px) saturate(145%);
  pointer-events: none;
}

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
.turn-notice-sparkle { margin-left: auto; color: var(--accent-color, #5b8def); animation: notice-sparkle 1.8s ease-in-out infinite; }
.turn-notice-enter-active { animation: notice-in 420ms cubic-bezier(.2, .9, .25, 1.2); }
.turn-notice-leave-active { transition: opacity 180ms ease, transform 180ms ease; }
.turn-notice-leave-to { opacity: 0; transform: translateY(8px) scale(.98); }

@keyframes notice-in {
  from { opacity: 0; transform: translateY(18px) scale(.94); }
  to { opacity: 1; transform: translateY(0) scale(1); }
}
@keyframes notice-sparkle {
  0%, 100% { opacity: .55; transform: scale(.9) rotate(-8deg); }
  50% { opacity: 1; transform: scale(1.12) rotate(8deg); }
}

@media (prefers-reduced-motion: reduce) {
  .turn-notice-enter-active, .turn-notice-leave-active { animation: none; transition: none; }
  .turn-notice-sparkle { animation: none; }
}
</style>
