<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref } from 'vue'
import {
  Activity,
  ArrowDown,
  ArrowUp,
  ChevronDown,
  Cpu,
  HardDrive,
  MemoryStick,
  Network,
  Pause,
  Play,
  RefreshCw,
  Server,
  Thermometer,
} from 'lucide-vue-next'
import {
  buildSparkGeom as buildSharedSparkGeom,
  formatBitsRate,
  formatBytes,
  formatRate,
  formatTemp,
  formatUptime,
  metricLevelClass,
  selectSummaryThermalSensors,
  tempLevelClass,
  thermalBarPct,
  thermalCategoryLabel,
} from '@/utils/hostMetrics'
import { useHostMetrics } from '@/utils/useHostMetrics'

const SVG_W = 320
const SVG_H = 64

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
const showIfaces = ref(false)
const showAllSensors = ref(false)

const levelClass = metricLevelClass

function shortCPUModel(model: string): string {
  if (!model) return ''
  return model
    .replace(/\(R\)|\(TM\)|CPU|Processor|with Radeon.*|w\/ Radeon.*/gi, '')
    .replace(/\s+/g, ' ')
    .trim()
}

function buildSparkGeom(series: number[], maxVal: number) {
  return buildSharedSparkGeom(series, maxVal, SVG_W, SVG_H, 6, 4)
}

const cpuSpark = computed(() => buildSparkGeom(cpuHistory.value, 100))
const memSpark = computed(() => buildSparkGeom(memHistory.value, 100))

const netPeakScale = computed(() => {
  let maxVal = 64 * 1024 // 64 KB/s floor so idle trickle stays grounded
  for (const v of netRxHistory.value) if (v > maxVal) maxVal = v
  for (const v of netTxHistory.value) if (v > maxVal) maxVal = v
  return maxVal * 1.18
})

const netRxSpark = computed(() => buildSparkGeom(netRxHistory.value, netPeakScale.value))
const netTxSpark = computed(() => buildSparkGeom(netTxHistory.value, netPeakScale.value))

const primaryIfaceName = computed(() => {
  const ifaces = metrics.value?.network?.interfaces || []
  const phys = ifaces.find((x) => x.physical && x.totalRxBytes + x.totalTxBytes > 0)
  return phys?.name || ifaces[0]?.name || ''
})

const memUsedBarPct = computed(() => {
  const m = metrics.value?.memory
  if (!m || !m.totalBytes) return 0
  return Math.min(100, (m.usedBytes / m.totalBytes) * 100)
})

const memCacheBarPct = computed(() => {
  const m = metrics.value?.memory
  if (!m || !m.totalBytes) return 0
  return Math.min(100 - memUsedBarPct.value, (m.cacheReclaimableBytes / m.totalBytes) * 100)
})

const cpuTone = computed(() => levelClass(metrics.value?.cpu?.totalPct ?? 0))
const memTone = computed(() => levelClass(metrics.value?.memory?.usedPct ?? 0))
const diskTone = computed(() => levelClass(metrics.value?.disk?.usedPct ?? 0))

const thermal = computed(() => metrics.value?.thermal)
const thermalSensors = computed(() => thermal.value?.sensors || [])
const primaryTempSensor = computed(() => {
  if (!thermal.value?.available || thermalSensors.value.length === 0) return null
  return thermalSensors.value.find((s) => s.name === thermal.value?.primary) || thermalSensors.value[0] || null
})
const tempTone = computed(() => {
  const s = primaryTempSensor.value
  return tempLevelClass(thermal.value?.primaryC, s?.category, s?.highC, s?.critC)
})
const tempPeakScale = computed(() => {
  let maxVal = 100
  for (const v of tempHistory.value) if (v > maxVal) maxVal = v
  if (typeof thermal.value?.maxC === 'number' && thermal.value.maxC > maxVal) {
    maxVal = thermal.value.maxC
  }
  return Math.ceil(maxVal / 5) * 5
})
const tempSpark = computed(() => buildSparkGeom(tempHistory.value, tempPeakScale.value))
const summaryThermalSensors = computed(() => selectSummaryThermalSensors(thermalSensors.value, 6))
const hasExtraThermalSensors = computed(
  () => thermalSensors.value.length > summaryThermalSensors.value.length,
)
const visibleThermalSensors = computed(() =>
  showAllSensors.value ? thermalSensors.value : summaryThermalSensors.value,
)
</script>

