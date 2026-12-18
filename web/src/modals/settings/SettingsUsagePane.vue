<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ChartColumn, ChevronDown, RefreshCw } from 'lucide-vue-next'
import { apiGet } from '@/kernel/protocol'

type Range = '24h' | '7d' | '30d' | 'all'

interface Totals {
  costUsd: number
  inputTokens: number
  outputTokens: number
  cachedReadTokens: number
  turns: number
  unpricedTurns: number
  unknownTokenTurns: number
  durationMs: number
  lastActiveAt?: string
}

interface KeyStat extends Totals {
  key: string
  name?: string
  other?: boolean
}

interface DayStat extends Totals {
  date: string
}

interface UserStat {
  userId: number
  username: string
  displayName: string
  role: string
  disabled: boolean
  quotaLimitDay: number
  error?: string
  totals: Totals
  byAgent: KeyStat[]
  byModel: KeyStat[]
  daily: DayStat[]
}

interface Report {
  range: Range
  since?: string
  until: string
  generatedAt: string
  totals: Totals
  users: UserStat[]
  daily: DayStat[]
}

const ranges = computed<{ id: Range; label: string }[]>(() => [
  { id: '24h', label: tr('24 小时') },
  { id: '7d', label: tr('7 天') },
  { id: '30d', label: tr('30 天') },
  { id: 'all', label: tr('全部') },
])

const range = ref<Range>('24h')
const report = ref<Report | null>(null)
const loading = ref(false)
const error = ref('')
const expanded = ref<number | null>(null)
let disposed = false
let loadVersion = 0

async function load() {
  const version = ++loadVersion
  loading.value = true
  error.value = ''
  try {
    const rep = await apiGet<Report>(`/api/query/admin/usage?range=${range.value}`)
    if (disposed || version !== loadVersion) return
    report.value = rep
  } catch (e) {
    if (disposed || version !== loadVersion) return
    error.value = e instanceof Error && e.message ? e.message : tr('用量统计加载失败')
  } finally {
    if (!disposed && version === loadVersion) loading.value = false
  }
}

watch(range, () => { load() })
onMounted(() => { load() })
onBeforeUnmount(() => { disposed = true })

function toggle(userId: number) {
  expanded.value = expanded.value === userId ? null : userId
}

function fmtUsd(v: number) {
  if (!v) return '$0'
  if (v < 0.01) return `$${v.toFixed(4)}`
  if (v < 1) return `$${v.toFixed(3)}`
  return `$${v.toFixed(2)}`
}

