import { markRaw } from 'vue'
import { isAskQuestionTool, normalizeAskToolInput } from './askQuestion'
import {
  deletedTurnIds,
  findThread,
  findTurn,
  markRawSafe,
  NON_WHITESPACE_RE,
  touchThread,
  type ProjectedState,
} from './projectorState'
import type {
  AskCardItem,
  JournalEvent,
  QueueItem,
  ToolView,
  TurnBlock,
  TurnView,
} from './types'

function deriveAskCardsFromTools(threadTurns: TurnView[] | undefined, current: TurnView): AskCardItem[] {
  const priorIds = new Set<string>()
  if (threadTurns?.length) {
    for (let i = 0; i < threadTurns.length; i++) {
      const t = threadTurns[i]
      if (t.id === current.id) break
      if (t.actorId !== current.actorId) continue
      const tools = t.tools
      if (!tools?.length) continue
      for (let j = 0; j < tools.length; j++) {
        const tool = tools[j]
        if (tool.toolCallId && isAskQuestionTool(tool)) {
          priorIds.add(tool.toolCallId)
        }
      }
    }
  }
  const out: AskCardItem[] = []
  const tools = current.tools
  if (!tools?.length) return out
  for (let i = 0; i < tools.length; i++) {
    const tool = tools[i]
    if (!isAskQuestionTool(tool)) continue
    if (tool.toolCallId && priorIds.has(tool.toolCallId)) continue
    const items = normalizeAskToolInput(tool.rawInput)
    if (items.length > 0) out.push(...items)
  }
  return out
}

function addAssistantTurn(
  state: ProjectedState,
  ev: JournalEvent<'turn.started' | 'turn.interrupted'>,
  threadId: string,
): void {
  const p = ev.payload || {}
  const list = (state.turnsByThread[threadId] ||= [])
  const turnId = ev.turnId || ev.id
  if (!list.some((t) => t.id === turnId)) {
    list.push({
      id: turnId,
      threadId,
      role: 'assistant',
      actorId: ev.actorId || 'agent',
      actorName: p.actorName || ev.actorId,
      ...(p.isolatedUserTurn ? { isolatedUserTurn: p.isolatedUserTurn } : {}),
      ...('triggeredByUserId' in p && p.triggeredByUserId ? { triggeredByUserId: p.triggeredByUserId } : {}),
      ...('triggeredByName' in p && p.triggeredByName ? { triggeredByName: p.triggeredByName } : {}),
      model: p.model || '',
      content: '',
      thinking: '',
      hasContent: false,
      hasThinking: false,
      blocks: [],
      tools: [],
      plan: markRaw([]),
      permissions: [],
      status: 'streaming',
      createdAt: ev.ts,
    })
  }
}

function phaseSeparator(existing: string, incoming: string): string {
  if (!existing || !incoming) return ''
  let trailing = 0
  for (let i = existing.length - 1; i >= 0 && existing[i] === '\n' && trailing < 2; i--) {
    trailing++
  }
  let leading = 0
  for (let i = 0; i < incoming.length && incoming[i] === '\n' && leading < 2; i++) {
    leading++
  }
  const need = 2 - (trailing + leading)
  if (need === 2) return '\n\n'
  if (need === 1) return '\n'
  return ''
}

function ensureTurnBlocks(turn: TurnView): TurnBlock[] {
  if (turn.blocks) return turn.blocks
  const seeded: TurnBlock[] = []
  if (turn.thinking || turn.thinkingOmitted) {
    seeded.push({
      kind: 'thought',
      text: turn.thinking || '',
      omitted: Boolean(turn.thinkingOmitted),
    })
  }
  if (turn.tools?.length) {
    const ids = turn.tools.map((t) => t.toolCallId).filter(Boolean)
    if (ids.length) seeded.push({ kind: 'tool_group', toolCallIds: ids })
  }
  if (turn.permissions?.length) {
    for (const perm of turn.permissions) {
      if (perm.requestId) seeded.push({ kind: 'permission', requestId: perm.requestId })
    }
  }
  if (turn.content) {
    seeded.push({ kind: 'text', text: turn.content })
  }
  turn.blocks = seeded
  return seeded
}

function appendTurnText(turn: TurnView, delta: string): void {
  if (!delta) return
  const blocks = ensureTurnBlocks(turn)
  const last = blocks[blocks.length - 1]
  if (last && last.kind === 'text') {
    last.text = (last.text || '') + delta
    turn.content += delta
    return
  }
  if (turn.content) {
    turn.content += phaseSeparator(turn.content, delta)
  }
  turn.content += delta
  blocks.push({ kind: 'text', text: delta })
}

