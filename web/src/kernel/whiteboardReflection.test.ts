import { expect, it } from 'vitest'
import type { WhiteboardData } from './whiteboard'
import { whiteboardReflection } from './whiteboardReflection'

function prompt(card: Pick<WhiteboardData, 'kind'> & Partial<WhiteboardData>, page = 1) {
  return whiteboardReflection({ title: '', steps: [], svg: '', ...card }, page)
}

it('does not ask about a picture when its necessary visual conditions cannot be retained', () => {
  const data = { kind: 'steps' as const, alt: '全图结论', steps: [{ say: 'T 是天数' }, { say: '按日分组' }, { say: '结论' }] }
  expect(prompt(data, 1)).toBeUndefined()
  expect(prompt(data, 2)).toBeUndefined()
  expect(prompt(data, 4)).toBeUndefined()
  expect(prompt({ ...data, streaming: true })).toBeUndefined()
  expect(prompt({ kind: 'draw', alt: '画面里的结论' })).toBeUndefined()
})

it('retains symbol definitions and asks for the relationship', () => {
  const entry = prompt({ kind: 'formula', tex: 'v=s/t', parts: [{ sym: 't', means: '时间' }], read: '距离除以时间' })
  expect(entry?.context).toContain('时间')
  expect(entry?.context).not.toContain('除以')
  expect(entry?.reference).toContain('除以')
})

it('asks for one omitted cause, code annotation, analogy boundary or comparison', () => {
  const cause = prompt({ kind: 'cause', chain: ['甲', '乙', '丙'].map(text => ({ text })) })
  expect(cause?.context).toBe('甲 → 〔 ? 〕 → 丙')
  expect(cause?.reference).toBe('乙')
  const code = prompt({ kind: 'instance', code: 'a()\nb()', marks: [{ line: 9, note: '不存在' }, { line: 2, note: '写入' }] })
  expect(code?.question).toContain('2')
  expect(code?.code).not.toContain('写入')
  expect(code?.reference).toBe('写入')
  expect(prompt({ kind: 'analogy', pairs: [{ real: '电流', like: '水流' }], breaks: '边界' })?.reference).toBe('边界')
  expect(prompt({ kind: 'compare', items: [{ name: 'A' }, { name: 'B' }], rows: [{ aspect: '速度', values: ['快','慢'] }], bottom: '结论' })?.context).toBe('A / B\n速度 · 快 / 慢')
  expect(prompt({ kind: 'interactive', html: '<script>example()</script>' })).toBeUndefined()
})
