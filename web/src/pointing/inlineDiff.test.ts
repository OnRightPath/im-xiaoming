import { describe, expect, it } from 'vitest'
import { computeLineDiff } from './inlineDiff'

describe('computeLineDiff', () => {
  it('computes accurate additions, deletions, and unchanged context', () => {
    const before = 'line 1\nold line 2\nline 3\nremove me'
    const after = 'line 1\nnew line 2\nline 3\nadded line 4'
    const diff = computeLineDiff(before, after)

    expect(diff.changed).toBe(true)
    expect(diff.added).toBe(2)
    expect(diff.removed).toBe(2)
    expect(diff.lines.map((l) => `${l.kind}:${l.text}`)).toEqual([
      'same:line 1',
      'del:old line 2',
      'add:new line 2',
      'same:line 3',
      'del:remove me',
      'add:added line 4',
    ])
  })

  it('marks identical text as unchanged', () => {
    const diff = computeLineDiff('a\nb', 'a\nb')
    expect(diff.changed).toBe(false)
    expect(diff.added).toBe(0)
    expect(diff.removed).toBe(0)
  })
})