function appendTurnThought(turn: TurnView, delta: string): void {
  if (!delta) return
  const blocks = ensureTurnBlocks(turn)
  const last = blocks[blocks.length - 1]
  if (last && last.kind === 'thought') {
    last.text = (last.text || '') + delta
    turn.thinking = (turn.thinking || '') + delta
    return
  }
  if (turn.thinking) {
    turn.thinking += phaseSeparator(turn.thinking, delta)
  }
  turn.thinking = (turn.thinking || '') + delta
  blocks.push({ kind: 'thought', text: delta })
}

function recordTurnToolBlock(turn: TurnView, toolCallId?: string): void {
  if (!toolCallId) return
  const blocks = ensureTurnBlocks(turn)
  const last = blocks[blocks.length - 1]
  if (last && last.kind === 'tool_group') {
    last.toolCallIds ||= []
    if (!last.toolCallIds.includes(toolCallId)) {
      last.toolCallIds.push(toolCallId)
    }
    return
  }
  blocks.push({ kind: 'tool_group', toolCallIds: [toolCallId] })
}

function recordTurnPermissionBlock(turn: TurnView, requestId?: string): void {
  if (!requestId) return
  const blocks = ensureTurnBlocks(turn)
  if (blocks.some((b) => b.kind === 'permission' && b.requestId === requestId)) return
  blocks.push({ kind: 'permission', requestId })
}

/**
 * Reduces all `turn.*` events (streaming deltas, tools, permissions, completion, and queues).
 * Returns `true` if the event kind was handled.
 */
