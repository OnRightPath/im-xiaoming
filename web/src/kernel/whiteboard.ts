/**
 * Next-Gen Streaming Whiteboard Block Parser
 * Supports:
 * 1. Native NDJSON teaching blocks (vibe-learning protocol + 10x extensions:
 *    draw, steps, compare, formula, instance, cause, analogy, quiz) with
 *    live partial-JSON repair so text and SVG draw progressively while streaming!
 * 2. Legacy/inline <im-xiaoming-whiteboard>...</im-xiaoming-whiteboard> tags in normal chat.
 */

import { parseDiagram, type Graph } from '@/learning/graph'
import { findProtectedCodeRanges } from './protectedCode'
import { MAX_WHITEBOARD_SVG_CHARS } from './markdown'
import type { VisualContinuityItem } from './whiteboardSpec'

export { MAX_WHITEBOARD_SVG_CHARS }
export {
  applySvgStepState,
  evalStepElementState,
  parseStepRule,
  stampSvgStepClasses,
} from './whiteboardSteps'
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

const VALID_KINDS = new Set<WhiteboardViewKind>([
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

const INTERACTIVE_KIND_ALIASES = new Set(['interactive', 'sim', 'sandbox', 'lab', 'widget'])

const WB_COMPLETE_RE = /<im-xiaoming-whiteboard\b([^>]*)>([\s\S]*?)<\/im-xiaoming-whiteboard>/g

interface WhiteboardTagAttrs {
  title: string
  kind: string
  alt?: string
  height?: number
}

function clampInteractiveHeight(raw: unknown): number | undefined {
  if (raw == null || raw === '') return undefined
  const n = Number(raw)
  if (!Number.isFinite(n) || n <= 0) return undefined
  return Math.max(220, Math.min(920, Math.round(n)))
}

function parseTagAttrs(attrStr: string): WhiteboardTagAttrs {
  const out: WhiteboardTagAttrs = { title: '', kind: '' }
  if (!attrStr) return out
  const attrRe = /([a-zA-Z0-9_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')/g
  let m: RegExpExecArray | null
  while ((m = attrRe.exec(attrStr)) !== null) {
    const key = m[1].toLowerCase()
    const val = (m[2] ?? m[3] ?? '').trim()
    if (key === 'title') out.title = val
    else if (key === 'kind') out.kind = val.toLowerCase()
    else if (key === 'alt') out.alt = val
    else if (key === 'height') out.height = clampInteractiveHeight(val)
  }
  return out
}

function unwrapHtmlFence(raw: string): string {
  const trimmed = raw.trim()
  const fenceMatch = /^```(?:html|htm)?\s*\n([\s\S]*?)\n```\s*$/i.exec(trimmed)
  return fenceMatch ? fenceMatch[1].trim() : trimmed
}

function isInsideRanges(pos: number, ranges: Array<[number, number]>): boolean {
  for (let i = 0; i < ranges.length; i++) {
    const [start, end] = ranges[i]
    if (pos >= start && pos < end) return true
    if (start > pos) break
  }
  return false
}

function rewriteFencedBlocks(
  raw: string,
  transform: (info: string, body: string) => string | null,
): string {
  if (!raw.includes('```') && !raw.includes('~~~')) return raw
  const lines = raw.split('\n')
  const out: string[] = []
  let i = 0

  while (i < lines.length) {
    const openMatch = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(lines[i])
    if (!openMatch || (openMatch[1][0] === '`' && openMatch[2].includes('`'))) {
      out.push(lines[i])
      i++
      continue
    }
    const fenceChar = openMatch[1][0]
    const fenceLen = openMatch[1].length
    const info = openMatch[2].trim().toLowerCase()
    const bodyLines: string[] = []
    let j = i + 1
    let closed = false
    while (j < lines.length) {
      const closeMatch = /^ {0,3}(`{3,}|~{3,})\s*$/.exec(lines[j])
      if (closeMatch && closeMatch[1][0] === fenceChar && closeMatch[1].length >= fenceLen) {
        closed = true
        break
      }
      bodyLines.push(lines[j])
      j++
    }
    const body = bodyLines.join('\n')
    const replacement = transform(info, body)
    if (replacement !== null) {
      out.push(replacement)
    } else {
      out.push(...lines.slice(i, closed ? j + 1 : lines.length))
    }
    i = closed ? j + 1 : lines.length
  }

  return out.join('\n')
}

function unwrapDedicatedWhiteboardFences(raw: string): string {
  return rewriteFencedBlocks(raw, (info, body) => {
    if (info !== 'whiteboard' && info !== 'im-xiaoming-whiteboard') return null
    return body.trimStart().startsWith('<im-xiaoming-whiteboard') ? body.trim() : null
  })
}

/**
 * Strips optional ```json / ```ndjson fences if an LLM accidentally wraps NDJSON output,
 * including when preceded or followed by brief prose lines.
 */
function unwrapCodeFenceIfNDJSON(raw: string): string {
  const trimmed = raw.trim()
  const wholeFence = /^```(?:json|jsonl|ndjson)?\s*\n([\s\S]*?)(?:\n```)?\s*$/i.exec(trimmed)
  if (wholeFence) {
    const inner = wholeFence[1].trim()
    if (
      inner.startsWith('{') &&
      (/"t"\s*:\s*"(?:text|view)"/.test(inner) || inner.startsWith('{"t":') || inner.startsWith('{ "t":'))
    ) {
      return inner
    }
  }
  return rewriteFencedBlocks(raw, (info, body) => {
    if (info !== '' && info !== 'json' && info !== 'jsonl' && info !== 'ndjson') return null
    const inner = body.trim()
    if (!inner.startsWith('{') || !/"t"\s*:\s*"view"/.test(inner)) return null
    const { objs } = scanJsonObjects(inner)
    if (objs.length === 0) return null
    if (!objs.every((o) => o && typeof o === 'object' && (o.t === 'text' || o.t === 'view'))) {
      return null
    }
    return inner
  })
}

/**
 * Scans top-level JSON objects from a streaming text buffer.
 * Returns completed parsed objects, any non-JSON leading/trailing prose, and the start offset
 * of an incomplete trailing `{...` object (or -1 if none).
 */
export function scanJsonObjects(text: string): { objs: any[]; tailStart: number } {
  const objs: any[] = []
  let depth = 0
  let start = -1
  let inStr = false
  let esc = false

  for (let i = 0; i < text.length; i++) {
    const ch = text[i]
    if (inStr) {
      if (esc) esc = false
      else if (ch === '\\') esc = true
      else if (ch === '"') inStr = false
      continue
    }
    if (ch === '"') {
      if (depth > 0) inStr = true
      continue
    }
    if (ch === '{') {
      if (depth === 0) start = i
      depth++
    } else if (ch === '}' && depth > 0) {
      depth--
      if (depth === 0 && start >= 0) {
        try {
          objs.push(JSON.parse(text.slice(start, i + 1)))
        } catch {
          // ignore malformed object
        }
        start = -1
      }
    }
  }
  return { objs, tailStart: depth > 0 ? start : -1 }
}

/**
 * Attempts to repair an incomplete streaming JSON object so text and SVG can render live
 * while the model is still generating tokens.
 */
export function repairPartialJson(partial: string): any | null {
  const closerStack: string[] = []
  // Keep only the last 6 cut snapshots in a tiny ring buffer (avoiding closers() allocs per comma).
  const MAX_CUTS = 6
  const cutPos = new Array<number>(MAX_CUTS)
  const cutStacks = new Array<string[]>(MAX_CUTS)
  let cutWrite = 0
  let cutCount = 0
  let inStr = false
  let esc = false

  const recordCut = (pos: number) => {
    const slot = cutWrite % MAX_CUTS
    cutPos[slot] = pos
    cutStacks[slot] = closerStack.slice()
    cutWrite++
    if (cutCount < MAX_CUTS) cutCount++
  }

  const stackToCloser = (st: string[]): string => {
    if (st.length === 0) return ''
    let s = ''
    for (let k = st.length - 1; k >= 0; k--) s += st[k]
    return s
  }

  for (let i = 0; i < partial.length; i++) {
    const ch = partial[i]
    if (inStr) {
      if (esc) esc = false
      else if (ch === '\\') esc = true
      else if (ch === '"') inStr = false
      continue
    }
    if (ch === '"') {
      inStr = true
    } else if (ch === '{') {
      closerStack.push('}')
    } else if (ch === '[') {
      closerStack.push(']')
    } else if (ch === '}' || ch === ']') {
      closerStack.pop()
      recordCut(i + 1)
    } else if (ch === ',') {
      recordCut(i)
    }
  }

  const finalClosers = stackToCloser(closerStack)
  const direct = inStr
    ? partial
        .slice(0, esc ? -1 : undefined)
        .replace(/\\u[0-9a-fA-F]{0,3}$/, '') +
      '"' +
      finalClosers
    : partial + finalClosers

  const candidates: string[] = [direct]
  for (let offset = 1; offset <= cutCount; offset++) {
    const slot = (cutWrite - offset) % MAX_CUTS
    candidates.push(partial.slice(0, cutPos[slot]) + stackToCloser(cutStacks[slot]))
  }

  for (const cand of candidates) {
    try {
      const parsed = JSON.parse(cand)
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        return parsed
      }
    } catch {
      // try shorter cut
    }
  }
  return null
}

function normalizeSteps(rawSteps: any): WhiteboardStep[] {
  if (!Array.isArray(rawSteps)) return []
  return rawSteps
    .filter((s: any) => s && typeof s === 'object' && (s.say || s.md || s.title || s.summary || s.svg))
    .map((s: any, idx: number) => ({
      title: typeof s.title === 'string' && s.title.trim() ? s.title.trim() : `第 ${idx + 1} 步`,
      say: typeof s.say === 'string' ? s.say : typeof s.summary === 'string' ? s.summary : '',
      md: typeof s.md === 'string' ? s.md : undefined,
      svg: typeof s.svg === 'string' ? s.svg : undefined,
    }))
}

function normalizeViewObject(obj: any, isStreaming = false): WhiteboardData | null {
  if (!obj || typeof obj !== 'object') return null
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
    const title = typeof obj.title === 'string' && obj.title.trim() || defaultTitleForKind(kind)
    const alt = Object.values(graph.relations).map(r =>
      [graph.mentions[r.from].name, r.kind, graph.mentions[r.to].name, r.condition].filter(Boolean).join(' ')
    ).join('；').slice(0, 600)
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
      ? [...new Set<string>(obj.topics.filter((v: unknown) => typeof v === 'string' && v.trim())
          .map((v: string) => v.trim().replace(/\s+/g, ' ').slice(0, 40)))].slice(0, 12)
      : undefined,
    topic: typeof obj.topic === 'string' ? obj.topic.trim().replace(/\s+/g, ' ').slice(0, 40) : undefined,
    alt: typeof obj.alt === 'string' ? obj.alt : undefined,
    svg,
    steps,
    html,
    height,
    items: Array.isArray(obj.items) ? obj.items : undefined,
    rows: Array.isArray(obj.rows) ? obj.rows : undefined,
    bottom: typeof obj.bottom === 'string' ? obj.bottom : undefined,
    tex: typeof obj.tex === 'string' ? obj.tex : undefined,
    parts: Array.isArray(obj.parts) ? obj.parts : undefined,
    read: typeof obj.read === 'string' ? obj.read : undefined,
    lang: typeof obj.lang === 'string' ? obj.lang : undefined,
    code: typeof obj.code === 'string' ? obj.code : undefined,
    marks: Array.isArray(obj.marks) ? obj.marks : undefined,
    chain: Array.isArray(obj.chain) ? obj.chain : undefined,
    flip: typeof obj.flip === 'string' ? obj.flip : undefined,
    source: typeof obj.source === 'string' ? obj.source : undefined,
    pairs: Array.isArray(obj.pairs) ? obj.pairs : undefined,
    breaks: typeof obj.breaks === 'string' ? obj.breaks : undefined,
    question: typeof obj.question === 'string' ? obj.question : undefined,
    hint: typeof obj.hint === 'string' ? obj.hint : undefined,
    answer: typeof obj.answer === 'string' ? obj.answer : undefined,
    streaming: isStreaming,
  }
}

function defaultTitleForKind(kind: WhiteboardViewKind): string {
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

function hasStreamingRenderableContent(view: WhiteboardData): boolean {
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

function parseStreamingTagPayload(attrs: WhiteboardTagAttrs, rawBody: string): WhiteboardData | null {
  if (INTERACTIVE_KIND_ALIASES.has(attrs.kind)) {
    return null
  }
  const trimmed = rawBody.trim()
  const jsonStart = trimmed.indexOf('{')
  if (jsonStart < 0) return null
  const repaired = repairPartialJson(trimmed.slice(jsonStart))
  if (!repaired || typeof repaired !== 'object') return null
  if (!repaired.title && attrs.title) repaired.title = attrs.title
  if (!repaired.kind && attrs.kind) repaired.kind = attrs.kind
  if (!repaired.alt && attrs.alt) repaired.alt = attrs.alt
  if (repaired.height == null && attrs.height != null) repaired.height = attrs.height
  const normalized = normalizeViewObject(repaired, true)
  if (!normalized || !hasStreamingRenderableContent(normalized)) return null
  return normalized
}

function parseTagPayload(attrs: WhiteboardTagAttrs, rawBody: string): WhiteboardData | null {
  const trimmed = rawBody.trim()

  // Fast path: <im-xiaoming-whiteboard kind="interactive" title="..." height="440"> raw HTML </im-xiaoming-whiteboard>
  if (INTERACTIVE_KIND_ALIASES.has(attrs.kind)) {
    if (trimmed.startsWith('{') && trimmed.endsWith('}')) {
      try {
        const obj = JSON.parse(trimmed)
        if (!obj.kind) obj.kind = 'interactive'
        if (!obj.title && attrs.title) obj.title = attrs.title
        if (!obj.alt && attrs.alt) obj.alt = attrs.alt
        if (obj.height == null && attrs.height != null) obj.height = attrs.height
        const normalized = normalizeViewObject(obj, false)
        if (normalized) return normalized
      } catch {
        // Fall through and treat body as raw HTML
      }
    }
    const html = unwrapHtmlFence(trimmed)
    if (html) {
      return {
        kind: 'interactive',
        title: attrs.title || defaultTitleForKind('interactive'),
        alt: attrs.alt,
        svg: '',
        steps: [],
        html,
        height: attrs.height,
      }
    }
    return null
  }

  const jsonStart = trimmed.indexOf('{')
  const jsonEnd = trimmed.lastIndexOf('}')
  if (jsonStart >= 0 && jsonEnd > jsonStart) {
    try {
      const obj = JSON.parse(trimmed.slice(jsonStart, jsonEnd + 1))
      if (!obj.title && attrs.title) obj.title = attrs.title
      if (!obj.kind && attrs.kind) obj.kind = attrs.kind
      if (!obj.alt && attrs.alt) obj.alt = attrs.alt
      if (obj.height == null && attrs.height != null) obj.height = attrs.height
      const normalized = normalizeViewObject(obj, false)
      if (normalized) return normalized
    } catch {
      // fall through to raw HTML / raw SVG
    }
  }

  const unwrappedHtml = unwrapHtmlFence(trimmed)
  if (/<script\b/i.test(unwrappedHtml) || /<!doctype\s+html/i.test(unwrappedHtml) || /<canvas\b/i.test(unwrappedHtml)) {
    return {
      kind: 'interactive',
      title: attrs.title || defaultTitleForKind('interactive'),
      alt: attrs.alt,
      svg: '',
      steps: [],
      html: unwrappedHtml,
      height: attrs.height,
    }
  }

  const svgMatch = trimmed.match(/<svg[\s\S]*?<\/svg>/i)
  if (svgMatch) {
    return {
      kind: 'draw',
      title: attrs.title || '概念白板',
      alt: attrs.alt,
      svg: svgMatch[0],
      steps: [],
    }
  }
  return null
}

type NDJSONMixItem =
  | { kind: 'text'; raw: string }
  | { kind: 'seg'; seg: TurnSegment }

const NDJSON_OBJ_START_RE = /^\{\s*"t"\s*:\s*"(?:text|view)"/
const NDJSON_STREAM_PREFIX_RE = /^\{\s*(?:"t"?(?:\s*:\s*(?:"(?:t(?:e(?:x(?:t)?)?)?|v(?:i(?:e(?:w)?)?)?)?)?)?)?$/
const NDJSON_MARKER_RE = /\{\s*"t"\s*:\s*"(?:text|view)"/
const NDJSON_STREAM_TAIL_RE =
  /(?:^|\n)[ \t]*\{\s*(?:"t"?(?:\s*:\s*(?:"(?:t(?:e(?:x(?:t)?)?)?|v(?:i(?:e(?:w)?)?)?)?)?)?)?$/

const MAX_SEGMENT_CACHE_ENTRIES = 64
const ndjsonSegmentCache = new Map<string, TurnSegment | null>()
const inlineWbSegmentCache = new Map<string, TurnSegment>()

function getCachedLru<V>(map: Map<string, V>, key: string): V | undefined {
  if (!map.has(key)) return undefined
  const val = map.get(key)!
  map.delete(key)
  map.set(key, val)
  return val
}

function putCachedLru<V>(map: Map<string, V>, key: string, val: V) {
  if (map.has(key)) map.delete(key)
  else if (map.size >= MAX_SEGMENT_CACHE_ENTRIES) {
    const oldest = map.keys().next().value as string | undefined
    if (oldest !== undefined) map.delete(oldest)
  }
  map.set(key, val)
}

interface StreamingPrefixCacheEntry {
  prefixText: string
  consumedEnd: number
  lastObjEnd: number
  protocolObjCount: number
  items: NDJSONMixItem[]
}

const MAX_STREAM_PREFIX_ENTRIES = 8
const ndjsonPrefixCache: StreamingPrefixCacheEntry[] = []

function findMatchingStreamPrefix(text: string): StreamingPrefixCacheEntry | null {
  for (let i = ndjsonPrefixCache.length - 1; i >= 0; i--) {
    const entry = ndjsonPrefixCache[i]
    if (text.length >= entry.consumedEnd && text.startsWith(entry.prefixText)) {
      return entry
    }
  }
  return null
}

function recordStreamPrefix(entry: StreamingPrefixCacheEntry) {
  for (let i = ndjsonPrefixCache.length - 1; i >= 0; i--) {
    if (entry.prefixText.startsWith(ndjsonPrefixCache[i].prefixText)) {
      ndjsonPrefixCache.splice(i, 1)
    }
  }
  ndjsonPrefixCache.push(entry)
  if (ndjsonPrefixCache.length > MAX_STREAM_PREFIX_ENTRIES) {
    ndjsonPrefixCache.shift()
  }
}

function convertProtocolObjectToSegment(o: any, streamingTail: boolean): TurnSegment | null {
  if (!o || typeof o !== 'object') return null
  if (o.t === 'text' && typeof o.md === 'string' && o.md.trim()) {
    return { type: 'markdown', text: o.md }
  }
  if (o.t === 'view') {
    const view = normalizeViewObject(o, streamingTail)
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
        title: typeof o.title === 'string' && o.title ? `正在绘制：${o.title}` : '正在绘制交互白板',
      }
    }
  }
  return null
}

function parseCompletedNDJSONObject(rawObj: string): { isProtocol: boolean; seg: TurnSegment | null } {
  if (ndjsonSegmentCache.has(rawObj)) {
    const cached = getCachedLru(ndjsonSegmentCache, rawObj)
    return { isProtocol: true, seg: cached ?? null }
  }
  try {
    const parsed = JSON.parse(rawObj)
    if (parsed && typeof parsed === 'object' && (parsed.t === 'text' || parsed.t === 'view')) {
      const seg = convertProtocolObjectToSegment(parsed, false)
      putCachedLru(ndjsonSegmentCache, rawObj, seg)
      return { isProtocol: true, seg }
    }
  } catch {
    // Malformed JSON: keep as prose so text is never silently lost
  }
  return { isProtocol: false, seg: null }
}

function isAtProtocolBoundary(text: string, pos: number, lastObjEnd: number): boolean {
  if (pos === 0) return true
  if (lastObjEnd >= 0) {
    let allWs = true
    for (let k = lastObjEnd; k < pos; k++) {
      const ch = text[k]
      if (ch !== ' ' && ch !== '\t') {
        allWs = false
        break
      }
    }
    if (allWs) return true
  }
  let p = pos - 1
  while (p >= 0 && (text[p] === ' ' || text[p] === '\t')) p--
  return p < 0 || text[p] === '\n' || text[p] === '\r'
}

function scanBalancedObjectEnd(text: string, start: number): number {
  let depth = 0
  let inStr = false
  let esc = false
  for (let i = start; i < text.length; i++) {
    const ch = text[i]
    if (inStr) {
      if (esc) esc = false
      else if (ch === '\\') esc = true
      else if (ch === '"') inStr = false
      continue
    }
    if (ch === '"') {
      inStr = true
    } else if (ch === '{') {
      depth++
    } else if (ch === '}') {
      depth--
      if (depth === 0) return i
    }
  }
  return -1
}

function scanNDJSONMix(
  text: string,
  isStreaming: boolean,
): { items: NDJSONMixItem[]; tailStart: number; protocolObjCount: number } {
  const prefixHit = findMatchingStreamPrefix(text)
  const scanOffset = prefixHit ? prefixHit.consumedEnd : 0
  const tailSlice = scanOffset > 0 ? text.slice(scanOffset) : text
  const hasCodeFenceOrTick = tailSlice.includes('`') || tailSlice.includes('~~~')
  const protectedRanges = hasCodeFenceOrTick ? findProtectedCodeRanges(tailSlice) : []
  let rangeIdx = 0

  const items: NDJSONMixItem[] = prefixHit ? prefixHit.items.slice() : []
  let proseStart = scanOffset
  let lastObjEnd = prefixHit ? prefixHit.lastObjEnd : -1
  let protocolObjCount = prefixHit ? prefixHit.protocolObjCount : 0
  let i = scanOffset

  const flushProse = (end: number) => {
    if (end <= proseStart) return
    const chunk = text.slice(proseStart, end).trim()
    if (chunk) items.push({ kind: 'text', raw: chunk })
  }

  const savePrefixIfProgressed = () => {
    if (isStreaming && lastObjEnd > scanOffset && protocolObjCount > 0) {
      recordStreamPrefix({
        prefixText: text.slice(0, lastObjEnd),
        consumedEnd: lastObjEnd,
        lastObjEnd,
        protocolObjCount,
        items: items.slice(),
      })
    }
  }

  while (i < text.length) {
    if (text[i] === '{') {
      const relPos = i - scanOffset
      while (rangeIdx < protectedRanges.length && protectedRanges[rangeIdx][1] <= relPos) {
        rangeIdx++
      }
      const inProtected =
        rangeIdx < protectedRanges.length &&
        relPos >= protectedRanges[rangeIdx][0] &&
        relPos < protectedRanges[rangeIdx][1]

      if (!inProtected && isAtProtocolBoundary(text, i, lastObjEnd)) {
        const head = text.slice(i, i + 32)
        const isCompleteStart = NDJSON_OBJ_START_RE.test(head)
        const isEarlyStreamStart =
          isStreaming && text.length - i < 28 && NDJSON_STREAM_PREFIX_RE.test(head)
        if (isCompleteStart || isEarlyStreamStart) {
          const end = scanBalancedObjectEnd(text, i)
          if (end < 0) {
            flushProse(i)
            savePrefixIfProgressed()
            return { items, tailStart: i, protocolObjCount }
          }
          const rawObj = text.slice(i, end + 1)
          const parsedRes = parseCompletedNDJSONObject(rawObj)
          if (parsedRes.isProtocol) {
            flushProse(i)
            if (parsedRes.seg) {
              items.push({ kind: 'seg', seg: parsedRes.seg })
            }
            protocolObjCount++
            proseStart = end + 1
            lastObjEnd = end + 1
            i = end + 1
            continue
          }
        }
      }
    }
    i++
  }

  flushProse(text.length)
  savePrefixIfProgressed()
  return { items, tailStart: -1, protocolObjCount }
}

function parseNDJSONStream(text: string, isStreaming: boolean): TurnSegment[] | null {
  const { items, tailStart, protocolObjCount } = scanNDJSONMix(text, isStreaming)
  if (protocolObjCount === 0 && !(isStreaming && tailStart >= 0)) {
    return null
  }
  const segments: TurnSegment[] = []

  for (let idx = 0; idx < items.length; idx++) {
    const item = items[idx]
    if (item.kind === 'text') {
      segments.push({ type: 'markdown', text: item.raw })
    } else {
      segments.push(item.seg)
    }
  }

  if (isStreaming && tailStart >= 0) {
    const partial = repairPartialJson(text.slice(tailStart))
    const seg = partial ? convertProtocolObjectToSegment(partial, true) : null
    if (seg) {
      segments.push(seg)
    } else {
      segments.push({ type: 'whiteboard_pending', title: '正在构思并绘制白板' })
    }
  }

  return segments
}

/**
 * Splits assistant message text into interleaved Markdown prose and interactive Whiteboard views.
 * Automatically handles BOTH native streaming NDJSON blocks and <im-xiaoming-whiteboard> tags,
 * while ignoring literal examples inside Markdown fenced code blocks and inline code spans.
 */
export function splitTurnSegments(content: string, isStreaming: boolean): TurnSegment[] {
  if (!content) return []

  const hasInlineTag = content.includes('<im-xiaoming-whiteboard')
  const hasBrace = content.includes('{')
  const maybeNdjson =
    hasBrace &&
    ((content.includes('"t"') && NDJSON_MARKER_RE.test(content)) ||
      (isStreaming &&
        content.lastIndexOf('{') >= content.length - 32 &&
        NDJSON_STREAM_TAIL_RE.test(content.slice(Math.max(0, content.length - 40)))))

  // O(1) fast-path for ordinary Markdown/code/LaTeX replies containing neither whiteboard tags nor NDJSON markers.
  if (!hasInlineTag && !maybeNdjson) {
    return content.trim() ? [{ type: 'markdown', text: content }] : []
  }

  let cleanedInline = content
  let hasUnprotectedInlineTag = false
  let inlineProtectedRanges: Array<[number, number]> | null = null

  if (hasInlineTag) {
    cleanedInline = unwrapDedicatedWhiteboardFences(content)
    if (cleanedInline.includes('<im-xiaoming-whiteboard')) {
      inlineProtectedRanges = findProtectedCodeRanges(cleanedInline)
      const tagRe = /<im-xiaoming-whiteboard\b/g
      let m: RegExpExecArray | null
      while ((m = tagRe.exec(cleanedInline)) !== null) {
        if (!isInsideRanges(m.index, inlineProtectedRanges)) {
          hasUnprotectedInlineTag = true
          break
        }
      }
    }
  }

  if (!hasUnprotectedInlineTag && maybeNdjson) {
    const unwrapped = unwrapCodeFenceIfNDJSON(content)
    const ndjsonSegs = parseNDJSONStream(unwrapped, isStreaming)
    if (ndjsonSegs && (ndjsonSegs.length > 0 || isStreaming)) {
      return ndjsonSegs
    }
  }

  // Skip inline-tag fallback scan completely when no unprotected <im-xiaoming-whiteboard> tag exists.
  if (!hasUnprotectedInlineTag) {
    return content.trim() ? [{ type: 'markdown', text: content }] : []
  }

  // Fallback: interleaved Markdown + <im-xiaoming-whiteboard> tags (skipping protected code spans)
  const protectedRanges = inlineProtectedRanges ?? findProtectedCodeRanges(cleanedInline)
  const segments: TurnSegment[] = []
  let lastIndex = 0
  WB_COMPLETE_RE.lastIndex = 0

  let match: RegExpExecArray | null
  while ((match = WB_COMPLETE_RE.exec(cleanedInline)) !== null) {
    if (isInsideRanges(match.index, protectedRanges)) {
      // Advance just past the opening tag so we don't skip later unprotected tags
      WB_COMPLETE_RE.lastIndex = match.index + '<im-xiaoming-whiteboard'.length
      continue
    }
    if (match.index > lastIndex) {
      const before = cleanedInline.slice(lastIndex, match.index).trim()
      if (before) segments.push({ type: 'markdown', text: before })
    }
    const rawTag = match[0]
    let cachedSeg = getCachedLru(inlineWbSegmentCache, rawTag)
    if (!cachedSeg) {
      const attrs = parseTagAttrs(match[1] || '')
      const parsed = parseTagPayload(attrs, match[2] || '')
      cachedSeg = parsed
        ? { type: 'whiteboard', data: parsed }
        : { type: 'markdown', text: rawTag }
      putCachedLru(inlineWbSegmentCache, rawTag, cachedSeg)
    }
    segments.push(cachedSeg)
    lastIndex = match.index + rawTag.length
  }

  const tail = cleanedInline.slice(lastIndex)
  if (isStreaming) {
    const openRe = /<im-xiaoming-whiteboard\b([^>]*)>/g
    let openMatch: RegExpExecArray | null = null
    let m: RegExpExecArray | null
    while ((m = openRe.exec(tail)) !== null) {
      if (!isInsideRanges(lastIndex + m.index, protectedRanges)) {
        openMatch = m
      }
    }
    if (openMatch && openMatch.index !== undefined) {
      const beforeOpen = tail.slice(0, openMatch.index).trim()
      if (beforeOpen) segments.push({ type: 'markdown', text: beforeOpen })
      const attrs = parseTagAttrs(openMatch[1] || '')
      const openBody = tail.slice(openMatch.index + openMatch[0].length)
      const partialView = parseStreamingTagPayload(attrs, openBody)
      if (partialView) {
        segments.push({ type: 'whiteboard', data: partialView })
      } else {
        const isInteractivePending =
          INTERACTIVE_KIND_ALIASES.has(attrs.kind) || /"kind"\s*:\s*"(?:interactive|sim|sandbox|lab|widget)"/i.test(openBody)
        const fallbackTitle = isInteractivePending
          ? attrs.title ? `正在构建交互实验：${attrs.title}` : '正在构建交互实验白板'
          : attrs.title || '正在绘制交互白板'
        segments.push({ type: 'whiteboard_pending', title: fallbackTitle })
      }
      return segments
    }
  }

  if (tail.trim()) {
    segments.push({ type: 'markdown', text: tail })
  }
  return segments
}

/**
 * Extracts prior visual diagrams' titles, alt metaphors, and step summaries from turns
 * so follow-up questions maintain visual continuity.
 */
export function extractVisualContinuity(contents: string[]): VisualContinuityItem[] {
  const out: VisualContinuityItem[] = []
  for (const raw of contents) {
    const segs = splitTurnSegments(raw, false)
    for (const s of segs) {
      if (s.type !== 'whiteboard') continue
      const d = s.data
      const stepText = d.steps
        .map((st) => st.say || st.md || '')
        .filter(Boolean)
        .join(' → ')
      out.push({
        kind: d.kind,
        title: d.title,
        alt: d.alt,
        stepsSummary: stepText ? stepText.slice(0, 260) : undefined,
      })
    }
  }
  return out
}

/**
 * Extracts a concise plain-text teaching summary of assistant turns for Feynman retell grading.
 */
export function extractTeachingSummary(contents: string[]): string {
  const parts: string[] = []
  for (const raw of contents) {
    const segs = splitTurnSegments(raw, false)
    for (const s of segs) {
      if (s.type === 'markdown') {
        parts.push(s.text)
      } else if (s.type === 'whiteboard') {
        const d = s.data
        const lines: string[] = [`[图示「${d.title}」${d.alt ? `：${d.alt}` : ''}]`]
        if (d.steps.length) {
          d.steps.forEach((st, idx) => {
            const txt = st.say || st.md || st.title || ''
            if (txt) lines.push(`第 ${idx + 1} 步：${txt}`)
          })
        }
        if (d.bottom) lines.push(`结论：${d.bottom}`)
        if (d.read) lines.push(`公式解读：${d.read}`)
        if (d.flip) lines.push(`反事实：${d.flip}`)
        if (d.breaks) lines.push(`类比边界：${d.breaks}`)
        parts.push(lines.join('\n'))
      }
    }
  }
  return parts.join('\n\n')
}
