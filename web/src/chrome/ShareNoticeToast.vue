<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ChevronRight, ShieldOff, X } from 'lucide-vue-next'
import MemberAvatar from '@/components/MemberAvatar.vue'
import { sharedWsKey, type ShareNotice } from '@/stores/shareModule'
import { useStudioStore } from '@/stores/studio'

const studio = useStudioStore()
const hovered = ref(false)
let hideTimer: ReturnType<typeof setTimeout> | null = null

const notice = computed<ShareNotice | null>(() => studio.shareNotices[0] || null)

function clearTimer() {
  if (hideTimer) {
    clearTimeout(hideTimer)
    hideTimer = null
  }
}

function armTimer() {
  clearTimer()
  if (!notice.value || hovered.value) return
  const id = notice.value.id
  hideTimer = setTimeout(() => {
    hideTimer = null
    studio.dismissShareNotice(id)
  }, 8500)
}

watch(
  () => notice.value?.id,
  () => {
    armTimer()
  },
  { immediate: true },
)

watch(hovered, (isHovered) => {
  if (isHovered) clearTimer()
  else armTimer()
})

const headingText = computed(() => {
  const n = notice.value
  if (!n) return ''
  if (n.kind === 'revoked') {
    return tr('{0} 已取消「{1}」的共享', [n.ownerName, n.title])
  }
  if (n.kind === 'updated') {
    const perm = n.permission === 'collaborate' ? tr('可协作') : tr('仅查看')
    return tr('{0} 已将「{1}」权限调整为{2}', [n.ownerName, n.title, perm])
  }
  return tr('{0} 共享了「{1}」给你', [n.ownerName, n.title])
})

const snippetText = computed(() => {
  const n = notice.value
  if (!n || n.kind === 'revoked') return ''
  if (n.summary?.summary?.trim()) return n.summary.summary.trim()
  if (n.summary?.status === 'generating') return tr('正在生成速览摘要…')
  return ''
})

async function openTarget() {
  const n = notice.value
  if (!n || n.kind === 'revoked') return
  studio.dismissShareNotice(n.id)
  if (n.targetType === 'thread') {
    await studio.jumpToThread(n.targetId)
  } else {
    const key = sharedWsKey(n.ownerUserId, n.targetId)
    await studio.setRailFilterWorkspace(key)
    studio.openCanvas('files')
  }
}

onBeforeUnmount(clearTimer)
</script>

<template>
  <Transition name="share-toast">
    <aside
      v-if="notice"
      class="share-notice"
      :class="notice.kind"
      role="status"
      aria-live="polite"
      @mouseenter="hovered = true"
      @mouseleave="hovered = false"
    >
      <div class="sn-lead">
        <span v-if="notice.kind === 'revoked'" class="sn-revoked-ic">
          <ShieldOff :size="15" />
        </span>
        <MemberAvatar
          v-else
          :name="notice.ownerName"
          :user-id="notice.ownerUserId"
          :size="28"
        />
      </div>

      <div class="sn-copy">
        <div class="sn-head-line">
          <strong class="sn-title">{{ headingText }}</strong>
          <span v-if="notice.kind === 'granted' && notice.permission" class="sn-perm" :class="notice.permission">
            {{ notice.permission === 'collaborate' ? tr('可协作') : tr('可查看') }}
          </span>
        </div>
        <p v-if="snippetText" class="sn-snippet">{{ snippetText }}</p>
      </div>

      <div class="sn-ops">
        <button
          v-if="notice.kind !== 'revoked'"
          type="button"
          class="sn-view-btn"
          @click="openTarget"
        >
          <span>{{ tr('查看') }}</span>
          <ChevronRight :size="13" />
        </button>
        <button
          type="button"
          class="sn-close-btn"
          :aria-label="tr('关闭')"
          @click="studio.dismissShareNotice(notice.id)"
        >
          <X :size="14" />
        </button>
      </div>
    </aside>
  </Transition>
</template>

<style scoped>
.share-notice {
  position: fixed;
  top: calc(var(--safe-top, 0px) + var(--topbar-height) + 10px);
  right: 14px;
  z-index: 97;
  width: min(410px, calc(100vw - 24px));
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 10px 10px 12px;
  border-radius: 18px;
  background: var(--glass-popover-frosted-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-shadow-lg);
  backdrop-filter: var(--glass-blur-popover);
  -webkit-backdrop-filter: var(--glass-blur-popover);
}
.share-notice.revoked {
  border-color: color-mix(in srgb, var(--warn) 38%, var(--glass-rim-border-side));
}
.sn-lead {
  flex-shrink: 0;
  display: flex;
  align-items: center;
}
.sn-revoked-ic {
  width: 28px;
  height: 28px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--warn-soft);
  color: var(--warn);
}
.sn-copy {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.sn-head-line {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.sn-title {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sn-perm {
  flex-shrink: 0;
  font-size: 10.5px;
  font-weight: 600;
  padding: 1px 6px;
  border-radius: 99px;
  background: color-mix(in srgb, var(--ink-muted) 12%, transparent);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.sn-perm.collaborate {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}
.sn-snippet {
  margin: 0;
  font-size: 11.5px;
  line-height: 1.4;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.sn-ops {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  flex-shrink: 0;
}
.sn-view-btn {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  height: 28px;
  padding: 0 9px;
  border-radius: 99px;
  font-size: 12px;
  font-weight: 600;
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
}
.sn-view-btn:hover {
  background: color-mix(in srgb, var(--accent-color) 20%, transparent);
}
.sn-close-btn {
  width: 26px;
  height: 26px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.sn-close-btn:hover {
  background: var(--bg-hover);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.share-toast-enter-active,
.share-toast-leave-active {
  transition: opacity 180ms var(--ease-out), transform 220ms var(--ease-liquid);
}
.share-toast-enter-from,
.share-toast-leave-to {
  opacity: 0;
  transform: translateY(-8px) scale(0.98);
}
</style>
