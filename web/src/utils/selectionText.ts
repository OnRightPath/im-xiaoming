/**
 * Clean DOM text selection extraction for im 小明.
 *
 * Solves KaTeX's dual-DOM (.katex-mathml + .katex-html) selection corruption where
 * browser `Selection.toString()` duplicates every formula, splits every symbol onto
 * separate lines, emits Mathematical Italic Unicode + invisible U+200B/U+2061, and
 * scrambles fractions/subscripts. Restores clean `$...$` / `$$...$$` LaTeX from
 * KaTeX `<annotation encoding="application/x-tex">`, preserves paragraph/list/table/
 * code structure, and strips non-content UI chrome.
 */

const INVISIBLE_UNICODE_RE = /[\u200B\u200C\u200D\u2060-\u2064\uFEFF]/g

const SKIP_SELECTOR = [
  'script',
  'style',
  'noscript',
  'template',
  'button',
  '.code-head',
  '.copy-code-btn',
  '.turn-head',
  '.chat-meta-bar',
  '.wb-head',
  '.wb-controls',
  '.wb-foot',
  '.wb-step-bar',
  '.wb-step-nav',
  '.wb-dots',
  '.wb-step-dots',
  '.wb-ln',
  '.wb-mk-badge',
  '.ln-num',
  '.st-off',
  '.vlist-s',
  '[data-selection-ignore="true"]',
].join(',')

const BLOCK_TAGS = new Set([
  'p',
  'div',
  'li',
  'h1',
  'h2',
  'h3',
  'h4',
  'h5',
  'h6',
  'blockquote',
  'section',
  'article',
  'header',
  'footer',
  'aside',
  'main',
  'dl',
  'dt',
  'dd',
  'figcaption',
  'figure',
  'hr',
  'pre',
])

const CONTAINER_ONLY_TAGS = new Set(['ul', 'ol', 'table', 'thead', 'tbody', 'tfoot'])

function closestElement(node: Node | null): Element | null {
  if (!node) return null
  if (node.nodeType === Node.ELEMENT_NODE) return node as Element
  return node.parentElement
}

function closestKatexRoot(node: Node | null): Element | null {
  const el = closestElement(node)
  if (!el) return null
  return el.closest('.katex-display') || el.closest('.katex')
}

function isPreformattedElement(el: Element | null): boolean {
  if (!el) return false
  if (el.closest('pre, textarea, .ln-code, .user-bubble')) return true
  if (typeof window !== 'undefined' && typeof window.getComputedStyle === 'function') {
    const ws = window.getComputedStyle(el).whiteSpace || ''
    if (ws.startsWith('pre') || ws === 'break-spaces') return true
  }
  return false
}

function extractKatexTex(el: Element): string {
  const dataTex = el.getAttribute('data-tex')?.trim()
  if (dataTex) return dataTex
  const ann =
    el.querySelector('annotation[encoding="application/x-tex"]') ||
    el.querySelector('annotation')
  const raw = ann?.textContent?.trim() || ''
  return raw.replace(/\r\n?/g, '\n').replace(INVISIBLE_UNICODE_RE, '').trim()
}

interface OutChunk {
  text: string
  pre: boolean
}

