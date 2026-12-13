export interface DiffLine {
  kind: 'same' | 'add' | 'del'
  text: string
  oldLine?: number
  newLine?: number
}

export interface InlineDiffSummary {
  lines: DiffLine[]
  added: number
  removed: number
  changed: boolean
}

/**
 * Lightweight line-level LCS diff for in-place red/green visual verification.
 * Gracefully degrades to a fast prefix/suffix diff on very large files (>600 lines)
 * so UI frames stay instant without external editor dependencies.
 */
export function computeLineDiff(before: string, after: string): InlineDiffSummary {
  if (before === after) {
    const same = after.split('\n').map((text, i) => ({
      kind: 'same' as const,
      text,
      oldLine: i + 1,
      newLine: i + 1,
    }))
    return { lines: same, added: 0, removed: 0, changed: false }
  }

  const a = before.split('\n')
  const b = after.split('\n')

  // Trim shared prefix and suffix first to keep LCS table tiny.
  let prefix = 0
  while (prefix < a.length && prefix < b.length && a[prefix] === b[prefix]) {
    prefix++
  }
  let suffix = 0
  while (
    suffix < a.length - prefix &&
    suffix < b.length - prefix &&
    a[a.length - 1 - suffix] === b[b.length - 1 - suffix]
  ) {
    suffix++
  }

  const midA = a.slice(prefix, a.length - suffix)
  const midB = b.slice(prefix, b.length - suffix)

  const out: DiffLine[] = []
  let added = 0
  let removed = 0

  for (let i = 0; i < prefix; i++) {
    out.push({ kind: 'same', text: a[i], oldLine: i + 1, newLine: i + 1 })
  }

  if (midA.length * midB.length > 360_000) {
    for (let i = 0; i < midA.length; i++) {
      out.push({ kind: 'del', text: midA[i], oldLine: prefix + i + 1 })
      removed++
    }
    for (let j = 0; j < midB.length; j++) {
      out.push({ kind: 'add', text: midB[j], newLine: prefix + j + 1 })
      added++
    }
  } else {
    const n = midA.length
    const m = midB.length
    const dp: number[][] = Array.from({ length: n + 1 }, () => new Array<number>(m + 1).fill(0))
    for (let i = n - 1; i >= 0; i--) {
      for (let j = m - 1; j >= 0; j--) {
        if (midA[i] === midB[j]) {
          dp[i][j] = dp[i + 1][j + 1] + 1
        } else {
          dp[i][j] = Math.max(dp[i + 1][j], dp[i][j + 1])
        }
      }
    }

    let i = 0
    let j = 0
    while (i < n && j < m) {
      if (midA[i] === midB[j]) {
        out.push({ kind: 'same', text: midA[i], oldLine: prefix + i + 1, newLine: prefix + j + 1 })
        i++
        j++
      } else if (dp[i + 1][j] >= dp[i][j + 1]) {
        out.push({ kind: 'del', text: midA[i], oldLine: prefix + i + 1 })
        removed++
        i++
      } else {
        out.push({ kind: 'add', text: midB[j], newLine: prefix + j + 1 })
        added++
        j++
      }
    }
    while (i < n) {
      out.push({ kind: 'del', text: midA[i], oldLine: prefix + i + 1 })
      removed++
      i++
    }
    while (j < m) {
      out.push({ kind: 'add', text: midB[j], newLine: prefix + j + 1 })
      added++
      j++
    }
  }

  const tailOldStart = a.length - suffix
  const tailNewStart = b.length - suffix
  for (let k = 0; k < suffix; k++) {
    out.push({
      kind: 'same',
      text: a[tailOldStart + k],
      oldLine: tailOldStart + k + 1,
      newLine: tailNewStart + k + 1,
    })
  }

  return { lines: out, added, removed, changed: added > 0 || removed > 0 }
}
