<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref } from 'vue'
import { Activity, Camera, Hash, ShieldCheck, Lock } from 'lucide-vue-next'
import { useStudioStore } from '@/stores/studio'
import GlassSwitch from './GlassSwitch.vue'

const emit = defineEmits<{
  notify: [message: string, tone?: 'ok' | 'err']
}>()

const studio = useStudioStore()
const togglingPrivacy = ref(false)

type EventFilter = 'all' | 'thread' | 'turn' | 'snapshot' | 'other'
const filter = ref<EventFilter>('all')

const filters = computed<{ id: EventFilter; label: string }[]>(() => [
  { id: 'all', label: tr("全部事件") },
  { id: 'turn', label: tr("对话与工具") },
  { id: 'thread', label: tr("会话变更") },
  { id: 'snapshot', label: tr("工作区快照") },
  { id: 'other', label: tr("其他") },
])

function categoryOf(kind: string): Exclude<EventFilter, 'all'> {
  if (kind.startsWith('turn.') || kind.startsWith('tool.') || kind.startsWith('permission.')) return 'turn'
  if (kind.startsWith('thread.')) return 'thread'
  if (kind.startsWith('snapshot.') || kind.startsWith('workspace.')) return 'snapshot'
  return 'other'
}

function toneOf(kind: string) {
  if (kind.includes('error') || kind.includes('fail') || kind.includes('delete')) return 'danger'
  if (kind.startsWith('snapshot.')) return 'ok'
  if (kind.startsWith('turn.') || kind.startsWith('tool.')) return 'accent'
  return 'neutral'
}

const sandboxLabel = computed(() => {
  const sb = studio.kernelInfo.sandbox
  switch (sb?.posture) {
    case 'admin-direct': return tr('管理员直连')
    case 'development-fallback': return tr('开发降级 · 未隔离')
    case 'disabled': return tr('已关闭')
    case 'blocked': return tr('隔离不可用 · 已阻止')
    case 'bwrap': return tr('bwrap 强隔离')
  }
  if (sb?.bwrapAvailable && sb.mode !== 'disabled') return tr("bwrap 强隔离")
  return sb?.mode || tr('未知')
})

const sandboxHealthy = computed(() => studio.kernelInfo.sandbox?.posture === 'bwrap')

const serverPrivacyEnabled = computed(() => {
  const p = studio.kernelInfo.privacy
  if (!p) return false
  if (typeof p.serverEnabled === 'boolean') return p.serverEnabled
  return Boolean(p.enabled)
})

const privacyEnabled = computed(() => Boolean(studio.kernelInfo.privacy?.enabled))

const privacyLabel = computed(() => {
  const p = studio.kernelInfo.privacy
  if (!serverPrivacyEnabled.value) return tr("服务端未启用")
  if (!p?.enabled) return tr("已关闭")
  return p.healthy ? tr("PasteGuard 运行中") : tr("本地兜底脱敏")
})

const privacyTone = computed(() => {
  const p = studio.kernelInfo.privacy
  if (!p?.enabled) return 'muted'
  return p.healthy ? 'ok' : 'warn'
})

async function togglePrivacy(next: boolean) {
  if (togglingPrivacy.value || !serverPrivacyEnabled.value) return
  togglingPrivacy.value = true
  try {
    await studio.setPrivacyEnabled(next)
    emit('notify', next ? tr("已开启隐私保护") : tr("已关闭隐私保护"), 'ok')
  } catch (err: any) {
    emit('notify', err?.message || tr("更新隐私保护设置失败"), 'err')
  } finally {
    togglingPrivacy.value = false
  }
}

const filteredEvents = computed(() => {
  const list = studio.projected.recentEvents || []
  const reversed = list.slice().reverse()
  if (filter.value === 'all') return reversed
  return reversed.filter((ev) => categoryOf(ev.kind) === filter.value)
})

function formatShortTime(ts?: string) {
  if (!ts) return ''
  const d = new Date(ts)
  if (!Number.isFinite(d.getTime())) return ''
  return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}:${String(d.getSeconds()).padStart(2, '0')}`
}

function formatTokens(n: number) {
  if (!n) return '0'
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`
  return String(n)
}
</script>

