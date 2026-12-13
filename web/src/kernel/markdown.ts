import { ref } from 'vue'
import { marked } from 'marked'
import DOMPurify from 'dompurify'

type KatexApi = typeof import('katex')['default']

let katexMod: KatexApi | null = null
let katexLoadPromise: Promise<KatexApi | null> | null = null
export const katexVersion = ref(0)

export function ensureKatexLoaded(): Promise<KatexApi | null> {
  if (katexMod) return Promise.resolve(katexMod)
  if (!katexLoadPromise) {
    katexLoadPromise = Promise.all([
      import('katex'),
      import('katex/dist/katex.min.css'),
    ])
      .then(async ([mod]) => {
        const api = (mod.default || mod) as KatexApi
        // Load chemistry extension (\ce, \pu) best-effort without blocking core math on failure.
        await import('katex/contrib/mhchem').catch(() => null)
        katexMod = api
        katexVersion.value++
        return katexMod
      })
      .catch((err) => {
        console.warn('[im-xiaoming] KaTeX load failed:', err)
        katexLoadPromise = null
        return null
      })
  }
  return katexLoadPromise
}

function escapeHtmlText(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
}

function escapeHtmlAttr(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/"/g, '&quot;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
}

const KNOWN_FILE_EXT_RE =
  /\.(?:go|ts|tsx|mts|cts|js|jsx|mjs|cjs|vue|svelte|css|scss|less|html|htm|json|jsonc|yaml|yml|toml|md|markdown|txt|py|rb|rs|java|kt|c|h|cc|cpp|hpp|cs|php|swift|sh|bash|zsh|fish|sql|xml|svg|png|jpg|jpeg|gif|webp|bmp|ico|avif|pdf|docx|doc|odt|rtf|wps|xlsx|xls|ods|pptx|ppt|odp|csv|tsv|zip|tar|gz|tgz|env|ini|conf|cfg|service|socket|timer|mod|sum|lock|log|proto|graphql|gql|tf|dockerfile|makefile)$/i

const MIME_PREFIX_RE = /^(?:text|image|audio|video|font|application|multipart)\//i

export interface ParsedFileRef {
  path: string
  line?: number
}

/**
 * Parses a link href or inline-code token into a local file path + optional 1-based line number.
 * Returns null if the input is an external URL, unsafe scheme, or non-path token.
 */