<template>
  <div class="monitor-lens">
    <!-- Top Live Status Strip -->
    <div class="mon-toolbar">
      <div class="mon-host-meta">
        <span class="live-badge" :class="{ paused, err: !!errorMsg }">
          <span class="live-dot" />
          <span>{{ errorMsg ? tr("连接异常") : paused ? tr("已暂停") : tr("实时 2s") }}</span>
        </span>
        <span v-if="metrics" class="host-chip" :title="`${metrics.os} · ${metrics.kernel}`">
          <Server :size="11.5" />
          <span class="host-name">{{ metrics.hostname }}</span>
        </span>
        <span v-if="metrics" class="uptime-chip mono"> {{ tr("运行") }} {{ formatUptime(metrics.uptimeSec) }}
        </span>
      </div>

      <div class="mon-ops">
        <span v-if="metrics" class="load-chip mono" :title="tr('1分钟 / 5分钟 / 15分钟 系统平均负载')">
          Load {{ metrics.load1.toFixed(2) }} · {{ metrics.load5.toFixed(2) }} · {{ metrics.load15.toFixed(2) }}
        </span>
        <button
          type="button"
          class="mon-icon-btn"
          :title="paused ? tr('恢复实时刷新') : tr('暂停实时刷新')"
          @click="togglePause"
        >
          <Play v-if="paused" :size="13" />
          <Pause v-else :size="13" />
        </button>
        <button
          type="button"
          class="mon-icon-btn"
          :class="{ spinning: refreshing }"
          :title="tr('立即刷新')"
          @click="fetchMetrics(true)"
        >
          <RefreshCw :size="13" />
        </button>
      </div>
    </div>

    <!-- Scrollable Container-Query Grid -->
    <div class="mon-scroll">
      <div v-if="loading && !metrics" class="mon-state">
        <Activity :size="18" class="pulse-ic" />
        <span>{{ tr("正在采样服务器性能指标…") }}</span>
      </div>

      <div v-else-if="errorMsg && !metrics" class="mon-state err">
        <span>{{ errorMsg }}</span>
        <button type="button" class="mon-retry-btn" @click="fetchMetrics(true)">{{ tr("重试") }}</button>
      </div>

      <template v-else-if="metrics">
        <div v-if="errorMsg" class="mon-banner-err"> {{ tr("刷新暂时失败：") }}{{ errorMsg }}{{ tr("（显示最近一次采样）") }} </div>

        <div class="mon-grid">
          <!-- 1. CPU Card -->
          <section class="mon-card">
            <div class="card-head">
              <div class="card-title-wrap">
                <div class="card-title">
                  <Cpu :size="14" class="title-ic accent" />
                  <span>{{ tr("处理器") }}</span>
                </div>
                <div class="card-sub" :title="metrics.cpuModel">
                  {{ metrics.numCpu }} {{ tr("核") }}<template v-if="shortCPUModel(metrics.cpuModel)"> · {{ shortCPUModel(metrics.cpuModel) }}</template>
                </div>
              </div>
              <div class="card-hero mono" :class="cpuTone">
                {{ metrics.cpu.totalPct.toFixed(1) }}<span class="hero-unit">%</span>
              </div>
            </div>

            <div class="spark-stage">
              <svg :viewBox="`0 0 ${SVG_W} ${SVG_H}`" preserveAspectRatio="none" class="spark-svg">
                <defs>
                  <linearGradient id="mon-cpu-grad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" class="grad-stop-top" :class="cpuTone || 'accent'" />
                    <stop offset="100%" class="grad-stop-bot" :class="cpuTone || 'accent'" />
                  </linearGradient>
                </defs>
                <line x1="0" :y1="SVG_H * 0.5" :x2="SVG_W" :y2="SVG_H * 0.5" class="spark-grid" />
                <path :d="cpuSpark.area" fill="url(#mon-cpu-grad)" />
                <path :d="cpuSpark.line" class="spark-line" :class="cpuTone || 'accent'" vector-effect="non-scaling-stroke" />
              </svg>
              <span
                class="spark-dot"
                :class="cpuTone || 'accent'"
                :style="{ top: `${cpuSpark.lastYPct}%` }"
              />
            </div>

            <div class="stat-pills mono">
              <span>{{ tr("用户") }} <b>{{ metrics.cpu.userPct.toFixed(1) }}%</b></span>
              <span>{{ tr("系统") }} <b>{{ metrics.cpu.systemPct.toFixed(1) }}%</b></span>
              <span>I/O <b>{{ metrics.cpu.iowaitPct.toFixed(1) }}%</b></span>
              <span v-if="metrics.procsTotal > 0" class="stat-right"> {{ tr("进程") }} <b>{{ metrics.procsRunning }}</b>/{{ metrics.procsTotal }}
              </span>
            </div>

            <div v-if="metrics.cpu.cores.length > 0" class="cores-wrap">
              <div class="cores-label">
                <span>{{ tr("各核心负载") }}</span>
                <span class="mono">{{ metrics.cpu.cores.length }} {{ tr("线程") }}</span>
              </div>
              <div class="cores-bars">
                <div
                  v-for="(pct, idx) in metrics.cpu.cores"
                  :key="idx"
                  class="core-bar-slot"
                  :title="`CPU #${idx}: ${pct.toFixed(1)}%`"
                >
                  <div
                    class="core-bar-fill"
                    :class="levelClass(pct)"
                    :style="{ height: `${Math.max(6, Math.min(100, pct))}%` }"
                  />
                </div>
              </div>
            </div>
          </section>

          <!-- 2. Memory & Swap Card -->
          <section class="mon-card">
            <div class="card-head">
              <div class="card-title-wrap">
                <div class="card-title">
                  <MemoryStick :size="14" class="title-ic accent" />
                  <span>{{ tr("内存") }}</span>
                </div>
                <div class="card-sub mono">
                  {{ formatBytes(metrics.memory.usedBytes) }} / {{ formatBytes(metrics.memory.totalBytes) }}
                </div>
              </div>
              <div class="card-hero mono" :class="memTone">
                {{ metrics.memory.usedPct.toFixed(1) }}<span class="hero-unit">%</span>
              </div>
            </div>

            <div class="spark-stage">
              <svg :viewBox="`0 0 ${SVG_W} ${SVG_H}`" preserveAspectRatio="none" class="spark-svg">
                <defs>
                  <linearGradient id="mon-mem-grad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" class="grad-stop-top" :class="memTone || 'accent'" />
                    <stop offset="100%" class="grad-stop-bot" :class="memTone || 'accent'" />
                  </linearGradient>
                </defs>
                <line x1="0" :y1="SVG_H * 0.5" :x2="SVG_W" :y2="SVG_H * 0.5" class="spark-grid" />
                <path :d="memSpark.area" fill="url(#mon-mem-grad)" />
                <path :d="memSpark.line" class="spark-line" :class="memTone || 'accent'" vector-effect="non-scaling-stroke" />
              </svg>
              <span
                class="spark-dot"
                :class="memTone || 'accent'"
                :style="{ top: `${memSpark.lastYPct}%` }"
              />
            </div>

            <!-- Segmented Used + Reclaimable Cache + Free Bar -->
            <div class="seg-track" :title="tr('已用 {0} · 缓存 {1} · 空闲 {2}', [formatBytes(metrics.memory.usedBytes), formatBytes(metrics.memory.cacheReclaimableBytes), formatBytes(metrics.memory.freeBytes)])">
              <div class="seg-fill used" :class="memTone" :style="{ width: `${memUsedBarPct}%` }" />
              <div class="seg-fill cache" :style="{ width: `${memCacheBarPct}%` }" />
            </div>

            <div class="mem-legend mono">
              <span><i class="lg-dot used" :class="memTone" />{{ tr("已用") }} <b>{{ formatBytes(metrics.memory.usedBytes) }}</b></span>
              <span><i class="lg-dot cache" />{{ tr("缓存") }} <b>{{ formatBytes(metrics.memory.cacheReclaimableBytes) }}</b></span>
              <span><i class="lg-dot free" />{{ tr("可用") }} <b>{{ formatBytes(metrics.memory.availableBytes) }}</b></span>
            </div>

            <div v-if="metrics.memory.swapTotalBytes > 0" class="swap-row">
              <div class="swap-head">
                <span class="swap-label">Swap</span>
                <span class="mono swap-val">
                  {{ formatBytes(metrics.memory.swapUsedBytes) }} / {{ formatBytes(metrics.memory.swapTotalBytes) }}
                  <span class="swap-pct">({{ metrics.memory.swapUsedPct.toFixed(1) }}%)</span>
                </span>
              </div>
              <div class="slim-track">
                <div
                  class="slim-fill"
                  :class="levelClass(metrics.memory.swapUsedPct)"
                  :style="{ width: `${Math.min(100, metrics.memory.swapUsedPct)}%` }"
                />
              </div>
            </div>
          </section>

          <!-- 3. Network Bandwidth Card -->
          <section class="mon-card">
            <div class="card-head">
              <div class="card-title-wrap">
                <div class="card-title">
                  <Network :size="14" class="title-ic accent" />
                  <span>{{ tr("网络带宽") }}</span>
                  <span v-if="primaryIfaceName" class="nic-pill mono">{{ primaryIfaceName }}</span>
                </div>
                <div class="card-sub mono"> {{ tr("总计 ↓") }}{{ formatBytes(metrics.network.totalRxBytes) }} · ↑{{ formatBytes(metrics.network.totalTxBytes) }}
                </div>
              </div>
            </div>

            <div class="net-dual-row">
              <div class="net-box rx">
                <div class="net-dir">
                  <ArrowDown :size="12" />
                  <span>{{ tr("下行") }}</span>
                </div>
                <div class="net-rate mono">{{ formatRate(metrics.network.rxBytesPerSec) }}</div>
                <div class="net-bits mono">{{ formatBitsRate(metrics.network.rxBytesPerSec) }}</div>
              </div>
              <div class="net-box tx">
                <div class="net-dir">
                  <ArrowUp :size="12" />
                  <span>{{ tr("上行") }}</span>
                </div>
                <div class="net-rate mono">{{ formatRate(metrics.network.txBytesPerSec) }}</div>
                <div class="net-bits mono">{{ formatBitsRate(metrics.network.txBytesPerSec) }}</div>
              </div>
            </div>

            <div class="spark-stage net-spark">
              <span class="spark-scale mono">{{ formatRate(netPeakScale) }}</span>
              <svg :viewBox="`0 0 ${SVG_W} ${SVG_H}`" preserveAspectRatio="none" class="spark-svg">
                <defs>
                  <linearGradient id="mon-rx-grad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" class="grad-stop-top accent" />
                    <stop offset="100%" class="grad-stop-bot accent" />
                  </linearGradient>
                </defs>
                <line x1="0" :y1="SVG_H * 0.5" :x2="SVG_W" :y2="SVG_H * 0.5" class="spark-grid" />
                <path :d="netRxSpark.area" fill="url(#mon-rx-grad)" />
                <path :d="netRxSpark.line" class="spark-line accent" vector-effect="non-scaling-stroke" />
                <path :d="netTxSpark.line" class="spark-line success" vector-effect="non-scaling-stroke" />
              </svg>
              <span class="spark-dot accent" :style="{ top: `${netRxSpark.lastYPct}%` }" />
              <span class="spark-dot success" :style="{ top: `${netTxSpark.lastYPct}%` }" />
            </div>

            <div v-if="metrics.network.interfaces.length > 0" class="iface-section">
              <button
                type="button"
                class="iface-toggle"
                :class="{ open: showIfaces }"
                @click="showIfaces = !showIfaces"
              >
                <span>{{ tr("网卡明细 (") }}{{ metrics.network.interfaces.length }})</span>
                <ChevronDown :size="12.5" class="iface-chev" />
              </button>
              <div v-if="showIfaces" class="iface-list mono">
                <div v-for="nic in metrics.network.interfaces" :key="nic.name" class="iface-row">
                  <span class="iface-name">
                    {{ nic.name }}
                    <span class="iface-tag" :class="{ phys: nic.physical }">
                      {{ nic.physical ? tr("物理") : tr("虚拟") }}
                    </span>
                  </span>
                  <span class="iface-rates">
                    <span class="rx-txt">↓{{ formatRate(nic.rxBytesPerSec) }}</span>
                    <span class="tx-txt">↑{{ formatRate(nic.txBytesPerSec) }}</span>
                  </span>
                </div>
              </div>
            </div>
          </section>

          <!-- 4. Disk Storage & I/O Card -->
          <section class="mon-card">
            <div class="card-head">
              <div class="card-title-wrap">
                <div class="card-title">
                  <HardDrive :size="14" class="title-ic accent" />
                  <span>{{ tr("硬盘存储") }}</span>
                </div>
                <div class="card-sub mono"> {{ tr("读") }} {{ formatRate(metrics.disk.readBytesPerSec) }} {{ tr("· 写") }} {{ formatRate(metrics.disk.writeBytesPerSec) }}
                </div>
              </div>
              <div class="card-hero mono" :class="diskTone">
                {{ metrics.disk.usedPct.toFixed(1) }}<span class="hero-unit">%</span>
              </div>
            </div>

            <div class="mounts-list">
              <div v-for="m in metrics.disk.mounts" :key="`${m.device}:${m.mount}`" class="mount-item">
                <div class="mount-top">
                  <div class="mount-left">
                    <span class="mount-path mono">{{ m.mount }}</span>
                    <span class="fs-badge mono">{{ m.fsType }}</span>
                  </div>
                  <div class="mount-right mono">
                    <span class="mount-pct" :class="levelClass(m.usedPct)">{{ m.usedPct.toFixed(1) }}%</span>
                  </div>
                </div>
                <div class="slim-track">
                  <div
                    class="slim-fill"
                    :class="levelClass(m.usedPct)"
                    :style="{ width: `${Math.min(100, m.usedPct)}%` }"
                  />
                </div>
                <div class="mount-foot mono">
                  <span>{{ tr("已用") }} {{ formatBytes(m.usedBytes) }} / {{ formatBytes(m.totalBytes) }}</span>
                  <span>{{ tr("可用") }} {{ formatBytes(m.freeBytes) }}</span>
                </div>
              </div>
              <div v-if="metrics.disk.mounts.length === 0" class="empty-mounts"> {{ tr("未检测到可统计的挂载分区") }} </div>
            </div>
          </section>

          <!-- 5. Hardware Thermal Card -->
          <section class="mon-card mon-card-wide">
            <div class="card-head">
              <div class="card-title-wrap">
                <div class="card-title">
                  <Thermometer :size="14" class="title-ic accent" />
                  <span>{{ tr("硬件温度") }}</span>
                  <span v-if="primaryTempSensor" class="nic-pill mono">
                    {{ thermalCategoryLabel(primaryTempSensor.category) }} · {{ primaryTempSensor.name }}
                  </span>
                </div>
                <div class="card-sub mono">
                  <template v-if="thermal?.available">
                    {{ tr("最高") }} {{ formatTemp(thermal.maxC) }}<template v-if="thermal.maxSensor"> · {{ thermal.maxSensor }}</template> · {{ tr("{0} 个传感器", [thermalSensors.length]) }}
                  </template>
                  <template v-else>{{ tr("未检测到硬件温度传感器") }}</template>
                </div>
              </div>
              <div v-if="thermal?.available && typeof thermal.primaryC === 'number'" class="card-hero mono" :class="tempTone">
                {{ thermal.primaryC.toFixed(1) }}<span class="hero-unit">°C</span>
              </div>
            </div>

            <template v-if="thermal?.available && thermalSensors.length > 0">
              <div class="spark-stage" :title="`0–${tempPeakScale}°C`">
                <svg :viewBox="`0 0 ${SVG_W} ${SVG_H}`" preserveAspectRatio="none" class="spark-svg">
                  <defs>
                    <linearGradient id="mon-temp-grad" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" class="grad-stop-top" :class="tempTone || 'accent'" />
                      <stop offset="100%" class="grad-stop-bot" :class="tempTone || 'accent'" />
                    </linearGradient>
                  </defs>
                  <line x1="0" :y1="SVG_H * 0.5" :x2="SVG_W" :y2="SVG_H * 0.5" class="spark-grid" />
                  <path :d="tempSpark.area" fill="url(#mon-temp-grad)" />
                  <path :d="tempSpark.line" class="spark-line" :class="tempTone || 'accent'" vector-effect="non-scaling-stroke" />
                </svg>
                <span
                  class="spark-dot"
                  :class="tempTone || 'accent'"
                  :style="{ top: `${tempSpark.lastYPct}%` }"
                />
              </div>

              <div class="thermal-grid">
                <div v-for="s in visibleThermalSensors" :key="s.id" class="thermal-item">
                  <div class="thermal-top">
                    <div class="thermal-left">
                      <span class="fs-badge">{{ thermalCategoryLabel(s.category) }}</span>
                      <span class="thermal-name mono" :title="`${s.chip} · ${s.name}`">{{ s.name }}</span>
                    </div>
                    <span
                      class="mount-pct mono"
                      :class="tempLevelClass(s.tempC, s.category, s.highC, s.critC)"
                    >
                      {{ formatTemp(s.tempC) }}
                    </span>
                  </div>
                  <div class="slim-track">
                    <div
                      class="slim-fill"
                      :class="tempLevelClass(s.tempC, s.category, s.highC, s.critC)"
                      :style="{ width: `${thermalBarPct(s.tempC, s.category, s.highC, s.critC)}%` }"
                    />
                  </div>
                  <div class="thermal-foot mono">
                    <span class="thermal-chip">{{ s.chip }}</span>
                    <span v-if="typeof s.highC === 'number' || typeof s.critC === 'number'" class="thermal-thresh">
                      <template v-if="typeof s.highC === 'number'">{{ tr("高") }} {{ s.highC.toFixed(0) }}°C</template>
                      <template v-if="typeof s.highC === 'number' && typeof s.critC === 'number'"> · </template>
                      <template v-if="typeof s.critC === 'number'">{{ tr("临界") }} {{ s.critC.toFixed(0) }}°C</template>
                    </span>
                  </div>
                </div>
              </div>

              <div v-if="hasExtraThermalSensors" class="iface-section">
                <button
                  type="button"
                  class="iface-toggle"
                  :class="{ open: showAllSensors }"
                  @click="showAllSensors = !showAllSensors"
                >
                  <span>{{ showAllSensors ? tr("收起次要传感器") : tr("全部传感器 ({0})", [thermalSensors.length]) }}</span>
                  <ChevronDown :size="12.5" class="iface-chev" />
                </button>
              </div>
            </template>
            <div v-else class="empty-mounts">{{ tr("当前宿主机未提供可读温度传感器") }}</div>
          </section>
        </div>

        <!-- Quiet Footer Telemetry -->
        <footer class="mon-footer mono">
          <span>{{ metrics.os }} · {{ metrics.kernel }} ({{ metrics.arch }})</span>
          <span> {{ tr("im 小明 进程") }} {{ formatBytes(metrics.process.memAllocBytes) }} · {{ metrics.process.goRoutines }} {{ tr("协程") }} </span>
        </footer>
      </template>
    </div>
  </div>
