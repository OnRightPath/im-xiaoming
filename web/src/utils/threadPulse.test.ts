import { describe, expect, it } from 'vitest'
import type { TurnView } from '@/kernel/types'
import { buildThreadPulse, formatPulseToolLabel } from './threadPulse'

function makeAssistantTurn(patch: Partial<TurnView> = {}): TurnView {
  return {
    id: 'turn-1',
    threadId: 'th-1',
    role: 'assistant',
    actorId: 'agent',
    content: '',
    status: 'streaming',
    createdAt: '',
    ...patch,
  }
}

describe('threadPulse', () => {
  it('returns empty inactive summary when not running', () => {
    const res = buildThreadPulse(false, [makeAssistantTurn({ content: 'hello' })])
    expect(res.running).toBe(false)
    expect(res.label).toBe('')
    expect(res.progress).toBe('')
  })

  it('strips noisy leading cd prefix from shell tool titles and reports tool progress', () => {
    expect(
      formatPulseToolLabel({
        toolCallId: 't1',
        title: 'cd /home/alice/projects/im-xiaoming && npm test',
        kind: 'execute',
        status: 'in_progress',
      }),
    ).toBe('npm test')

    const res = buildThreadPulse(true, [
      makeAssistantTurn({
        tools: [
          { toolCallId: '1', title: 'Read App.vue', kind: 'read', status: 'completed' },
          {
            toolCallId: '2',
            title: 'cd /home/alice/projects/im-xiaoming && rg TopBar web/src',
            kind: 'execute',
            status: 'in_progress',
          },
        ],
      }),
    ])
    expect(res.progress).toBe('1/2')
    expect(res.label).toBe('rg TopBar web/src')
    expect(res.detail).toBe('cd /home/alice/projects/im-xiaoming && rg TopBar web/src')
  })

  it('prefers active plan step over raw tool command', () => {
    const res = buildThreadPulse(true, [
      makeAssistantTurn({
        plan: [
          { content: '梳理架构', status: 'completed' },
          { content: '分析前端状态栏', status: 'in_progress' },
          { content: '汇总建议', status: 'pending' },
        ],
        tools: [
          { toolCallId: '1', title: 'cd /tmp && ls -la', kind: 'execute', status: 'in_progress' },
        ],
      }),
    ])
    expect(res.progress).toBe('1/3')
    expect(res.label).toBe('分析前端状态栏')
  })

  it('falls back cleanly to streaming text, thinking, or generic running label', () => {
    expect(buildThreadPulse(true, [makeAssistantTurn({ content: '正在输出正文' })]).label).toBe('回复中…')
    expect(buildThreadPulse(true, [makeAssistantTurn({ thinking: '分析上下文' })]).label).toBe('思考中…')
    expect(buildThreadPulse(true, []).label).toBe('运行中')
  })
})
