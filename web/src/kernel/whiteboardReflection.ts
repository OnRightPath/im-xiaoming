import { t } from '@/i18n'
import type { WhiteboardData } from './whiteboard'

export interface Reflection {
  question: string
  reference: string
  context?: string
  tex?: string
  code?: string
  source?: string
}

// Keep the conditions of the task visible, and withhold only the step the
// learner will try. Never infer an answer from arbitrary HTML or SVG.
export function whiteboardReflection(data: WhiteboardData, _page?: number): Reflection | undefined {
  if (data.streaming) return
  switch (data.kind) {
    case 'formula':
      if (!data.tex || !data.read) return
      return {
        tex: data.tex,
        context: data.parts?.map(p => '$' + p.sym + '$ · ' + p.means).join('\n'),
        question: t('这些量之间有什么关系？用一句话解释。'),
        reference: data.read,
      }
    case 'cause': {
      const nodes = data.chain?.map(node => node.text)
      if (!nodes || nodes.length < 3 || nodes.some(text => !text)) return
      const missing = Math.floor(nodes.length / 2)
      return {
        context: nodes.map((node, i) => i === missing ? '〔 ? 〕' : node).join(' → '),
        question: t('中间少了哪一步？它怎样把前后连起来？'),
        reference: nodes[missing],
      }
    }
    case 'instance': {
      const lines = data.code?.split('\n')
      if (!lines) return
      const mark = data.marks?.find(m => m.note && lines[m.line - 1]?.trim())
      if (!mark) return
      return {
        code: lines.map((line, i) => (i + 1) + '  ' + line).join('\n'),
        question: t('第 {0} 行在这里起什么作用？', [mark.line]),
        reference: mark.note,
      }
    }
    case 'compare': {
      if (!data.bottom || !data.items?.length || !data.rows?.length) return
      const rows = data.rows.flatMap(row => 'values' in row ? [row.aspect + ' · ' + row.values.join(' / ')] : [])
      if (!rows.length) return
      return {
        context: [data.items.map(item => item.name).join(' / '), ...rows].join('\n'),
        question: t('从这些差异中，你能得出什么结论？'),
        reference: data.bottom,
      }
    }
    case 'analogy':
      if (!data.breaks || !data.pairs?.length) return
      return {
        context: data.pairs.map(p => p.real + ' ≈ ' + p.like).join('\n'),
        question: t('这个比喻用到哪里会误导你？'),
        reference: data.breaks,
      }
    case 'quiz':
      if (data.question && data.answer) return { question: data.question, reference: data.answer }
  }
}