</template>

<style scoped>
.monitor-lens {
  height: 100%;
  display: flex;
  flex-direction: column;
  min-height: 0;
  color: var(--ink-primary);
}

.mon-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 16px 8px;
  border-bottom: none;
  flex-shrink: 0;
  flex-wrap: wrap;
}

.mon-host-meta {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex-wrap: wrap;
}

.live-badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 22px;
  padding: 0 8px;
  border-radius: var(--radius-pill);
  font-size: 11px;
  font-weight: 600;
  color: var(--success);
  background: var(--success-soft);
}
.live-badge.paused {
  color: var(--warn);
  background: var(--warn-soft);
}
.live-badge.err {
  color: var(--danger);
  background: var(--danger-soft);
}

.live-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  animation: livePulse 2s ease-in-out infinite;
}
.live-badge.paused .live-dot,
.live-badge.err .live-dot {
  animation: none;
}

@keyframes livePulse {
  0%, 100% { opacity: 1; transform: scale(1); }
  50% { opacity: 0.42; transform: scale(0.82); }
}

.host-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 8px;
  border-radius: var(--radius-pill);
  background: var(--mon-pill-bg);
  border: 1px solid var(--mon-pill-border);
  font-size: 11.5px;
  font-weight: 500;
  color: var(--ink-primary);
  max-width: 170px;
}
.host-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.uptime-chip,
.load-chip {
  font-size: 11px;
  color: var(--ink-muted);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.mon-ops {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-left: auto;
}

.mon-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border-radius: var(--radius-pill);
  border: 1px solid var(--mon-pill-border);
  background: var(--mon-pill-bg);
  color: var(--ink-secondary);
  cursor: pointer;
  transition:
    color 140ms var(--ease-out),
    border-color 140ms var(--ease-out),
    background 140ms var(--ease-out),
    box-shadow 170ms var(--ease-liquid),
    filter 150ms var(--ease-out);
}
.mon-icon-btn:hover {
  color: var(--ink-primary);
  border-color: color-mix(in srgb, var(--accent-color) 42%, var(--mon-pill-border));
}
.mon-icon-btn:active {
  filter: brightness(1.07);
  color: var(--accent-color);
  box-shadow: var(--glass-refract-rim), var(--glass-refract-glow);
  transition-duration: 80ms;
}
.mon-icon-btn.spinning svg {
  animation: spinOnce 320ms var(--ease-tactile);
}
@keyframes spinOnce {
  from { transform: rotate(0deg); }
  to { transform: rotate(360deg); }
}

