import { t as tr } from '@/i18n'
import type { HostMetrics, HostTempSensorMetric } from '@/kernel/types'
import { formatUnitScale } from './formatters'

export const MONITOR_POLL_MS = 2000
export const MONITOR_MAX_SAMPLES = 45
export const MONITOR_CACHE_FRESH_MS = 90_000

// Shared module-level ring cache so opening the compact popover or expanding to the
// full detail canvas inherits recent sparklines immediately with zero blank flash.
export const hostMetricsCache = {
  updatedAt: 0,
  metrics: null as HostMetrics | null,
  cpu: [] as number[],
  mem: [] as number[],
  netRx: [] as number[],
  netTx: [] as number[],
  temp: [] as number[],
}

export function isHostMetricsCacheFresh(): boolean {
  return hostMetricsCache.metrics !== null && Date.now() - hostMetricsCache.updatedAt < MONITOR_CACHE_FRESH_MS
}

export function appendMetricSample(arr: number[], val: number, maxSamples = MONITOR_MAX_SAMPLES): number[] {
  const safeVal = Number.isFinite(val) ? Math.max(0, val) : 0
  if (arr.length < maxSamples) {
    return [...arr, safeVal]
  }
  return [...arr.slice(arr.length - maxSamples + 1), safeVal]
}

export function recordHostMetricsSampleImmutable(
  data: HostMetrics,
  cpu: number[],
  mem: number[],
  netRx: number[],
  netTx: number[],
  temp: number[] = [],
): { cpu: number[]; mem: number[]; netRx: number[]; netTx: number[]; temp: number[] } {
  const nextCpu = appendMetricSample(cpu, data.cpu?.totalPct ?? 0)
  const nextMem = appendMetricSample(mem, data.memory?.usedPct ?? 0)
  const nextNetRx = appendMetricSample(netRx, data.network?.rxBytesPerSec ?? 0)
  const nextNetTx = appendMetricSample(netTx, data.network?.txBytesPerSec ?? 0)
  const primaryTemp = data.thermal?.available ? data.thermal.primaryC : undefined
  const nextTemp =
    typeof primaryTemp === 'number' && Number.isFinite(primaryTemp)
      ? appendMetricSample(temp, primaryTemp)
      : temp

  hostMetricsCache.updatedAt = Date.now()
  hostMetricsCache.metrics = data
  hostMetricsCache.cpu = nextCpu
  hostMetricsCache.mem = nextMem
  hostMetricsCache.netRx = nextNetRx
  hostMetricsCache.netTx = nextNetTx
  hostMetricsCache.temp = nextTemp

  return { cpu: nextCpu, mem: nextMem, netRx: nextNetRx, netTx: nextNetTx, temp: nextTemp }
}

const BYTE_UNITS = ['B', 'KiB', 'MiB', 'GiB', 'TiB'] as const
const RATE_UNITS = ['B/s', 'KB/s', 'MB/s', 'GB/s'] as const
const BIT_RATE_UNITS = ['bps', 'Kbps', 'Mbps', 'Gbps'] as const

export function formatBytes(bytes: number): string {
  return formatUnitScale(bytes, BYTE_UNITS, 1024)
}

export function formatRate(bps: number): string {
  if (!Number.isFinite(bps) || bps < 1) return '0 B/s'
  return formatUnitScale(bps, RATE_UNITS, 1024)
}

export function formatBitsRate(bps: number): string {
  const bits = Math.max(0, (Number.isFinite(bps) ? bps : 0) * 8)
  if (bits < 1000) return `${Math.round(bits)} bps`
  return formatUnitScale(bits, BIT_RATE_UNITS, 1000)
}

export function formatUptime(sec: number): string {
  if (!Number.isFinite(sec) || sec <= 0) return '--'
  const days = Math.floor(sec / 86400)
  const hours = Math.floor((sec % 86400) / 3600)
  const mins = Math.floor((sec % 3600) / 60)
  if (days > 0) return tr("{0}天 {1}时", [days, hours])
  if (hours > 0) return tr("{0}时 {1}分", [hours, mins])
  return tr("{0}分", [Math.max(1, mins)])
}

export function metricLevelClass(pct: number): '' | 'warn' | 'danger' {
  if (pct >= 88) return 'danger'
  if (pct >= 70) return 'warn'
  return ''
}

export function formatTemp(tempC: number | null | undefined, digits = 1): string {
  if (typeof tempC !== 'number' || !Number.isFinite(tempC)) return '--'
  return `${tempC.toFixed(digits)}°C`
}

function defaultThermalThresholds(category?: string): { warn: number; danger: number } {
  switch (category) {
    case 'cpu':
      return { warn: 80, danger: 90 }
    case 'gpu':
      return { warn: 78, danger: 88 }
    case 'disk':
      return { warn: 60, danger: 72 }
    case 'memory':
      return { warn: 55, danger: 70 }
    default:
      return { warn: 70, danger: 85 }
  }
}

