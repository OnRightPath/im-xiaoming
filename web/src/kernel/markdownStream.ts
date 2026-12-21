import {
  maskInlineCodeSpans,
  MATH_ENV_DELIM_RE,
  MATH_ENV_SET,
  UNESCAPED_BRACKET_DELIM_RE,
  UNESCAPED_DOUBLE_DOLLAR_RE,
} from './markdownMath'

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
