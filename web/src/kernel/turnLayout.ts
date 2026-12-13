import { stripAskQuestionEcho } from './askQuestion'
import { splitTurnSegments, type TurnSegment } from './whiteboard'
import type { AskCardItem, PermissionView, ToolView, TurnView } from './types'

const NON_WHITESPACE_RE = /\S/

export type PromotedWhiteboardSegment = Exclude<TurnSegment, { type: 'markdown' }>

export type ProcessRailItem =
  | { key: string; kind: 'thought'; thoughtIndex: number; text: string; omitted: boolean }
  | { key: string; kind: 'narration'; text: string }
  | { key: string; kind: 'tool_group'; tools: ToolView[] }
  | { key: string; kind: 'permission'; permission: PermissionView }

export interface TurnLayout {
  structured: boolean
  processItems: ProcessRailItem[]
  thoughtsOnly: boolean
  pendingPermissions: PermissionView[]
  promotedWhiteboards: PromotedWhiteboardSegment[]
  deliverableTexts: string[]
  deliverableCopyText: string
  hasProcessNarration: boolean
  narrationCount: number
  toolCount: number
  thoughtCount: number
  resolvedPermissionCount: number
}

type TimelineNode =
  | { kind: 'thought'; thoughtIndex: number; text: string; omitted: boolean }
  | { kind: 'text'; text: string }
  | { kind: 'tool_group'; tools: ToolView[] }
  | { kind: 'permission'; permission: PermissionView }
  | { kind: 'pending_perm_boundary' }

function joinBlocks(a: string, b: string): string {
  const left = a.trimEnd()
  const right = b.trimStart()
  if (!left) return b
  if (!right) return a
  return `${left}\n\n${right}`
}

function splitWhiteboardsFromText(
  text: string,
  streaming: boolean,
): { prose: string; whiteboards: PromotedWhiteboardSegment[] } {
  if (!text.includes('<im-xiaoming-whiteboard')) {
    return { prose: text.trim(), whiteboards: [] }
  }
  const segs = splitTurnSegments(text, streaming)
  const whiteboards: PromotedWhiteboardSegment[] = []
  const markdownParts: string[] = []
  for (const seg of segs) {
    if (seg.type === 'markdown') {
      if (NON_WHITESPACE_RE.test(seg.text)) {
        markdownParts.push(seg.text.trim())
      }
    } else {
      whiteboards.push(seg)
    }
  }
  return {
    prose: markdownParts.join('\n\n'),
    whiteboards,
  }
}

/**
 * Partitions a TurnView's chronological blocks into two clear typographic layers:
 * 1. `processItems` — thoughts, intermediate narrations, tool groups, and resolved approvals.
 * 2. `deliverableTexts` — the final response after the last execution step (or a promoted
 *    fallback when no text follows the last tool call).
 */
