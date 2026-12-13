<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getActivePinia } from 'pinia'
import { Clock, Loader2, RefreshCw, RotateCcw } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import { useAuthStore } from '@/stores/auth'
import {
  consumeAccountResetCard,
  fetchAccountQuota,
  formatCardExpiry,
  formatResetCardTitle,
  formatResetSchedule,
  getQuotaSnapshot,
  isQuotaLoading,
  orderDetailGroups,
  providerDisplayName,
  resolveQuotaProvider,
  supportsResetCardsProvider,
  type QuotaGroupData,
  type QuotaWindowData,
  type ResetCardItem,
} from './useAccountQuota'

const props = defineProps<{
  backend: string
  agentId?: string
  agentName?: string
  model?: string
  embedded?: boolean
}>()

const auth = getActivePinia() ? useAuthStore() : null
const isAdmin = computed(() => auth?.user?.role === 'admin')

const nowMs = ref(Date.now())
const confirmingCardId = ref<string | null>(null)
const consumingCardId = ref<string | null>(null)
const feedback = ref<{ tone: 'ok' | 'warn' | 'err'; text: string } | null>(null)
let clockTimer: ReturnType<typeof setInterval> | null = null

const normalizedProvider = computed(() =>
  resolveQuotaProvider(props.backend, props.agentId, props.agentName),
)

const title = computed(() =>
  providerDisplayName(normalizedProvider.value, props.agentName, props.backend),
)

const snapshot = computed(() =>
  getQuotaSnapshot(normalizedProvider.value, props.agentId || ''),
)

const loading = computed(() =>
  isQuotaLoading(normalizedProvider.value, props.agentId || ''),
)

const detailGroups = computed<QuotaGroupData[]>(() => {
  const groups = snapshot.value?.groups || []
  if (!groups.length) return [{}]
  return orderDetailGroups(normalizedProvider.value, groups, props.model)
})

const resetCards = computed(() => (isAdmin.value ? snapshot.value?.resetCards : undefined))

const showResetCardsSection = computed(() =>
  isAdmin.value && (Boolean(resetCards.value) || supportsResetCardsProvider(normalizedProvider.value)),
)

const canConsumeResetCards = computed(() =>
  isAdmin.value && Boolean(resetCards.value?.canConsume),
)

const resetCardBadge = computed(() => {
  const rc = resetCards.value
  if (!rc) return loading.value ? tr('获取中') : '—'
  if (rc.state === 'auth_required') return tr('需登录')
  if (rc.state === 'unavailable') return tr('暂不可用')
  return tr('{0} 张可用', [rc.availableCount])
})

interface WindowRow {
  key: string
  label: string
  window?: QuotaWindowData
}

function rowsForGroup(group: QuotaGroupData): WindowRow[] {
  const all: WindowRow[] = [
    { key: '5h', label: tr('5 小时剩余'), window: group.fiveHour },
    { key: '7d', label: tr('7 天剩余'), window: group.week },
  ]
  return group.fiveHour || group.week ? all.filter((r) => r.window != null) : all
}

function clampPct(value: number): number {
  return Math.max(0, Math.min(100, value))
}

function levelClass(window?: QuotaWindowData): string {
  if (!window || !Number.isFinite(window.remaining)) return 'is-unavailable'
  if (window.remaining <= 15) return 'is-critical'
  if (window.remaining <= 35) return 'is-warn'
  return 'is-ok'
}

function scheduleText(window?: QuotaWindowData): string {
  if (!window) return loading.value ? tr('获取中') : tr('暂无数据')
  const formatted = formatResetSchedule(window.resetAt, nowMs.value)
  if (formatted) return formatted
  if (window.remaining >= 100) return tr('额度满额，消耗后开始计窗')
  return tr('暂无刷新时间')
}

async function refresh(force = true) {
  if (!normalizedProvider.value) return
  try {
    await fetchAccountQuota(normalizedProvider.value, props.agentId || '', force)
  } catch {
    // Keep existing snapshot on transient error.
  }
}

function startConfirm(cardId: string) {
  if (!canConsumeResetCards.value) return
  feedback.value = null
  confirmingCardId.value = cardId
}

function cancelConfirm() {
  confirmingCardId.value = null
}

