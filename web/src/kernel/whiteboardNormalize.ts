import { parseDiagram } from '@/learning/graph'
import {
  clampInteractiveHeight,
  defaultTitleForKind,
  INTERACTIVE_KIND_ALIASES,
  isRecord,
  unwrapHtmlFence,
  VALID_KINDS,
  type TurnSegment,
  type WhiteboardAnalogyPair,
  type WhiteboardCauseNode,
  type WhiteboardCompareItem,
  type WhiteboardCompareRow,
  type WhiteboardData,
  type WhiteboardFormulaPart,
  type WhiteboardInstanceMark,
  type WhiteboardInstanceRow,
  type WhiteboardStep,
  type WhiteboardViewKind,
} from './whiteboardTypes'

export function normalizeSteps(rawSteps: unknown): WhiteboardStep[] {
  if (!Array.isArray(rawSteps)) return []
  return rawSteps
    .filter(
      (s): s is Record<string, unknown> =>
        isRecord(s) && Boolean(s.say || s.md || s.title || s.summary || s.svg),
    )
    .map((s, idx) => ({
      title: typeof s.title === 'string' && s.title.trim() ? s.title.trim() : `第 ${idx + 1} 步`,
      say: typeof s.say === 'string' ? s.say : typeof s.summary === 'string' ? s.summary : '',
      md: typeof s.md === 'string' ? s.md : undefined,
      svg: typeof s.svg === 'string' ? s.svg : undefined,
    }))
}

export function normalizeViewObject(raw: unknown, isStreaming = false): WhiteboardData | null {
  if (!isRecord(raw)) return null
  const obj = raw
  const rawKind = typeof obj.kind === 'string' ? obj.kind.trim().toLowerCase() : ''
  const steps = normalizeSteps(obj.steps)
  const svg = typeof obj.svg === 'string' ? obj.svg : ''
  const normalizedRawKind = INTERACTIVE_KIND_ALIASES.has(rawKind) ? 'interactive' : rawKind
  const html =
    typeof obj.html === 'string'
      ? unwrapHtmlFence(obj.html)
      : normalizedRawKind === 'interactive' && typeof obj.code === 'string'
        ? unwrapHtmlFence(obj.code)
        : undefined
  const height = clampInteractiveHeight(obj.height)

  let kind: WhiteboardViewKind | null = VALID_KINDS.has(normalizedRawKind as WhiteboardViewKind)
    ? (normalizedRawKind as WhiteboardViewKind)
    : null

  if (!kind) {
    if (html && html.trim()) kind = 'interactive'
    else if (svg && steps.length) kind = 'steps'
    else if (svg) kind = 'draw'
    else return null
  }

  if (kind === 'graph') {
    const graph = !isStreaming && parseDiagram(obj)
    if (!graph) return null
    const title = (typeof obj.title === 'string' && obj.title.trim()) || defaultTitleForKind(kind)
    const alt = Object.values(graph.relations)
      .map((r) =>
        [graph.mentions[r.from]?.name, r.kind, graph.mentions[r.to]?.name, r.condition]
          .filter(Boolean)
          .join(' '),
      )
      .join('；')
      .slice(0, 600)
    return { kind, title, graph, alt, svg: '', steps: [] }
  }

  // Validate required payload for non-streaming completed views
  if (!isStreaming) {
    if (kind === 'draw' && !svg.includes('<svg')) return null
    if (kind === 'steps' && !svg.includes('<svg') && !steps.some((s) => s.svg)) return null
    if (kind === 'interactive' && (!html || !html.trim())) return null
    if (kind === 'compare' && (!Array.isArray(obj.items) || !Array.isArray(obj.rows))) return null
    if (kind === 'formula' && typeof obj.tex !== 'string') return null
    if (kind === 'instance' && typeof obj.code !== 'string' && !Array.isArray(obj.rows)) return null
    if (kind === 'cause' && !Array.isArray(obj.chain)) return null
    if (kind === 'analogy' && !Array.isArray(obj.pairs)) return null
    if (kind === 'quiz' && typeof obj.question !== 'string') return null
  }

  return {
    kind,
    title: typeof obj.title === 'string' && obj.title.trim() ? obj.title.trim() : defaultTitleForKind(kind),
    topics: Array.isArray(obj.topics)
      ? [
          ...new Set<string>(
            obj.topics
              .filter((v): v is string => typeof v === 'string' && Boolean(v.trim()))
              .map((v) => v.trim().replace(/\s+/g, ' ').slice(0, 40)),
          ),
        ].slice(0, 12)
      : undefined,
    topic: typeof obj.topic === 'string' ? obj.topic.trim().replace(/\s+/g, ' ').slice(0, 40) : undefined,
    alt: typeof obj.alt === 'string' ? obj.alt : undefined,
    svg,
    steps,
    html,
    height,
    items: Array.isArray(obj.items) ? (obj.items as WhiteboardCompareItem[]) : undefined,
    rows: Array.isArray(obj.rows) ? (obj.rows as WhiteboardCompareRow[] | WhiteboardInstanceRow[]) : undefined,
    bottom: typeof obj.bottom === 'string' ? obj.bottom : undefined,
    tex: typeof obj.tex === 'string' ? obj.tex : undefined,
    parts: Array.isArray(obj.parts) ? (obj.parts as WhiteboardFormulaPart[]) : undefined,
    read: typeof obj.read === 'string' ? obj.read : undefined,
    lang: typeof obj.lang === 'string' ? obj.lang : undefined,
    code: typeof obj.code === 'string' ? obj.code : undefined,
    marks: Array.isArray(obj.marks) ? (obj.marks as WhiteboardInstanceMark[]) : undefined,
    chain: Array.isArray(obj.chain) ? (obj.chain as WhiteboardCauseNode[]) : undefined,
    flip: typeof obj.flip === 'string' ? obj.flip : undefined,
    source: typeof obj.source === 'string' ? obj.source : undefined,
    pairs: Array.isArray(obj.pairs) ? (obj.pairs as WhiteboardAnalogyPair[]) : undefined,
    breaks: typeof obj.breaks === 'string' ? obj.breaks : undefined,
    question: typeof obj.question === 'string' ? obj.question : undefined,
    hint: typeof obj.hint === 'string' ? obj.hint : undefined,
    answer: typeof obj.answer === 'string' ? obj.answer : undefined,
    streaming: isStreaming,
  }
}

