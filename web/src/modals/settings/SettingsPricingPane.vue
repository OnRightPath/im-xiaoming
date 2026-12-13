<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, ref } from 'vue'
import { DollarSign, Pencil, RefreshCw, Search, Trash2, X } from 'lucide-vue-next'

export interface PricingRule {
  modelPattern: string
  inputPerMUsd: number
  outputPerMUsd: number
  cachePerMUsd?: number
  perTurnUsd?: number
}

export interface PricingSyncStatus {
  source?: string
  intervalHours?: number
  lastSyncAt?: string
  lastSyncCount?: number
}

const props = defineProps<{
  pricing: PricingRule[]
  pricingSync: PricingSyncStatus | null
  syncing: boolean
}>()

const emit = defineEmits<{
  sync: []
  edit: [rule: PricingRule]
  delete: [modelPattern: string]
}>()

type Family = 'all' | 'claude' | 'openai' | 'gemini' | 'deepseek' | 'kimi' | 'other'
const family = ref<Family>('all')
const query = ref('')
const confirmPattern = ref('')
let confirmTimer: ReturnType<typeof setTimeout> | null = null

const families = computed<{ id: Family; label: string }[]>(() => [
  { id: 'all', label: tr("全部") },
  { id: 'claude', label: 'Claude' },
  { id: 'openai', label: tr("GPT / o 系列") },
  { id: 'gemini', label: 'Gemini' },
  { id: 'deepseek', label: 'DeepSeek' },
  { id: 'kimi', label: 'Kimi' },
  { id: 'other', label: tr("其他") },
])

function detectFamily(pattern: string): Exclude<Family, 'all'> {
  const s = pattern.toLowerCase()
  if (s.includes('claude')) return 'claude'
  if (s.includes('gpt') || s.includes('codex') || /\bo[134]\b|^o[134]-/.test(s)) return 'openai'
  if (s.includes('gemini')) return 'gemini'
  if (s.includes('deepseek')) return 'deepseek'
  if (s.includes('kimi') || s.includes('moonshot')) return 'kimi'
  return 'other'
}

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  return props.pricing.filter((p) => {
    const pat = p.modelPattern || ''
    if (family.value !== 'all' && detectFamily(pat) !== family.value) return false
    if (q && !pat.toLowerCase().includes(q)) return false
    return true
  })
})

function formatSyncTime(raw?: string) {
  if (!raw) return tr("待同步")
  const d = new Date(raw)
  return Number.isFinite(d.getTime()) ? d.toLocaleString() : raw
}

function fmtUsd(v?: number) {
  if (!v) return '$0'
  if (v < 0.01) return `$${v.toFixed(4)}`
  if (v < 1) return `$${v.toFixed(3)}`
  return `$${v.toFixed(2)}`
}

function requestDelete(pattern: string) {
  if (confirmPattern.value === pattern) {
    confirmPattern.value = ''
    if (confirmTimer) clearTimeout(confirmTimer)
    emit('delete', pattern)
    return
  }
  confirmPattern.value = pattern
  if (confirmTimer) clearTimeout(confirmTimer)
  confirmTimer = setTimeout(() => {
    confirmPattern.value = ''
    confirmTimer = null
  }, 3200)
}

onBeforeUnmount(() => {
  if (confirmTimer) clearTimeout(confirmTimer)
})
</script>