.mon-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 12px;
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.mon-state {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  font-size: 13px;
  color: var(--ink-muted);
  min-height: 220px;
}
.mon-state.err {
  color: var(--danger);
}
.pulse-ic {
  color: var(--accent-color);
  animation: livePulse 1.4s ease-in-out infinite;
}
.mon-retry-btn {
  height: 28px;
  padding: 0 14px;
  border-radius: var(--radius-pill);
  border: 1px solid var(--mon-pill-border);
  background: var(--mon-pill-bg);
  color: var(--ink-primary);
  font-size: 12px;
  cursor: pointer;
}

.mon-banner-err {
  padding: 7px 10px;
  border-radius: var(--radius-sm);
  background: var(--danger-soft);
  color: var(--danger);
  font-size: 11.5px;
}

.mon-grid {
  display: grid;
  grid-template-columns: 1fr;
  gap: 10px;
}

@container (min-width: 680px) {
  .mon-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .mon-card-wide {
    grid-column: 1 / -1;
  }
}

.mon-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 11px 13px;
  border-radius: var(--radius-md);
  background: var(--mon-card-bg);
  border: 1px solid var(--mon-card-border);
  box-shadow: var(--mon-card-shadow);
  min-width: 0;
}

.card-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
}

.card-title-wrap {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.card-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 600;
  color: var(--ink-primary);
}
.title-ic.accent {
  color: var(--accent-color);
  flex-shrink: 0;
}

