import { t as tr } from '@/i18n'
import { findThread, syncThreadIndex, type ProjectedState } from './projectorState'
import type { JournalEvent, ThreadView, WorkspaceView } from './types'

function validIsoOrFallback(ts: string | undefined, fallback: string): string {
  if (!ts || ts.startsWith('0001-')) return fallback
  return ts
}

/**
 * Optimistically inserts or updates a ThreadView in ProjectedState while keeping
 * `threadIndexCache` consistent with `reduceEvent('thread.created')`.
 */
export function upsertThreadLocally(
  state: ProjectedState,
  raw: Partial<ThreadView> & { id: string },
): ThreadView {
  const nowIso = new Date().toISOString()
  const idx = state.threads.findIndex((t) => t.id === raw.id)
  const existing = idx >= 0 ? state.threads[idx] : undefined
  const th: ThreadView = {
    ...(existing || {}),
    ...raw,
    id: raw.id,
    workspaceId: raw.workspaceId ?? existing?.workspaceId ?? '',
    title: raw.title ?? existing?.title ?? tr('新对话'),
    kind: raw.kind ?? existing?.kind ?? 'direct',
    agentId: raw.agentId ?? existing?.agentId ?? '',
    model: raw.model ?? existing?.model ?? '',
    fastMode: raw.fastMode ?? existing?.fastMode,
    thinkingEffort: raw.thinkingEffort ?? existing?.thinkingEffort ?? 'medium',
    permissionProfile: raw.permissionProfile ?? existing?.permissionProfile,
    autoApprove: raw.autoApprove ?? existing?.autoApprove ?? false,
    pinned: raw.pinned ?? existing?.pinned ?? false,
    archived: raw.archived ?? existing?.archived ?? false,
    acpSessions: raw.acpSessions || existing?.acpSessions || {},
    queue: raw.queue || existing?.queue || [],
    running: existing ? existing.running : Boolean(raw.running),
    createdAt: validIsoOrFallback(raw.createdAt, existing?.createdAt || nowIso),
    updatedAt: validIsoOrFallback(raw.updatedAt, existing?.updatedAt || nowIso),
  }
  if (idx >= 0) {
    state.threads[idx] = th
  } else {
    state.threads.unshift(th)
  }
  const stored = state.threads[idx >= 0 ? idx : 0]
  syncThreadIndex(state.threads, stored)
  return stored
}

/**
 * Reduces workspace & thread lifecycle events. Returns `true` if the event kind was handled.
 */