export function computeTurnLayout(
  turn: TurnView,
  visibleTools: readonly ToolView[],
  effectiveAskCards: readonly AskCardItem[],
): TurnLayout {
  const allPerms = turn.permissions || []
  const pendingPermissions = allPerms.filter((p) => p.status === 'pending')

  if (!turn.blocks?.length) {
    const clean = stripAskQuestionEcho(turn.content || '', [...effectiveAskCards])
    const deliverableTexts = NON_WHITESPACE_RE.test(clean) ? [clean] : []
    return {
      structured: false,
      processItems: [],
      thoughtsOnly: false,
      pendingPermissions: allPerms,
      promotedWhiteboards: [],
      deliverableTexts,
      deliverableCopyText: clean || turn.content || '',
      hasProcessNarration: false,
      narrationCount: 0,
      toolCount: visibleTools.length,
      thoughtCount: turn.hasThinking || turn.thinking || turn.thinkingOmitted ? 1 : 0,
      resolvedPermissionCount: allPerms.length - pendingPermissions.length,
    }
  }

  const streaming = turn.status === 'streaming'
  const visibleToolById = new Map<string, ToolView>()
  for (const tool of visibleTools) {
    if (tool.toolCallId) visibleToolById.set(tool.toolCallId, tool)
  }
  const permById = new Map<string, PermissionView>()
  for (const perm of allPerms) {
    if (perm.requestId) permById.set(perm.requestId, perm)
  }

  const timeline: TimelineNode[] = []
  const placedToolIds = new Set<string>()
  const placedPermIds = new Set<string>()
  let thoughtCounter = 0

  for (const block of turn.blocks) {
    if (block.kind === 'thought') {
      const thoughtIndex = thoughtCounter++
      const text = block.text || ''
      const omitted = Boolean(block.omitted)
      if (!omitted && !NON_WHITESPACE_RE.test(text)) continue
      timeline.push({ kind: 'thought', thoughtIndex, text, omitted })
      continue
    }

    if (block.kind === 'text') {
      const cleaned = effectiveAskCards.length
        ? stripAskQuestionEcho(block.text || '', [...effectiveAskCards])
        : block.text || ''
      if (!NON_WHITESPACE_RE.test(cleaned)) continue
      const prev = timeline[timeline.length - 1]
      if (prev && prev.kind === 'text') {
        prev.text = joinBlocks(prev.text, cleaned)
      } else {
        timeline.push({ kind: 'text', text: cleaned })
      }
      continue
    }

    if (block.kind === 'tool_group') {
      const resolved: ToolView[] = []
      for (const id of block.toolCallIds || []) {
        if (!id || placedToolIds.has(id)) continue
        const tool = visibleToolById.get(id)
        if (!tool) continue
        placedToolIds.add(id)
        resolved.push(tool)
      }
      if (!resolved.length) continue
      const prev = timeline[timeline.length - 1]
      if (prev && prev.kind === 'tool_group') {
        prev.tools.push(...resolved)
      } else {
        timeline.push({ kind: 'tool_group', tools: resolved })
      }
      continue
    }

    if (block.kind === 'permission') {
      const id = block.requestId
      if (!id || placedPermIds.has(id)) continue
      const perm = permById.get(id)
      if (!perm) continue
      placedPermIds.add(id)
      if (perm.status === 'pending') {
        timeline.push({ kind: 'pending_perm_boundary' })
      } else {
        timeline.push({ kind: 'permission', permission: perm })
      }
    }
  }

  // Include any visible tools not explicitly referenced in blocks (e.g. tools missing toolCallId).
  const unplacedTools = visibleTools.filter((t) => !t.toolCallId || !placedToolIds.has(t.toolCallId))
  if (unplacedTools.length) {
    timeline.push({ kind: 'tool_group', tools: unplacedTools })
  }

  let lastWorkIdx = -1
  for (let i = timeline.length - 1; i >= 0; i--) {
    if (timeline[i].kind !== 'text') {
      lastWorkIdx = i
      break
    }
  }

  const processNodes = lastWorkIdx >= 0 ? timeline.slice(0, lastWorkIdx + 1) : []
  const deliverableNodes = lastWorkIdx >= 0 ? timeline.slice(lastWorkIdx + 1) : timeline

  // When a finished turn ends immediately after a tool call without follow-up text,
  // promote the last narration block into the deliverable so the card body is never blank.
  if (!streaming && deliverableNodes.length === 0 && effectiveAskCards.length === 0) {
    let lastTextIdx = -1
    for (let i = processNodes.length - 1; i >= 0; i--) {
      if (processNodes[i].kind === 'text') {
        lastTextIdx = i
        break
      }
    }
    if (lastTextIdx >= 0) {
      const [promoted] = processNodes.splice(lastTextIdx, 1)
      deliverableNodes.push(promoted)
    }
  }

  const processItems: ProcessRailItem[] = []
  const promotedWhiteboards: PromotedWhiteboardSegment[] = []
  let narrationCount = 0
  let toolCount = 0
  let thoughtCount = 0
  let resolvedPermissionCount = 0

  for (let i = 0; i < processNodes.length; i++) {
    const node = processNodes[i]
    if (node.kind === 'pending_perm_boundary') continue

    if (node.kind === 'thought') {
      thoughtCount++
      processItems.push({
        key: `thought-${node.thoughtIndex}`,
        kind: 'thought',
        thoughtIndex: node.thoughtIndex,
        text: node.text,
        omitted: node.omitted,
      })
      continue
    }

    if (node.kind === 'text') {
      const { prose, whiteboards } = splitWhiteboardsFromText(node.text, streaming)
      if (whiteboards.length) {
        promotedWhiteboards.push(...whiteboards)
      }
      if (prose) {
        narrationCount++
        processItems.push({
          key: `narration-${i}`,
          kind: 'narration',
          text: prose,
        })
      }
      continue
    }

    if (node.kind === 'tool_group') {
      toolCount += node.tools.length
      const prev = processItems[processItems.length - 1]
      if (prev && prev.kind === 'tool_group') {
        prev.tools.push(...node.tools)
      } else {
        processItems.push({
          key: `tools-${node.tools[0]?.toolCallId || i}`,
          kind: 'tool_group',
          tools: [...node.tools],
        })
      }
      continue
    }

    if (node.kind === 'permission') {
      resolvedPermissionCount++
      processItems.push({
        key: `perm-${node.permission.requestId}`,
        kind: 'permission',
        permission: node.permission,
      })
    }
  }

  const deliverableTexts: string[] = []
  for (const node of deliverableNodes) {
    if (node.kind === 'text' && NON_WHITESPACE_RE.test(node.text)) {
      deliverableTexts.push(node.text.trim())
    }
  }

  const deliverableCopyText = deliverableTexts.length
    ? deliverableTexts.join('\n\n')
    : stripAskQuestionEcho(turn.content || '', [...effectiveAskCards]).trim()

  const thoughtsOnly =
    processItems.length > 0 &&
    toolCount === 0 &&
    narrationCount === 0 &&
    resolvedPermissionCount === 0

  return {
    structured: true,
    processItems,
    thoughtsOnly,
    pendingPermissions,
    promotedWhiteboards,
    deliverableTexts,
    deliverableCopyText,
    hasProcessNarration: narrationCount > 0,
    narrationCount,
    toolCount,
    thoughtCount,
    resolvedPermissionCount,
  }
}