export function hasStreamingRenderableContent(view: WhiteboardData): boolean {
  switch (view.kind) {
    case 'steps':
      return view.svg.includes('<svg') || view.steps.length > 0
    case 'draw':
      return view.svg.includes('<svg')
    case 'graph':
    case 'interactive':
      // Never execute half-streamed HTML/JS mid-generation; mount cleanly once complete.
      return false
    case 'compare':
      return Boolean(view.items?.length || view.rows?.length)
    case 'formula':
      return Boolean(view.tex)
    case 'instance':
      return Boolean(view.code || view.rows?.length)
    case 'cause':
      return Boolean(view.chain?.length)
    case 'analogy':
      return Boolean(view.pairs?.length)
    case 'quiz':
      return Boolean(view.question)
  }
}

export function convertProtocolObjectToSegment(raw: unknown, streamingTail: boolean): TurnSegment | null {
  if (!isRecord(raw)) return null
  if (raw.t === 'text' && typeof raw.md === 'string' && raw.md.trim()) {
    return { type: 'markdown', text: raw.md }
  }
  if (raw.t === 'view') {
    const view = normalizeViewObject(raw, streamingTail)
    if (view) {
      if (streamingTail && view.kind === 'interactive') {
        return {
          type: 'whiteboard_pending',
          title: view.title ? `正在构建交互实验：${view.title}` : '正在构建交互实验白板',
        }
      }
      if (
        streamingTail &&
        (view.kind === 'draw' || view.kind === 'steps') &&
        !view.svg.includes('<svg') &&
        !view.steps.length
      ) {
        return { type: 'whiteboard_pending', title: view.title || '正在绘制交互白板' }
      }
      return { type: 'whiteboard', data: view }
    }
    if (streamingTail) {
      return {
        type: 'whiteboard_pending',
        title: typeof raw.title === 'string' && raw.title ? `正在绘制：${raw.title}` : '正在绘制交互白板',
      }
    }
  }
  return null
}