async function confirmConsume(cardId: string) {
  if (!canConsumeResetCards.value || !normalizedProvider.value || consumingCardId.value !== null) return
  consumingCardId.value = cardId || '__next__'
  confirmingCardId.value = null
  feedback.value = null
  try {
    const res = await consumeAccountResetCard(
      normalizedProvider.value,
      props.agentId || '',
      cardId,
    )
    if (res.outcome === 'reset') {
      feedback.value = { tone: 'ok', text: res.message || tr('重置卡已使用，额度已刷新') }
    } else {
      feedback.value = { tone: 'warn', text: res.message || tr('本次未消耗重置卡') }
    }
  } catch (err) {
    const msg = err instanceof Error && err.message ? err.message : tr('重置卡使用失败')
    feedback.value = { tone: 'err', text: msg }
  } finally {
    consumingCardId.value = null
  }
}

function canUseCard(card: ResetCardItem): boolean {
  return Boolean(canConsumeResetCards.value && card.consumable)
}

watch(isAdmin, (admin) => {
  if (!admin) {
    confirmingCardId.value = null
    consumingCardId.value = null
    feedback.value = null
  }
})

watch(
  () => [normalizedProvider.value, props.agentId || ''],
  () => {
    confirmingCardId.value = null
    consumingCardId.value = null
    feedback.value = null
    if (normalizedProvider.value) {
      void fetchAccountQuota(normalizedProvider.value, props.agentId || '', false).catch(() => {})
    }
  },
  { immediate: true },
)

onMounted(() => {
  nowMs.value = Date.now()
  clockTimer = setInterval(() => {
    nowMs.value = Date.now()
  }, 30_000)
})

onBeforeUnmount(() => {
  if (clockTimer) {
    clearInterval(clockTimer)
    clockTimer = null
  }
})
</script>

