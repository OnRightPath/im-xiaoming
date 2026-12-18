import { prepareTurnView, type ProjectedState } from '@/kernel/projector'
import type { TurnView } from '@/kernel/types'

function isSameHydratedTurn(local: TurnView, fetched: TurnView): boolean {
  const sameThinking =
    (fetched.thinkingOmitted && Boolean(local.thinking)) ||
    (local.thinking || '') === (fetched.thinking || '')
  if (
    local.status !== fetched.status ||
    local.recoveryForTurnId !== fetched.recoveryForTurnId ||
    local.content !== fetched.content ||
    !sameThinking ||
    (local.snapshot?.id || '') !== (fetched.snapshot?.id || '') ||
    local.inputTokens !== fetched.inputTokens ||
    local.outputTokens !== fetched.outputTokens ||
    local.contextUsed !== fetched.contextUsed ||
    local.contextSize !== fetched.contextSize ||
    local.durationMs !== fetched.durationMs ||
    local.costUsd !== fetched.costUsd ||
    (local.askCards?.length || 0) !== (fetched.askCards?.length || 0) ||
    (local.askCards?.length && JSON.stringify(local.askCards) !== JSON.stringify(fetched.askCards)) ||
    (local.plan?.length || 0) !== (fetched.plan?.length || 0) ||
    local.plan?.some((step, i) => {
      const next = fetched.plan?.[i]
      return !next || step.content !== next.content || step.status !== next.status || step.priority !== next.priority
    })
  ) {
    return false
  }
  const lTools = local.tools
  const fTools = fetched.tools
  const toolLen = lTools?.length || 0
  if (toolLen !== (fTools?.length || 0)) return false
  for (let i = 0; i < toolLen; i++) {
    const lt = lTools![i]
    const ft = fTools![i]
    const sameTitle =
      lt.title === ft.title || (Boolean(ft.hasDetails) && lt.rawInput !== undefined) || (Boolean(ft.hasDetails) && lt.rawOutput !== undefined)
    if (lt.toolCallId !== ft.toolCallId || lt.status !== ft.status || !sameTitle) {
      return false
    }
  }
  const lPerms = local.permissions
  const fPerms = fetched.permissions
  const permLen = lPerms?.length || 0
  if (permLen !== (fPerms?.length || 0)) return false
  for (let i = 0; i < permLen; i++) {
    const lp = lPerms![i]
    const fp = fPerms![i]
    if (lp.requestId !== fp.requestId || lp.status !== fp.status || lp.decision !== fp.decision) {
      return false
    }
  }
  const lBlocks = local.blocks
  const fBlocks = fetched.blocks
  const blockLen = lBlocks?.length || 0
  if (blockLen !== (fBlocks?.length || 0)) return false
  for (let i = 0; i < blockLen; i++) {
    const lb = lBlocks![i]
    const fb = fBlocks![i]
    if (lb.kind !== fb.kind || (lb.requestId || '') !== (fb.requestId || '')) return false
    if (lb.kind === 'thought') {
      const sameBlockThought = (fb.omitted && Boolean(lb.text)) || (lb.text || '') === (fb.text || '')
      if (!sameBlockThought) return false
    } else if (lb.kind === 'text') {
      if ((lb.text || '') !== (fb.text || '')) return false
    } else if (lb.kind === 'tool_group') {
      const lIds = lb.toolCallIds || []
      const fIds = fb.toolCallIds || []
      if (lIds.length !== fIds.length) return false
      for (let j = 0; j < lIds.length; j++) {
        if (lIds[j] !== fIds[j]) return false
      }
    }
  }
  return true
}

function mergeHydratedTurnWithLocal(local: TurnView, fetched: TurnView): TurnView {
  if (fetched.thinkingOmitted && local.thinking) {
    fetched.thinking = local.thinking
    fetched.thinkingOmitted = false
    fetched.hasThinking = true
    if (fetched.blocks?.length && local.blocks?.length) {
      const localThoughts = local.blocks.filter((b) => b.kind === 'thought' && b.text)
      let tIdx = 0
      for (let i = 0; i < fetched.blocks.length; i++) {
        const fb = fetched.blocks[i]
        if (fb.kind === 'thought' && fb.omitted && tIdx < localThoughts.length) {
          fb.text = localThoughts[tIdx++].text
          fb.omitted = false
        }
      }
    }
  }
  if (local.tools?.length && fetched.tools?.length) {
    const localToolById = new Map(local.tools.map((t) => [t.toolCallId, t]))
    for (let i = 0; i < fetched.tools.length; i++) {
      const ft = fetched.tools[i]
      if (!ft.hasDetails || ft.rawInput !== undefined || ft.rawOutput !== undefined) continue
      const lt = localToolById.get(ft.toolCallId)
      if (!lt) continue
      if (lt.rawInput !== undefined || lt.rawOutput !== undefined) {
        if (lt.title && lt.title.length > ft.title.length) ft.title = lt.title
        if (lt.rawInput !== undefined) ft.rawInput = lt.rawInput
        if (lt.rawOutput !== undefined) ft.rawOutput = lt.rawOutput
      }
    }
  }
  return fetched
}

// A fresh page replaces the cached window. A late response must not erase
// newer stream events, and an in-flight user message has no server record yet.
export function applyThreadHistory(
  state: ProjectedState,
  threadId: string,
  turns: TurnView[],
  seq: number,
  pendingSends: ReadonlySet<string>,
  newerTurns?: ReadonlySet<string>,
  paged = false,
) {
  const lastFetch = state.hydratedSeqByThread[threadId] || 0
  if (seq && seq < lastFetch) return
  if (seq > lastFetch) state.hydratedSeqByThread[threadId] = seq

  const existing = state.turnsByThread[threadId]
  if (!existing?.length) {
    state.turnsByThread[threadId] = turns.map(prepareTurnView)
    return
  }

  const stale = !seq || seq < state.lastSeq
  const byId = new Map(existing.map((turn) => [turn.id, turn]))
  const merged = turns.map((raw) => {
    const fetched = prepareTurnView(raw)
    const local = byId.get(fetched.id)
    if (!local) return fetched
    byId.delete(fetched.id)
    if (stale && (!newerTurns || newerTurns.has(fetched.id)) && local.content.length >= fetched.content.length) return local
    return isSameHydratedTurn(local, fetched) ? local : mergeHydratedTurnWithLocal(local, fetched)
  })
  for (const local of byId.values()) {
    // An unmatched old page is not a new message at the end of the thread.
    const keepLive = stale && (!paged || newerTurns?.has(local.id))
    if (keepLive || pendingSends.has(local.id)) merged.push(local)
  }
  if (merged.length !== existing.length || merged.some((turn, i) => turn !== existing[i])) {
    state.turnsByThread[threadId] = merged
  }
}

export function prependThreadHistory(state: ProjectedState, threadId: string, turns: TurnView[]) {
  const existing = state.turnsByThread[threadId] || []
  const ids = new Set(existing.map((turn) => turn.id))
  const older = turns.map(prepareTurnView).filter((turn) => !ids.has(turn.id))
  if (!older.length) return
  state.turnsByThread[threadId] = [...older, ...existing]
}
