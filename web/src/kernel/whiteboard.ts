/**
 * Next-Gen Streaming Whiteboard Block Parser
 * Supports:
 * 1. Native NDJSON teaching blocks (vibe-learning protocol + 10x extensions:
 *    draw, steps, compare, formula, instance, cause, analogy, quiz) with
 *    live partial-JSON repair so text and SVG draw progressively while streaming!
 * 2. Legacy/inline <im-xiaoming-whiteboard>...</im-xiaoming-whiteboard> tags in normal chat.
 */

import { LruCache } from '@/utils/lruCache'
import { findProtectedCodeRanges } from './protectedCode'
import { MAX_WHITEBOARD_SVG_CHARS } from './markdown'
import type { VisualContinuityItem } from './whiteboardSpec'
import {
  repairPartialJson,
  scanBalancedObjectEnd,
  unwrapCodeFenceIfNDJSON,
  unwrapDedicatedWhiteboardFences,
} from './whiteboardJson'
import { convertProtocolObjectToSegment } from './whiteboardNormalize'
import { isInsideRanges, parseInlineWhiteboardTags } from './whiteboardTags'
import { isRecord, type TurnSegment } from './whiteboardTypes'

export { MAX_WHITEBOARD_SVG_CHARS }
export {
  applySvgStepState,
  evalStepElementState,
  parseStepRule,
  stampSvgStepClasses,
} from './whiteboardSteps'
export {
  MAX_WHITEBOARD_HTML_CHARS,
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
export { repairPartialJson, scanJsonObjects } from './whiteboardJson'

type NDJSONMixItem =
  | { kind: 'text'; raw: string }
  | { kind: 'seg'; seg: TurnSegment }

const NDJSON_OBJ_START_RE = /^\{\s*"t"\s*:\s*"(?:text|view)"/
const NDJSON_STREAM_PREFIX_RE = /^\{\s*(?:"t"?(?:\s*:\s*(?:"(?:t(?:e(?:x(?:t)?)?)?|v(?:i(?:e(?:w)?)?)?)?)?)?)?$/
const NDJSON_MARKER_RE = /\{\s*"t"\s*:\s*"(?:text|view)"/
const NDJSON_STREAM_TAIL_RE =
  /(?:^|\n)[ \t]*\{\s*(?:"t"?(?:\s*:\s*(?:"(?:t(?:e(?:x(?:t)?)?)?|v(?:i(?:e(?:w)?)?)?)?)?)?)?$/

const ndjsonSegmentCache = new LruCache<string, TurnSegment | null>({ maxEntries: 64 })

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

function parseCompletedNDJSONObject(rawObj: string): { isProtocol: boolean; seg: TurnSegment | null } {
  if (ndjsonSegmentCache.has(rawObj)) {
    const cached = ndjsonSegmentCache.get(rawObj)
    return { isProtocol: true, seg: cached ?? null }
  }
  try {
    const parsed: unknown = JSON.parse(rawObj)
    if (isRecord(parsed) && (parsed.t === 'text' || parsed.t === 'view')) {
      const seg = convertProtocolObjectToSegment(parsed, false)
      ndjsonSegmentCache.set(rawObj, seg)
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
  return parseInlineWhiteboardTags(cleanedInline, protectedRanges, isStreaming)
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