function serializeInto(
  node: Node,
  chunks: OutChunk[],
  opts: { preserveNewlines: boolean; inSvg: boolean },
) {
  if (node.nodeType === Node.TEXT_NODE) {
    const raw = (node.textContent || '')
      .replace(/\r\n?/g, '\n')
      .replace(INVISIBLE_UNICODE_RE, '')
    if (!raw) return
    if (opts.preserveNewlines) {
      chunks.push({ text: raw, pre: true })
    } else {
      // Collapse HTML source newlines/tabs/multiple spaces into a single space.
      const collapsed = raw.replace(/[\t\n\f\r ]+/g, ' ')
      if (collapsed === ' ') {
        // Avoid emitting pure whitespace between block elements.
        const prev = chunks[chunks.length - 1]
        if (!prev || prev.text.endsWith('\n') || prev.text.endsWith(' ')) return
      }
      chunks.push({ text: collapsed, pre: false })
    }
    return
  }

  if (node.nodeType === Node.DOCUMENT_FRAGMENT_NODE) {
    node.childNodes.forEach((child) => serializeInto(child, chunks, opts))
    return
  }

  if (node.nodeType !== Node.ELEMENT_NODE) return

  const el = node as Element
  const tag = el.tagName.toLowerCase()

  if (el.matches(SKIP_SELECTOR)) return

  // Display math: emit $$...$$ as its own line block.
  if (el.matches('.katex-display')) {
    const tex = extractKatexTex(el)
    if (tex) {
      pushLineBreak(chunks)
      chunks.push({ text: `$$${tex}$$`, pre: false })
      pushLineBreak(chunks)
      return
    }
  }

  // Inline math: emit $...$ inline.
  if (el.matches('.katex')) {
    const tex = extractKatexTex(el)
    if (tex) {
      chunks.push({ text: `$${tex}$`, pre: false })
      return
    }
  }

  // Partial selection that somehow only grabbed .katex-mathml.
  if (el.matches('.katex-mathml')) {
    const tex = extractKatexTex(el)
    if (tex) {
      chunks.push({ text: `$${tex}$`, pre: false })
    }
    return
  }

  // Skip .katex-html if sibling .katex-mathml exists (prevents duplication).
  if (el.matches('.katex-html')) {
    const parent = el.parentElement
    if (parent && parent.querySelector('.katex-mathml')) return
  }

  if (tag === 'br') {
    chunks.push({ text: '\n', pre: opts.preserveNewlines })
    return
  }

  if (tag === 'hr') {
    pushLineBreak(chunks)
    return
  }

  if (tag === 'pre') {
    pushLineBreak(chunks)
    el.childNodes.forEach((child) =>
      serializeInto(child, chunks, { preserveNewlines: true, inSvg: false }),
    )
    pushLineBreak(chunks)
    return
  }

  if (tag === 'tr') {
    const cells: string[] = []
    el.childNodes.forEach((child) => {
      if (child.nodeType !== Node.ELEMENT_NODE) return
      const ctag = (child as Element).tagName.toLowerCase()
      if (ctag !== 'td' && ctag !== 'th') return
      const cellChunks: OutChunk[] = []
      serializeInto(child, cellChunks, { preserveNewlines: false, inSvg: false })
      const cellText = finalizeChunks(cellChunks).replace(/\n+/g, ' ').trim()
      if (cellText) cells.push(cellText)
    })
    if (cells.length) {
      pushLineBreak(chunks)
      chunks.push({ text: cells.join(' | '), pre: false })
      pushLineBreak(chunks)
    }
    return
  }

  if (tag === 'svg') {
    pushLineBreak(chunks)
    el.childNodes.forEach((child) =>
      serializeInto(child, chunks, { preserveNewlines: false, inSvg: true }),
    )
    pushLineBreak(chunks)
    return
  }

  if (opts.inSvg && tag === 'text') {
    const lineChunks: OutChunk[] = []
    el.childNodes.forEach((child) =>
      serializeInto(child, lineChunks, { preserveNewlines: false, inSvg: true }),
    )
    const lineText = finalizeChunks(lineChunks).replace(/\n+/g, ' ').trim()
    if (lineText) {
      pushLineBreak(chunks)
      chunks.push({ text: lineText, pre: false })
      pushLineBreak(chunks)
    }
    return
  }

  if (CONTAINER_ONLY_TAGS.has(tag)) {
    pushLineBreak(chunks)
    el.childNodes.forEach((child) => serializeInto(child, chunks, opts))
    pushLineBreak(chunks)
    return
  }

  const childPreserve = opts.preserveNewlines || el.matches('.ln-code, .user-bubble')
  const isBlock = BLOCK_TAGS.has(tag)

  if (isBlock) pushLineBreak(chunks)
  el.childNodes.forEach((child) =>
    serializeInto(child, chunks, { preserveNewlines: childPreserve, inSvg: opts.inSvg }),
  )
  if (isBlock) pushLineBreak(chunks)
}

