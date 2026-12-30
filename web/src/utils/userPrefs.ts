import type { CanvasLens } from '@/kernel/types'

export interface AgentPref {
  model?: string
  mode?: string
  thinkingEffort?: string
  autoApprove?: boolean
}

export type PermissionProfile = 'strict' | 'daily' | 'trusted' | 'auto'


export interface UserPrefs {
  workspaceApprovals?: Record<string, PermissionProfile>
  activeWorkspaceId?: string
  activeSharedThreadKey?: string
  railFilterWorkspaceId?: string
  activeThreadByWorkspace?: Record<string, string>
  lastAgentId?: string
  lastAutoApprove?: boolean
  agentPrefs?: Record<string, AgentPref>
  shortcuts?: Record<string, string>
  railOpen?: boolean
  canvasOpen?: boolean
  canvasExpanded?: boolean
  activeLens?: CanvasLens
  reviewBaselineSeq?: number
  threadReviewedSeq?: Record<string, number>
  sharedReviewedSeq?: Record<string, number>
  dismissedShareSummaries?: Record<string, string>
  agendaReviewedAt?: string
  completionSound?: boolean
  completionNotifications?: boolean
}

const PREFS_PREFIX = 'imx_prefs_v1:'

const prefsCache = new Map<string, UserPrefs>()
const dirtyKeys = new Set<string>()
let flushScheduled = false
let lifecycleBound = false

function storageKey(username: string): string {
  return `${PREFS_PREFIX}${username || 'default'}`
}

export function flushPendingUserPrefs(): void {
  flushScheduled = false
  if (dirtyKeys.size === 0) return
  for (const key of dirtyKeys) {
    const data = prefsCache.get(key)
    if (!data) continue
    try {
      localStorage.setItem(key, JSON.stringify(data))
    } catch {
      // Ignore storage quota or private-mode errors
    }
  }
  dirtyKeys.clear()
}

function bindLifecycleFlush(): void {
  if (lifecycleBound || typeof window === 'undefined') return
  lifecycleBound = true
  window.addEventListener('pagehide', flushPendingUserPrefs)
  window.addEventListener('beforeunload', flushPendingUserPrefs)
  window.addEventListener('storage', (ev) => {
    if (ev.key === null) {
      prefsCache.clear()
    } else if (ev.key.startsWith(PREFS_PREFIX)) {
      prefsCache.delete(ev.key)
    }
  })
}

function schedulePrefsFlush(key: string): void {
  dirtyKeys.add(key)
  bindLifecycleFlush()
  if (flushScheduled) return
  flushScheduled = true
  if (typeof queueMicrotask === 'function') {
    queueMicrotask(flushPendingUserPrefs)
  } else {
    Promise.resolve().then(flushPendingUserPrefs)
  }
}

export function loadUserPrefs(username: string): UserPrefs {
  const key = storageKey(username)
  const cached = prefsCache.get(key)
  if (cached) return cached
  bindLifecycleFlush()
  try {
    const raw = localStorage.getItem(key)
    if (!raw) {
      const empty: UserPrefs = {}
      prefsCache.set(key, empty)
      return empty
    }
    const parsed = JSON.parse(raw)
    const normalized = parsed && typeof parsed === 'object' ? (parsed as UserPrefs) : {}
    prefsCache.set(key, normalized)
    return normalized
  } catch {
    return {}
  }
}

