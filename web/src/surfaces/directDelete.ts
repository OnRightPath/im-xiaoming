export interface DirectDeleteTarget {
  quote: string
  line?: number
}

function locateLineBounds(content: string, line: number): { start: number; end: number; nextNl: number } | null {
  if (!Number.isInteger(line) || line < 1) return null
  let start = 0
  let current = 1
  while (current < line) {
    const nl = content.indexOf('\n', start)
    if (nl < 0) return null
    start = nl + 1
    current++
  }
  const nextNl = content.indexOf('\n', start)
  const end = nextNl >= 0 ? nextNl : content.length
  return { start, end, nextNl }
}

/**
 * Deletes only the targeted line or quote from `content`, using 1-based `target.line`
 * bounds whenever provided so earlier duplicate occurrences in the file are never removed.
 */
export function deleteDirectTextTarget(content: string, target: DirectDeleteTarget): string | null {
  const { quote, line } = target
  if (!quote) return null

  if (typeof line === 'number' && line > 0) {
    const bounds = locateLineBounds(content, line)
    if (!bounds) return null

    if (!quote.includes('\n')) {
      const lineSlice = content.slice(bounds.start, bounds.end)
      if (lineSlice.trim() === quote) {
        if (bounds.nextNl >= 0) {
          return content.slice(0, bounds.start) + content.slice(bounds.nextNl + 1)
        }
        if (bounds.start > 0) {
          const removeFrom =
            bounds.start >= 2 && content[bounds.start - 2] === '\r' ? bounds.start - 2 : bounds.start - 1
          return content.slice(0, removeFrom)
        }
        return ''
      }
      const relIdx = lineSlice.indexOf(quote)
      if (relIdx < 0) return null
      if (lineSlice.indexOf(quote, relIdx + 1) >= 0) return null
      const absStart = bounds.start + relIdx
      return content.slice(0, absStart) + content.slice(absStart + quote.length)
    }

    let matchedIdx = -1
    let searchFrom = 0
    while (searchFrom <= content.length) {
      const idx = content.indexOf(quote, searchFrom)
      if (idx < 0) break
      if (idx <= bounds.end && idx + quote.length > bounds.start) {
        if (matchedIdx >= 0) return null
        matchedIdx = idx
      }
      searchFrom = idx + 1
    }
    if (matchedIdx < 0) return null
    return content.slice(0, matchedIdx) + content.slice(matchedIdx + quote.length)
  }

  const idx = content.indexOf(quote)
  if (idx < 0 || content.indexOf(quote, idx + 1) >= 0) return null
  return content.slice(0, idx) + content.slice(idx + quote.length)
}
