import { t as tr } from '@/i18n'

const MAX_TS_MS_CACHE_ENTRIES = 2000
const tsMsCache = new Map<string, number>()

export function parseTsMs(ts?: string): number {
  if (!ts) return 0
  const hit = tsMsCache.get(ts)
  if (hit !== undefined) return hit
  const ms = Date.parse(ts)
  const val = Number.isNaN(ms) ? 0 : ms
  if (tsMsCache.size >= MAX_TS_MS_CACHE_ENTRIES) tsMsCache.clear()
  tsMsCache.set(ts, val)
  return val
}

export function compareIsoDesc(a?: string, b?: string): number {
  const sa = a || ''
  const sb = b || ''
  if (sb === sa) return 0
  return sb > sa ? 1 : -1
}

export function formatShortTime(ts?: string): string {
  if (!ts) return ''
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ''
  const now = new Date()
  const diffMin = Math.floor((now.getTime() - d.getTime()) / 60000)
  if (diffMin < 1) return tr('刚刚')
  if (diffMin < 60) return `${diffMin}m`
  if (diffMin < 24 * 60 && d.getDate() === now.getDate()) {
    return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
  }
  return `${d.getMonth() + 1}/${d.getDate()}`
}

export function formatTokens(n?: number): string {
  const v = typeof n === 'number' && Number.isFinite(n) ? n : 0
  if (v >= 1_000_000) return `${(v / 1_000_000).toFixed(1)}M`
  if (v >= 1_000) return `${(v / 1_000).toFixed(1)}k`
  return String(v)
}

export function formatUsd(n?: number, digits?: number): string {
  const v = typeof n === 'number' && Number.isFinite(n) ? n : 0
  if (digits !== undefined) return `$${v.toFixed(digits)}`
  if (!v) return '$0'
  if (Math.abs(v) < 0.01) return `$${v.toFixed(4)}`
  if (Math.abs(v) < 1) return `$${v.toFixed(3)}`
  return `$${v.toFixed(2)}`
}

export function formatUnitScale(
  value: number,
  units: readonly string[],
  divisor = 1024,
): string {
  if (!units.length) return String(value)
  if (!Number.isFinite(value) || value <= 0) return `0 ${units[0]}`
  let v = value
  let u = 0
  while (v >= divisor && u < units.length - 1) {
    v /= divisor
    u++
  }
  const digits = u === 0 ? 0 : v >= 100 ? 0 : v >= 10 ? 1 : 2
  return `${v.toFixed(digits)} ${units[u]}`
}

export function formatFileBytes(n = 0): string {
  if (!n || n < 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(2)} MB`
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`
}