<template>
  <div class="quota-detail" :class="{ embedded }" role="group" :aria-label="tr('账户额度详情')">
    <div class="qd-head">
      <div class="qd-title-wrap">
        <span class="qd-title">{{ title }}</span>
      </div>
      <button
        type="button"
        class="qd-refresh-btn"
        :disabled="loading"
        :title="tr('刷新额度')"
        @click="refresh(true)"
      >
        <RefreshCw :size="12" :class="{ spin: loading }" />
      </button>
    </div>

    <div class="qd-groups">
      <div
        v-for="(group, gIdx) in detailGroups"
        :key="group.name || gIdx"
        class="qd-group"
      >
        <div v-if="detailGroups.length > 1 && group.name" class="qd-group-name">
          {{ group.name }}
        </div>
        <div
          v-for="row in rowsForGroup(group)"
          :key="row.key"
          class="qd-window"
          :class="levelClass(row.window)"
        >
          <div class="qd-window-top">
            <span class="qd-window-label">{{ row.label }}</span>
            <span class="qd-window-val mono">
              {{ row.window != null ? `${Math.round(clampPct(row.window.remaining))}%` : '—' }}
            </span>
          </div>
          <div class="qd-track" role="progressbar" :aria-label="row.label" :aria-valuenow="row.window != null ? Math.round(clampPct(row.window.remaining)) : undefined" aria-valuemin="0" aria-valuemax="100">
            <span
              v-if="row.window != null"
              class="qd-fill"
              :style="{ width: `${clampPct(row.window.remaining)}%` }"
            />
          </div>
          <div class="qd-reset-row">
            <Clock :size="11" class="qd-clock-ic" />
            <span class="qd-reset-text">{{ scheduleText(row.window) }}</span>
          </div>
        </div>
      </div>
    </div>

    <template v-if="showResetCardsSection">
      <div class="qd-sep" />
      <details class="qd-cards-section" @toggle="cancelConfirm">
        <summary class="qd-cards-head">
          <span class="qd-cards-title">
            <RotateCcw :size="12" class="qd-cards-ic" />
            <span>{{ tr('重置卡') }}</span>
          </span>
          <span
            class="qd-cards-badge mono"
            :class="{
              'has-cards': resetCards?.state === 'available' && (resetCards.availableCount || 0) > 0,
              'needs-auth': resetCards?.state === 'auth_required',
            }"
          >
            {{ resetCardBadge }}
          </span>
        </summary>

        <div v-if="feedback" class="qd-feedback" :class="`tone-${feedback.tone}`" role="status">
          {{ feedback.text }}
        </div>

        <div v-if="!resetCards" class="qd-empty">
          {{ loading ? tr('正在获取重置卡…') : tr('暂无重置卡数据') }}
        </div>

        <div v-else-if="resetCards.state === 'auth_required'" class="qd-empty">
          {{ tr('当前以 API Key 读取额度，在宿主机执行 mcode login 后可查看并使用重置卡') }}
        </div>

        <div v-else-if="resetCards.state === 'unavailable'" class="qd-empty">
          {{ tr('暂无法读取重置卡信息，可稍后刷新重试') }}
        </div>

        <div v-else-if="(resetCards.cards?.length || 0) > 0" class="qd-card-list">
          <div
            v-for="card in resetCards.cards"
            :key="card.id"
            class="qd-card-item"
          >
            <div class="qd-card-info">
              <div class="qd-card-name">{{ formatResetCardTitle(card, normalizedProvider) }}</div>
              <div class="qd-card-exp">{{ formatCardExpiry(card.expiresAt, nowMs) }}</div>
            </div>

            <div v-if="canUseCard(card)" class="qd-card-ops">
              <template v-if="consumingCardId === card.id">
                <span class="qd-busy">
                  <Loader2 :size="12" class="spin" />
                  <span>{{ tr('重置中') }}</span>
                </span>
              </template>
              <template v-else-if="confirmingCardId === card.id">
                <button
                  type="button"
                  class="qd-act-btn confirm"
                  :disabled="consumingCardId !== null"
                  @click="confirmConsume(card.id)"
                >
                  {{ tr('确认使用') }}
                </button>
                <button
                  type="button"
                  class="qd-act-btn ghost"
                  :disabled="consumingCardId !== null"
                  @click="cancelConfirm"
                >
                  {{ tr('取消') }}
                </button>
              </template>
              <template v-else>
                <button
                  type="button"
                  class="qd-act-btn"
                  :disabled="consumingCardId !== null"
                  @click="startConfirm(card.id)"
                >
                  {{ tr('使用') }}
                </button>
              </template>
            </div>
          </div>
        </div>

        <div v-else-if="resetCards.availableCount > 0" class="qd-card-item">
          <div class="qd-card-info">
            <div class="qd-card-name">{{ tr('额度重置卡') }}</div>
            <div class="qd-card-exp">{{ tr('可用 {0} 张', [resetCards.availableCount]) }}</div>
          </div>
          <div v-if="canConsumeResetCards" class="qd-card-ops">
            <template v-if="consumingCardId === '__next__'">
              <span class="qd-busy">
                <Loader2 :size="12" class="spin" />
                <span>{{ tr('重置中') }}</span>
              </span>
            </template>
            <template v-else-if="confirmingCardId === '__next__'">
              <button
                type="button"
                class="qd-act-btn confirm"
                :disabled="consumingCardId !== null"
                @click="confirmConsume('')"
              >
                {{ tr('确认使用') }}
              </button>
              <button
                type="button"
                class="qd-act-btn ghost"
                :disabled="consumingCardId !== null"
                @click="cancelConfirm"
              >
                {{ tr('取消') }}
              </button>
            </template>
            <template v-else>
              <button
                type="button"
                class="qd-act-btn"
                :disabled="consumingCardId !== null"
                @click="startConfirm('__next__')"
              >
                {{ tr('使用') }}
              </button>
            </template>
          </div>
        </div>

        <div v-else class="qd-empty">
          {{ tr('当前无可用重置卡') }}
        </div>
      </details>
    </template>
  </div>
</template>

