<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed } from 'vue'
import {
  Activity,
  ArrowUpRight,
  Cpu,
  HardDrive,
  MemoryStick,
  Network,
  Pause,
  Play,
  RefreshCw,
  Thermometer,
} from 'lucide-vue-next'
import {
  buildSparkGeom,
  formatBytes,
  formatRate,
  formatTemp,
  formatUptime,
  metricLevelClass,
  selectPopoverThermalChips,
  tempLevelClass,
  thermalCategoryLabel,
} from '@/utils/hostMetrics'
import { useHostMetrics } from '@/utils/useHostMetrics'

const emit = defineEmits<{
  (e: 'open-detail'): void
}>()

const SPARK_W = 120
const SPARK_W_WIDE = 280
const SPARK_H = 26

const {
  metrics,
  cpuHistory,
  memHistory,
  netRxHistory,
  netTxHistory,
  tempHistory,
  loading,
  refreshing,
  paused,
  errorMsg,
  fetchMetrics,
  togglePause,
} = useHostMetrics()

const cpuSpark = computed(() => buildSparkGeom(cpuHistory.value, 100, SPARK_W, SPARK_H))
const memSpark = computed(() => buildSparkGeom(memHistory.value, 100, SPARK_W, SPARK_H))

const netPeakScale = computed(() => {
  let maxVal = 64 * 1024
  for (const v of netRxHistory.value) if (v > maxVal) maxVal = v
  for (const v of netTxHistory.value) if (v > maxVal) maxVal = v
  return maxVal * 1.18
})

const netRxSpark = computed(() => buildSparkGeom(netRxHistory.value, netPeakScale.value, SPARK_W, SPARK_H))
const netTxSpark = computed(() => buildSparkGeom(netTxHistory.value, netPeakScale.value, SPARK_W, SPARK_H))

const cpuTone = computed(() => metricLevelClass(metrics.value?.cpu?.totalPct ?? 0))
const memTone = computed(() => metricLevelClass(metrics.value?.memory?.usedPct ?? 0))
const diskTone = computed(() => metricLevelClass(metrics.value?.disk?.usedPct ?? 0))

const primaryMount = computed(() => {
  const list = metrics.value?.disk?.mounts || []
  return list.find((m) => m.mount === '/') || list[0] || null
})

const thermal = computed(() => metrics.value?.thermal)
const thermalPrimarySensor = computed(() => {
  const list = thermal.value?.sensors || []
  if (!thermal.value?.available || list.length === 0) return null
  return list.find((s) => s.name === thermal.value?.primary) || list[0] || null
})
const tempTone = computed(() => {
  const s = thermalPrimarySensor.value
  const val = thermal.value?.primaryC
  return tempLevelClass(val, s?.category, s?.highC, s?.critC)
})
const tempPeakScale = computed(() => {
  let maxVal = 100
  for (const v of tempHistory.value) if (v > maxVal) maxVal = v
  if (typeof thermal.value?.primaryC === 'number' && thermal.value.primaryC > maxVal) {
    maxVal = thermal.value.primaryC
  }
  return Math.ceil(maxVal / 5) * 5
})
const tempSpark = computed(() => buildSparkGeom(tempHistory.value, tempPeakScale.value, SPARK_W_WIDE, SPARK_H))
const thermalChips = computed(() =>
  selectPopoverThermalChips(thermal.value?.sensors || [], thermalPrimarySensor.value?.category, 3),
)
</script>

