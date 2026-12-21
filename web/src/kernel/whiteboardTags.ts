import { LruCache } from '@/utils/lruCache'
import { repairPartialJson } from './whiteboardJson'
import { hasStreamingRenderableContent, normalizeViewObject } from './whiteboardNormalize'
import {
  clampInteractiveHeight,
  defaultTitleForKind,
  INTERACTIVE_KIND_ALIASES,
  isRecord,
  unwrapHtmlFence,
  type TurnSegment,
  type WhiteboardData,
} from './whiteboardTypes'

const WB_COMPLETE_RE = /<im-xiaoming-whiteboard\b([^>]*)>([\s\S]*?)<\/im-xiaoming-whiteboard>/g

export interface WhiteboardTagAttrs {
  title: string
  kind: string
  alt?: string
  height?: number
}

const inlineWbSegmentCache = new LruCache<string, TurnSegment>({ maxEntries: 64 })

export function isInsideRanges(pos: number, ranges: Array<[number, number]>): boolean {
  for (let i = 0; i < ranges.length; i++) {
    const [start, end] = ranges[i]
    if (pos >= start && pos < end) return true
    if (start > pos) break
  }
  return false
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

function mergeTagAttrsIntoPayload(obj: Record<string, unknown>, attrs: WhiteboardTagAttrs): void {
  if (!obj.title && attrs.title) obj.title = attrs.title
  if (!obj.kind && attrs.kind) obj.kind = attrs.kind
  if (!obj.alt && attrs.alt) obj.alt = attrs.alt
  if (obj.height == null && attrs.height != null) obj.height = attrs.height
}

function parseStreamingTagPayload(attrs: WhiteboardTagAttrs, rawBody: string): WhiteboardData | null {
  if (INTERACTIVE_KIND_ALIASES.has(attrs.kind)) {
    return null
  }
  const trimmed = rawBody.trim()
  const jsonStart = trimmed.indexOf('{')
  if (jsonStart < 0) return null
  const repaired = repairPartialJson(trimmed.slice(jsonStart))
  if (!repaired) return null
  mergeTagAttrsIntoPayload(repaired, attrs)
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
        const parsed: unknown = JSON.parse(trimmed)
        if (isRecord(parsed)) {
          if (!parsed.kind) parsed.kind = 'interactive'
          mergeTagAttrsIntoPayload(parsed, attrs)
          const normalized = normalizeViewObject(parsed, false)
          if (normalized) return normalized
        }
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
      const parsed: unknown = JSON.parse(trimmed.slice(jsonStart, jsonEnd + 1))
      if (isRecord(parsed)) {
        mergeTagAttrsIntoPayload(parsed, attrs)
        const normalized = normalizeViewObject(parsed, false)
        if (normalized) return normalized
      }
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

/**
 * Parses interleaved Markdown + `<im-xiaoming-whiteboard>` tags while skipping protected code spans.
 */
export function parseInlineWhiteboardTags(
  cleanedInline: string,
  protectedRanges: Array<[number, number]>,
  isStreaming: boolean,
): TurnSegment[] {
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
    let cachedSeg = inlineWbSegmentCache.get(rawTag)
    if (!cachedSeg) {
      const attrs = parseTagAttrs(match[1] || '')
      const parsed = parseTagPayload(attrs, match[2] || '')
      cachedSeg = parsed
        ? { type: 'whiteboard', data: parsed }
        : { type: 'markdown', text: rawTag }
      inlineWbSegmentCache.set(rawTag, cachedSeg)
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
          INTERACTIVE_KIND_ALIASES.has(attrs.kind) ||
          /"kind"\s*:\s*"(?:interactive|sim|sandbox|lab|widget)"/i.test(openBody)
        const fallbackTitle = isInteractivePending
          ? attrs.title
            ? `正在构建交互实验：${attrs.title}`
            : '正在构建交互实验白板'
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
