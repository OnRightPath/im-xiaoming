import { describe, expect, it } from 'vitest'
import {
  formatAskOption,
  isAskQuestionTool,
  normalizeAskToolInput,
  parsePlainTextAskBlocks,
  resolveToolAskCards,
  resolveTurnAskCards,
  stripAskQuestionEcho,
} from './askQuestion'
import type { TurnView } from './types'

describe('askQuestion kernel helpers', () => {
  it('identifies ask-question tools across ACP backends without false positives', () => {
    expect(isAskQuestionTool({ title: 'Run ask_question', kind: 'other' })).toBe(true)
    expect(isAskQuestionTool({ title: 'ask_question', kind: '' })).toBe(true)
    expect(isAskQuestionTool({ title: 'AskUserQuestion', kind: 'AskUserQuestion' })).toBe(true)
    expect(isAskQuestionTool({ title: 'request_user_input', kind: 'other' })).toBe(true)
    expect(isAskQuestionTool({ title: "python3 -c 'ask_question'", kind: 'execute' })).toBe(false)
    expect(isAskQuestionTool({ title: 'ask_question', kind: 'execute' })).toBe(false)
    expect(isAskQuestionTool({ title: 'Read: AskQuestionCard.vue', kind: 'read' })).toBe(false)
  })

  it('extracts Antigravity Run ask_question cards and strips echoed text cleanly', () => {
    const turn: TurnView = {
      id: 'turn-1',
      threadId: 'th-1',
      role: 'assistant',
      actorId: 'antigravity',
      status: 'done',
      createdAt: '2026-12-06T18:00:00Z',
      tools: [
        {
          toolCallId: 'call_7457063533112050111',
          title: 'Run ask_question',
          kind: 'other',
          status: 'pending',
          rawInput: {
            questions: [
              {
                is_multi_select: false,
                question: '发完语音后，你最希望手表怎么接收 Agent 的回复？',
                options: [
                  '(Recommended) 发射即睡 + 按需取回（100x 续航 ~45–60 天）：发完语音立刻 0.15mA 深睡',
                  '平衡快返（~15–30 天）：发完后息屏浅休眠最多等 12 秒',
                ],
              },
              {
                is_multi_select: true,
                question: '通信链路保留哪一条？（只留一条，彻底删掉另一套代码）',
                options: [
                  '(Recommended) BLE 走手机中继：单次唤醒最省电',
                  '纯 Wi-Fi 脉冲直连服务器：无需手机 App',
                ],
              },
            ],
          },
        },
      ],
      content: `<ask_question>
Let's invoke \`ask_question\` now.
发完语音后，你最希望手表怎么接收 Agent 的回复？
- [1] (Recommended) 发射即睡 + 按需取回（100x 续航 ~45–60 天）：发完语音立刻 0.15mA 深睡
- [2] 平衡快返（~15–30 天）：发完后息屏浅休眠最多等 12 秒

通信链路保留哪一条？（只留一条，彻底删掉另一套代码）
- [1] (Recommended) BLE 走手机中继：单次唤醒最省电
- [2] 纯 Wi-Fi 脉冲直连服务器：无需手机 App
`,
    }

    const cards = resolveTurnAskCards(turn)
    expect(cards).toHaveLength(2)
    expect(cards[0].multiSelect).toBe(false)
    expect(cards[1].multiSelect).toBe(true)
    expect(cards[0].options).toHaveLength(2)

    const cleaned = stripAskQuestionEcho(turn.content, cards)
    expect(cleaned).toBe('')
  })

  it('skips resumed prior-turn ask_question completion echoes', () => {
    const followUpTurn: TurnView = {
      id: 'turn-2',
      threadId: 'th-1',
      role: 'assistant',
      actorId: 'antigravity',
      status: 'done',
      createdAt: '2026-12-06T18:01:00Z',
      tools: [
        {
          toolCallId: 'call_7457063533112050111',
          title: 'Run ask_question',
          kind: 'other',
          status: 'completed',
          rawInput: {
            questions: [
              { question: 'Q1', options: ['A', 'B'] },
            ],
          },
        },
      ],
      content: '收到，开始按方案 1 执行。',
    }

    const cards = resolveTurnAskCards(followUpTurn, new Set(['call_7457063533112050111']))
    expect(cards).toHaveLength(0)
  })

  it('extracts AskUserQuestion tool cards while keeping surrounding analysis prose intact', () => {
    const turn: TurnView = {
      id: 'turn-v1',
      threadId: 'th-1',
      role: 'assistant',
      actorId: 'antigravity',
      status: 'done',
      createdAt: '2026-12-05T10:00:00Z',
      tools: [
        {
          toolCallId: 'ask-614e',
          title: 'AskUserQuestion',
          kind: 'AskUserQuestion',
          status: 'completed',
          rawInput: {
            questions: [
              {
                header: '下一步工作安排',
                multiSelect: false,
                question: '接下来希望推进哪项工作？',
                options: [
                  { label: '归档整理文档', description: '按规范保存定稿' },
                  { label: '暂不写入文件', description: '仅保留本次梳理结果' },
                ],
              },
            ],
          },
        },
      ],
      content: '我已经完成初步梳理，以下是核心结论。',
    }

    const cards = resolveTurnAskCards(turn)
    expect(cards).toHaveLength(1)
    expect(cards[0].header).toBe('下一步工作安排')
    expect(cards[0].options[0]).toEqual({ label: '归档整理文档', description: '按规范保存定稿' })
    expect(stripAskQuestionEcho(turn.content, cards)).toBe('我已经完成初步梳理，以下是核心结论。')
  })

  it('parses plain-text <ask_question> fallback when no tool call is present', () => {
    const raw = `<ask_question>
Let's invoke ask_question now.
发完语音后，你最希望手表怎么接收 Agent 的回复？

[1] (Recommended) 发射即睡 + 按需取回：发完语音立刻 0.15mA 深睡
[2] 平衡快返：发完后息屏浅休眠最多等 12 秒
通信链路保留哪一条？

[1] (Recommended) BLE 走手机中继：单次唤醒最省电
[2] 纯 Wi-Fi 脉冲直连服务器：无需手机 App`

    const cards = parsePlainTextAskBlocks(raw)
    expect(cards).toHaveLength(2)
    expect(cards[0].question).toBe('发完语音后，你最希望手表怎么接收 Agent 的回复？')
    expect(cards[0].options).toHaveLength(2)
    expect(cards[1].question).toBe('通信链路保留哪一条？')
    expect(cards[1].options).toHaveLength(2)

    expect(stripAskQuestionEcho(raw, cards)).toBe('')
  })

  it('does not parse or strip <ask_question> inside fenced code blocks', () => {
    const raw = '示例代码如下：\n```xml\n<ask_question>\nQ?\n- [1] A\n- [2] B\n</ask_question>\n```'
    expect(parsePlainTextAskBlocks(raw)).toHaveLength(0)
    const cards = normalizeAskToolInput({ question: 'Q?', options: ['A', 'B'] })
    expect(stripAskQuestionEcho(raw, cards)).toBe(raw)
  })

  it('formats recommended badge and splits compact title/description strings', () => {
    expect(
      formatAskOption({
        label: '(Recommended) 发射即睡 + 按需取回（100x 续航 ~45–60 天）：发完语音立刻 0.15mA 深睡',
      }),
    ).toEqual({
      label: '发射即睡 + 按需取回（100x 续航 ~45–60 天）',
      description: '发完语音立刻 0.15mA 深睡',
      recommended: true,
      rawLabel: '(Recommended) 发射即睡 + 按需取回（100x 续航 ~45–60 天）：发完语音立刻 0.15mA 深睡',
    })

    expect(
      formatAskOption({
        label: '阿里云 ECS 改按流量计费（推荐）',
        description: '带宽峰值可提到 50–100 Mbps',
      }),
    ).toEqual({
      label: '阿里云 ECS 改按流量计费',
      description: '带宽峰值可提到 50–100 Mbps',
      recommended: true,
      rawLabel: '阿里云 ECS 改按流量计费（推荐）',
    })
  })

  it('memoizes resolveToolAskCards identity and skips plain-text <ask_question> fallback while streaming', () => {
    const streamingTurn: TurnView = {
      id: 'turn-stream',
      threadId: 'th-1',
      role: 'assistant',
      actorId: 'antigravity',
      status: 'streaming',
      createdAt: '2026-12-11T10:00:00Z',
      content: '<ask_question>\n选哪一个？\n- [1] 方案 A\n- [2] 方案 B\n</ask_question>',
    }
    expect(resolveTurnAskCards(streamingTurn)).toHaveLength(0)

    const doneTurn: TurnView = { ...streamingTurn, status: 'done' }
    expect(resolveTurnAskCards(doneTurn)).toHaveLength(1)

    const toolTurn: TurnView = {
      id: 'turn-tool',
      threadId: 'th-1',
      role: 'assistant',
      actorId: 'antigravity',
      status: 'streaming',
      createdAt: '2026-12-11T10:00:00Z',
      content: 'streaming...',
      tools: [
        {
          toolCallId: 'ask-1',
          title: 'AskUserQuestion',
          kind: 'AskUserQuestion',
          status: 'pending',
          rawInput: { questions: [{ question: '继续吗？', options: ['是', '否'] }] },
        },
      ],
    }
    const first = resolveToolAskCards(toolTurn)
    const second = resolveToolAskCards(toolTurn)
    expect(first).toHaveLength(1)
    expect(second).toBe(first)
  })

  it('renders all closed question blocks and keeps prose in an unparseable block', () => {
    const raw = [
      '<ask_question>First?\n- A\n- B\n</ask_question>',
      '<ask_question>Keep this explanation.</ask_question>',
      '<ask_question>Second?\n- [ ] C\n- [ ] D\n</ask_question>',
    ].join('\n')
    const cards = parsePlainTextAskBlocks(raw)
    expect(cards.map(c => c.question)).toEqual(['First?', 'Second?'])
    expect(cards[1].multiSelect).toBe(true)
    expect(stripAskQuestionEcho(raw, cards)).toBe('Keep this explanation.')
  })

  it('preserves tilde fences, unclosed examples and inline code when rendering a live question', () => {
    const prompt = '<ask_question>Live?\n- A\n- B\n</ask_question>'
    const example = '~~~xml\n' + prompt + '\n~~~\n`<ask_question>example</ask_question>`\n```\n' + prompt
    const raw = prompt + '\n' + example
    const cards = parsePlainTextAskBlocks(raw)
    expect(cards).toHaveLength(1)
    expect(stripAskQuestionEcho(raw, cards)).toBe(example)
    expect(resolveTurnAskCards({ role: 'user', content: prompt, status: 'done' } as TurnView)).toEqual([])
  })
})