<template>
  <div class="set-stack">
    <!-- Auto-Sync Telemetry Strip -->
    <div class="set-card sync-strip">
      <div class="sync-left">
        <div class="sync-head">
          <span class="sync-dot" />
          <span class="sync-source">{{ pricingSync?.source || 'llmapiprices.xyz' }}</span>
          <span class="set-tag mono">{{ pricing.length }} {{ tr("条规则") }}</span>
        </div>
        <div class="sync-sub mono"> {{ tr("每") }} {{ pricingSync?.intervalHours || 6 }} {{ tr("小时自动同步 · 上次") }} {{ formatSyncTime(pricingSync?.lastSyncAt) }}
        </div>
      </div>
      <button
        type="button"
        class="glass-pill-btn"
        :disabled="syncing"
        @click="emit('sync')"
      >
        <RefreshCw :size="12.5" :class="{ 'set-spin': syncing }" />
        <span>{{ syncing ? tr("同步中") : tr("立即同步") }}</span>
      </button>
    </div>

    <!-- Search & Vendor Filter -->
    <div class="pricing-filters">
      <div class="set-search-bar">
        <Search :size="14" class="set-search-ic" />
        <input
          v-model="query"
          type="text"
          class="set-search-input mono"
          :placeholder="tr('筛选模型匹配模式，如 claude / gpt-5 / gemini')"
          autocomplete="off"
        />
        <button
          v-if="query"
          type="button"
          class="icon-btn"
          :title="tr('清空搜索')"
          @click="query = ''"
        >
          <X :size="13" />
        </button>
      </div>

      <div class="set-seg-row">
        <button
          v-for="f in families"
          :key="f.id"
          type="button"
          class="set-seg-chip"
          :class="{ active: family === f.id }"
          @click="family = f.id"
        >
          {{ f.label }}
        </button>
      </div>
    </div>

    <!-- Single-Scroll Clean Pricing List -->
    <div v-if="filtered.length > 0" class="set-group">
      <div v-for="p in filtered" :key="p.modelPattern" class="set-row">
        <div class="set-row-left">
          <div class="set-row-body">
            <div class="set-row-title mono">{{ p.modelPattern }}</div>
            <div class="pricing-nums mono">
              <span>{{ tr("输入") }} {{ fmtUsd(p.inputPerMUsd) }}/M</span>
              <span class="num-sep">·</span>
              <span>{{ tr("输出") }} {{ fmtUsd(p.outputPerMUsd) }}/M</span>
              <template v-if="p.cachePerMUsd">
                <span class="num-sep">·</span>
                <span>{{ tr("缓存") }} {{ fmtUsd(p.cachePerMUsd) }}/M</span>
              </template>
              <template v-if="p.perTurnUsd">
                <span class="num-sep">·</span>
                <span>{{ tr("单轮") }} {{ fmtUsd(p.perTurnUsd) }}</span>
              </template>
            </div>
          </div>
        </div>

        <div class="set-row-ops">
          <button
            type="button"
            class="icon-btn"
            :title="tr('编辑规则')"
            @click="emit('edit', p)"
          >
            <Pencil :size="13" />
          </button>
          <button
            type="button"
            class="set-del-btn"
            :class="{ confirming: confirmPattern === p.modelPattern }"
            :title="confirmPattern === p.modelPattern ? tr('再次点击确认删除') : tr('删除规则')"
            @click="requestDelete(p.modelPattern)"
          >
            <Trash2 :size="13" />
            <span v-if="confirmPattern === p.modelPattern">{{ tr("确认删除") }}</span>
          </button>
        </div>
      </div>
    </div>

    <div v-else class="set-empty">
      <DollarSign :size="22" />
      <div class="set-empty-title">{{ tr("无匹配的定价规则") }}</div>
      <div class="set-empty-sub">{{ tr("调整筛选条件，或点击右上角新增覆盖规则") }}</div>
    </div>
  </div>
</template>

<style scoped>
.sync-strip {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 13px 16px;
}

.sync-left {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.sync-head {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.sync-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--success);
  box-shadow: 0 0 8px color-mix(in srgb, var(--success) 56%, transparent);
}

.sync-source {
  font-size: 13.5px;
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.sync-sub {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.pricing-filters {
  display: flex;
  flex-direction: column;
  gap: 9px;
}

.pricing-nums {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.num-sep {
  opacity: 0.45;
}

@media (max-width: 640px) {
  .sync-strip {
    flex-wrap: wrap;
  }
}
</style>