<template>
  <div class="popover-menu mon-pop" role="dialog" :aria-label="tr('服务器实时监测')">
    <div class="mp-head">
      <div class="mp-host">
        <span class="mp-dot" :class="{ paused, err: !!errorMsg }" />
        <span class="mp-hostname">{{ metrics?.hostname || tr("宿主机") }}</span>
        <span v-if="metrics" class="mp-uptime mono">{{ formatUptime(metrics.uptimeSec) }}</span>
      </div>
      <div class="mp-ops">
        <button
          type="button"
          class="mon-icon-btn mp-btn"
          :title="paused ? tr('恢复刷新') : tr('暂停刷新')"
          @click="togglePause"
        >
          <Play v-if="paused" :size="12" />
          <Pause v-else :size="12" />
        </button>
        <button
          type="button"
          class="mon-icon-btn mp-btn"
          :class="{ spinning: refreshing }"
          :title="tr('立即刷新')"
          @click="fetchMetrics(true)"
        >
          <RefreshCw :size="12" />
        </button>
      </div>
    </div>

    <div v-if="loading && !metrics" class="mp-empty">
      <Activity :size="14" class="mp-pulse" />
      <span>{{ tr("正在采样…") }}</span>
    </div>

    <div v-else-if="errorMsg && !metrics" class="mp-empty err">
      <span>{{ errorMsg }}</span>
      <button type="button" class="btn btn-sm btn-outline" @click="fetchMetrics(true)">{{ tr("重试") }}</button>
    </div>

    <template v-else-if="metrics">
      <div class="mp-grid">
        <!-- CPU -->
        <div class="mp-cell">
          <div class="mp-cell-top">
            <span class="mp-lbl"><Cpu :size="11.5" />CPU</span>
            <span class="mp-val mono" :class="cpuTone">{{ metrics.cpu.totalPct.toFixed(1) }}%</span>
          </div>
          <svg :viewBox="`0 0 ${SPARK_W} ${SPARK_H}`" preserveAspectRatio="none" class="mp-spark">
            <path :d="cpuSpark.area" class="mp-area" :class="cpuTone || 'accent'" />
            <path :d="cpuSpark.line" class="mp-line" :class="cpuTone || 'accent'" vector-effect="non-scaling-stroke" />
          </svg>
          <div class="mp-sub mono">{{ metrics.numCpu }} {{ tr("核 · I/O") }} {{ metrics.cpu.iowaitPct.toFixed(1) }}%</div>
        </div>

        <!-- Memory -->
        <div class="mp-cell">
          <div class="mp-cell-top">
            <span class="mp-lbl"><MemoryStick :size="11.5" />{{ tr("内存") }}</span>
            <span class="mp-val mono" :class="memTone">{{ metrics.memory.usedPct.toFixed(1) }}%</span>
          </div>
          <svg :viewBox="`0 0 ${SPARK_W} ${SPARK_H}`" preserveAspectRatio="none" class="mp-spark">
            <path :d="memSpark.area" class="mp-area" :class="memTone || 'accent'" />
            <path :d="memSpark.line" class="mp-line" :class="memTone || 'accent'" vector-effect="non-scaling-stroke" />
          </svg>
          <div class="mp-sub mono">
            {{ formatBytes(metrics.memory.usedBytes) }} / {{ formatBytes(metrics.memory.totalBytes) }}
          </div>
        </div>

        <!-- Network -->
        <div class="mp-cell">
          <div class="mp-cell-top">
            <span class="mp-lbl"><Network :size="11.5" />{{ tr("网络") }}</span>
            <span class="mp-net-rx mono">↓{{ formatRate(metrics.network.rxBytesPerSec) }}</span>
          </div>
          <svg :viewBox="`0 0 ${SPARK_W} ${SPARK_H}`" preserveAspectRatio="none" class="mp-spark">
            <path :d="netRxSpark.area" class="mp-area accent" />
            <path :d="netRxSpark.line" class="mp-line accent" vector-effect="non-scaling-stroke" />
            <path :d="netTxSpark.line" class="mp-line success" vector-effect="non-scaling-stroke" />
          </svg>
          <div class="mp-sub mono">↑{{ formatRate(metrics.network.txBytesPerSec) }}</div>
        </div>

        <!-- Primary Disk -->
        <div
          class="mp-cell"
          :title="tr('读 {0} · 写 {1}', [formatRate(metrics.disk.readBytesPerSec), formatRate(metrics.disk.writeBytesPerSec)])"
        >
          <div class="mp-cell-top">
            <span class="mp-lbl"><HardDrive :size="11.5" />{{ tr("硬盘") }}</span>
            <span class="mp-val mono" :class="diskTone">{{ metrics.disk.usedPct.toFixed(1) }}%</span>
          </div>
          <div class="mp-disk-track">
            <div
              class="mp-disk-fill"
              :class="diskTone || 'accent'"
              :style="{ width: `${Math.min(100, metrics.disk.usedPct)}%` }"
            />
          </div>
          <div class="mp-sub mono">
            <template v-if="primaryMount">{{ tr("可用") }} {{ formatBytes(primaryMount.freeBytes) }}</template>
            <template v-else>{{ tr("读") }} {{ formatRate(metrics.disk.readBytesPerSec) }}</template>
          </div>
        </div>

        <!-- Thermal -->
        <div v-if="thermal?.available && thermalPrimarySensor" class="mp-cell mp-cell-wide">
          <div class="mp-cell-top">
            <span class="mp-lbl">
              <Thermometer :size="11.5" />{{ tr("温度") }}
              <span class="mp-temp-src mono">{{ thermalCategoryLabel(thermalPrimarySensor.category) }}</span>
            </span>
            <span class="mp-val mono" :class="tempTone">{{ formatTemp(thermal.primaryC) }}</span>
          </div>
          <svg :viewBox="`0 0 ${SPARK_W_WIDE} ${SPARK_H}`" preserveAspectRatio="none" class="mp-spark">
            <path :d="tempSpark.area" class="mp-area" :class="tempTone || 'accent'" />
            <path :d="tempSpark.line" class="mp-line" :class="tempTone || 'accent'" vector-effect="non-scaling-stroke" />
          </svg>
          <div class="mp-sub mono mp-temp-chips">
            <template v-if="thermalChips.length > 0">
              <span
                v-for="s in thermalChips"
                :key="s.id"
                class="mp-temp-chip"
                :class="tempLevelClass(s.tempC, s.category, s.highC, s.critC)"
              >
                {{ thermalCategoryLabel(s.category) }} {{ formatTemp(s.tempC, 0) }}
              </span>
            </template>
            <template v-else>
              {{ thermalPrimarySensor.name }} · {{ tr("{0} 个传感器", [thermal.sensors.length]) }}
            </template>
          </div>
        </div>
      </div>

      <div class="mp-foot">
        <span class="mp-load mono">
          Load {{ metrics.load1.toFixed(2) }} · {{ metrics.load5.toFixed(2) }} · {{ metrics.load15.toFixed(2) }}
        </span>
        <button type="button" class="mp-detail-link" @click="emit('open-detail')">
          <span>{{ tr("详细视图") }}</span>
          <ArrowUpRight :size="11.5" />
        </button>
      </div>
    </template>
  </div>
