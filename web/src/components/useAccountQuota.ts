import { reactive } from 'vue'
import { t as tr, useI18n } from '@/i18n'
import { apiGet, apiPost } from '@/kernel/protocol'

export interface QuotaWindowData {
  remaining: number
  resetAt?: string
}

export interface QuotaGroupData {
  name?: string
  description?: string
  fiveHour?: QuotaWindowData
  week?: QuotaWindowData
}

export interface ResetCardItem {
  id: string
  title?: string
  description?: string
  status?: string
  grantedAt?: string
  expiresAt?: string
  consumable?: boolean
}

export interface ResetCardsSummary {
  state: 'available' | 'auth_required' | 'unavailable'
  availableCount: number
  canConsume?: boolean
  cards?: ResetCardItem[]
}

export interface AccountQuotaPayload {
  groups: QuotaGroupData[]
  resetCards?: ResetCardsSummary
}

export interface AccountQuotaSnapshot extends AccountQuotaPayload {
  fetchedAt: number
}

export interface ConsumeResetCardResponse {
  outcome: 'reset' | 'nothing_to_reset' | 'no_credit' | 'already_redeemed'
  message?: string
  quota?: AccountQuotaPayload
}

const QUOTA_FRESH_TTL_MS = 20_000

const quotaSnapshots = reactive<Record<string, AccountQuotaSnapshot>>({})
const quotaLoading = reactive<Record<string, boolean>>({})
const quotaInFlight = new Map<string, Promise<AccountQuotaSnapshot>>()
let storeEpoch = 0

export function resolveQuotaProvider(backend?: string, agentId?: string, agentName?: string): string {
  const b = (backend || '').toLowerCase().trim()
  const a = (agentId || '').toLowerCase().trim()
  const n = (agentName || '').toLowerCase().trim()
  if (b === 'codex' || a.includes('codex')) return 'codex'
  if (b === 'antigravity' || a.includes('antigravity') || a === 'agy') return 'antigravity'
  if (b === 'kimi' || a.includes('kimi')) return 'kimi'
  if (b === 'minimax' || a.includes('minimax') || n.includes('minimax') || a.includes('mcode')) return 'minimax'
  return ''
}

export function supportsResetCardsProvider(provider: string): boolean {
  return provider === 'codex' || provider === 'minimax'
}

export function quotaCacheKey(provider: string, agentId = ''): string {
  return `${provider}:${agentId}`
}

export function providerDisplayName(provider: string, agentName?: string, fallback?: string): string {
  const map: Record<string, string> = {
    codex: 'Codex',
    antigravity: 'Antigravity',
    kimi: 'Kimi',
    minimax: 'MiniMax',
  }
  return agentName || map[provider] || fallback || provider
}

export function selectDisplayedGroups(provider: string, groups: QuotaGroupData[], model?: string): QuotaGroupData[] {
  if (!groups.length) return [{}]
  if (provider !== 'antigravity' || groups.length === 1) return groups
  const m = (model || '').toLowerCase().trim()
  if (m) {
    const loose = m.replace(/[-_]/g, ' ')
    const byDesc = groups.find((g) => {
      const text = `${g.name || ''} ${g.description || ''}`.toLowerCase()
      return text.includes(m) || text.includes(loose)
    })
    if (byDesc) return [byDesc]

    const family = /gemini|orchestrator/.test(m)
      ? 'gemini'
      : /claude|gpt|opus|sonnet|haiku/.test(m)
        ? 'claude'
        : ''
    if (family) {
      const byFamily = groups.find((g) => (g.name || '').toLowerCase().includes(family))
      if (byFamily) return [byFamily]
    }
  }
  return [groups[0]]
}

export function orderDetailGroups(provider: string, groups: QuotaGroupData[], model?: string): QuotaGroupData[] {
  if (!groups.length) return []
  if (provider !== 'antigravity' || groups.length <= 1) return groups
  const primary = selectDisplayedGroups(provider, groups, model)[0]
  if (!primary) return groups
  return [primary, ...groups.filter((g) => g !== primary)]
}

export function getQuotaSnapshot(provider: string, agentId = ''): AccountQuotaSnapshot | undefined {
  if (!provider) return undefined
  return quotaSnapshots[quotaCacheKey(provider, agentId)]
}

export function isQuotaLoading(provider: string, agentId = ''): boolean {
  if (!provider) return false
  return Boolean(quotaLoading[quotaCacheKey(provider, agentId)])
}

export async function fetchAccountQuota(
  provider: string,
  agentId = '',
  force = false,
): Promise<AccountQuotaSnapshot | undefined> {
  if (!provider) return undefined
  const key = quotaCacheKey(provider, agentId)
  if (!force) {
    const cached = quotaSnapshots[key]
    if (cached && Date.now() - cached.fetchedAt < QUOTA_FRESH_TTL_MS) {
      return cached
    }
  }

  let req = !force ? quotaInFlight.get(key) : undefined
  if (!req) {
    const epoch = storeEpoch
    quotaLoading[key] = true
    const params = new URLSearchParams({ provider })
    if (agentId) params.set('agentId', agentId)
    if (force) params.set('refresh', '1')
    req = apiGet<AccountQuotaPayload>(`/api/query/account-quota?${params.toString()}`)
      .then((result) => {
        const snap: AccountQuotaSnapshot = {
          groups: result.groups || [],
          resetCards: result.resetCards,
          fetchedAt: Date.now(),
        }
        if (epoch === storeEpoch) {
          quotaSnapshots[key] = snap
        }
        return snap
      })
      .finally(() => {
        if (epoch !== storeEpoch) return
        if (quotaInFlight.get(key) === req) {
          quotaInFlight.delete(key)
        }
        quotaLoading[key] = false
      })
    quotaInFlight.set(key, req)
  }
  return req
}