<template>
  <div class="set-stack">
    <!-- Balanced 2x2 Telemetry Cards matching MonitorSurface optical language -->
    <div class="kernel-grid">
      <div class="set-card k-card">
        <div class="k-head">
          <span class="k-ic" :class="{ ok: sandboxHealthy }"><ShieldCheck :size="14" /></span>
          <span class="k-label">{{ tr("执行沙箱") }}</span>
          <span class="k-dot" :class="{ ok: sandboxHealthy }" />
        </div>
        <div class="k-val mono">{{ sandboxLabel }}</div>
        <small v-if="studio.kernelInfo.sandbox?.nativeBroker !== undefined" class="k-label">
          {{ studio.kernelInfo.sandbox.nativeBroker ? tr('原生 MCP 服务就绪') : tr('原生 MCP 服务不可用') }}
        </small>
      </div>

      <div class="set-card k-card">
        <div class="k-head">
          <span class="k-ic" :class="privacyTone"><Lock :size="14" /></span>
          <span class="k-label">{{ tr("隐私保护") }}</span>
          <GlassSwitch
            v-if="serverPrivacyEnabled"
            :model-value="privacyEnabled"
            :disabled="togglingPrivacy"
            :label="tr('切换隐私保护')"
            @update:model-value="togglePrivacy"
          />
          <span v-else class="k-dot" :class="privacyTone" />
        </div>
        <div class="k-val mono">{{ privacyLabel }}</div>
      </div>

      <div class="set-card k-card">
        <div class="k-head">
          <span class="k-ic accent"><Hash :size="14" /></span>
          <span class="k-label">{{ tr("事件流序列") }}</span>
        </div>
        <div class="k-val mono">#{{ studio.projected.lastSeq }}</div>
      </div>

      <div class="set-card k-card">
        <div class="k-head">
          <span class="k-ic accent"><Camera :size="14" /></span>
          <span class="k-label">{{ tr("工作区快照") }}</span>
        </div>
        <div class="k-val mono">{{ studio.projected.snapshots.length }} {{ tr("个") }}</div>
      </div>
    </div>

    <!-- Quiet Usage Telemetry Strip -->
    <div class="set-card kernel-usage-strip mono">
      <span>{{ tr("累计 Tokens") }} <strong>{{ formatTokens(studio.projected.usage.tokensTotal) }}</strong></span>
      <span class="ku-sep">·</span>
      <span>{{ tr("未知用量") }} <strong>{{ studio.projected.usage.unknownTokenTurns || 0 }} {{ tr("轮") }}</strong></span>
      <span class="ku-sep">·</span>
      <span>{{ tr("未计价") }} <strong>{{ studio.projected.usage.unpricedTurns || 0 }} {{ tr("轮") }}</strong></span>
      <span class="ku-sep">·</span>
      <span>{{ tr("总轮次") }} <strong>{{ studio.projected.usage.turnsTotal }}</strong></span>
      <span class="ku-sep">·</span>
      <span>{{ tr("累计消费") }} <strong>{{ studio.projected.usage.unpricedTurns ? tr("未完整") : `$${studio.projected.usage.costTotalUsd.toFixed(3)}` }}</strong></span>
    </div>

    <!-- Event Stream Section -->
    <div class="set-sec-head">
      <span class="set-sec-title">{{ tr("不可变事件流") }}</span>
      <span class="ev-count mono">{{ filteredEvents.length }} {{ tr("条") }}</span>
    </div>

    <div class="set-seg-row">
      <button
        v-for="f in filters"
        :key="f.id"
        type="button"
        class="set-seg-chip"
        :class="{ active: filter === f.id }"
        @click="filter = f.id"
      >
        {{ f.label }}
      </button>
    </div>

    <div v-if="filteredEvents.length > 0" class="set-group">
      <div v-for="ev in filteredEvents" :key="ev.seq" class="ev-item mono">
        <span class="ev-dot" :class="toneOf(ev.kind)" />
        <span class="ev-seq">#{{ ev.seq }}</span>
        <span class="ev-kind">{{ ev.kind }}</span>
        <span class="ev-actor">{{ ev.actorId || 'kernel' }}</span>
        <span v-if="ev.ts" class="ev-time">{{ formatShortTime(ev.ts) }}</span>
      </div>
    </div>

    <div v-else class="set-empty">
      <Activity :size="20" />
      <div class="set-empty-title">{{ tr("当前分类暂无事件记录") }}</div>
    </div>
  </div>
</template>

<style scoped>
.kernel-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}

.k-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 13px 15px;
}

.k-head {
  display: flex;
  align-items: center;
  gap: 7px;
}

.k-ic {
  width: 24px;
  height: 24px;
  border-radius: 7px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: var(--mon-subcard-bg);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.k-ic.ok { color: var(--success); background: var(--success-soft); }
.k-ic.warn { color: var(--warn); background: var(--warn-soft); }
.k-ic.accent { color: var(--accent-color); background: color-mix(in srgb, var(--accent-color) 12%, transparent); }

.k-label {
  font-size: 12px;
  font-weight: 550;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  flex: 1;
}

.k-dot {
  width: 6.5px;
  height: 6.5px;
  border-radius: 50%;
  background: var(--vibrancy-text-muted, var(--ink-muted));
}

.k-dot.ok {
  background: var(--success);
  box-shadow: 0 0 7px color-mix(in srgb, var(--success) 56%, transparent);
}

.k-dot.warn {
  background: var(--warn);
}

.k-val {
  font-size: 15px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}

.kernel-usage-strip {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding: 10px 15px;
  font-size: 12px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  font-variant-numeric: tabular-nums;
}

.kernel-usage-strip strong {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-weight: 650;
  margin-left: 4px;
}

.ku-sep {
  opacity: 0.4;
}

.ev-count {
  font-size: 11px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.ev-item {
  position: relative;
  display: flex;
  align-items: center;
  gap: 9px;
  padding: 8px 14px;
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
}

.ev-item + .ev-item::before {
  content: '';
  position: absolute;
  top: 0;
  left: 14px;
  right: 14px;
  height: 1px;
  background: var(--mon-grid-line);
}

.ev-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  flex-shrink: 0;
  background: var(--vibrancy-text-muted, var(--ink-muted));
}

.ev-dot.accent { background: var(--accent-color); }
.ev-dot.ok { background: var(--success); }
.ev-dot.danger { background: var(--danger); }

.ev-seq {
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-weight: 600;
  min-width: 44px;
}

.ev-kind {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.ev-actor {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  max-width: 110px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ev-time {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.72;
  font-size: 10.5px;
}

@media (max-width: 560px) {
  .kernel-grid {
    grid-template-columns: 1fr;
  }
  .ev-time {
    display: none;
  }
}
</style>
