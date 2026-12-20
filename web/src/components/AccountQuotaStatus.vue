<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onMounted, onUnmounted, watch } from 'vue'
import { getActivePinia } from 'pinia'
import { useAuthStore } from '@/stores/auth'
import AccountQuotaBar, { type QuotaWindow } from './AccountQuotaBar.vue'
import {
  fetchAccountQuota,
  getQuotaSnapshot,
  isQuotaLoading,
  providerDisplayName,
  resolveQuotaProvider,
  selectDisplayedGroups,
  supportsResetCardsProvider,
  type QuotaGroupData,
} from './useAccountQuota'

const props = withDefaults(
  defineProps<{
    backend: string
    agentId?: string
    agentName?: string
    model?: string
    visible?: boolean
    active?: boolean
  }>(),
  {
    visible: true,
    active: false,
  },
)

const auth = getActivePinia() ? useAuthStore() : null
const isAdmin = computed(() => auth?.user?.role === 'admin')

const emit = defineEmits<{
  toggle: []
}>()

let timer: ReturnType<typeof setInterval> | undefined

const normalizedProvider = computed(() =>
  resolveQuotaProvider(props.backend, props.agentId, props.agentName),
)

const supported = computed(() => normalizedProvider.value !== '')

const providerName = computed(() =>
  providerDisplayName(normalizedProvider.value, props.agentName, props.backend),
)

const snapshot = computed(() =>
  getQuotaSnapshot(normalizedProvider.value, props.agentId || ''),
)

const loading = computed(() =>
  isQuotaLoading(normalizedProvider.value, props.agentId || ''),
)

const displayedGroups = computed<QuotaGroupData[]>(() =>
  selectDisplayedGroups(normalizedProvider.value, snapshot.value?.groups || [], props.model),
)

const triggerTitle = computed(() =>
  isAdmin.value && supportsResetCardsProvider(normalizedProvider.value)
    ? tr('点击查看刷新时间与重置卡')
    : tr('点击查看额度刷新时间'),
)

function windowsFor(group: QuotaGroupData): QuotaWindow[] {
  const windows: QuotaWindow[] = [
    { label: tr('5小时剩余'), shortLabel: '5h', remaining: group.fiveHour?.remaining ?? null, resetAt: group.fiveHour?.resetAt },
    { label: tr('7天剩余'), shortLabel: '7d', remaining: group.week?.remaining ?? null, resetAt: group.week?.resetAt },
  ]
  return group.fiveHour || group.week ? windows.filter((w) => w.remaining != null) : windows
}

async function refresh(force = false) {
  if (!supported.value || props.visible === false) return
  try {
    await fetchAccountQuota(normalizedProvider.value, props.agentId || '', force)
  } catch {
    // Keep last successful reading during transient CLI probe errors.
  }
}

watch(
  () => [normalizedProvider.value, props.agentId || '', props.visible !== false],
  () => {
    void refresh(false)
  },
  { immediate: true },
)

defineExpose({ refresh })

function onVisibilityChange() {
  if (document.visibilityState === 'visible') {
    void refresh(false)
  }
}

onMounted(() => {
  document.addEventListener('visibilitychange', onVisibilityChange)
  timer = setInterval(() => {
    if (document.visibilityState === 'visible') {
      void refresh(false)
    }
  }, 60_000)
})

onUnmounted(() => {
  document.removeEventListener('visibilitychange', onVisibilityChange)
  if (timer) clearInterval(timer)
})
</script>

<template>
  <button
    v-if="supported && visible !== false"
    type="button"
    class="account-quota-trigger"
    :class="{ loading, active }"
    :title="triggerTitle"
    :aria-expanded="Boolean(active)"
    aria-haspopup="dialog"
    @click="emit('toggle')"
  >
    <span v-if="!displayedGroups.some(g => g.fiveHour || g.week)">{{ tr('账号额度') }}</span>
    <AccountQuotaBar
      v-for="group in displayedGroups"
      :key="group.name || normalizedProvider"
      :label="group.name ? `${providerName} · ${group.name}` : providerName"
      :unavailable-label="loading ? tr('获取中') : tr('暂无数据')"
      :windows="windowsFor(group)"
    />
  </button>
</template>

<style scoped>
.account-quota-trigger {
  display: inline-flex;
  align-items: center;
  height: 26px;
  padding: 0 7px;
  border-radius: var(--radius-sm);
  background: transparent;
  background-clip: padding-box;
  border: 1px solid transparent;
  box-shadow: none;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  cursor: pointer;
  flex: 0 0 auto;
  transition: background 140ms var(--ease-out), border-color 140ms var(--ease-out), opacity 140ms var(--ease-out);
}
.account-quota-trigger:hover,
.account-quota-trigger.active {
  background: color-mix(in srgb, var(--glass-tint) 36%, transparent);
  border-color: color-mix(in srgb, var(--glass-border) 68%, transparent);
}
.account-quota-trigger.active {
  border-color: color-mix(in srgb, var(--accent-color) 38%, var(--glass-border));
}
.account-quota-trigger.loading {
  opacity: 0.72;
}

@media (max-width: 768px) {
  .account-quota-trigger {
    height: 36px;
    padding: 0 4px;
    gap: 8px;
  }
}

@media (hover: none) {
  .account-quota-trigger:hover {
    transform: none;
  }
}
</style>