function pushLineBreak(chunks: OutChunk[]) {
  if (!chunks.length) return
  const last = chunks[chunks.length - 1]
  if (last.text.endsWith('\n')) return
  chunks.push({ text: '\n', pre: false })
}

function finalizeChunks(chunks: OutChunk[]): string {
  if (!chunks.length) return ''

  // Assemble line-by-line while keeping preformatted lines untouched.
  const lines: { text: string; pre: boolean }[] = [{ text: '', pre: false }]

  for (const ch of chunks) {
    const parts = ch.text.split('\n')
    for (let i = 0; i < parts.length; i++) {
      if (i > 0) {
        lines.push({ text: '', pre: ch.pre })
      }
      const cur = lines[lines.length - 1]
      if (ch.pre) cur.pre = true
      cur.text += parts[i]
    }
  }

  const normalized = lines.map((line) => {
    if (line.pre) return line.text
    return line.text.replace(/[ \t]{2,}/g, ' ').trim()
  })

  // Trim leading/trailing empty lines and collapse 3+ consecutive blank lines.
  let start = 0
  let end = normalized.length
  while (start < end && normalized[start] === '') start++
  while (end > start && normalized[end - 1] === '') end--

  const out: string[] = []
  let emptyRun = 0
  for (let i = start; i < end; i++) {
    const line = normalized[i]
    if (line === '') {
      emptyRun++
      if (emptyRun <= 1) out.push('')
    } else {
      emptyRun = 0
      out.push(line)
    }
  }

  return out.join('\n')
}

/**
 * Extracts clean, human-readable text from a DOM Range without mutating the original Range.
 */
export function extractCleanRangeText(range: Range): string {
  const cloned = range.cloneRange()

  // Expand selection boundaries if either endpoint lands inside a KaTeX formula
  // so the cloned fragment includes the full `<annotation encoding="application/x-tex">`.
  const startKatex = closestKatexRoot(cloned.startContainer)
  if (startKatex) {
    try {
      cloned.setStartBefore(startKatex)
    } catch {
      // keep original start
    }
  }
  const endKatex = closestKatexRoot(cloned.endContainer)
  if (endKatex) {
    try {
      cloned.setEndAfter(endKatex)
    } catch {
      // keep original end
    }
  }

  const preserveNewlines = isPreformattedElement(closestElement(cloned.commonAncestorContainer))
  const inSvg = Boolean(closestElement(cloned.commonAncestorContainer)?.closest('svg'))

  const fragment = cloned.cloneContents()
  const chunks: OutChunk[] = []
  serializeInto(fragment, chunks, { preserveNewlines, inSvg })
  return finalizeChunks(chunks)
}

/**
 * Extracts clean selected text from a browser Selection (or active textarea/input).
 */
export function extractCleanSelectionText(selection: Selection | null): string {
  if (typeof document !== 'undefined') {
    const active = document.activeElement
    if (
      active instanceof HTMLTextAreaElement ||
      (active instanceof HTMLInputElement &&
        /^(?:text|search|url|tel|password)$/i.test(active.type || 'text'))
    ) {
      const start = active.selectionStart
      const end = active.selectionEnd
      if (start != null && end != null && end > start) {
        return active.value.slice(start, end)
      }
    }
  }

  if (!selection || selection.isCollapsed || selection.rangeCount === 0) {
    return ''
  }

  const parts: string[] = []
  for (let i = 0; i < selection.rangeCount; i++) {
    const cleaned = extractCleanRangeText(selection.getRangeAt(i))
    if (cleaned) parts.push(cleaned)
  }

  const joined = parts.join('\n').trim()
  if (joined) return joined

  // Safe fallback if the selection had no extractable DOM fragment.
  return (selection.toString() || '')
    .replace(/\r\n?/g, '\n')
    .replace(INVISIBLE_UNICODE_RE, '')
    .trim()
}