export function reduceThreadEvent(state: ProjectedState, ev: JournalEvent): boolean {
  const { kind, payload: p } = ev
  switch (kind) {
    case 'workspace.registered': {
      const idx = state.workspaces.findIndex((w) => w.id === p.id)
      const item: WorkspaceView = {
        id: p.id,
        name: p.name,
        path: p.path,
        archived: Boolean(p.archived),
        createdAt: ev.ts,
      }
      if (idx >= 0) state.workspaces[idx] = item
      else state.workspaces.push(item)
      return true
    }

    case 'workspace.updated': {
      const ws = state.workspaces.find((w) => w.id === (ev.workspaceId || p.id))
      if (ws) {
        if (typeof p.name === 'string' && p.name.trim()) ws.name = p.name.trim()
        if (typeof p.archived === 'boolean') ws.archived = p.archived
      }
      return true
    }

    case 'workspace.deleted':
      state.workspaces = state.workspaces.filter((w) => w.id !== ev.workspaceId)
      return true

    // Inherited turns are history. Only the paged thread GET populates them.
    case 'thread.forked':
    case 'thread.created': {
      const id = p.id || ev.threadId
      if (!id) return true
      upsertThreadLocally(state, {
        ...p,
        id,
        directory: undefined,
        pendingWrite: undefined,
        guestPhase: undefined,
        writeNotice: undefined,
        workspaceId: p.workspaceId || ev.workspaceId || '',
        acpSessions: p.acpSessions || {},
        queue: p.queue || [],
        running: false,
        createdAt: p.createdAt || ev.ts,
        updatedAt: p.updatedAt || ev.ts,
      })
      return true
    }

    case 'thread.updated': {
      const th = findThread(state, ev.threadId)
      if (th) {
        if ('directory' in p) {
          th.directory = p.directory
          if (p.directory && ev.turnId) {
            const turns = state.turnsByThread[th.id]
            const source = turns?.find((turn) => turn.id === ev.turnId)?.isolatedUserTurn
            const user = source && turns?.find((turn) => turn.id === source)
            if (user) user.accessId = p.directory.id
          }
        }
        if ('guestPhase' in p) th.guestPhase = p.guestPhase
        if (p.pendingWrite) {
          th.pendingWrite = p.pendingWrite
          th.writeNotice = undefined
        }
        if (p.recoveringWrite && p.recoveringWrite === th.pendingWrite) th.writeNotice = p.reason
        if (p.finishedWrite && p.finishedWrite === th.pendingWrite) {
          th.pendingWrite = undefined
          th.writeNotice = undefined
        }
        if (typeof p.workspaceId === 'string' && p.workspaceId) {
          if (th.workspaceId && p.workspaceId !== th.workspaceId) {
            th.directory = undefined
            th.acpSessionId = ''
            th.acpSessions = {}
          }
          th.workspaceId = p.workspaceId
        }
        if (typeof p.title === 'string') th.title = p.title
        if (typeof p.agentId === 'string') {
          if (p.agentId !== th.agentId) th.directory = undefined
          if (th.kind !== 'group' && p.agentId && th.agentId && p.agentId !== th.agentId) {
            if (th.acpSessionId) {
              th.acpSessions = { ...(th.acpSessions || {}) }
              if (!th.acpSessions[th.agentId]) {
                th.acpSessions[th.agentId] = th.acpSessionId
              }
            }
            th.agentId = p.agentId
            th.acpSessionId = (th.acpSessions && th.acpSessions[p.agentId]) || ''
          } else {
            th.agentId = p.agentId
          }
        }
        if (typeof p.acpSessionId === 'string') {
          const owner = typeof p.acpSessionAgentId === 'string' ? p.acpSessionAgentId : ''
          if (owner) {
            th.acpSessions = { ...(th.acpSessions || {}) }
            if (p.acpSessionId) th.acpSessions[owner] = p.acpSessionId
            else delete th.acpSessions[owner]
            if (th.kind !== 'group' && owner === th.agentId) th.acpSessionId = p.acpSessionId
          } else {
            th.acpSessionId = p.acpSessionId
            if (th.kind !== 'group' && th.agentId && p.acpSessionId) {
              th.acpSessions = { ...(th.acpSessions || {}), [th.agentId]: p.acpSessionId }
            }
          }
        }
        if (p.acpSessions && typeof p.acpSessions === 'object') {
          if (Object.keys(p.acpSessions).length === 0) {
            th.acpSessions = {}
            if (th.kind !== 'group') th.acpSessionId = ''
          } else {
            const mergedSessions: Record<string, string> = { ...(th.acpSessions || {}) }
            for (const [agent, session] of Object.entries(p.acpSessions)) {
              if (typeof session !== 'string') continue
              if (session) mergedSessions[agent] = session
              else delete mergedSessions[agent]
            }
            th.acpSessions = mergedSessions
            if (th.kind !== 'group' && th.agentId && typeof mergedSessions[th.agentId] === 'string') {
              th.acpSessionId = mergedSessions[th.agentId]
            }
          }
        }
        if (typeof p.model === 'string') th.model = p.model
        if (typeof p.mode === 'string') th.mode = p.mode
        if (typeof p.fastMode === 'string') th.fastMode = p.fastMode
        if (typeof p.thinkingEffort === 'string') th.thinkingEffort = p.thinkingEffort
        if (typeof p.autoApprove === 'boolean') {
          th.autoApprove = p.autoApprove
          th.permissionProfile = undefined
        }
        if (
          p.permissionProfile === 'strict' ||
          p.permissionProfile === 'daily' ||
          p.permissionProfile === 'trusted' ||
          p.permissionProfile === 'auto'
        ) {
          th.permissionProfile = p.permissionProfile
        }
        if (typeof p.pinned === 'boolean') th.pinned = p.pinned
        if (typeof p.archived === 'boolean') th.archived = p.archived
        if (typeof p.reviewedSeq === 'number' && p.reviewedSeq > (th.reviewedSeq || 0)) {
          th.reviewedSeq = p.reviewedSeq
        }
        if (typeof p.groupMode === 'string') th.groupMode = p.groupMode
        if (typeof p.groupHostId === 'string') th.groupHostId = p.groupHostId
        if (Array.isArray(p.groupMembers)) {
          th.groupMembers = p.groupMembers.filter((x: unknown): x is string => typeof x === 'string')
        }
        if (p.preserveUpdatedAt !== true) {
          th.updatedAt = ev.ts
        }
      }
      return true
    }

    case 'thread.deleted':
      state.threads = state.threads.filter((t) => t.id !== ev.threadId)
      if (ev.threadId) {
        delete state.turnsByThread[ev.threadId]
        delete state.hydratedSeqByThread[ev.threadId]
      }
      return true

    default:
      return false
  }
}