<style scoped>
.quota-detail {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 4px 4px 2px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.quota-detail.embedded {
  margin-top: 8px;
  padding: 10px;
  border-radius: 12px;
  background: color-mix(in srgb, var(--glass-tint) 24%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 68%, transparent);
}
.qd-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 0 2px;
}
.qd-title-wrap {
  display: flex;
  align-items: baseline;
  gap: 7px;
  min-width: 0;
}
.qd-title {
  font-size: var(--ui-font-control);
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.qd-refresh-btn {
  width: calc(30px * var(--ui-scale));
  height: calc(30px * var(--ui-scale));
  border-radius: var(--radius-xs);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex-shrink: 0;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
}
.qd-refresh-btn:hover:not(:disabled) {
  background: var(--bg-hover);
  color: var(--accent-color);
}
.qd-refresh-btn:disabled {
  opacity: 0.55;
}

.qd-groups {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.qd-group {
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.qd-group + .qd-group {
  padding-top: 8px;
  border-top: 1px solid color-mix(in srgb, var(--glass-border) 52%, transparent);
}
.qd-group-name {
  font-size: var(--ui-font-meta);
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  padding: 0 2px;
}
.qd-window {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 4px 2px;
}
.qd-window-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.qd-window-label {
  font-size: var(--ui-font-sub);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.qd-window-val {
  font-size: calc(17px * var(--ui-scale));
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.qd-window.is-warn .qd-window-val {
  color: var(--warn);
}
.qd-window.is-critical .qd-window-val {
  color: var(--danger);
}
.qd-window.is-unavailable .qd-window-val {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.qd-track {
  position: relative;
  width: 100%;
  height: 3px;
  border-radius: var(--radius-pill);
  background: var(--quota-track-bg);
  overflow: hidden;
}
.qd-fill {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: currentColor;
  transition: width 300ms var(--ease-out), background 220ms var(--ease-out);
}
.qd-window.is-warn .qd-fill {
  background: var(--quota-fill-warn);
}
.qd-window.is-critical .qd-fill {
  background: var(--quota-fill-crit);
}
.qd-reset-row {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  line-height: 1.35;
}
.qd-clock-ic {
  flex-shrink: 0;
  opacity: 0.78;
}
.qd-reset-text {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.qd-sep {
  height: 1px;
  background: color-mix(in srgb, var(--glass-border) 68%, transparent);
}
.qd-cards-head::after { content: '⌄'; }
.qd-cards-section[open] .qd-cards-head::after { transform: rotate(180deg); }
.qd-cards-section[open] .qd-cards-head { margin-bottom: 8px; }
.qd-cards-head {
  cursor: pointer;
  min-height: 32px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 0 2px;
}
.qd-cards-title {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--ui-font-sub);
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.qd-cards-ic {
  opacity: 0.8;
}
.qd-cards-badge {
  margin-left: auto;
  font-size: var(--ui-font-meta);
  font-weight: 600;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.qd-cards-badge.has-cards {
  color: var(--accent-color);
}
.qd-cards-badge.needs-auth {
  color: var(--warn);
}

.qd-feedback {
  padding: 8px 10px;
  border-radius: 9px;
  font-size: var(--ui-font-sub);
  line-height: 1.4;
}
.qd-feedback.tone-ok {
  background: var(--success-soft);
  color: var(--success);
}
.qd-feedback.tone-warn {
  background: var(--warn-soft);
  color: var(--warn);
}
.qd-feedback.tone-err {
  background: var(--danger-soft);
  color: var(--danger);
}

.qd-empty {
  padding: 9px 11px;
  border-radius: 10px;
  font-size: var(--ui-font-sub);
  line-height: 1.45;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: color-mix(in srgb, var(--glass-tint) 18%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 50%, transparent);
}

.qd-card-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 180px;
  overflow-y: auto;
}
.qd-card-item {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 10px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--glass-tint) 24%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 62%, transparent);
}
.qd-card-info {
  min-width: 0;
  flex: 1;
}
.qd-card-name {
  font-size: var(--ui-font-sub);
  font-weight: 550;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.qd-card-exp {
  margin-top: 2px;
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.qd-card-ops {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
}
.qd-act-btn {
  min-height: calc(30px * var(--ui-scale));
  padding: 0 11px;
  border-radius: var(--radius-pill);
  font-size: var(--ui-font-sub);
  font-weight: 550;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: color-mix(in srgb, var(--glass-tint) 42%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border-strong) 80%, transparent);
  transition: background 140ms var(--ease-out), border-color 140ms var(--ease-out), color 140ms var(--ease-out);
}
.qd-act-btn:hover:not(:disabled) {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 42%, transparent);
  color: var(--accent-color);
}
.qd-act-btn.confirm {
  color: #ffffff;
  background: var(--accent-color);
  border-color: transparent;
}
.qd-act-btn.confirm:hover:not(:disabled) {
  opacity: 0.92;
  color: #ffffff;
}
.qd-act-btn.ghost {
  background: transparent;
  border-color: transparent;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  padding: 0 6px;
}
.qd-act-btn.ghost:hover:not(:disabled) {
  background: var(--bg-hover);
  border-color: transparent;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.qd-act-btn:disabled {
  opacity: 0.45;
}
.qd-busy {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.spin {
  animation: qd-spin 1s linear infinite;
}
@keyframes qd-spin {
  to { transform: rotate(360deg); }
}
</style>
