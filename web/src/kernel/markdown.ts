import { marked } from 'marked'
import DOMPurify from 'dompurify'
import { useI18n } from '@/i18n'
import { LruCache } from '@/utils/lruCache'
import { createMarkdownRenderer } from './markdownFileRef'
import { extractMathBlocks, MAX_MD_CACHE_INPUT_LEN } from './markdownMath'
import { splitStreamingMarkdownBlocks } from './markdownStream'
import { MARKDOWN_PURIFY_CONFIG } from './svgSanitize'

export { parseFileRef, type ParsedFileRef } from './markdownFileRef'
export {
  ensureKatexLoaded,
  hasMathDelimiters,
  katexVersion,
  renderMathText,
  renderTexBlock,
} from './markdownMath'
export { splitStreamingMarkdownBlocks } from './markdownStream'
export { MAX_WHITEBOARD_SVG_CHARS, sanitizeSVG } from './svgSanitize'

marked.setOptions({
  gfm: true,
  breaks: true,
  renderer: createMarkdownRenderer(),
})

const ASK_TAG_RE = /<im-xiaoming-ask-question>[\s\S]*?<\/im-xiaoming-ask-question>/g
const { locale } = useI18n()

const markdownCache = new LruCache<string, string>({
  maxEntries: 400,
  maxBytes: 8 * 1024 * 1024,
  sizeOf: (key, html) => (key.length + html.length) * 2,
})

export function renderMarkdown(raw: string, stripAskCards = false, skipCache = false): string {
  if (!raw) return ''
  let text = raw
  if (stripAskCards) {
    text = text.replace(ASK_TAG_RE, '').trim()
  }
  if (!text) return ''

  const currentLocale = locale.value
  const cacheable = !skipCache && text.length <= MAX_MD_CACHE_INPUT_LEN
  const cacheKey = cacheable ? `${currentLocale}:${stripAskCards ? '1' : '0'}:${text}` : ''
  if (cacheable) {
    const cached = markdownCache.get(cacheKey)
    if (cached !== undefined) return cached
  }

  const { masked, mathHtml, katexPending } = extractMathBlocks(text)
  const parsed = marked.parse(masked) as string
  const html = mathHtml.length
    ? parsed.replace(/\uE000CBMATH(\d+)\uE001/g, (_, idx) => mathHtml[Number(idx)] ?? '')
    : parsed
  const clean = DOMPurify.sanitize(html, MARKDOWN_PURIFY_CONFIG)
  if (cacheable && !katexPending) {
    markdownCache.set(cacheKey, clean)
  }
  return clean
}

export function renderStreamingMarkdownBlocks(
  raw: string,
  stripAskCards = false,
  cacheTail = false,
): string[] {
  if (!raw) return []
  const text = stripAskCards ? raw.replace(ASK_TAG_RE, '').trim() : raw
  if (!text) return []
  const blocks = splitStreamingMarkdownBlocks(text)
  const lastIdx = blocks.length - 1
  // Skip LRU caching for the actively mutating tail block while streaming so intermediate
  // prefixes never evict settled earlier blocks; cache tail too once completed (`cacheTail = true`).
  return blocks.map((block, idx) => renderMarkdown(block, false, !cacheTail && idx === lastIdx))
}
