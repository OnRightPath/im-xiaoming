import DOMPurify from 'dompurify'
import { LruCache } from '@/utils/lruCache'

export const MARKDOWN_PURIFY_CONFIG = {
  // Raw HTML in messages shares the workbench document. Keep KaTeX's
  // inline layout, but do not let a message install document-wide CSS.
  FORBID_TAGS: ['style', 'form', 'iframe', 'object', 'embed'],
  FORBID_ATTR: ['formaction', 'autofocus', 'srcdoc'],
  ADD_TAGS: [
    'math',
    'semantics',
    'mrow',
    'mi',
    'mo',
    'mn',
    'mtext',
    'msup',
    'msub',
    'msubsup',
    'mfrac',
    'mover',
    'munder',
    'munderover',
    'msqrt',
    'mroot',
    'mtable',
    'mtr',
    'mtd',
    'mspace',
    'mpadded',
    'mstyle',
    'menclose',
    'mprescripts',
    'none',
    'mmultiscripts',
    'annotation',
    'button',
  ],
  ADD_ATTR: [
    'type',
    'class',
    'target',
    'rel',
    'role',
    'tabindex',
    'data-file-path',
    'data-file-line',
    'encoding',
    'xmlns',
    'aria-hidden',
    'mathvariant',
    'stretchy',
    'fence',
    'separator',
    'lspace',
    'rspace',
    'accent',
    'columnalign',
    'rowspacing',
    'columnspacing',
  ],
}

const SVG_PURIFY_CONFIG = {
  USE_PROFILES: { svg: true, svgFilters: true },
  ADD_ATTR: ['data-step', 'data-say', 'dominant-baseline', 'text-anchor', 'marker-start', 'marker-mid', 'marker-end'],
  FORBID_TAGS: ['script', 'style', 'image', 'foreignObject', 'a', 'iframe', 'object', 'embed'],
  FORBID_ATTR: ['onload', 'onerror', 'onclick', 'onmouseover', 'href', 'xlink:href'],
}

let svgScopeSeq = 0

export const MAX_WHITEBOARD_SVG_CHARS = 48_000

interface CachedSanitizedSvg {
  baseHtml: string
  hasIds: boolean
  bytes: number
}

const svgSanitizeCache = new LruCache<string, CachedSanitizedSvg>({
  maxEntries: 64,
  maxBytes: 2 * 1024 * 1024,
  sizeOf: (_key, entry) => entry.bytes,
})

export function sanitizeSVG(rawSvg: string): string {
  if (!rawSvg || rawSvg.length > MAX_WHITEBOARD_SVG_CHARS) return ''

  let cached = svgSanitizeCache.get(rawSvg)
  if (!cached) {
    const clean = DOMPurify.sanitize(rawSvg, SVG_PURIFY_CONFIG)
    if (!clean || !clean.includes('<svg')) return ''
    // Remove fixed width/height on root <svg> tag so viewBox governs aspect ratio cleanly.
    const baseHtml = clean.replace(/<svg\b([^>]*)>/i, (_m, attrs: string) => {
      const cleanedAttrs = attrs.replace(/\s+(?:width|height)=(["'])[^"']*\1/gi, '')
      return `<svg${cleanedAttrs}>`
    })
    const hasIds = /\bid=(["'])([^"']+)\1/.test(baseHtml)
    cached = {
      baseHtml,
      hasIds,
      bytes: (rawSvg.length + baseHtml.length) * 2,
    }
    svgSanitizeCache.set(rawSvg, cached)
  }

  if (!cached.hasIds) {
    return cached.baseHtml
  }

  // Scope internal SVG IDs (markers, clipPaths, gradients) so multiple whiteboards never collide.
  const prefix = `wb${++svgScopeSeq}-`
  const ids = new Set<string>()
  let scoped = cached.baseHtml.replace(/\bid=(["'])([^"']+)\1/g, (_m, q, id) => {
    ids.add(id)
    return `id=${q}${prefix}${id}${q}`
  })
  if (ids.size > 0) {
    scoped = scoped.replace(/url\(\s*['"]?#([^'")\s]+)['"]?\s*\)/g, (m, id) =>
      ids.has(id) ? `url(#${prefix}${id})` : m,
    )
  }
  return scoped
}