.card-sub {
  font-size: 11px;
  color: var(--ink-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.card-hero {
  font-size: 22px;
  font-weight: 700;
  line-height: 1.05;
  letter-spacing: -0.02em;
  color: var(--ink-primary);
  font-variant-numeric: tabular-nums;
  flex-shrink: 0;
}
.card-hero.warn {
  color: var(--warn);
}
.card-hero.danger {
  color: var(--danger);
}
.hero-unit {
  font-size: 12px;
  font-weight: 500;
  color: var(--ink-muted);
  margin-left: 1px;
}

/* Pure-SVG Sparklines */
.spark-stage {
  position: relative;
  height: 54px;
  border-radius: var(--radius-sm);
  background: var(--mon-subcard-bg);
  overflow: hidden;
}
.spark-stage.net-spark {
  height: 58px;
}
.spark-svg {
  width: 100%;
  height: 100%;
  display: block;
}
.spark-grid {
  stroke: var(--mon-grid-line);
  stroke-width: 1;
  stroke-dasharray: 3 3;
  vector-effect: non-scaling-stroke;
}
.spark-line {
  fill: none;
  stroke-width: 1.75;
  stroke-linecap: round;
  stroke-linejoin: round;
}
.spark-line.accent { stroke: var(--accent-color); }
.spark-line.success { stroke: var(--success); }
.spark-line.warn { stroke: var(--warn); }
.spark-line.danger { stroke: var(--danger); }

.grad-stop-top.accent { stop-color: var(--accent-color); stop-opacity: 0.28; }
.grad-stop-bot.accent { stop-color: var(--accent-color); stop-opacity: 0.01; }
.grad-stop-top.warn { stop-color: var(--warn); stop-opacity: 0.30; }
.grad-stop-bot.warn { stop-color: var(--warn); stop-opacity: 0.01; }
.grad-stop-top.danger { stop-color: var(--danger); stop-opacity: 0.32; }
.grad-stop-bot.danger { stop-color: var(--danger); stop-opacity: 0.01; }

.spark-dot {
  position: absolute;
  right: 2px;
  width: 6px;
  height: 6px;
  border-radius: 50%;
  transform: translate(0, -50%);
  pointer-events: none;
}
.spark-dot.accent {
  background: var(--accent-color);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent-color) 24%, transparent);
}
.spark-dot.success {
  background: var(--success);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--success) 24%, transparent);
}
.spark-dot.warn {
  background: var(--warn);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--warn) 26%, transparent);
}
.spark-dot.danger {
  background: var(--danger);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--danger) 28%, transparent);
}