/**
 * Extracts a contextual window around `quote` from the raw turn markdown `fullContent`,
 * so selections near the middle/end of a long assistant message keep relevant context.
 */
export function extractSurroundingContext(
  fullContent: string,
  quote: string,
  maxLen = 1800,
): string {
  const content = (fullContent || '').trim()
  if (!content) return ''
  if (content.length <= maxLen) return content

  const cleanQuote = (quote || '').trim()
  let anchorPos = -1

  if (cleanQuote) {
    // Try progressively simpler anchor candidates to match across markdown formatting (**bold**, `code`, $math$).
    const firstLine = cleanQuote.split('\n').map((s) => s.trim()).find((s) => s.length >= 6) || cleanQuote
    const candidates = [
      firstLine.slice(0, 48),
      firstLine.replace(/\$\$?[^$]+\$\$?/g, ' ').replace(/\s+/g, ' ').trim().slice(0, 32),
      ...cleanQuote
        .replace(/\$\$?[^$]+\$\$?/g, '\n')
        .split(/[\n，。！？；：、,.!?;:()（）]+/)
        .map((s) => s.trim())
        .filter((s) => s.length >= 6)
        .sort((a, b) => b.length - a.length)
        .slice(0, 4),
    ].filter((c) => c.length >= 4)

    for (const cand of candidates) {
      const idx = content.indexOf(cand)
      if (idx >= 0) {
        anchorPos = idx
        break
      }
    }
  }

  if (anchorPos < 0) {
    return content.slice(0, maxLen)
  }

  const lead = Math.min(400, Math.floor(maxLen * 0.25))
  const start = Math.max(0, Math.min(anchorPos - lead, content.length - maxLen))
  return content.slice(start, start + maxLen)
}

let copyHandlerInstalled = false

/**
 * Installs a lightweight global `copy` handler so native Ctrl+C / Cmd+C across
 * KaTeX-rendered math formulas also copies clean `$...$` / `$$...$$` text instead
 * of duplicated MathML + broken HTML lines.
 */
export function installKatexCopyHandler() {
  if (copyHandlerInstalled || typeof document === 'undefined') return
  copyHandlerInstalled = true

  document.addEventListener('copy', (event: ClipboardEvent) => {
    const sel = window.getSelection()
    if (!sel || sel.isCollapsed || sel.rangeCount === 0 || !event.clipboardData) return

    const range = sel.getRangeAt(0)
    const ancestorEl = closestElement(range.commonAncestorContainer)
    const touchesKatex = Boolean(
      closestKatexRoot(range.startContainer) ||
        closestKatexRoot(range.endContainer) ||
        (range.commonAncestorContainer.nodeType !== Node.TEXT_NODE &&
          ancestorEl?.querySelector('.katex, .katex-mathml') &&
          range.cloneContents().querySelector('.katex, .katex-mathml')),
    )
    if (!touchesKatex) return

    const cleanText = extractCleanSelectionText(sel)
    if (!cleanText) return

    // Preserve HTML copy using an expanded cloned range (without mutating live selection).
    const cloned = range.cloneRange()
    const startK = closestKatexRoot(cloned.startContainer)
    const endK = closestKatexRoot(cloned.endContainer)
    if (startK) try { cloned.setStartBefore(startK) } catch { /* ignore */ }
    if (endK) try { cloned.setEndAfter(endK) } catch { /* ignore */ }
    const frag = cloned.cloneContents()
    const html = Array.from(frag.childNodes)
      .map((n) => (n.nodeType === Node.TEXT_NODE ? n.textContent || '' : (n as Element).outerHTML || ''))
      .join('')

    event.clipboardData.setData('text/plain', cleanText)
    if (html) event.clipboardData.setData('text/html', html)
    event.preventDefault()
  })
}
