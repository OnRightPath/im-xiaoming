import { ref } from 'vue'
import DOMPurify from 'dompurify'
import { LruCache } from '@/utils/lruCache'
import { escapeHtmlText } from './markdownFileRef'
import { MARKDOWN_PURIFY_CONFIG } from './svgSanitize'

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
export const MATH_ENV_SET = new Set<string>(MATH_ENV_LIST)
const BARE_MATH_ENV_RE = new RegExp(
  `(?<!\\\\)\\\\begin\\{(equation\\*?|align\\*?|aligned|gather\\*?|gathered|alignat\\*?|CD|d?r?cases|[pbBvV]?matrix)\\}([\\s\\S]*?)\\\\end\\{\\1\\}`,
  'g',
)
const FENCED_MATH_FAST_RE = /(?:^|\n)[ \t]*(?:>[ \t]*)*(?:`{3,}|~{3,})[ \t]*math(?:[ \t]*\r?\n|$)/i
export const UNESCAPED_DOUBLE_DOLLAR_RE = /(?<!\\)\$\$/g
export const UNESCAPED_BRACKET_DELIM_RE = /(?<!\\)\\([[\]])/g
export const MATH_ENV_DELIM_RE = /(?<!\\)\\(begin|end)\{([a-zA-Z]+\*?)\}/g

export const MAX_MD_CACHE_INPUT_LEN = 131_072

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

const katexCache = new LruCache<string, string>({ maxEntries: 512 })
const mathTextCache = new LruCache<string, string>({ maxEntries: 256 })

function renderKatexCached(expr: string, displayMode: boolean): string {
  const trimmed = expr.trim()
  if (!trimmed) return ''
  const key = `${displayMode ? 'D' : 'I'}:${trimmed}`
  const hit = katexCache.get(key)
  if (hit !== undefined) return hit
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
export function maskInlineCodeSpans(src: string, maskCode: (raw: string) => string): string {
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

export function extractMathBlocks(src: string): { masked: string; mathHtml: string[]; katexPending: boolean } {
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
      return displayMode
        ? `<pre class="math-pending"><code>${escaped}</code></pre>`
        : `<code class="math-pending">${escaped}</code>`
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
    if (hit !== undefined) return hit
  }

  const { masked, mathHtml, katexPending } = extractMathBlocks(raw)
  if (mathHtml.length === 0) {
    const escaped = escapeHtmlText(raw)
    if (cacheable) mathTextCache.set(raw, escaped)
    return escaped
  }

  const escaped = escapeHtmlText(masked)
  const html = escaped.replace(/\uE000CBMATH(\d+)\uE001/g, (_, idx) => mathHtml[Number(idx)] ?? '')
  const clean = DOMPurify.sanitize(html, MARKDOWN_PURIFY_CONFIG)
  if (cacheable && !katexPending) {
    mathTextCache.set(raw, clean)
  }
  return clean
}