.spark-scale {
  position: absolute;
  top: 4px;
  right: 7px;
  font-size: 10px;
  color: var(--ink-muted);
  z-index: 2;
  pointer-events: none;
  font-variant-numeric: tabular-nums;
}

/* Breakdown pills & Per-Core Strip */
.stat-pills {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  font-size: 11px;
  color: var(--ink-muted);
  font-variant-numeric: tabular-nums;
}
.stat-pills b {
  font-weight: 600;
  color: var(--ink-secondary);
}
.stat-right {
  margin-left: auto;
}

.cores-wrap {
  display: flex;
  flex-direction: column;
  gap: 5px;
}
.cores-label {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 10.5px;
  color: var(--ink-muted);
}
.cores-bars {
  display: grid;
  grid-auto-flow: column;
  grid-auto-columns: 1fr;
  gap: 3px;
  height: 26px;
  align-items: end;
}
.core-bar-slot {
  height: 100%;
  border-radius: 3px;
  background: var(--mon-core-idle);
  display: flex;
  align-items: flex-end;
  overflow: hidden;
}
.core-bar-fill {
  width: 100%;
  border-radius: 3px;
  background: color-mix(in srgb, var(--accent-color) 76%, transparent);
  transition: height 320ms var(--ease-tactile), background 200ms var(--ease-out);
}
.core-bar-fill.warn {
  background: var(--warn);
}
.core-bar-fill.danger {
  background: var(--danger);
}