export async function consumeAccountResetCard(
  provider: string,
  agentId = '',
  cardId = '',
): Promise<ConsumeResetCardResponse> {
  const epoch = storeEpoch
  const key = quotaCacheKey(provider, agentId)
  const payload: Record<string, string> = { provider }
  if (agentId) payload.agentId = agentId
  if (cardId) payload.cardId = cardId

  const res = await apiPost<ConsumeResetCardResponse>('/api/account-quota/reset-card/consume', payload)
  if (epoch !== storeEpoch) return res
  if (res.quota) {
    quotaSnapshots[key] = {
      groups: res.quota.groups || [],
      resetCards: res.quota.resetCards,
      fetchedAt: Date.now(),
    }
  } else {
    void fetchAccountQuota(provider, agentId, true).catch(() => {})
  }
  return res
}

export function resetAccountQuotaStore() {
  storeEpoch += 1
  for (const k of Object.keys(quotaSnapshots)) {
    delete quotaSnapshots[k]
  }
  for (const k of Object.keys(quotaLoading)) {
    delete quotaLoading[k]
  }
  quotaInFlight.clear()
}

function pad2(n: number): string {
  return n < 10 ? `0${n}` : `${n}`
}

function isValidTimestamp(d: Date): boolean {
  return Number.isFinite(d.getTime()) && d.getUTCFullYear() > 1971
}

function sameLocalDay(a: Date, b: Date): boolean {
  return a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate()
}

export function formatShortDateTime(target: Date, now: Date): string {
  const hhmm = `${pad2(target.getHours())}:${pad2(target.getMinutes())}`
  if (sameLocalDay(target, now)) {
    return tr('今天 {0}', [hhmm])
  }
  const tomorrow = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1)
  if (sameLocalDay(target, tomorrow)) {
    return tr('明天 {0}', [hhmm])
  }
  const locale = useI18n().locale.value
  if (target.getFullYear() === now.getFullYear()) {
    if (locale === 'en-US') {
      const month = target.toLocaleString('en-US', { month: 'short' })
      return `${month} ${target.getDate()} ${hhmm}`
    }
    return tr('{0}月{1}日 {2}', [target.getMonth() + 1, target.getDate(), hhmm])
  }
  return `${target.getFullYear()}-${pad2(target.getMonth() + 1)}-${pad2(target.getDate())} ${hhmm}`
}

export function formatResetSchedule(resetAt?: string, nowMs = Date.now()): string {
  if (!resetAt) return ''
  const target = new Date(resetAt)
  if (!isValidTimestamp(target)) return ''
  const now = new Date(nowMs)
  const diffMs = target.getTime() - nowMs
  if (diffMs <= 0) {
    return tr('即将刷新')
  }
  const totalMinutes = Math.max(1, Math.ceil(diffMs / 60_000))
  const days = Math.floor(totalMinutes / (60 * 24))
  const hours = Math.floor((totalMinutes % (60 * 24)) / 60)
  const mins = totalMinutes % 60

  let relative = ''
  if (days > 0) {
    relative = hours > 0 ? tr('{0} 天 {1} 小时后刷新', [days, hours]) : tr('{0} 天后刷新', [days])
  } else if (hours > 0) {
    relative = mins > 0 ? tr('{0} 小时 {1} 分后刷新', [hours, mins]) : tr('{0} 小时后刷新', [hours])
  } else {
    relative = tr('{0} 分钟后刷新', [totalMinutes])
  }
  return `${relative} · ${formatShortDateTime(target, now)}`
}

export function formatCardExpiry(expiresAt?: string, nowMs = Date.now()): string {
  if (!expiresAt) return tr('长期有效')
  const target = new Date(expiresAt)
  if (!isValidTimestamp(target)) return tr('长期有效')
  const diffMs = target.getTime() - nowMs
  if (diffMs <= 0) return tr('已过期')
  const now = new Date(nowMs)
  const abs = formatShortDateTime(target, now)
  if (diffMs < 24 * 3_600_000) {
    const hrs = Math.max(1, Math.ceil(diffMs / 3_600_000))
    return `${tr('{0} 小时后到期', [hrs])} · ${abs}`
  }
  return tr('{0} 到期', [abs])
}

export function formatResetCardTitle(card: ResetCardItem, provider: string): string {
  const raw = (card.title || '').trim()
  if (provider === 'codex' && /full reset/i.test(raw)) {
    return tr('完全重置 · 5h 与 7d')
  }
  return raw || tr('额度重置卡')
}
