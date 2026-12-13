import { describe, expect, it } from 'vitest'
import { computeTurnLayout } from './turnLayout'
import type { ToolView, TurnView } from './types'

const baseTurn: TurnView = {
  id: 'turn-1',
  threadId: 'th-1',
  role: 'assistant',
  actorId: 'claude',
  content: '',
  status: 'done',
  createdAt: '2026-12-12T10:00:00Z',
}

describe('computeTurnLayout', () => {
  it('separates multi-phase process rail items from the final deliverable', () => {
    const tools: ToolView[] = [
      { toolCallId: 'tc-1', title: 'read_file config.go', kind: 'read', status: 'completed' },
      { toolCallId: 'tc-2', title: 'grep error.log', kind: 'search', status: 'completed' },
    ]
    const turn: TurnView = {
      ...baseTurn,
      tools,
      content: '先看配置。\n\n再查日志。\n\n### 结论\n问题已定位。',
      blocks: [
        { kind: 'thought', text: '第一步思考' },
        { kind: 'text', text: '先看配置。' },
        { kind: 'tool_group', toolCallIds: ['tc-1'] },
        { kind: 'text', text: '再查日志。' },
        { kind: 'tool_group', toolCallIds: ['tc-2'] },
        { kind: 'text', text: '### 结论\n问题已定位。' },
      ],
    }

    const layout = computeTurnLayout(turn, tools, [])
    expect(layout.structured).toBe(true)
    expect(layout.thoughtsOnly).toBe(false)
    expect(layout.narrationCount).toBe(2)
    expect(layout.toolCount).toBe(2)
    expect(layout.thoughtCount).toBe(1)
    expect(layout.processItems.map((i) => i.kind)).toEqual([
      'thought',
      'narration',
      'tool_group',
      'narration',
      'tool_group',
    ])
    expect(layout.deliverableTexts).toEqual(['### 结论\n问题已定位。'])
    expect(layout.deliverableCopyText).toBe('### 结论\n问题已定位。')
    expect(layout.hasProcessNarration).toBe(true)
  })

  it('marks pure thinking + answer turns as thoughtsOnly so classic ThoughtBlock renders', () => {
    const turn: TurnView = {
      ...baseTurn,
      thinking: '简单推理',
      content: '直接给你答案。',
      blocks: [
        { kind: 'thought', text: '简单推理' },
        { kind: 'text', text: '直接给你答案。' },
      ],
    }
    const layout = computeTurnLayout(turn, [], [])
    expect(layout.structured).toBe(true)
    expect(layout.thoughtsOnly).toBe(true)
    expect(layout.deliverableTexts).toEqual(['直接给你答案。'])
  })

  it('promotes the last narration block when a completed turn ends right after a tool call', () => {
    const tools: ToolView[] = [
      { toolCallId: 'tc-edit', title: 'edit_file app.ts', kind: 'edit', status: 'completed' },
    ]
    const turn: TurnView = {
      ...baseTurn,
      tools,
      content: '我先排查原因。\n\n已经为你修改好 app.ts。',
      blocks: [
        { kind: 'text', text: '我先排查原因。' },
        { kind: 'tool_group', toolCallIds: ['tc-edit'] },
        { kind: 'text', text: '已经为你修改好 app.ts。' },
        { kind: 'tool_group', toolCallIds: ['tc-verify'] },
      ],
    }
    const verifyTool: ToolView = { toolCallId: 'tc-verify', title: 'npm test', kind: 'execute', status: 'completed' }
    const layout = computeTurnLayout(turn, [...tools, verifyTool], [])
    expect(layout.deliverableTexts).toEqual(['已经为你修改好 app.ts。'])
    expect(layout.narrationCount).toBe(1)
    expect(layout.toolCount).toBe(2)
  })

  it('drops hidden ask_question tool groups and merges adjacent texts without creating an empty rail', () => {
    const turn: TurnView = {
      ...baseTurn,
      tools: [{ toolCallId: 'ask-old', title: 'Run ask_question', kind: 'other', status: 'completed' }],
      content: '收到你的选择。\n\n继续执行下一步。',
      blocks: [
        { kind: 'tool_group', toolCallIds: ['ask-old'] },
        { kind: 'text', text: '收到你的选择。' },
        { kind: 'tool_group', toolCallIds: ['ask-old'] },
        { kind: 'text', text: '继续执行下一步。' },
      ],
    }
    // `visibleTools` excludes hidden ask_question tools
    const layout = computeTurnLayout(turn, [], [])
    expect(layout.processItems).toEqual([])
    expect(layout.deliverableTexts).toEqual(['收到你的选择。\n\n继续执行下一步。'])
  })

  it('promotes whiteboards emitted during intermediate phases so they never hide in the collapsed rail', () => {
    const tools: ToolView[] = [
      { toolCallId: 'tc-1', title: 'verify', kind: 'execute', status: 'completed' },
    ]
    const wbTag = '<im-xiaoming-whiteboard title="架构图">{"kind":"draw","title":"架构图","svg":"<svg viewBox=\\"0 0 100 100\\"></svg>"}</im-xiaoming-whiteboard>'
    const turn: TurnView = {
      ...baseTurn,
      tools,
      content: `先画个图说明。\n${wbTag}\n\n验证通过。`,
      blocks: [
        { kind: 'text', text: `先画个图说明。\n${wbTag}` },
        { kind: 'tool_group', toolCallIds: ['tc-1'] },
        { kind: 'text', text: '验证通过。' },
      ],
    }
    const layout = computeTurnLayout(turn, tools, [])
    expect(layout.promotedWhiteboards).toHaveLength(1)
    expect(layout.promotedWhiteboards[0].type).toBe('whiteboard')
    expect(layout.processItems[0]).toMatchObject({ kind: 'narration', text: '先画个图说明。' })
    expect(layout.deliverableTexts).toEqual(['验证通过。'])
  })

  it('keeps pending permissions outside the process rail while moving resolved ones inside', () => {
    const turn: TurnView = {
      ...baseTurn,
      status: 'streaming',
      permissions: [
        { requestId: 'p-done', title: 'Read file', options: [], status: 'approved', decision: 'allow_once' },
        { requestId: 'p-wait', title: 'Run shell', options: [], status: 'pending' },
      ],
      blocks: [
        { kind: 'text', text: '准备读取文件。' },
        { kind: 'permission', requestId: 'p-done' },
        { kind: 'text', text: '接下来需要执行命令。' },
        { kind: 'permission', requestId: 'p-wait' },
      ],
    }
    const layout = computeTurnLayout(turn, [], [])
    expect(layout.pendingPermissions.map((p) => p.requestId)).toEqual(['p-wait'])
    expect(layout.processItems.map((i) => i.kind)).toEqual(['narration', 'permission', 'narration'])
    expect(layout.deliverableTexts).toEqual([])
  })

  it('falls back cleanly when legacy turns do not carry blocks', () => {
    const turn: TurnView = {
      ...baseTurn,
      content: '旧格式回复',
    }
    const layout = computeTurnLayout(turn, [], [])
    expect(layout.structured).toBe(false)
    expect(layout.deliverableTexts).toEqual(['旧格式回复'])
  })
})