</template>

<style scoped>
.mon-pop {
  position: absolute;
  top: calc(100% + 8px);
  right: 0;
  width: min(calc(340px * var(--ui-scale)), calc(100vw - 20px));
  padding: 11px;
  display: flex;
  flex-direction: column;
  gap: 9px;
  z-index: 42;
}

.mp-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 0 2px;
}
.mp-host {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.mp-dot {
  width: 6.5px;
  height: 6.5px;
  border-radius: 50%;
  background: var(--success);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--success) 20%, transparent);
  flex-shrink: 0;
}
.mp-dot.paused {
  background: var(--ink-muted);
  box-shadow: none;
}
.mp-dot.err {
  background: var(--danger);
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--danger) 22%, transparent);
}
.mp-hostname {
  font-size: var(--ui-font-control);
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.mp-uptime {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
}
.mp-ops {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  flex-shrink: 0;
}
.mp-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(30px * var(--ui-scale));
  height: calc(30px * var(--ui-scale));
  border-radius: 7px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: transparent;
  border: 1px solid transparent;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out), filter 150ms var(--ease-out);
}
.mp-btn:hover {
  background: color-mix(in srgb, var(--glass-tint) 42%, transparent);
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.mp-btn.spinning svg {
  animation: mpSpin 320ms var(--ease-tactile);
}
@keyframes mpSpin {
  from { transform: rotate(0deg); }
  to { transform: rotate(360deg); }
}

.mp-empty {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 20px 8px;
  font-size: var(--ui-font-control);
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.mp-empty.err {
  flex-direction: column;
  color: var(--danger);
}
.mp-pulse {
  color: var(--accent-color);
}

.mp-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 7px;
}

.mp-cell {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 8px 9px;
  border-radius: 10px;
  background: color-mix(in srgb, var(--glass-tint) 36%, transparent);
  border: 1px solid color-mix(in srgb, var(--glass-border) 66%, transparent);
  min-width: 0;
}
.mp-cell-wide {
  grid-column: 1 / -1;
}
.mp-temp-src {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.mp-temp-chips {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
}
.mp-temp-chip {
  white-space: nowrap;
}
.mp-temp-chip.warn { color: var(--warn); }
.mp-temp-chip.danger { color: var(--danger); }
.mp-cell-top {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 4px;
}
.mp-lbl {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--ui-font-sub);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
}
.mp-val {
  font-size: var(--ui-font-title);
  font-weight: 600;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-variant-numeric: tabular-nums;
}
.mp-val.warn { color: var(--warn); }
.mp-val.danger { color: var(--danger); }

.mp-net-rx {
  font-size: var(--ui-font-sub);
  font-weight: 600;
  color: var(--accent-color);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.mp-spark {
  width: 100%;
  height: 26px;
  display: block;
}
.mp-area.accent { fill: color-mix(in srgb, var(--accent-color) 16%, transparent); }
.mp-area.warn { fill: color-mix(in srgb, var(--warn) 18%, transparent); }
.mp-area.danger { fill: color-mix(in srgb, var(--danger) 18%, transparent); }

.mp-line {
  fill: none;
  stroke-width: 1.5;
  stroke-linecap: round;
  stroke-linejoin: round;
}
.mp-line.accent { stroke: var(--accent-color); }
.mp-line.success { stroke: var(--success); }
.mp-line.warn { stroke: var(--warn); }
.mp-line.danger { stroke: var(--danger); }

.mp-disk-track {
  height: 5px;
  margin: 11px 0 10px;
  border-radius: 99px;
  background: color-mix(in srgb, var(--ink-primary) 10%, transparent);
  overflow: hidden;
}
.mp-disk-fill {
  height: 100%;
  border-radius: 99px;
  transition: width 300ms var(--ease-liquid);
}
.mp-disk-fill.accent { background: var(--accent-color); }
.mp-disk-fill.warn { background: var(--warn); }
.mp-disk-fill.danger { background: var(--danger); }

.mp-sub {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  font-variant-numeric: tabular-nums;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mp-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 5px 2px 0;
  border-top: 1px solid color-mix(in srgb, var(--glass-border) 55%, transparent);
}
.mp-load {
  font-size: var(--ui-font-meta);
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  font-variant-numeric: tabular-nums;
}
.mp-detail-link {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-height: calc(30px * var(--ui-scale));
  padding: 3px 8px;
  border-radius: 7px;
  font-size: var(--ui-font-sub);
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: transparent;
  transition: color 140ms var(--ease-out), background 140ms var(--ease-out);
}
.mp-detail-link:hover {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}
</style>
