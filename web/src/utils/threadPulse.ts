import { t as tr } from '@/i18n'
import type { PlanStep, ToolView, TurnView } from '@/kernel/types'

export interface ThreadPulseSummary {
  running: boolean
  /** Single concise human-readable status label (never concatenates multiple truncated strings). */
  label: string
  /** Compact progress ratio such as "7/8", empty when no tool/plan steps exist. */
  progress: string
  /** Untruncated detail suitable for native hover tooltips. */
  detail: string
  toolDone: number
  toolTotal: number
  planDone: number
  planTotal: number
}

function collapseWhitespace(raw?: string): string {
  return (raw || '').replace(/\s+/g, ' ').trim()
}

/**
 * Strips noisy leading `cd <dir> && ` / `cd <dir>; ` prefixes from shell tool titles
 * so compact status capsules surface the actual command rather than a long home path.
 */
export function formatPulseToolLabel(tool?: ToolView | null): string {
  if (!tool) return ''
  const clean = collapseWhitespace(tool.title)
  if (!clean) return collapseWhitespace(tool.kind) || tr("执行工具")
  const stripped = clean.replace(/^cd\s+(?:"[^"]+"|'[^']+'|\S+)\s*(?:&&|;)\s*/i, '').trim()
  return stripped || clean
}

const INACTIVE_PULSE: ThreadPulseSummary = Object.freeze({
  running: false,
  label: '',
  progress: '',
  detail: '',
  toolDone: 0,
  toolTotal: 0,
  planDone: 0,
  planTotal: 0,
})

const NON_WHITESPACE_RE = /\S/

export function isSameThreadPulse(a: ThreadPulseSummary, b: ThreadPulseSummary): boolean {
  return (
    a.running === b.running &&
    a.label === b.label &&
    a.progress === b.progress &&
    a.detail === b.detail &&
    a.toolDone === b.toolDone &&
    a.toolTotal === b.toolTotal &&
    a.planDone === b.planDone &&
    a.planTotal === b.planTotal
  )
}

export function buildThreadPulse(running: boolean, turns: TurnView[]): ThreadPulseSummary {
  if (!running) {
    return INACTIVE_PULSE
  }

  let activeTurn: TurnView | undefined
  let fallbackAssistant: TurnView | undefined
  for (let i = turns.length - 1; i >= 0; i--) {
    const t = turns[i]
    if (t.role !== 'assistant') continue
    if (t.status === 'streaming') {
      activeTurn = t
      break
    }
    if (!fallbackAssistant) fallbackAssistant = t
  }
  if (!activeTurn) activeTurn = fallbackAssistant

  const tools: ToolView[] | undefined = activeTurn?.tools
  const toolTotal = tools ? tools.length : 0
  let toolDone = 0
  let activeTool: ToolView | undefined
  if (tools && toolTotal > 0) {
    for (let i = toolTotal - 1; i >= 0; i--) {
      const t = tools[i]
      const st = t.status
      if (st === 'completed' || st === 'done') {
        toolDone++
      } else if (!activeTool && st !== 'failed' && st !== 'error') {
        activeTool = t
      }
    }
    if (!activeTool) activeTool = tools[toolTotal - 1]
  }

  const plan: PlanStep[] | undefined = activeTurn?.plan
  const planTotal = plan ? plan.length : 0
  let planDone = 0
  let inProgressPlan: PlanStep | undefined
  let firstPendingPlan: PlanStep | undefined
  if (plan && planTotal > 0) {
    for (let i = 0; i < planTotal; i++) {
      const s = plan[i]
      if (s.status === 'completed') {
        planDone++
      } else {
        if (!firstPendingPlan) firstPendingPlan = s
        if (!inProgressPlan && s.status === 'in_progress') inProgressPlan = s
      }
    }
  }
  const activePlan = inProgressPlan || firstPendingPlan

  const progress = planTotal > 0 ? `${planDone}/${planTotal}` : toolTotal > 0 ? `${toolDone}/${toolTotal}` : ''

  let label = ''
  let detail = ''
  const planText = activePlan?.content ? collapseWhitespace(activePlan.content) : ''
  if (planText) {
    label = planText
    detail = planText
  } else if (activeTool) {
    label = formatPulseToolLabel(activeTool)
    detail = collapseWhitespace(activeTool.title) || label
  } else {
    // Prefer O(1) reactive boolean flags set by projector.ts so 60Hz text/thought deltas
    // never register activeTurn.content / activeTurn.thinking as reactive dependencies.
    const hasContent =
      activeTurn?.hasContent !== undefined
        ? activeTurn.hasContent
        : Boolean(activeTurn?.content && NON_WHITESPACE_RE.test(activeTurn.content))
    if (hasContent) {
      label = tr("回复中…")
      detail = tr("正在生成回复")
    } else {
      const hasThinking =
        activeTurn?.hasThinking !== undefined
          ? activeTurn.hasThinking
          : Boolean(activeTurn?.thinking && NON_WHITESPACE_RE.test(activeTurn.thinking))
      if (hasThinking) {
        label = tr("思考中…")
        detail = tr("正在思考")
      } else {
        label = tr("运行中")
        detail = tr("对话运行中")
      }
    }
  }

  return {
    running: true,
    label,
    progress,
    detail,
    toolDone,
    toolTotal,
    planDone,
    planTotal,
  }
}