export function parseFileRef(raw: string, strictInline = false): ParsedFileRef | null {
  const trimmed = (raw || '').trim()
  if (!trimmed || trimmed.length > 512) return null
  if (/^(?:https?:|mailto:|tel:|javascript:|data:|vbscript:|blob:|#)/i.test(trimmed)) return null

  let candidate = trimmed
  let line: number | undefined

  const isFileScheme = /^file:\/\//i.test(candidate)
  if (isFileScheme) {
    candidate = candidate.replace(/^file:\/\//i, '')
    // Strip optional localhost host in file://localhost/path
    if (/^localhost\//i.test(candidate)) {
      candidate = candidate.slice('localhost'.length)
    }
  }

  // Extract #L123 or #L123-L145 fragment
  const hashIdx = candidate.indexOf('#')
  if (hashIdx >= 0) {
    const frag = candidate.slice(hashIdx + 1)
    candidate = candidate.slice(0, hashIdx)
    const m = /^L?(\d+)(?:-L?\d+)?$/i.exec(frag)
    if (m) line = Number(m[1])
  }

  // Extract trailing :123 or :123:45 or :123-145
  const colonMatch = /:(\d+)(?::\d+|-\d+)?$/.exec(candidate)
  if (colonMatch) {
    if (line == null) line = Number(colonMatch[1])
    candidate = candidate.slice(0, colonMatch.index)
  }

  // Decode URI-encoded paths (e.g. spaces or Chinese filenames in file:// links)
  if (candidate.includes('%')) {
    try {
      candidate = decodeURIComponent(candidate)
    } catch {
      // keep raw
    }
  }

  candidate = candidate.trim()
  if (!candidate) return null

  // Reject any other unknown URL scheme like ftp:// or conversation://
  if (!isFileScheme && /^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//.test(candidate)) {
    return null
  }

  if (strictInline) {
    if (/\s/.test(candidate)) return null
    if (MIME_PREFIX_RE.test(candidate)) return null
    const looksAbsolute = candidate.startsWith('/') || candidate.startsWith('~/')
    const looksRelative = candidate.startsWith('./') || candidate.startsWith('../')
    const hasSlash = candidate.includes('/')
    const hasKnownExt = KNOWN_FILE_EXT_RE.test(candidate)
    if (looksAbsolute) {
      // Require at least /dir/file or known extension so single `/help` slash commands aren't linked.
      const parts = candidate.replace(/^~?\//, '').split('/').filter(Boolean)
      if (parts.length < 2 && !hasKnownExt) return null
    } else if (looksRelative) {
      if (!hasKnownExt && candidate.replace(/^\.+\//, '').length < 2) return null
    } else if (hasSlash) {
      if (!hasKnownExt && line == null) return null
    } else {
      // Bare filename like `ComposerBar.vue` or `main.go:42`
      if (!hasKnownExt) return null
    }
  }

  return { path: candidate, line }
}

const renderer = new marked.Renderer()

renderer.link = function ({ href, title, tokens }) {
  const label = this.parser.parseInline(tokens)
  const rawHref = (href || '').trim()
  const titleAttr = title ? ` title="${escapeHtmlAttr(title)}"` : ''

  if (/^(?:https?:|mailto:)/i.test(rawHref)) {
    return `<a href="${escapeHtmlAttr(rawHref)}" target="_blank" rel="noopener noreferrer"${titleAttr}>${label}</a>`
  }

  const ref = parseFileRef(rawHref, false)
  if (ref) {
    const lineAttr = ref.line ? ` data-file-line="${ref.line}"` : ''
    const tip = title || (ref.line ? `${ref.path}:${ref.line}` : ref.path)
    return `<a href="#" class="file-ref-link" data-file-path="${escapeHtmlAttr(ref.path)}"${lineAttr} title="${escapeHtmlAttr(tip)}">${label}</a>`
  }

  if (rawHref.startsWith('#')) {
    return `<a href="${escapeHtmlAttr(rawHref)}"${titleAttr}>${label}</a>`
  }

  return label
}

renderer.codespan = function ({ text }) {
  const escaped = text
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
  const ref = parseFileRef(text, true)
  if (ref) {
    const lineAttr = ref.line ? ` data-file-line="${ref.line}"` : ''
    const tip = ref.line ? `打开 ${ref.path} 第 ${ref.line} 行` : `打开 ${ref.path}`
    return `<code class="file-ref-code" role="button" tabindex="0" data-file-path="${escapeHtmlAttr(ref.path)}"${lineAttr} title="${escapeHtmlAttr(tip)}">${escaped}</code>`
  }
  return `<code>${escaped}</code>`
}

marked.setOptions({
  gfm: true,
  breaks: true,
  renderer,
})

const ASK_TAG_RE = /<im-xiaoming-ask-question>[\s\S]*?<\/im-xiaoming-ask-question>/g
const DISPLAY_DOLLAR_MATH_RE = /(?<!\\)\$\$([\s\S]+?)(?<!\\)\$\$/g
const DISPLAY_BRACKET_MATH_RE = /(?<!\\)\\\[([\s\S]+?)(?<!\\)\\\]/g
const INLINE_PAREN_MATH_RE = /(?<!\\)\\\(((?:(?!\n\s*\n)[\s\S])+?)(?<!\\)\\\)/g
const INLINE_MATH_RE = /(?<!\\)\$(?!\s)((?:[^\n$\\]|\\.)+?)(?<!\s)\$(?!\d)/g
const SPACED_INLINE_MATH_RE = /(?<!\\)\$[ \t]+((?:[^\n$\\]|\\.)+?)[ \t]+\$(?![\dA-Za-z_])/g
const MATH_ENV_LIST = [
  'equation',
  'equation*',
  'align',
  'align*',
  'aligned',
  'gather',
  'gather*',
  'gathered',
  'alignat',
  'alignat*',
  'CD',
  'cases',
  'dcases',
  'rcases',
  'matrix',
  'pmatrix',
  'bmatrix',
  'Bmatrix',
  'vmatrix',
  'Vmatrix',
] as const
const MATH_ENV_SET = new Set<string>(MATH_ENV_LIST)
const BARE_MATH_ENV_RE = new RegExp(
  `(?<!\\\\)\\\\begin\\{(equation\\*?|align\\*?|aligned|gather\\*?|gathered|alignat\\*?|CD|d?r?cases|[pbBvV]?matrix)\\}([\\s\\S]*?)\\\\end\\{\\1\\}`,
  'g',
)
const FENCED_MATH_FAST_RE = /(?:^|\n)[ \t]*(?:>[ \t]*)*(?:`{3,}|~{3,})[ \t]*math(?:[ \t]*\r?\n|$)/i
const UNESCAPED_DOUBLE_DOLLAR_RE = /(?<!\\)\$\$/g
const UNESCAPED_BRACKET_DELIM_RE = /(?<!\\)\\([[\]])/g
const MATH_ENV_DELIM_RE = /(?<!\\)\\(begin|end)\{([a-zA-Z]+\*?)\}/g

export function hasMathDelimiters(src: string): boolean {
  if (!src) return false
  const firstDollar = src.indexOf('$')
  if (firstDollar >= 0 && src.indexOf('$', firstDollar + 1) >= 0) return true
  if (src.includes('\\(') && src.includes('\\)')) return true
  if (src.includes('\\[') && src.includes('\\]')) return true
  if (src.includes('\\begin{') && src.includes('\\end{')) return true
  if ((src.includes('```') || src.includes('~~~')) && FENCED_MATH_FAST_RE.test(src)) return true
  return false
}

const MAX_KATEX_CACHE_ENTRIES = 512
const katexCache = new Map<string, string>()

function renderKatexCached(expr: string, displayMode: boolean): string {
  const trimmed = expr.trim()
  if (!trimmed) return ''
  const key = `${displayMode ? 'D' : 'I'}:${trimmed}`
  const hit = katexCache.get(key)
  if (hit !== undefined) {
    katexCache.delete(key)
    katexCache.set(key, hit)
    return hit
  }
  let rendered: string
  try {
    rendered = katexMod!.renderToString(trimmed, {
      displayMode,
      throwOnError: false,
      strict: 'ignore',
      trust: false,
    })
  } catch {
    return escapeHtmlText(expr)
  }
  if (katexCache.size >= MAX_KATEX_CACHE_ENTRIES) {
    const oldest = katexCache.keys().next().value as string | undefined
    if (oldest !== undefined) katexCache.delete(oldest)
  }
  katexCache.set(key, rendered)
  return rendered
}

function stripBlockquotePrefix(expr: string, whole: string, offset: number): string {
  if (!expr.includes('\n')) return expr
  const lineStart = whole.lastIndexOf('\n', Math.max(0, offset - 1)) + 1
  const linePrefix = whole.slice(lineStart, offset)
  const bqMatch = /^[ \t]*((?:>[ \t]?)+)/.exec(linePrefix)
  if (!bqMatch) return expr
  const depth = (bqMatch[1].match(/>/g) || []).length
  if (!depth) return expr
  const stripRe = new RegExp(`^[ \\t]*(?:>[ \\t]?){1,${depth}}`)
  return expr
    .split('\n')
    .map((line, idx) => (idx === 0 ? line : line.replace(stripRe, '')))
    .join('\n')
}

function looksLikeSpacedInlineMath(inner: string, afterMatch: string): boolean {
  const trimmed = inner.trim()
  if (!trimmed || trimmed.length > 240) return false
  if (/^\s*\d/.test(afterMatch)) return false
  if (/^\d[\d,.\s]*[-–—~]?\s*$/.test(trimmed)) return false
  if (/\\[A-Za-z]+/.test(trimmed)) return true
  if (/\b(?:and|or|to|from|for|the|is|are|was|were|of|in|per|at|by|with|usd|eur|cny|rmb)\b/i.test(trimmed)) {
    return false
  }
  return /[=^_<>+\-*/{}()[\]|∑∫∏√±×÷≠≤≥≈∞α-ωΑ-Ω]/.test(trimmed) || /^[A-Za-z]$/.test(trimmed)
}

function isLikelyBracketCitation(expr: string, whole: string, offset: number, matchLen: number): boolean {
  if (expr.includes('\n')) return false
  const trimmed = expr.trim()
  if (!trimmed) return true
  if (trimmed.startsWith('!')) return true
  const lineStart = whole.lastIndexOf('\n', Math.max(0, offset - 1)) + 1
  const lineEndRaw = whole.indexOf('\n', offset + matchLen)
  const lineEnd = lineEndRaw < 0 ? whole.length : lineEndRaw
  const before = whole.slice(lineStart, offset).replace(/^[ \t]*(?:>[ \t]*)*/, '').trim()
  const after = whole.slice(offset + matchLen, lineEnd).trim()
  if (!before && !after) return false
  return /^\d+(?:\s*[-–—,]\s*\d+)*$/.test(trimmed)
}

/**
 * Linear O(N) CommonMark inline code span masker supporting 1..N backticks without ReDoS.
 */
function maskInlineCodeSpans(src: string, maskCode: (raw: string) => string): string {
  if (!src.includes('`')) return src
  let out = ''
  let i = 0
  const n = src.length
  while (i < n) {
    if (src.charCodeAt(i) !== 96 /* ` */) {
      const nextTick = src.indexOf('`', i)
      if (nextTick < 0) {
        out += src.slice(i)
        break
      }
      out += src.slice(i, nextTick)
      i = nextTick
      continue
    }
    let openEnd = i
    while (openEnd < n && src.charCodeAt(openEnd) === 96) openEnd++
    const tickLen = openEnd - i

    // Search for matching exact-length closing backtick run before any blank line.
    let j = openEnd
    let closeStart = -1
    while (j < n) {
      const ch = src.charCodeAt(j)
      if (ch === 10 /* \n */) {
        // Stop at blank line (\n\s*\n)
        let k = j + 1
        while (k < n && (src.charCodeAt(k) === 32 || src.charCodeAt(k) === 9 || src.charCodeAt(k) === 13)) k++
        if (k < n && src.charCodeAt(k) === 10) break
        j++
        continue
      }
      if (ch === 96) {
        let runEnd = j
        while (runEnd < n && src.charCodeAt(runEnd) === 96) runEnd++
        if (runEnd - j === tickLen) {
          closeStart = j
          break
        }
        j = runEnd
        continue
      }
      j++
    }

    if (closeStart > openEnd) {
      out += maskCode(src.slice(i, closeStart + tickLen))
      i = closeStart + tickLen
    } else {
      out += src.slice(i, openEnd)
      i = openEnd
    }
  }
  return out
}

/**
 * Masks closed & unclosed fenced code blocks (``` / ~~~ of length >= 3, including inside blockquotes),
 * and converts closed GFM ```math / ~~~math blocks directly into display math placeholders.
 */
function maskFencedCodeAndMathBlocks(
  src: string,
  maskCode: (raw: string) => string,
  maskDisplayMath: (expr: string) => string,
): string {
  if (!src.includes('```') && !src.includes('~~~')) return src
  const lines = src.split('\n')
  const outLines: string[] = []
  let i = 0

  while (i < lines.length) {
    const line = lines[i]
    const openMatch = /^([ \t]*(?:>[ \t]*)*)(`{3,}|~{3,})([^\n]*)$/.exec(line)
    if (!openMatch) {
      outLines.push(line)
      i++
      continue
    }
    const bqPrefix = openMatch[1]
    const fence = openMatch[2]
    const fenceChar = fence[0]
    const fenceLen = fence.length
    const info = openMatch[3].trim()
    // Backtick fence info strings cannot contain backticks per CommonMark.
    if (fenceChar === '`' && info.includes('`')) {
      outLines.push(line)
      i++
      continue
    }

    const bqDepth = (bqPrefix.match(/>/g) || []).length
    const closeRe = new RegExp(
      bqDepth > 0
        ? `^[ \\t]*(?:>[ \\t]?){0,${bqDepth}}[ \\t]*${fenceChar}{${fenceLen},}[ \\t]*\\r?$`
        : `^[ \\t]*${fenceChar}{${fenceLen},}[ \\t]*\\r?$`,
    )
    let closeIdx = -1
    for (let j = i + 1; j < lines.length; j++) {
      if (closeRe.test(lines[j])) {
        closeIdx = j
        break
      }
    }

    if (closeIdx < 0) {
      // Unclosed streaming code fence: protect everything through EOF so partial code never triggers KaTeX.
      outLines.push(maskCode(lines.slice(i).join('\n')))
      break
    }

    const isMathFence = /^math(?:\s|$)/i.test(info)
    if (isMathFence) {
      const stripRe = bqDepth > 0 ? new RegExp(`^[ \\t]*(?:>[ \\t]?){1,${bqDepth}}`) : null
      const bodyLines = lines.slice(i + 1, closeIdx).map((l) => (stripRe ? l.replace(stripRe, '') : l))
      const expr = bodyLines.join('\n').trim()
      if (expr) {
        outLines.push(`${bqPrefix}${maskDisplayMath(expr)}`)
      } else {
        outLines.push(maskCode(lines.slice(i, closeIdx + 1).join('\n')))
      }
    } else {
      outLines.push(maskCode(lines.slice(i, closeIdx + 1).join('\n')))
    }
    i = closeIdx + 1
  }

  return outLines.join('\n')
}

function extractMathBlocks(src: string): { masked: string; mathHtml: string[]; katexPending: boolean } {
  // Fast path: skip regex passes when the message contains no LaTeX delimiters.
  if (!hasMathDelimiters(src)) {
    return { masked: src, mathHtml: [], katexPending: false }
  }
  const codePlaceholders: string[] = []
  const mathHtml: string[] = []
  let katexPending = false
  const maskCode = (m: string) => {
    const id = `\uE000CBCODE${codePlaceholders.length}\uE001`
    codePlaceholders.push(m)
    return id
  }
  const maskMath = (rendered: string) => {
    const id = `\uE000CBMATH${mathHtml.length}\uE001`
    mathHtml.push(rendered)
    return id
  }
  const renderMath = (expr: string, displayMode: boolean) => {
    // Subscribe calling Vue computeds to lazy KaTeX availability only when actual math is matched.
    void katexVersion.value
    if (!katexMod) {
      katexPending = true
      void ensureKatexLoaded()
      const escaped = escapeHtmlText(expr.trim())
      return displayMode ? `<pre class="math-pending"><code>${escaped}</code></pre>` : `<code class="math-pending">${escaped}</code>`
    }
    return renderKatexCached(expr, displayMode)
  }

  // 1. Protect fenced code blocks (and extract GFM ```math / ~~~math blocks) + inline code spans.
  let out = maskFencedCodeAndMathBlocks(src, maskCode, (expr) => maskMath(renderMath(expr, true)))
  out = maskInlineCodeSpans(out, maskCode)

  // 2. Display math: $$...$$, \[...\], and bare top-level LaTeX math environments.
  if (out.includes('$$')) {
    out = out.replace(DISPLAY_DOLLAR_MATH_RE, (full, expr: string, offset: number, whole: string) => {
      const cleaned = stripBlockquotePrefix(expr, whole, offset)
      if (!cleaned.trim()) return full
      return maskMath(renderMath(cleaned, true))
    })
  }
  if (out.includes('\\[') && out.includes('\\]')) {
    out = out.replace(DISPLAY_BRACKET_MATH_RE, (full, expr: string, offset: number, whole: string) => {
      if (isLikelyBracketCitation(expr, whole, offset, full.length)) return full
      const cleaned = stripBlockquotePrefix(expr, whole, offset)
      if (!cleaned.trim()) return full
      return maskMath(renderMath(cleaned, true))
    })
  }
  if (out.includes('\\begin{') && out.includes('\\end{')) {
    out = out.replace(BARE_MATH_ENV_RE, (full, _env: string, _body: string, offset: number, whole: string) => {
      const cleaned = stripBlockquotePrefix(full, whole, offset)
      return maskMath(renderMath(cleaned, true))
    })
  }

  // 3. Inline math: \(...\), tight $...$, and guarded spaced $ ... $.
  if (out.includes('\\(') && out.includes('\\)')) {
    out = out.replace(INLINE_PAREN_MATH_RE, (full, expr: string, offset: number, whole: string) => {
      const cleaned = stripBlockquotePrefix(expr, whole, offset)
      if (!cleaned.trim()) return full
      return maskMath(renderMath(cleaned, false))
    })
  }
  if (out.includes('$')) {
    out = out.replace(INLINE_MATH_RE, (_, expr: string) => maskMath(renderMath(expr, false)))
    if (out.includes('$ ')) {
      out = out.replace(SPACED_INLINE_MATH_RE, (full, expr: string, offset: number, whole: string) => {
        const after = whole.slice(offset + full.length)
        if (!looksLikeSpacedInlineMath(expr, after)) return full
        return maskMath(renderMath(expr, false))
      })
    }
  }

  if (mathHtml.length === 0) {
    return { masked: src, mathHtml, katexPending: false }
  }
  const masked = codePlaceholders.length
    ? out.replace(/\uE000CBCODE(\d+)\uE001/g, (_, idx) => codePlaceholders[Number(idx)] ?? '')
    : out
  return { masked, mathHtml, katexPending }
}

const MARKDOWN_PURIFY_CONFIG = {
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

const MAX_MD_CACHE_ENTRIES = 400
const MAX_MD_CACHE_INPUT_LEN = 131_072
const MAX_MD_CACHE_BYTES = 8 * 1024 * 1024
const markdownCache = new Map<string, string>()
let markdownCacheBytes = 0

function entryByteSize(key: string, html: string): number {
  return (key.length + html.length) * 2
}

function getCachedMarkdown(key: string): string | undefined {
  const hit = markdownCache.get(key)
  if (hit === undefined) return undefined
  // Refresh LRU recency
  markdownCache.delete(key)
  markdownCache.set(key, hit)
  return hit
}

function putCachedMarkdown(key: string, html: string) {
  const existing = markdownCache.get(key)
  if (existing !== undefined) {
    markdownCacheBytes -= entryByteSize(key, existing)
    markdownCache.delete(key)
  }
  const addBytes = entryByteSize(key, html)
  while (
    markdownCache.size > 0 &&
    (markdownCache.size >= MAX_MD_CACHE_ENTRIES || markdownCacheBytes + addBytes > MAX_MD_CACHE_BYTES)
  ) {
    const oldest = markdownCache.entries().next().value as [string, string] | undefined
    if (!oldest) break
    markdownCache.delete(oldest[0])
    markdownCacheBytes = Math.max(0, markdownCacheBytes - entryByteSize(oldest[0], oldest[1]))
  }
  markdownCache.set(key, html)
  markdownCacheBytes += addBytes
}

export function renderMarkdown(raw: string, stripAskCards = false, skipCache = false): string {
  if (!raw) return ''
  let text = raw
  if (stripAskCards) {
    text = text.replace(ASK_TAG_RE, '').trim()
  }
  if (!text) return ''

  const cacheable = !skipCache && text.length <= MAX_MD_CACHE_INPUT_LEN
  const cacheKey = cacheable ? `${stripAskCards ? '1' : '0'}:${text}` : ''
  if (cacheable) {
    const cached = getCachedMarkdown(cacheKey)
    if (cached !== undefined) return cached
  }

  const { masked, mathHtml, katexPending } = extractMathBlocks(text)
  const parsed = marked.parse(masked) as string
  const html = mathHtml.length
    ? parsed.replace(/\uE000CBMATH(\d+)\uE001/g, (_, idx) => mathHtml[Number(idx)] ?? '')
    : parsed
  const clean = DOMPurify.sanitize(html, MARKDOWN_PURIFY_CONFIG)
  if (cacheable && !katexPending) {
    putCachedMarkdown(cacheKey, clean)
  }
  return clean
}

const STREAM_BLOCK_SPLIT_THRESHOLD = 600
const STREAM_LIST_MAX_CHARS = 1200
const UL_ITEM_RE = /^\s*[-*+]\s/
const OL_ITEM_RE = /^\s*\d+[.)]\s/
const LINK_REF_DEF_RE = /^\s*\[[^\]]+\]:\s/

type StreamBlockKind = 'none' | 'ul' | 'ol' | 'fence' | 'html' | 'other'

/**
 * Splits a long streaming Markdown turn into independent top-level blocks at blank lines
 * outside code fences, display math blocks, short loose lists, and link definitions.
 * Each settled block hits the renderMarkdown LRU cache so streaming stays O(1) per chunk.
 */
export function splitStreamingMarkdownBlocks(raw: string): string[] {
  if (!raw || raw.length <= STREAM_BLOCK_SPLIT_THRESHOLD) {
    return raw ? [raw] : []
  }
  const lines = raw.split('\n')
  if (raw.includes(']:') && lines.some((l) => LINK_REF_DEF_RE.test(l))) {
    return [raw]
  }
  const blocks: string[] = []
  let buf: string[] = []
  let bufChars = 0
  let bufKind: StreamBlockKind = 'none'
  let fenceChar = ''
  let fenceLen = 0
  let inDollarMath = false
  let bracketMathDepth = 0
  const envMathStack: string[] = []

  const flush = () => {
    const joined = buf.join('\n').trim()
    if (joined) blocks.push(joined)
    buf = []
    bufChars = 0
    bufKind = 'none'
  }

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    const trimmed = line.trim()
    const dequoted = trimmed.replace(/^(?:>[ \t]*)+/, '').trim()

    if (fenceChar) {
      buf.push(line)
      bufChars += line.length + 1
      const closeMatch = /^(`{3,}|~{3,})\s*$/.exec(dequoted)
      if (closeMatch && closeMatch[1][0] === fenceChar && closeMatch[1].length >= fenceLen) {
        fenceChar = ''
        fenceLen = 0
      }
      continue
    }

    const openMatch = /^(`{3,}|~{3,})/.exec(dequoted)
    if (openMatch && (openMatch[1][0] !== '`' || !dequoted.slice(openMatch[1].length).includes('`'))) {
      if (bufKind === 'none') bufKind = 'fence'
      fenceChar = openMatch[1][0]
      fenceLen = openMatch[1].length
      buf.push(line)
      bufChars += line.length + 1
      continue
    }

    // Track multi-line display math blocks ($$...$$, \[...\], and \begin{env}...\end{env})
    // outside inline code spans so blank lines inside display formulas never split blocks.
    const wasInMath = inDollarMath || bracketMathDepth > 0 || envMathStack.length > 0
    const scanLine = dequoted.includes('`') ? maskInlineCodeSpans(dequoted, () => '') : dequoted
    if (scanLine.includes('$$')) {
      UNESCAPED_DOUBLE_DOLLAR_RE.lastIndex = 0
      let count = 0
      while (UNESCAPED_DOUBLE_DOLLAR_RE.exec(scanLine)) count++
      if (count % 2 === 1) inDollarMath = !inDollarMath
    }
    if (!inDollarMath && (scanLine.includes('\\[') || scanLine.includes('\\]'))) {
      const bracketScan = scanLine.replace(/\\\[[^\]]*\]\([^)]*\)/g, '')
      UNESCAPED_BRACKET_DELIM_RE.lastIndex = 0
      let m: RegExpExecArray | null
      while ((m = UNESCAPED_BRACKET_DELIM_RE.exec(bracketScan)) !== null) {
        if (m[1] === '[') bracketMathDepth++
        else if (bracketMathDepth > 0) bracketMathDepth--
      }
    }
    if (!inDollarMath && bracketMathDepth === 0 && (scanLine.includes('\\begin{') || scanLine.includes('\\end{'))) {
      MATH_ENV_DELIM_RE.lastIndex = 0
      let m: RegExpExecArray | null
      while ((m = MATH_ENV_DELIM_RE.exec(scanLine)) !== null) {
        const envName = m[2]
        if (!MATH_ENV_SET.has(envName)) continue
        if (m[1] === 'begin') {
          envMathStack.push(envName)
        } else {
          const idx = envMathStack.lastIndexOf(envName)
          if (idx >= 0) envMathStack.splice(idx, 1)
        }
      }
    }
    const isInMath = inDollarMath || bracketMathDepth > 0 || envMathStack.length > 0
    if (wasInMath || isInMath) {
      if (bufKind === 'none' && trimmed !== '') bufKind = 'other'
      buf.push(line)
      bufChars += line.length + 1
      continue
    }

    if (trimmed === '') {
      if (!buf.length) continue
      let nextIdx = i + 1
      while (nextIdx < lines.length && lines[nextIdx].trim() === '') nextIdx++
      const nextLine = lines[nextIdx] ?? ''
      if (!nextLine) {
        buf.push(line)
        bufChars += line.length + 1
        continue
      }
      const nextIsUl = UL_ITEM_RE.test(nextLine)
      const nextIsOl = !nextIsUl && OL_ITEM_RE.test(nextLine)
      const nextIsIndented = /^\s+/.test(nextLine)

      // Keep short loose lists glued together (preserving tight/loose list semantics),
      // while safely splitting unrelated top-level blocks (paragraphs, headings, quotes,
      // tables, closed fences) and huge multi-KB loose lists (marked preserves <ol start="N">).
      const continuesSameList =
        (bufKind === 'ul' && (nextIsUl || nextIsIndented) && (nextIsIndented || bufChars < STREAM_LIST_MAX_CHARS)) ||
        (bufKind === 'ol' && (nextIsOl || nextIsIndented) && (nextIsIndented || bufChars < STREAM_LIST_MAX_CHARS))

      if (continuesSameList) {
        buf.push(line)
        bufChars += line.length + 1
      } else {
        flush()
      }
      continue
    }

    if (bufKind === 'none') {
      if (UL_ITEM_RE.test(line)) bufKind = 'ul'
      else if (OL_ITEM_RE.test(line)) bufKind = 'ol'
      else if (trimmed.startsWith('<')) bufKind = 'html'
      else bufKind = 'other'
    }
    buf.push(line)
    bufChars += line.length + 1
  }

  if (buf.length) {
    flush()
  }
  return blocks.length ? blocks : [raw]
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

let svgScopeSeq = 0

export const MAX_WHITEBOARD_SVG_CHARS = 48_000

interface CachedSanitizedSvg {
  baseHtml: string
  hasIds: boolean
  bytes: number
}

const MAX_SVG_CACHE_ENTRIES = 64
const MAX_SVG_CACHE_BYTES = 2 * 1024 * 1024
const svgSanitizeCache = new Map<string, CachedSanitizedSvg>()
let svgSanitizeCacheBytes = 0

function getCachedSanitizedSvg(rawSvg: string): CachedSanitizedSvg | undefined {
  const hit = svgSanitizeCache.get(rawSvg)
  if (!hit) return undefined
  svgSanitizeCache.delete(rawSvg)
  svgSanitizeCache.set(rawSvg, hit)
  return hit
}

function putCachedSanitizedSvg(rawSvg: string, entry: CachedSanitizedSvg) {
  const existing = svgSanitizeCache.get(rawSvg)
  if (existing) {
    svgSanitizeCacheBytes = Math.max(0, svgSanitizeCacheBytes - existing.bytes)
    svgSanitizeCache.delete(rawSvg)
  }
  while (
    svgSanitizeCache.size > 0 &&
    (svgSanitizeCache.size >= MAX_SVG_CACHE_ENTRIES || svgSanitizeCacheBytes + entry.bytes > MAX_SVG_CACHE_BYTES)
  ) {
    const oldest = svgSanitizeCache.entries().next().value as [string, CachedSanitizedSvg] | undefined
    if (!oldest) break
    svgSanitizeCache.delete(oldest[0])
    svgSanitizeCacheBytes = Math.max(0, svgSanitizeCacheBytes - oldest[1].bytes)
  }
  svgSanitizeCache.set(rawSvg, entry)
  svgSanitizeCacheBytes += entry.bytes
}

export function sanitizeSVG(rawSvg: string): string {
  if (!rawSvg || rawSvg.length > MAX_WHITEBOARD_SVG_CHARS) return ''

  let cached = getCachedSanitizedSvg(rawSvg)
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
    putCachedSanitizedSvg(rawSvg, cached)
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

function stripOuterMathDelimiters(raw: string): string {
  const s = raw.trim()
  if (s.startsWith('$$') && s.endsWith('$$') && s.length > 4) return s.slice(2, -2).trim()
  if (s.startsWith('\\[') && s.endsWith('\\]') && s.length > 4) return s.slice(2, -2).trim()
  if (s.startsWith('\\(') && s.endsWith('\\)') && s.length > 4) return s.slice(2, -2).trim()
  if (
    s.startsWith('$') &&
    s.endsWith('$') &&
    s.length > 2 &&
    !s.startsWith('$$') &&
    !s.slice(1, -1).includes('$')
  ) {
    return s.slice(1, -1).trim()
  }
  return s
}

export function renderTexBlock(tex: string, displayMode = true): string {
  if (!tex) return ''
  const cleaned = stripOuterMathDelimiters(tex)
  if (!cleaned) return ''
  void katexVersion.value
  if (!katexMod) {
    void ensureKatexLoaded()
    return displayMode
      ? `<pre class="math-pending"><code>${escapeHtmlText(cleaned)}</code></pre>`
      : `<code class="math-pending">${escapeHtmlText(cleaned)}</code>`
  }
  return renderKatexCached(cleaned, displayMode)
}

const MAX_MATH_TEXT_CACHE_ENTRIES = 256
const mathTextCache = new Map<string, string>()

/**
 * Renders LaTeX formulas inside otherwise plain text (preserving whitespace/newlines
 * without interpreting Markdown syntax like lists, emphasis, or links).
 */
export function renderMathText(raw: string): string {
  if (!raw) return ''
  if (!hasMathDelimiters(raw)) return escapeHtmlText(raw)

  const cacheable = raw.length <= MAX_MD_CACHE_INPUT_LEN
  if (cacheable) {
    const hit = mathTextCache.get(raw)
    if (hit !== undefined) {
      mathTextCache.delete(raw)
      mathTextCache.set(raw, hit)
      return hit
    }
  }

  const { masked, mathHtml, katexPending } = extractMathBlocks(raw)
  if (mathHtml.length === 0) {
    const escaped = escapeHtmlText(raw)
    if (cacheable) {
      if (mathTextCache.size >= MAX_MATH_TEXT_CACHE_ENTRIES) {
        const oldest = mathTextCache.keys().next().value as string | undefined
        if (oldest !== undefined) mathTextCache.delete(oldest)
      }
      mathTextCache.set(raw, escaped)
    }
    return escaped
  }

  const escaped = escapeHtmlText(masked)
  const html = escaped.replace(/\uE000CBMATH(\d+)\uE001/g, (_, idx) => mathHtml[Number(idx)] ?? '')
  const clean = DOMPurify.sanitize(html, MARKDOWN_PURIFY_CONFIG)
  if (cacheable && !katexPending) {
    if (mathTextCache.size >= MAX_MATH_TEXT_CACHE_ENTRIES) {
      const oldest = mathTextCache.keys().next().value as string | undefined
      if (oldest !== undefined) mathTextCache.delete(oldest)
    }
    mathTextCache.set(raw, clean)
  }
  return clean
}
