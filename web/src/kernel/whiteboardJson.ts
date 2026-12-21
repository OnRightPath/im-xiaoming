import { isRecord } from './whiteboardTypes'

export function rewriteFencedBlocks(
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

export function unwrapDedicatedWhiteboardFences(raw: string): string {
  return rewriteFencedBlocks(raw, (info, body) => {
    if (info !== 'whiteboard' && info !== 'im-xiaoming-whiteboard') return null
    return body.trimStart().startsWith('<im-xiaoming-whiteboard') ? body.trim() : null
  })
}

/**
 * Strips optional ```json / ```ndjson fences if an LLM accidentally wraps NDJSON output,
 * including when preceded or followed by brief prose lines.
 */
export function unwrapCodeFenceIfNDJSON(raw: string): string {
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
    if (!objs.every((o) => o.t === 'text' || o.t === 'view')) {
      return null
    }
    return inner
  })
}

/**
 * Scans top-level JSON objects from a streaming text buffer.
 * Returns completed parsed objects and the start offset
 * of an incomplete trailing `{...` object (or -1 if none).
 */
export function scanJsonObjects(text: string): { objs: Record<string, unknown>[]; tailStart: number } {
  const objs: Record<string, unknown>[] = []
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
          const parsed: unknown = JSON.parse(text.slice(start, i + 1))
          if (isRecord(parsed)) {
            objs.push(parsed)
          }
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
export function repairPartialJson(partial: string): Record<string, unknown> | null {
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
      const parsed: unknown = JSON.parse(cand)
      if (isRecord(parsed)) {
        return parsed
      }
    } catch {
      // try shorter cut
    }
  }
  return null
}

export function scanBalancedObjectEnd(text: string, start: number): number {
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
