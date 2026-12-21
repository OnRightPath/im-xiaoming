import type { Graph } from '@/learning/graph'

export const MAX_WHITEBOARD_HTML_CHARS = 128_000

export interface WhiteboardStep {
  title?: string
  say?: string
  md?: string
  svg?: string
}

export type WhiteboardViewKind =
  | 'graph'
  | 'draw'
  | 'steps'
  | 'interactive'
  | 'compare'
  | 'formula'
  | 'instance'
  | 'cause'
  | 'analogy'
  | 'quiz'

export interface WhiteboardCompareItem {
  name: string
}
export interface WhiteboardCompareRow {
  aspect: string
  values: string[]
}
export interface WhiteboardFormulaPart {
  sym: string
  means: string
}
export interface WhiteboardInstanceMark {
  line: number
  note: string
}
export interface WhiteboardInstanceRow {
  label: string
  value: string
}
export interface WhiteboardCauseNode {
  text: string
}
export interface WhiteboardAnalogyPair {
  real: string
  like: string
}

export interface WhiteboardData {
  graph?: Graph
  kind: WhiteboardViewKind
  title: string
  topics?: string[]
  topic?: string
  alt?: string
  svg: string
  steps: WhiteboardStep[]
  // Interactive sandbox HTML/CSS/JS lab fields
  html?: string
  height?: number
  // Structured multi-view fields
  items?: WhiteboardCompareItem[]
  rows?: WhiteboardCompareRow[] | WhiteboardInstanceRow[]
  bottom?: string
  tex?: string
  parts?: WhiteboardFormulaPart[]
  read?: string
  lang?: string
  code?: string
  marks?: WhiteboardInstanceMark[]
  chain?: WhiteboardCauseNode[]
  flip?: string
  source?: string
  pairs?: WhiteboardAnalogyPair[]
  breaks?: string
  question?: string
  hint?: string
  answer?: string
  streaming?: boolean
}

export type TurnSegment =
  | { type: 'markdown'; text: string }
  | { type: 'whiteboard'; data: WhiteboardData }
  | { type: 'whiteboard_pending'; title: string }

export const VALID_KINDS = new Set<WhiteboardViewKind>([
  'graph',
  'draw',
  'steps',
  'interactive',
  'compare',
  'formula',
  'instance',
  'cause',
  'analogy',
  'quiz',
])

export const INTERACTIVE_KIND_ALIASES = new Set(['interactive', 'sim', 'sandbox', 'lab', 'widget'])

export function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value && typeof value === 'object' && !Array.isArray(value))
}

export function clampInteractiveHeight(raw: unknown): number | undefined {
  if (raw == null || raw === '') return undefined
  const n = Number(raw)
  if (!Number.isFinite(n) || n <= 0) return undefined
  return Math.max(220, Math.min(920, Math.round(n)))
}

export function unwrapHtmlFence(raw: string): string {
  const trimmed = raw.trim()
  const fenceMatch = /^```(?:html|htm)?\s*\n([\s\S]*?)\n```\s*$/i.exec(trimmed)
  return fenceMatch ? fenceMatch[1].trim() : trimmed
}

export function defaultTitleForKind(kind: WhiteboardViewKind): string {
  switch (kind) {
    case 'steps': return '边讲边画'
    case 'graph': return '知识图谱'
    case 'draw': return '概念白板'
    case 'interactive': return '交互实验白板'
    case 'compare': return '核心对比'
    case 'formula': return '公式拆解'
    case 'instance': return '关键实例'
    case 'cause': return '因果推演'
    case 'analogy': return '直觉类比'
    case 'quiz': return '用模型预测一下'
  }
}
