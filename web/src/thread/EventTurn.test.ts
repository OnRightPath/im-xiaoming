// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick, reactive } from 'vue'
import EventTurn from './EventTurn.vue'
import { useStudioStore } from '@/stores/studio'
import type { TurnView } from '@/kernel/types'

describe('EventTurn process rail & deliverable separation', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('prioritizes pending approval over background work and stops the pulse on pause', async () => {
    const turn = reactive<TurnView>({
      id: 'reply', threadId: 'th', role: 'assistant', actorId: 'a', createdAt: '',
      content: '', status: 'streaming', background: true,
    })
    const wrapper = mount(EventTurn, { props: { turn }, global: { stubs: { PermissionCard: true } } })
    expect(wrapper.get('.streaming-tag').text()).toBe('后台执行中')
    expect(wrapper.find('.streaming-placeholder').exists()).toBe(false)
    turn.permissions = [{ requestId: 'p', title: 'approve', options: [], status: 'pending' }]
    await nextTick()
    expect(wrapper.get('.streaming-tag').text()).toBe('等待审批')
    turn.permissions[0].status = 'approved'
    await nextTick()
    expect(wrapper.get('.streaming-tag').text()).toBe('后台执行中')
    turn.background = false
    turn.status = 'limited'
    await nextTick()
    expect(wrapper.get('.streaming-tag').text()).toBe('已达限额')
    expect(wrapper.find('.status-dot.running').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows a restart interruption and an explicit retry action', async () => {
    const studio = useStudioStore()
    const retry = vi.spyOn(studio, 'regenerateFromTurn').mockResolvedValue()
    const wrapper = mount(EventTurn, { props: { turn: {
      id: 'reply', threadId: 't', role: 'assistant', actorId: 'a', createdAt: '',
      status: 'interrupted', recoveryForTurnId: 'user', content: 'Error: 服务重启前该消息尚未启动代理执行',
    } } })
    expect(wrapper.get('.err-tag').text()).toBe('已中断')
    expect(wrapper.text()).toContain('尚未启动代理执行')
    expect(retry).not.toHaveBeenCalled()
    await wrapper.get('button[title="重试"]').trigger('click')
    expect(retry).toHaveBeenCalledWith('reply')
    wrapper.unmount()
  })

  it('labels a turn with unavailable billing instead of showing zero cost', () => {
    const wrapper = mount(EventTurn, { props: { turn: {
      id: 'unpriced', threadId: 't', role: 'assistant', actorId: 'a', createdAt: '',
      status: 'done', content: 'Done', costSource: 'unavailable', costUsd: 0,
    } } })
    expect(wrapper.find('.meta-telemetry').text()).toContain('未计价')
    expect(wrapper.find('.meta-telemetry').text()).not.toContain('$0')
    wrapper.unmount()
  })

  it('expands the process rail while streaming, collapses automatically on completion, and copies only the final deliverable', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true,
    })

    const turn = reactive<TurnView>({
      id: 'turn-multi',
      threadId: 'th-1',
      role: 'assistant',
      actorId: 'claude',
      actorName: 'Claude',
      status: 'streaming',
      content: '先看配置文件。\n\n再检查日志。',
      tools: [
        { toolCallId: 'tc-1', title: 'read_file config.go', kind: 'read', status: 'completed' },
        { toolCallId: 'tc-2', title: 'grep error.log', kind: 'search', status: 'in_progress' },
      ],
      blocks: [
        { kind: 'text', text: '先看配置文件。' },
        { kind: 'tool_group', toolCallIds: ['tc-1'] },
        { kind: 'text', text: '再检查日志。' },
        { kind: 'tool_group', toolCallIds: ['tc-2'] },
      ],
      createdAt: '2026-12-12T10:00:00Z',
    })

    const wrapper = mount(EventTurn, {
      props: { turn, isLast: true },
      global: {
        stubs: { AgentIcon: true },
      },
    })

    // While streaming: Process Rail is expanded showing live stage narrations & tool rows
    expect(wrapper.find('.process-rail').exists()).toBe(true)
    expect(wrapper.find('.rail-body').exists()).toBe(true)
    expect(wrapper.find('.rail-body').text()).toContain('先看配置文件。')
    expect(wrapper.find('.rail-body').text()).toContain('read_file config.go')
    expect(wrapper.find('.streaming-placeholder').exists()).toBe(false)

    // Final deliverable arrives and turn completes
    turn.tools![1].status = 'completed'
    turn.blocks!.push({ kind: 'text', text: '### 排查完成\n根因已修复。' })
    turn.content += '\n\n### 排查完成\n根因已修复。'
    turn.status = 'done'
    await nextTick()

    // Rail auto-collapses into a single summary capsule while deliverable stays crisp & visible
    expect(wrapper.find('.rail-body').exists()).toBe(false)
    expect(wrapper.find('.rail-bar').text()).toContain('执行过程')
    expect(wrapper.find('.rail-bar').text()).toContain('2 个阶段')
    expect(wrapper.find('.rail-bar').text()).toContain('2 次工具调用')
    expect(wrapper.find('.assistant-card').text()).toContain('排查完成')
    expect(wrapper.find('.assistant-card').text()).toContain('根因已修复。')

    // Copy action copies only the clean deliverable (without intermediate narration chatter)
    await wrapper.find('.turn-actions .act-btn').trigger('click')
    expect(writeText).toHaveBeenCalledWith('### 排查完成\n根因已修复。')

    // Clicking the summary pill expands the full timeline on demand
    await wrapper.find('.rail-bar').trigger('click')
    expect(wrapper.find('.rail-body').exists()).toBe(true)
    expect(wrapper.find('.rail-body').text()).toContain('再检查日志。')
  })

  it('keeps AskQuestionCard interactive for retry when sendMessage fails and locks only after success', async () => {
    const studio = useStudioStore()
    const sendSpy = vi
      .spyOn(studio, 'sendMessage')
      .mockRejectedValueOnce(new Error('network down'))
      .mockResolvedValueOnce(undefined)

    const singleTurn = reactive<TurnView>({
      id: 'turn-ask-single',
      threadId: 'th-1',
      role: 'assistant',
      actorId: 'claude',
      actorName: 'Claude',
      status: 'done',
      content: '',
      askCards: [
        {
          header: 'Deploy',
          multiSelect: false,
          question: 'Choose target?',
          options: [{ label: 'Staging' }, { label: 'Production' }],
        },
      ],
      createdAt: '2026-12-12T10:00:00Z',
    })

    const wrapper = mount(EventTurn, {
      props: { turn: singleTurn, isLast: true },
      global: { stubs: { AgentIcon: true } },
    })

    expect(wrapper.get('.streaming-tag').text()).toBe('等待回复')
    const optBtn = () => wrapper.findAll('.ask-opt')[0]
    await optBtn().trigger('click')
    await vi.waitFor(() => expect(sendSpy).toHaveBeenCalledTimes(1))
    await nextTick()

    // Failed send must NOT lock the card as submitted; user can retry immediately.
    expect(wrapper.find('.ask-status-bar').exists()).toBe(false)
    expect((optBtn().element as HTMLButtonElement).disabled).toBe(false)

    // Retry succeeds and locks the card as submitted.
    await optBtn().trigger('click')
    await vi.waitFor(() => expect(sendSpy).toHaveBeenCalledTimes(2))
    await nextTick()

    expect(wrapper.find('.ask-status-bar').text()).toContain('已提交选择')
    expect((optBtn().element as HTMLButtonElement).disabled).toBe(true)
  })

  it('preserves multi-select AskQuestionCard selections on failed submit and succeeds on retry', async () => {
    const studio = useStudioStore()
    const sendSpy = vi
      .spyOn(studio, 'sendMessage')
      .mockRejectedValueOnce(new Error('timeout'))
      .mockResolvedValueOnce(undefined)

    const multiTurn = reactive<TurnView>({
      id: 'turn-ask-multi',
      threadId: 'th-1',
      role: 'assistant',
      actorId: 'claude',
      actorName: 'Claude',
      status: 'done',
      content: '',
      askCards: [
        {
          header: 'Checks',
          multiSelect: true,
          question: 'Select checks to run',
          options: [{ label: 'Lint' }, { label: 'Unit tests' }],
        },
      ],
      createdAt: '2026-12-12T10:00:00Z',
    })

    const wrapper = mount(EventTurn, {
      props: { turn: multiTurn, isLast: true },
      global: { stubs: { AgentIcon: true } },
    })

    await wrapper.findAll('.ask-opt')[0].trigger('click')
    await wrapper.findAll('.ask-opt')[1].trigger('click')
    await wrapper.find('.ask-submit-btn').trigger('click')
    await vi.waitFor(() => expect(sendSpy).toHaveBeenCalledTimes(1))
    await nextTick()

    expect(wrapper.find('.ask-status-bar').exists()).toBe(false)
    expect(wrapper.find('.ask-submit-btn').exists()).toBe(true)
    expect((wrapper.find('.ask-submit-btn').element as HTMLButtonElement).disabled).toBe(false)

    await wrapper.find('.ask-submit-btn').trigger('click')
    await vi.waitFor(() => expect(sendSpy).toHaveBeenCalledTimes(2))
    await nextTick()

    expect(wrapper.find('.ask-status-bar').text()).toContain('已提交选择')
  })

  it('renders LaTeX formulas lazily across assistant deliverables, process rail narrations, thoughts, and user bubbles', async () => {
    const assistantTurn = reactive<TurnView>({
      id: 'turn-math',
      threadId: 'th-1',
      role: 'assistant',
      actorId: 'codex',
      actorName: 'Codex',
      status: 'streaming',
      thinking: '先检查 \\(\\nabla \\cdot \\mathbf{E} = \\frac{\\rho}{\\varepsilon_0}\\)',
      hasThinking: true,
      content: '中间步骤：\\(a^2 + b^2 = c^2\\)\n\n最终公式：\n\\[\nE = mc^2\n\\]',
      tools: [{ toolCallId: 'tc-math', title: 'calc', kind: 'exec', status: 'completed' }],
      blocks: [
        { kind: 'thought', text: '先检查 \\(\\nabla \\cdot \\mathbf{E} = \\frac{\\rho}{\\varepsilon_0}\\)' },
        { kind: 'text', text: '中间步骤：\\(a^2 + b^2 = c^2\\)' },
        { kind: 'tool_group', toolCallIds: ['tc-math'] },
        { kind: 'text', text: '最终公式：\n\\[\nE = mc^2\n\\]' },
      ],
      createdAt: '2026-12-13T10:00:00Z',
    })

    const wrapper = mount(EventTurn, {
      props: { turn: assistantTurn, isLast: true },
      global: { stubs: { AgentIcon: true } },
    })

    // Lazy KaTeX resolves asynchronously and re-renders both deliverable and memoized rail narration.
    await vi.waitFor(() => {
      expect(wrapper.find('.prose .katex-display').exists()).toBe(true)
      expect(wrapper.find('.step-narration .katex').exists()).toBe(true)
    })

    // Expand thought block inside rail and verify formula renders there too.
    await wrapper.find('.step-thought-head').trigger('click')
    await nextTick()
    expect(wrapper.find('.step-thought-body .katex').exists()).toBe(true)
    wrapper.unmount()

    // User bubble also renders math safely without executing raw HTML.
    const userWrapper = mount(EventTurn, {
      props: {
        turn: {
          id: 'turn-user-math',
          threadId: 'th-1',
          role: 'user',
          actorId: 'user',
          status: 'done',
          content: '请推导 $E=mc^2$ <img src=x onerror=alert(1)>',
          createdAt: '2026-12-13T10:00:01Z',
        },
      },
      global: { stubs: { AgentIcon: true } },
    })
    await vi.waitFor(() => expect(userWrapper.find('.user-bubble .katex').exists()).toBe(true))
    expect(userWrapper.find('.user-bubble img').exists()).toBe(false)
    userWrapper.unmount()
  })

  it('renders left-aligned peer user bubble with sender avatar & name in shared threads and hides write actions in view mode', async () => {
    const { useAuthStore } = await import('@/stores/auth')
    const auth = useAuthStore()
    auth.user = {
      id: 2,
      username: 'bob',
      displayName: 'Bob',
      role: 'user',
      disabled: false,
      workspaceRoot: '/home/bob',
      skillsRoot: '/home/bob/.skills',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 0,
    }
    const studio = useStudioStore()
    studio.sharedState.threads = [
      {
        id: 'th-shared-ro',
        workspaceId: 'ws-1',
        title: '旅行',
        kind: 'direct',
        agentId: 'codex',
        model: '',
        thinkingEffort: '',
        autoApprove: false,
        pinned: false,
        archived: false,
        running: false,
        queue: [],
        createdAt: '',
        updatedAt: '',
        ownerUserId: 1,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'view',
        shareSource: 'thread',
        isShared: true,
      },
    ] as any
    studio.activeThreadId = 'th-shared-ro'

    const peerWrapper = mount(EventTurn, {
      props: {
        turn: {
          id: 'u-peer',
          threadId: 'th-shared-ro',
          role: 'user',
          actorId: 'alice',
          senderUserId: 1,
          senderUsername: 'alice',
          senderName: 'Alice',
          humanOnly: true,
          status: 'done',
          content: '周末去爬山吗？',
          createdAt: '',
        },
        isLast: true,
      },
    })
    try {
      expect(peerWrapper.get('article').classes()).toContain('is-peer')
      expect(peerWrapper.find('.peer-sender-name').text()).toBe('Alice')
      expect(peerWrapper.find('.member-avatar').exists()).toBe(true)
      expect(peerWrapper.find('button[title="编辑消息"]').exists()).toBe(false)
      expect(peerWrapper.find('button[title="删除上一条对话"]').exists()).toBe(false)
      expect(peerWrapper.find('button[title="复制"]').exists()).toBe(true)
    } finally {
      peerWrapper.unmount()
    }

    // Pre-share owner user message (senderUserId/senderName absent) still attributes to owner on recipient view
    const preShareOwnerWrapper = mount(EventTurn, {
      props: {
        turn: {
          id: 'u-preshare',
          threadId: 'th-shared-ro',
          role: 'user',
          actorId: 'user',
          status: 'done',
          content: '共享之前写的消息',
          createdAt: '',
        },
        isLast: false,
      },
    })
    try {
      expect(preShareOwnerWrapper.get('article').classes()).toContain('is-peer')
      expect(preShareOwnerWrapper.find('.peer-sender-name').text()).toBe('Alice')
      expect(preShareOwnerWrapper.find('.member-avatar').exists()).toBe(true)
    } finally {
      preShareOwnerWrapper.unmount()
    }
  })

  it('prefixes AskQuestionCard replies with @actorId in shared collaborative brainstorming threads', async () => {
    const { useAuthStore } = await import('@/stores/auth')
    const auth = useAuthStore()
    auth.user = {
      id: 2,
      username: 'bob',
      displayName: 'Bob',
      role: 'user',
      disabled: false,
      workspaceRoot: '/home/bob',
      skillsRoot: '/home/bob/.skills',
      allowedAgents: ['codex'],
      quotaLimit2h: 0,
      quotaLimitDay: 0,
    }
    const studio = useStudioStore()
    studio.agents = [{ id: 'codex', name: 'Codex', backend: 'codex', enabled: true }]
    studio.sharedState.threads = [
      {
        id: 'th-shared-collab',
        workspaceId: 'ws-1',
        title: '头脑风暴',
        kind: 'direct',
        agentId: 'codex',
        model: '',
        thinkingEffort: '',
        autoApprove: false,
        pinned: false,
        archived: false,
        running: false,
        queue: [],
        createdAt: '',
        updatedAt: '',
        ownerUserId: 1,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'collaborate',
        shareSource: 'workspace',
        isShared: true,
      },
    ] as any
    studio.activeThreadId = 'th-shared-collab'
    const sendSpy = vi.spyOn(studio, 'sendMessage').mockResolvedValue()

    const wrapper = mount(EventTurn, {
      props: {
        turn: {
          id: 'a-ask',
          threadId: 'th-shared-collab',
          role: 'assistant',
          actorId: 'codex',
          status: 'done',
          content: '',
          tools: [
            {
              toolCallId: 'ask-1',
              title: 'AskUserQuestion',
              kind: 'ask_user_question',
              status: 'completed',
              rawInput: {
                questions: [
                  {
                    question: '选哪个方案？',
                    header: '方案',
                    options: [{ label: '方案 A', description: '最快' }],
                  },
                ],
              },
            },
          ],
          createdAt: '',
        },
        isLast: true,
      },
      global: { stubs: { AgentIcon: true } },
    })
    try {
      const optBtn = wrapper.findAll('.ask-opt')[0]
      expect(optBtn).toBeTruthy()
      await optBtn.trigger('click')
      await vi.waitFor(() => expect(sendSpy).toHaveBeenCalledTimes(1))
      expect(sendSpy.mock.calls[0][0]).toMatch(/^@codex /)
    } finally {
      wrapper.unmount()
    }
  })

  it('renders uploaded image thumbnails and file chips in sent user bubbles instead of raw upload boilerplate text', async () => {
    const studio = useStudioStore()
    studio.projected.workspaces = [{ id: 'ws-1', name: 'Demo', path: '/tmp/demo', createdAt: '' }]
    studio.activeWorkspaceId = 'ws-1'
    const openFileSpy = vi.spyOn(studio, 'openFile').mockImplementation(() => {})

    const wrapper = mount(EventTurn, {
      props: {
        turn: {
          id: 'u-upload-1',
          threadId: 'th-1',
          role: 'user',
          actorId: 'user',
          status: 'done',
          content: '[已上传文件]\n- `uploads/img-a1b2c3d4.png`\n- `uploads/spec.pdf`\n\n请看这张截图和文档',
          createdAt: '',
        },
      },
    })
    try {
      const thumbCard = wrapper.get('.user-thumb-card')
      expect(thumbCard.classes()).toContain('is-single')
      const img = thumbCard.get('img.user-thumb-img')
      expect(img.attributes('src')).toBe('/api/query/file/raw?workspaceId=ws-1&path=uploads%2Fimg-a1b2c3d4.png')
      expect(thumbCard.get('.user-thumb-name').text()).toBe('img-a1b2c3d4.png')

      const fileChip = wrapper.get('.user-file-chip')
      expect(fileChip.text()).toContain('spec.pdf')
      expect(wrapper.get('.user-body').text()).toBe('请看这张截图和文档')
      expect(wrapper.get('.user-bubble').text()).not.toContain('[已上传文件]')

      await thumbCard.trigger('click')
      expect(openFileSpy).toHaveBeenCalledWith('uploads/img-a1b2c3d4.png')
      await fileChip.trigger('click')
      expect(openFileSpy).toHaveBeenCalledWith('uploads/spec.pdf')

      // Broken image gracefully degrades into clickable file chip
      await img.trigger('error')
      await nextTick()
      expect(wrapper.find('.user-thumb-card').exists()).toBe(false)
      expect(wrapper.findAll('.user-file-chip')).toHaveLength(2)
    } finally {
      wrapper.unmount()
    }

    // Upload-only image message renders cleanly without boilerplate text
    const imageOnly = mount(EventTurn, {
      props: {
        turn: {
          id: 'u-upload-2',
          threadId: 'th-1',
          role: 'user',
          actorId: 'user',
          status: 'done',
          content: '请查看我刚上传的文件：\n- `uploads/img-deadbeef.webp`\n- `uploads/img-12345678.jpg`',
          createdAt: '',
        },
      },
    })
    try {
      const thumbs = imageOnly.findAll('.user-thumb-card')
      expect(thumbs).toHaveLength(2)
      expect(thumbs[0].classes()).not.toContain('is-single')
      expect(imageOnly.find('.user-body').exists()).toBe(false)
    } finally {
      imageOnly.unmount()
    }
  })
})