export function saveUserPrefs(username: string, patch: Partial<UserPrefs>): UserPrefs {
  const key = storageKey(username)
  const current = loadUserPrefs(username)
  const mergedReviewed = patch.threadReviewedSeq
    ? {
        ...(current.threadReviewedSeq || {}),
        ...patch.threadReviewedSeq,
      }
    : current.threadReviewedSeq || {}

  let prunedReviewed = mergedReviewed
  if (patch.threadReviewedSeq) {
    const reviewedEntries = Object.entries(mergedReviewed)
    if (reviewedEntries.length > 400) {
      prunedReviewed = Object.fromEntries(reviewedEntries.sort((a, b) => b[1] - a[1]).slice(0, 400))
    }
  }

  let prunedSharedReviewed = patch.sharedReviewedSeq
    ? {
        ...(current.sharedReviewedSeq || {}),
        ...patch.sharedReviewedSeq,
      }
    : current.sharedReviewedSeq || {}
  if (patch.sharedReviewedSeq) {
    const entries = Object.entries(prunedSharedReviewed)
    if (entries.length > 400) {
      prunedSharedReviewed = Object.fromEntries(entries.sort((a, b) => b[1] - a[1]).slice(0, 400))
    }
  }

  let prunedDismissedSummaries = patch.dismissedShareSummaries
    ? {
        ...(current.dismissedShareSummaries || {}),
        ...patch.dismissedShareSummaries,
      }
    : current.dismissedShareSummaries || {}
  if (patch.dismissedShareSummaries) {
    const entries = Object.entries(prunedDismissedSummaries)
    if (entries.length > 200) {
      prunedDismissedSummaries = Object.fromEntries(entries.slice(-200))
    }
  }

  const merged: UserPrefs = {
    ...current,
    ...patch,
    activeThreadByWorkspace: patch.activeThreadByWorkspace
      ? {
          ...(current.activeThreadByWorkspace || {}),
          ...patch.activeThreadByWorkspace,
        }
      : current.activeThreadByWorkspace || {},
    agentPrefs: patch.agentPrefs
      ? {
          ...(current.agentPrefs || {}),
          ...patch.agentPrefs,
        }
      : current.agentPrefs || {},
    threadReviewedSeq: prunedReviewed,
    sharedReviewedSeq: prunedSharedReviewed,
    dismissedShareSummaries: prunedDismissedSummaries,
  }
  prefsCache.set(key, merged)
  schedulePrefsFlush(key)
  return merged
}

export function saveAgentPref(username: string, agentId: string, patch: Partial<AgentPref>): UserPrefs {
  if (!agentId) return loadUserPrefs(username)
  const current = loadUserPrefs(username)
  const prev = current.agentPrefs?.[agentId] || {}
  return saveUserPrefs(username, {
    lastAgentId: agentId,
    agentPrefs: {
      ...(current.agentPrefs || {}),
      [agentId]: { ...prev, ...patch },
    },
  })
}

export interface WhiteboardSeed {
  quote: string
  surroundingContext?: string
  workspaceId: string
  agentId: string
  model?: string
  mode?: string
  autoApprove?: boolean
  sourceTitle?: string
  createdAt: number
}

const WB_SEED_PREFIX = 'imx_wb_seed:'
const WB_SEED_TTL = 24 * 60 * 60 * 1000
let whiteboardOwner: number | undefined

export function setWhiteboardOwner(userId?: number) {
  whiteboardOwner = userId
}

export function storeWhiteboardSeed(seed: WhiteboardSeed): string {
  if (whiteboardOwner === undefined) return ''
  const sid = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`
  try {
    // Prune stale seeds older than 24h to keep localStorage tidy.
    const cutoff = Date.now() - WB_SEED_TTL
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const k = localStorage.key(i)
      if (!k || !k.startsWith(WB_SEED_PREFIX)) continue
      try {
        const parsed = JSON.parse(localStorage.getItem(k) || '{}')
        if (!parsed.createdAt || parsed.createdAt < cutoff) {
          localStorage.removeItem(k)
        }
      } catch {
        localStorage.removeItem(k)
      }
    }
    localStorage.setItem(`${WB_SEED_PREFIX}${sid}`, JSON.stringify({ ...seed, owner: whiteboardOwner }))
  } catch {
    return ''
  }
  return sid
}

export function loadWhiteboardSeed(sid: string): WhiteboardSeed | null {
  if (!sid || whiteboardOwner === undefined) return null
  try {
    const raw = localStorage.getItem(`${WB_SEED_PREFIX}${sid}`)
    if (!raw) return null
    const seed = JSON.parse(raw)
    if (seed?.owner !== whiteboardOwner || !Number.isFinite(seed.createdAt) ||
        seed.createdAt < Date.now() - WB_SEED_TTL || typeof seed.quote !== 'string') return null
    return seed as WhiteboardSeed
  } catch {
    return null
  }
}
