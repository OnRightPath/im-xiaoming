import { t as tr } from '@/i18n'
import type { HostMetrics } from '@/kernel/types'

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
}

export function isHostMetricsCacheFresh(): boolean {
  return hostMetricsCache.metrics !== null && Date.now() - hostMetricsCache.updatedAt < MONITOR_CACHE_FRESH_MS
}

export function pushMetricSample(arr: number[], val: number, maxSamples = MONITOR_MAX_SAMPLES): void {
  arr.push(Number.isFinite(val) ? Math.max(0, val) : 0)
  if (arr.length > maxSamples) {
    arr.splice(0, arr.length - maxSamples)
  }
}

export function appendMetricSample(arr: number[], val: number, maxSamples = MONITOR_MAX_SAMPLES): number[] {
  const safeVal = Number.isFinite(val) ? Math.max(0, val) : 0
  if (arr.length < maxSamples) {
    return [...arr, safeVal]
  }
  return [...arr.slice(arr.length - maxSamples + 1), safeVal]
}

export function recordHostMetricsSample(
  data: HostMetrics,
  cpu: number[],
  mem: number[],
  netRx: number[],
  netTx: number[],
): void {
  pushMetricSample(cpu, data.cpu?.totalPct ?? 0)
  pushMetricSample(mem, data.memory?.usedPct ?? 0)
  pushMetricSample(netRx, data.network?.rxBytesPerSec ?? 0)
  pushMetricSample(netTx, data.network?.txBytesPerSec ?? 0)

  hostMetricsCache.updatedAt = Date.now()
  hostMetricsCache.metrics = data
  hostMetricsCache.cpu = [...cpu]
  hostMetricsCache.mem = [...mem]
  hostMetricsCache.netRx = [...netRx]
  hostMetricsCache.netTx = [...netTx]
}

export function recordHostMetricsSampleImmutable(
  data: HostMetrics,
  cpu: number[],
  mem: number[],
  netRx: number[],
  netTx: number[],
): { cpu: number[]; mem: number[]; netRx: number[]; netTx: number[] } {
  const nextCpu = appendMetricSample(cpu, data.cpu?.totalPct ?? 0)
  const nextMem = appendMetricSample(mem, data.memory?.usedPct ?? 0)
  const nextNetRx = appendMetricSample(netRx, data.network?.rxBytesPerSec ?? 0)
  const nextNetTx = appendMetricSample(netTx, data.network?.txBytesPerSec ?? 0)

  hostMetricsCache.updatedAt = Date.now()
  hostMetricsCache.metrics = data
  hostMetricsCache.cpu = nextCpu
  hostMetricsCache.mem = nextMem
  hostMetricsCache.netRx = nextNetRx
  hostMetricsCache.netTx = nextNetTx

  return { cpu: nextCpu, mem: nextMem, netRx: nextNetRx, netTx: nextNetTx }
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  let v = bytes
  let u = 0
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024
    u++
  }
  const digits = u === 0 ? 0 : v >= 100 ? 0 : v >= 10 ? 1 : 2
  return `${v.toFixed(digits)} ${units[u]}`
}

export function formatRate(bps: number): string {
  if (!Number.isFinite(bps) || bps < 1) return '0 B/s'
  const units = ['B/s', 'KB/s', 'MB/s', 'GB/s']
  let v = bps
  let u = 0
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024
    u++
  }
  const digits = u === 0 ? 0 : v >= 100 ? 0 : v >= 10 ? 1 : 2
  return `${v.toFixed(digits)} ${units[u]}`
}

export function formatBitsRate(bps: number): string {
  const bits = Math.max(0, (Number.isFinite(bps) ? bps : 0) * 8)
  if (bits < 1000) return `${Math.round(bits)} bps`
  const units = ['bps', 'Kbps', 'Mbps', 'Gbps']
  let v = bits
  let u = 0
  while (v >= 1000 && u < units.length - 1) {
    v /= 1000
    u++
  }
  const digits = v >= 100 ? 0 : v >= 10 ? 1 : 2
  return `${v.toFixed(digits)} ${units[u]}`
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