export function reduceTurnEvent(state: ProjectedState, ev: JournalEvent, covered: boolean): boolean {
  const { kind, payload: p } = ev
  switch (kind) {
    case 'turn.deleted': {
      if (!ev.threadId) return true
      const removeSet = deletedTurnIds(ev)
      if (!covered && removeSet.size > 0 && state.turnsByThread[ev.threadId]) {
        state.turnsByThread[ev.threadId] = state.turnsByThread[ev.threadId].filter((t) => !removeSet.has(t.id))
      }
      const th = findThread(state, ev.threadId)
      if (th) {
        th.acpSessionId = ''
        th.acpSessions = {}
        const list = state.turnsByThread[ev.threadId] || []
        th.running = list.some((t) => t.status === 'streaming')
        th.updatedAt = ev.ts
      }
      return true
    }

    case 'turn.user_message': {
      if (!ev.threadId) return true
      const list = (state.turnsByThread[ev.threadId] ||= [])
      const turnId = ev.turnId || ev.id
      const existing = list.find((t) => t.id === turnId)
      if (!covered && existing && p.isolatedTargets) existing.isolatedTargets = p.isolatedTargets
      if (!covered && existing && p.accessId) existing.accessId = p.accessId
      if (!covered && existing) {
        if (p.senderUserId) existing.senderUserId = p.senderUserId
        if (p.senderUsername) existing.senderUsername = p.senderUsername
        if (p.senderName) existing.senderName = p.senderName
        if (typeof p.humanOnly === 'boolean') existing.humanOnly = p.humanOnly
      }
      if (!covered && !existing) {
        const content = p.content || ''
        list.push({
          id: turnId,
          threadId: ev.threadId,
          role: 'user',
          ...(p.isolatedTargets ? { isolatedTargets: p.isolatedTargets } : {}),
          ...(p.accessId ? { accessId: p.accessId } : {}),
          ...(p.senderUserId ? { senderUserId: p.senderUserId } : {}),
          ...(p.senderUsername ? { senderUsername: p.senderUsername } : {}),
          ...(p.senderName ? { senderName: p.senderName } : {}),
          ...(typeof p.humanOnly === 'boolean' ? { humanOnly: p.humanOnly } : {}),
          actorId: ev.actorId || 'user',
          content,
          hasContent: Boolean(content && NON_WHITESPACE_RE.test(content)),
          hasThinking: false,
          status: 'done',
          createdAt: ev.ts,
        })
      }
      touchThread(state, ev.threadId, ev.ts)
      return true
    }

    case 'turn.started': {
      if (!ev.threadId) return true
      if (!covered) addAssistantTurn(state, ev, ev.threadId)
      const th = findThread(state, ev.threadId)
      if (th) {
        th.running = true
        th.updatedAt = ev.ts
      }
      return true
    }

    case 'turn.text_delta': {
      if (covered) return true
      const turn = findTurn(state, ev.threadId, ev.turnId)
      const delta = p.text || ''
      if (turn && delta) {
        appendTurnText(turn, delta)
        if (!turn.hasContent && NON_WHITESPACE_RE.test(delta)) {
          turn.hasContent = true
        }
      }
      return true
    }

    case 'turn.thought_delta': {
      if (covered) return true
      const turn = findTurn(state, ev.threadId, ev.turnId)
      const delta = p.text || ''
      if (turn && delta) {
        appendTurnThought(turn, delta)
        if (!turn.hasThinking && NON_WHITESPACE_RE.test(delta)) {
          turn.hasThinking = true
        }
      }
      return true
    }

    case 'turn.tool': {
      if (covered) return true
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (!turn) return true
      turn.tools ||= []
      const tv = p as ToolView
      const existing = turn.tools.find((t) => t.toolCallId === tv.toolCallId)
      const wasAskTool = existing ? isAskQuestionTool(existing) : false
      let targetTool: ToolView
      if (existing) {
        if (tv.title) existing.title = tv.title
        if (tv.kind) existing.kind = tv.kind
        if (tv.status) existing.status = tv.status
        if (tv.parentToolCallId !== undefined) existing.parentToolCallId = tv.parentToolCallId
        if (tv.actionContext !== undefined) existing.actionContext = markRawSafe(tv.actionContext)
        if (tv.rawInput !== undefined) existing.rawInput = markRawSafe(tv.rawInput)
        if (tv.rawOutput !== undefined) existing.rawOutput = markRawSafe(tv.rawOutput)
        if (tv.hasDetails !== undefined) existing.hasDetails = tv.hasDetails
        targetTool = existing
      } else {
        targetTool = {
          ...tv,
          ...(tv.actionContext !== undefined ? { actionContext: markRawSafe(tv.actionContext) } : {}),
          rawInput: markRawSafe(tv.rawInput),
          rawOutput: markRawSafe(tv.rawOutput),
        }
        turn.tools.push(targetTool)
        recordTurnToolBlock(turn, tv.toolCallId)
      }
      const isNowAskTool = isAskQuestionTool(targetTool)
      if (wasAskTool || isNowAskTool) {
        const cards = deriveAskCardsFromTools(
          ev.threadId ? state.turnsByThread[ev.threadId] : undefined,
          turn,
        )
        if (cards.length > 0) {
          turn.askCards = markRawSafe(cards)
        } else if (wasAskTool && !isNowAskTool) {
          turn.askCards = undefined
        }
      }
      return true
    }

    case 'turn.background': {
      if (covered) return true
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (turn?.status === 'streaming') turn.background = true
      return true
    }

    case 'turn.context': {
      const turn = ev.threadId && !covered ? findTurn(state, ev.threadId, ev.turnId) : undefined
      if (turn?.status === 'streaming' && (p.contextSize > 0 || p.contextUsed > 0)) {
        turn.contextSize = p.contextSize
        turn.contextUsed = p.contextUsed
      }
      return true
    }

    case 'turn.plan': {
      if (covered) return true
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (turn && Array.isArray(p)) turn.plan = markRawSafe(p)
      return true
    }

    case 'turn.patch': {
      if (covered) return true
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (turn && p.id) turn.patch = markRawSafe({ ...p })
      return true
    }

    case 'turn.permission.requested': {
      if (covered) return true
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (turn) {
        turn.permissions ||= []
        if (p.requestId && turn.permissions.some((perm) => perm.requestId === p.requestId)) return true
        turn.permissions.push({
          ...p,
          title: p.title || '',
          rawInput: markRawSafe(p.rawInput),
          options: markRawSafe(p.options || []),
          status: 'pending',
        })
        recordTurnPermissionBlock(turn, p.requestId)
      }
      return true
    }

    case 'turn.permission.resolved': {
      if (covered) return true
      const turn = findTurn(state, ev.threadId, ev.turnId)
      if (turn) {
        turn.permissions ||= []
        const perm = turn.permissions.find((x) => x.requestId === p.requestId)
        if (perm) {
          perm.decision = p.optionId
          if (p.project) perm.project = markRawSafe(p.project)
          if (p.resolvedByUserId) perm.resolvedByUserId = p.resolvedByUserId
          if (p.resolvedByName) perm.resolvedByName = p.resolvedByName
          perm.status = !p.optionId || String(p.optionId).startsWith('reject') ? 'denied' : 'approved'
        } else if (p.auto && p.requestId) {
          turn.permissions.push({
            requestId: p.requestId,
            toolCallId: p.toolCallId,
            title: p.title || '',
            options: markRaw([]),
            ...(p.triggeredByUserId ? { triggeredByUserId: p.triggeredByUserId } : {}),
            ...(p.triggeredByName ? { triggeredByName: p.triggeredByName } : {}),
            ...(p.resolvedByUserId ? { resolvedByUserId: p.resolvedByUserId } : {}),
            ...(p.resolvedByName ? { resolvedByName: p.resolvedByName } : {}),
            status: !p.optionId || String(p.optionId).startsWith('reject') ? 'denied' : 'approved',
            decision: p.optionId,
          })
          recordTurnPermissionBlock(turn, p.requestId)
        }
      }
      return true
    }

    case 'turn.interrupted':
    case 'turn.completed': {
      if (
        !covered &&
        ev.kind === 'turn.interrupted' &&
        p.startFailed &&
        ev.threadId &&
        findThread(state, ev.threadId)
      ) {
        addAssistantTurn(state, ev, ev.threadId)
      }
      const turn = covered ? undefined : findTurn(state, ev.threadId, ev.turnId)
      const finalStatus = p.status || (ev.kind === 'turn.interrupted' ? 'cancelled' : 'done')
      if (turn) {
        turn.status = finalStatus
        turn.background = false
        if (ev.kind === 'turn.interrupted' && typeof p.recoveryForTurnId === 'string' && p.recoveryForTurnId) {
          turn.recoveryForTurnId = p.recoveryForTurnId
        }
        if ((ev.kind === 'turn.interrupted' || finalStatus !== 'done') && turn.permissions?.length) {
          for (let i = 0; i < turn.permissions.length; i++) {
            if (turn.permissions[i].status === 'pending') {
              turn.permissions[i].status = 'cancelled'
            }
          }
        }
        if (p.askCards) turn.askCards = markRawSafe(p.askCards)
        if (p.error && !turn.content) {
          appendTurnText(turn, `Error: ${p.error}`)
          turn.hasContent = true
        }
        const hasTokenValues = (p.inputTokens || 0) > 0 || (p.outputTokens || 0) > 0
        const tokensReported = p.tokensReported === true || (p.tokensReported === undefined && hasTokenValues)
        turn.tokensReported = tokensReported
        turn.inputTokens = tokensReported ? p.inputTokens || 0 : 0
        turn.cachedReadTokens = tokensReported ? p.cachedReadTokens || 0 : 0
        turn.outputTokens = tokensReported ? p.outputTokens || 0 : 0
        if ((p.contextSize || 0) > 0 || (p.contextUsed || 0) > 0) {
          turn.contextSize = p.contextSize
          turn.contextUsed = p.contextUsed
        }
        const costSource = p.costSource === 'reported' || p.costSource === 'estimated' ? p.costSource : 'unavailable'
        turn.costSource = costSource
        turn.costUsd = costSource === 'unavailable' ? 0 : p.costUsd || 0
        if (typeof p.durationMs === 'number') turn.durationMs = p.durationMs
      }
      const th = findThread(state, ev.threadId)
      if (th) {
        const list = ev.threadId ? state.turnsByThread[ev.threadId] || [] : []
        th.running = list.some((t) => t.status === 'streaming')
        th.updatedAt = ev.ts
        if (!th.running) {
          th.lastCompletedSeq = ev.seq
          th.lastCompletedAt = ev.ts
          th.lastCompletedStatus = finalStatus
        }
      }
      return true
    }

    case 'turn.queued': {
      const th = findThread(state, ev.threadId)
      if (th) {
        th.queue ||= []
        const existing = p.id && th.queue.find((q) => q.id === p.id)
        if (existing && p.isolatedTargets) existing.isolatedTargets = p.isolatedTargets
        if (existing && p.accessId) existing.accessId = p.accessId
        if (!existing) {
          th.queue.push({ ...p })
        }
      }
      return true
    }

    case 'turn.queue_popped': {
      const th = findThread(state, ev.threadId)
      if (th && th.queue?.length) {
        if (p.id) {
          th.queue = th.queue.filter((item) => item.id !== p.id)
        } else {
          th.queue.shift()
        }
      }
      return true
    }

    case 'turn.queue_revised': {
      const th = findThread(state, ev.threadId)
      if (th && Array.isArray(p.items)) {
        th.queue = p.items.map((item: QueueItem) => ({ ...item }))
      }
      return true
    }

    case 'turn.queue_prioritized': {
      const th = findThread(state, ev.threadId)
      if (th && th.queue && th.queue.length > 1 && p.id) {
        const idx = th.queue.findIndex((item) => item.id === p.id)
        if (idx > 0) {
          const [picked] = th.queue.splice(idx, 1)
          th.queue.unshift(picked)
        }
      }
      return true
    }

    case 'turn.queue_cleared': {
      const th = findThread(state, ev.threadId)
      if (th) th.queue = []
      return true
    }

    default:
      return false
  }
}