/* Memory Stacked Bar & Swap */
.seg-track {
  display: flex;
  height: 8px;
  border-radius: var(--radius-pill);
  background: var(--mon-track-bg);
  overflow: hidden;
  gap: 1px;
}
.seg-fill {
  height: 100%;
  transition: width 320ms var(--ease-tactile);
}
.seg-fill.used {
  background: var(--accent-color);
  border-radius: var(--radius-pill) 0 0 var(--radius-pill);
}
.seg-fill.used.warn { background: var(--warn); }
.seg-fill.used.danger { background: var(--danger); }
.seg-fill.cache {
  background: var(--mon-cache-fill);
}

.mem-legend {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 11px;
  color: var(--ink-muted);
  font-variant-numeric: tabular-nums;
}
.mem-legend b {
  font-weight: 600;
  color: var(--ink-secondary);
}
.lg-dot {
  display: inline-block;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  margin-right: 4px;
  vertical-align: middle;
}
.lg-dot.used { background: var(--accent-color); }
.lg-dot.used.warn { background: var(--warn); }
.lg-dot.used.danger { background: var(--danger); }
.lg-dot.cache { background: var(--mon-cache-fill); }
.lg-dot.free { background: var(--mon-track-bg); border: 1px solid var(--mon-card-border); }

.swap-row {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding-top: 4px;
  border-top: 1px dashed var(--mon-card-border);
}
.swap-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: 11px;
}
.swap-label {
  color: var(--ink-muted);
  font-weight: 500;
}
.swap-val {
  color: var(--ink-secondary);
  font-variant-numeric: tabular-nums;
}
.swap-pct {
  color: var(--ink-muted);
}