function formatTokens(n: number) {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`
  return String(n)
}

function tokensOf(t: Totals) {
  return t.inputTokens + t.outputTokens
}

function fmtTime(raw?: string) {
  if (!raw) return tr('无活动')
  const d = new Date(raw)
  return Number.isFinite(d.getTime()) ? d.toLocaleString() : raw
}

function avatarOf(u: UserStat) {
  return (u.displayName || u.username || 'U').slice(0, 1).toUpperCase()
}

function subLine(u: UserStat) {
  const quota = u.quotaLimitDay > 0 ? tr('每日额度 ${0}', [`$${u.quotaLimitDay}`]) : tr('不限额')
  return `${quota} · ${tr('最近活跃')} ${fmtTime(u.totals.lastActiveAt)}`
}

const dailyBars = computed(() => {
  const days = report.value?.daily ?? []
  const max = days.reduce((m, d) => Math.max(m, d.costUsd), 0)
  return days.map((d) => ({
    date: d.date,
    pct: max > 0 ? Math.max(d.costUsd > 0 ? 4 : 0, Math.round((d.costUsd / max) * 100)) : 0,
    title: `${d.date} · ${fmtUsd(d.costUsd)} · ${tr('{0} 轮', [d.turns])}`,
  }))
})

const firstDay = computed(() => dailyBars.value[0]?.date ?? '')
const lastDay = computed(() => dailyBars.value[dailyBars.value.length - 1]?.date ?? '')
</script>

<template>
  <div class="set-stack">
    <div class="set-card usage-toolbar">
      <div class="set-seg-row">
        <button
          v-for="r in ranges"
          :key="r.id"
          type="button"
          class="set-seg-chip"
          :class="{ active: range === r.id }"
          :disabled="loading"
          @click="range = r.id"
        >
          {{ r.label }}
        </button>
      </div>
      <button type="button" class="glass-pill-btn" :disabled="loading" @click="load()">
        <RefreshCw :size="12.5" :class="{ 'set-spin': loading }" />
        <span>{{ loading ? tr('统计中') : tr('刷新') }}</span>
      </button>
    </div>

    <div v-if="error" class="set-card usage-error">
      <span>{{ error }}</span>
      <button type="button" class="btn btn-ghost btn-sm" @click="load()">{{ tr('重试') }}</button>
    </div>

    <template v-else-if="report">
      <div class="set-card usage-summary mono">
        <div class="usage-stat">
          <span class="usage-stat-k">{{ tr('总花费') }}</span>
          <strong class="usage-stat-v">{{ fmtUsd(report.totals.costUsd) }}</strong>
          <span v-if="report.totals.unpricedTurns" class="set-tag warn">{{ tr('未完整') }}</span>
        </div>
        <div class="usage-stat">
          <span class="usage-stat-k">{{ tr('总 Tokens') }}</span>
          <strong class="usage-stat-v">{{ formatTokens(tokensOf(report.totals)) }}</strong>
        </div>
        <div class="usage-stat">
          <span class="usage-stat-k">{{ tr('总轮次') }}</span>
          <strong class="usage-stat-v">{{ report.totals.turns }}</strong>
        </div>
        <div class="usage-stat">
          <span class="usage-stat-k">{{ tr('未计价') }}</span>
          <strong class="usage-stat-v">{{ report.totals.unpricedTurns }}</strong>
          <span v-if="report.totals.unknownTokenTurns" class="usage-stat-sub">
            {{ tr('未知用量 {0} 轮', [report.totals.unknownTokenTurns]) }}
          </span>
        </div>
      </div>

      <div v-if="dailyBars.length" class="set-card usage-daily">
        <div class="usage-daily-head">
          <span class="set-sec-title">{{ tr('每日花费') }}</span>
          <span class="usage-daily-sub mono">{{ tr('按 UTC 自然日') }}</span>
        </div>
        <div class="usage-bars">
          <div v-for="d in dailyBars" :key="d.date" class="usage-bar" :title="d.title">
            <span class="usage-bar-fill" :style="{ height: d.pct + '%' }" />
          </div>
        </div>
        <div class="usage-daily-foot mono">
          <span>{{ firstDay }}</span>
          <span>{{ lastDay }}</span>
        </div>
      </div>

      <div v-if="report.users.length" class="set-group">
        <div v-for="u in report.users" :key="u.userId" class="usage-user">
          <div
            class="set-row usage-user-row"
            role="button"
            tabindex="0"
            :aria-expanded="expanded === u.userId"
            @click="toggle(u.userId)"
            @keydown.enter.prevent="toggle(u.userId)"
            @keydown.space.prevent="toggle(u.userId)"
          >
            <div class="set-row-left">
              <span class="set-avatar sm" :class="{ muted: u.disabled }">{{ avatarOf(u) }}</span>
              <div class="set-row-body">
                <div class="set-row-title-line">
                  <span class="set-row-title">{{ u.displayName || u.username }}</span>
                  <span class="usage-handle mono">@{{ u.username }}</span>
                  <span class="set-tag" :class="{ accent: u.role === 'admin' }">
                    {{ u.role === 'admin' ? tr('管理员') : tr('成员') }}
                  </span>
                  <span v-if="u.disabled" class="set-tag danger">{{ tr('已禁用') }}</span>
                  <span v-if="u.error" class="set-tag danger" :title="u.error">{{ tr('日志读取失败') }}</span>
                </div>
                <div class="set-row-sub mono">{{ subLine(u) }}</div>
              </div>
            </div>
            <div class="set-row-ops usage-user-ops mono">
              <span class="usage-cost">{{ fmtUsd(u.totals.costUsd) }}</span>
              <span class="usage-meta">
                {{ formatTokens(tokensOf(u.totals)) }} · {{ tr('{0} 轮', [u.totals.turns]) }}
              </span>
              <ChevronDown :size="14" class="usage-chevron" :class="{ open: expanded === u.userId }" />
            </div>
          </div>

          <div v-if="expanded === u.userId" class="usage-detail">
            <div class="usage-detail-col">
              <div class="usage-detail-title">{{ tr('按代理') }}</div>
              <div v-if="!u.byAgent.length" class="usage-detail-empty">{{ tr('暂无记录') }}</div>
              <div v-for="a in u.byAgent" :key="a.key" class="usage-detail-row mono">
                <span class="usage-detail-name">{{ a.other ? tr('其他') : (a.name || a.key) }}</span>
                <span>{{ fmtUsd(a.costUsd) }}</span>
                <span>{{ tr('{0} 轮', [a.turns]) }}</span>
              </div>
            </div>
            <div class="usage-detail-col">
              <div class="usage-detail-title">{{ tr('按模型') }}</div>
              <div v-if="!u.byModel.length" class="usage-detail-empty">{{ tr('暂无记录') }}</div>
              <div v-for="m in u.byModel" :key="m.key" class="usage-detail-row mono">
                <span class="usage-detail-name">{{ m.other ? tr('其他') : m.key }}</span>
                <span>{{ fmtUsd(m.costUsd) }}</span>
                <span>{{ tr('{0} 轮', [m.turns]) }}</span>
              </div>
            </div>
          </div>
        </div>
      </div>

      <div v-else class="set-empty">
        <ChartColumn :size="22" />
        <div class="set-empty-title">{{ tr('所选时间范围内没有用量') }}</div>
        <div class="set-empty-sub">{{ tr('切换更长的时间范围，或等待新的对话产生用量') }}</div>
      </div>
    </template>

    <div v-else class="set-card usage-loading mono">{{ tr('正在统计用量…') }}</div>
  </div>
</template>

<style scoped>
.usage-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 16px;
  flex-wrap: wrap;
}

.usage-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 16px;
  font-size: 12.5px;
}

.usage-loading {
  padding: 16px;
  font-size: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.usage-summary {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(140px, 1fr));
  gap: 12px;
  padding: 14px 16px;
}

.usage-stat {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.usage-stat-k {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.usage-stat-v {
  font-size: 17px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.usage-stat-sub {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.usage-daily {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 13px 16px;
}

.usage-daily-head,
.usage-daily-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.usage-daily-sub,
.usage-daily-foot {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.usage-bars {
  display: flex;
  align-items: flex-end;
  gap: 3px;
  height: 72px;
  overflow-x: auto;
}

.usage-bar {
  flex: 1 1 6px;
  min-width: 6px;
  height: 100%;
  display: flex;
  align-items: flex-end;
}

.usage-bar-fill {
  width: 100%;
  border-radius: 3px 3px 0 0;
  background: var(--accent, currentColor);
  opacity: 0.72;
}

.usage-user + .usage-user {
  border-top: 1px solid var(--mon-grid-line);
}

.usage-user-row {
  cursor: pointer;
}

.usage-handle {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.usage-user-ops {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}

.usage-cost {
  font-size: 14px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.usage-meta {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  white-space: nowrap;
}

.usage-chevron {
  transition: transform 0.16s ease;
  opacity: 0.6;
}

.usage-chevron.open {
  transform: rotate(180deg);
}

.usage-detail {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: 12px;
  margin: 0 16px 12px;
  padding: 11px 12px;
  border-radius: 12px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}

.usage-detail-col {
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-width: 0;
}

.usage-detail-title {
  font-size: 12px;
  font-weight: 550;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.usage-detail-empty {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.usage-detail-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  gap: 10px;
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
}

.usage-detail-name {
  overflow-wrap: anywhere;
}

@media (max-width: 640px) {
  .usage-user-row {
    flex-wrap: wrap;
    gap: 6px;
  }

  .usage-user-row .set-row-left {
    flex-basis: 100%;
  }
}
</style>