export function tempLevelClass(
  tempC: number | null | undefined,
  category?: string,
  highC?: number,
  critC?: number,
): '' | 'warn' | 'danger' {
  if (typeof tempC !== 'number' || !Number.isFinite(tempC)) return ''
  const defaults = defaultThermalThresholds(category)
  const hasCrit = typeof critC === 'number' && Number.isFinite(critC) && critC > 0
  const hasHigh = typeof highC === 'number' && Number.isFinite(highC) && highC > 0
  const danger = hasCrit ? critC! : defaults.danger
  const warn =
    hasHigh && highC! < danger
      ? highC!
      : hasCrit
        ? Math.min(defaults.warn, Math.max(40, critC! - 10))
        : defaults.warn
  if (tempC >= danger) return 'danger'
  if (tempC >= warn) return 'warn'
  return ''
}

export function thermalBarPct(
  tempC: number,
  category?: string,
  highC?: number,
  critC?: number,
): number {
  if (!Number.isFinite(tempC)) return 0
  const hasCrit = typeof critC === 'number' && Number.isFinite(critC) && critC > 0
  const hasHigh = typeof highC === 'number' && Number.isFinite(highC) && highC > 0
  const fallbackCeil = category === 'disk' || category === 'memory' ? 90 : 100
  const ceil = hasCrit ? critC! : hasHigh ? Math.max(highC!, 80) : fallbackCeil
  return Math.max(4, Math.min(100, (tempC / Math.max(ceil, 1)) * 100))
}

export function thermalCategoryLabel(category: string): string {
  switch (category) {
    case 'cpu':
      return 'CPU'
    case 'gpu':
      return 'GPU'
    case 'disk':
      return tr('硬盘')
    case 'memory':
      return tr('内存')
    case 'network':
      return tr('网络')
    case 'system':
      return tr('系统')
    default:
      return tr('其他')
  }
}

export function selectSummaryThermalSensors(
  sensors: HostTempSensorMetric[],
  maxItems = 6,
): HostTempSensorMetric[] {
  if (sensors.length <= maxItems) return sensors
  const picked = new Set<string>()
  const seenCategories = new Set<string>()

  // 1. First sensor per distinct hardware category (order already prioritized by backend).
  for (const s of sensors) {
    if (!seenCategories.has(s.category)) {
      seenCategories.add(s.category)
      picked.add(s.id)
    }
  }
  // 2. Always surface any warning or critical sensor regardless of slot limit.
  for (const s of sensors) {
    if (tempLevelClass(s.tempC, s.category, s.highC, s.critC) !== '') {
      picked.add(s.id)
    }
  }
  // 3. Fill remaining slots up to maxItems in original order.
  for (const s of sensors) {
    if (picked.size >= maxItems) break
    picked.add(s.id)
  }
  return sensors.filter((s) => picked.has(s.id))
}

export function selectPopoverThermalChips(
  sensors: HostTempSensorMetric[],
  primaryCategory?: string,
  maxItems = 3,
): HostTempSensorMetric[] {
  const seen = new Set<string>()
  if (primaryCategory) seen.add(primaryCategory)
  const out: HostTempSensorMetric[] = []
  for (const s of sensors) {
    if (seen.has(s.category)) continue
    seen.add(s.category)
    out.push(s)
    if (out.length >= maxItems) break
  }
  return out
}

export interface SparkGeom {
  line: string
  area: string
  lastYPct: number
}

export function buildSparkGeom(
  series: number[],
  maxVal: number,
  width: number,
  height: number,
  padTop = 4,
  padBottom = 3,
): SparkGeom {
  const safeMax = Math.max(maxVal, 1e-6)
  const pts = series.length === 0 ? [0, 0] : series.length === 1 ? [series[0]!, series[0]!] : series
  const usableH = Math.max(1, height - padTop - padBottom)

  const coords = pts.map((v, i) => {
    const x = (i / (pts.length - 1)) * width
    const ratio = Math.min(1, Math.max(0, v / safeMax))
    const y = padTop + (1 - ratio) * usableH
    return { x, y }
  })

  let line = `M ${coords[0]!.x.toFixed(1)} ${coords[0]!.y.toFixed(1)}`
  for (let i = 1; i < coords.length; i++) {
    const prev = coords[i - 1]!
    const curr = coords[i]!
    const midX = ((prev.x + curr.x) / 2).toFixed(1)
    const midY = ((prev.y + curr.y) / 2).toFixed(1)
    line += ` Q ${prev.x.toFixed(1)} ${prev.y.toFixed(1)} ${midX} ${midY}`
  }
  const last = coords[coords.length - 1]!
  line += ` L ${last.x.toFixed(1)} ${last.y.toFixed(1)}`

  const area = `${line} L ${width} ${height} L 0 ${height} Z`
  const lastYPct = (last.y / height) * 100
  return { line, area, lastYPct }
}