.slim-track {
  height: 5px;
  border-radius: var(--radius-pill);
  background: var(--mon-track-bg);
  overflow: hidden;
}
.slim-fill {
  height: 100%;
  border-radius: var(--radius-pill);
  background: var(--accent-color);
  transition: width 320ms var(--ease-tactile);
}
.slim-fill.warn { background: var(--warn); }
.slim-fill.danger { background: var(--danger); }

/* Network Dual Readouts & Interface Drawer */
.nic-pill {
  height: 18px;
  padding: 0 6px;
  border-radius: var(--radius-pill);
  font-size: 10.5px;
  font-weight: 500;
  background: var(--mon-pill-bg);
  border: 1px solid var(--mon-pill-border);
  color: var(--ink-secondary);
  display: inline-flex;
  align-items: center;
}

.net-dual-row {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}
.net-box {
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  background: var(--mon-subcard-bg);
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.net-dir {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  font-size: 11px;
  font-weight: 600;
}
.net-box.rx .net-dir { color: var(--accent-color); }
.net-box.tx .net-dir { color: var(--success); }

.net-rate {
  font-size: 16px;
  font-weight: 700;
  color: var(--ink-primary);
  font-variant-numeric: tabular-nums;
  line-height: 1.2;
}
.net-bits {
  font-size: 10.5px;
  color: var(--ink-muted);
  font-variant-numeric: tabular-nums;
}

.iface-section {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.iface-toggle {
  display: inline-flex;
  align-items: center;
  justify-content: space-between;
  width: 100%;
  padding: 4px 2px 0;
  border: none;
  border-top: 1px dashed var(--mon-card-border);
  background: transparent;
  color: var(--ink-muted);
  font-size: 11px;
  cursor: pointer;
  transition: color 140ms var(--ease-out);
}
.iface-toggle:hover {
  color: var(--ink-primary);
}
.iface-chev {
  transition: transform 180ms var(--ease-out);
}
.iface-toggle.open .iface-chev {
  transform: rotate(180deg);
}

.iface-list {
  display: flex;
  flex-direction: column;
  gap: 5px;
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}
.iface-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 5px 8px;
  border-radius: var(--radius-xs);
  background: var(--mon-subcard-bg);
}
.iface-name {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  color: var(--ink-primary);
  min-width: 0;
}
.iface-tag {
  font-size: 9.5px;
  padding: 1px 5px;
  border-radius: var(--radius-pill);
  background: var(--mon-track-bg);
  color: var(--ink-muted);
}
.iface-tag.phys {
  background: var(--accent-soft);
  color: var(--accent-color);
}
.iface-rates {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  white-space: nowrap;
}
.rx-txt { color: var(--accent-color); }
.tx-txt { color: var(--success); }

/* Disk Mounts */
.mounts-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.mount-item {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  background: var(--mon-subcard-bg);
}
.mount-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.mount-left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.mount-path {
  font-size: 12.5px;
  font-weight: 600;
  color: var(--ink-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.fs-badge {
  font-size: 10px;
  padding: 1px 6px;
  border-radius: var(--radius-pill);
  background: var(--mon-pill-bg);
  border: 1px solid var(--mon-pill-border);
  color: var(--ink-muted);
}
.mount-pct {
  font-size: 12px;
  font-weight: 700;
  color: var(--ink-primary);
  font-variant-numeric: tabular-nums;
}
.mount-pct.warn { color: var(--warn); }
.mount-pct.danger { color: var(--danger); }

.mount-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 10.5px;
  color: var(--ink-muted);
  font-variant-numeric: tabular-nums;
}
.empty-mounts {
  font-size: 12px;
  color: var(--ink-muted);
  padding: 10px 0;
  text-align: center;
}

/* Thermal Sensors */
.thermal-grid {
  display: grid;
  grid-template-columns: 1fr;
  gap: 8px;
}

@container (min-width: 480px) {
  .thermal-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

@container (min-width: 720px) {
  .thermal-grid {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}

.thermal-item {
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 8px 10px;
  border-radius: var(--radius-sm);
  background: var(--mon-subcard-bg);
  min-width: 0;
}

.thermal-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.thermal-left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.thermal-name {
  font-size: 12px;
  font-weight: 600;
  color: var(--ink-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.thermal-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: 10.5px;
  color: var(--ink-muted);
  font-variant-numeric: tabular-nums;
}

.thermal-chip {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.thermal-thresh {
  white-space: nowrap;
  flex-shrink: 0;
}

/* Footer */
.mon-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  padding: 4px 2px 8px;
  font-size: 10.5px;
  color: var(--ink-muted);
  font-variant-numeric: tabular-nums;
}

@media (prefers-reduced-motion: reduce) {
  .live-dot,
  .pulse-ic,
  .mon-icon-btn.spinning svg {
    animation: none;
  }
  .core-bar-fill,
  .seg-fill,
  .slim-fill {
    transition: none;
  }
}
</style>
