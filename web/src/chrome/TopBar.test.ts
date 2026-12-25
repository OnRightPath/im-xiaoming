// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import TopBar from './TopBar.vue'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'

const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({}),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: any[]) => dispatchCommandMock(...args),
  SeqEventStream: vi.fn(),
}))

describe('TopBar conversation controls', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    dispatchCommandMock.mockReset()
    dispatchCommandMock.mockResolvedValue({})
  })

  function seedRunningThread() {
    const studio = useStudioStore()
    studio.projected.workspaces = [
      { id: 'ws-1', name: '临时', path: '/tmp', createdAt: '' },
    ]
    studio.activeWorkspaceId = 'ws-1'
    studio.projected.threads = [
      {
        id: 'th-1',
        workspaceId: 'ws-1',
        title: '研读前端代码',
        kind: 'direct',
        agentId: 'antigravity',
        model: '',
        thinkingEffort: '',
        autoApprove: false,
        pinned: false,
        archived: false,
        running: true,
        queue: [],
        updatedAt: '',
        createdAt: '',
      },
    ]
    studio.activeThreadId = 'th-1'
    studio.projected.turnsByThread['th-1'] = [
      {
        id: 'turn-1',
        threadId: 'th-1',
        role: 'assistant',
        actorId: 'antigravity',
        content: '',
        status: 'streaming',
        tools: [
          { toolCallId: 't1', title: 'Read TopBar.vue', kind: 'read', status: 'completed' },
          { toolCallId: 't2', title: 'cd /home/alice/projects && npm test', kind: 'execute', status: 'in_progress' },
        ],
        createdAt: '',
      },
    ]
    return studio
  }

  it.each([false, true])('keeps the same title and toolbar throughout a run (mobile: %s)', async (mobile) => {
    const studio = seedRunningThread()
    studio.isMobile = mobile
    const wrapper = mount(TopBar)
    try {
      const heading = wrapper.get(mobile ? '.mobile-thread-heading' : '.thread-heading')
      expect(heading.text()).toBe('研读前端代码')
      expect(studio.activeThreadPulse.progress).toBe('1/2')
      const runningText = wrapper.text()
      expect(runningText).not.toMatch(/运行中|1\/2|npm test/)
      expect(wrapper.find('[role="status"], .run-pill-stop').exists()).toBe(false)

      studio.projected.threads[0].running = false
      await flushPromises()
      expect(wrapper.text()).toBe(runningText)
      expect(heading.text()).toBe('研读前端代码')
    } finally {
      wrapper.unmount()
    }
  })

  it.each([false, true])('offers only open and stop icons when dialogue is collapsed (mobile: %s)', async (mobile) => {
    const studio = seedRunningThread()
    studio.isMobile = mobile
    const stage = useStageStore()
    stage.openCanvas('files')
    const wrapper = mount(TopBar)
    try {
      const actions = wrapper.get(mobile ? '.mobile-run-pill' : '.thread-run-pill')
      expect(actions.text()).toBe('')
      expect(actions.findAll('button')).toHaveLength(2)
      await actions.get('[aria-label="停止当前对话运行"]').trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenCalledWith('thread.cancel', { threadId: 'th-1' })
      expect(stage.companionOpen).toBe(false)

      await actions.get('[aria-label="展开对话"]').trigger('click')
      expect(stage.companionOpen).toBe(true)
      expect(wrapper.find('.mobile-run-pill, .thread-run-pill, [role="status"]').exists()).toBe(false)
      expect(wrapper.text()).not.toMatch(/运行中|1\/2|npm test/)
    } finally {
      wrapper.unmount()
    }
  })

  it('omits redundant agent badge from desktop top context island while preserving workspace and title', async () => {
    const studio = seedRunningThread()
    studio.agents = [
      { id: 'antigravity', name: 'Antigravity', backend: 'antigravity', enabled: true },
    ]
    studio.isMobile = false

    const wrapper = mount(TopBar)
    await flushPromises()

    const island = wrapper.find('.top-context-island')
    expect(island.exists()).toBe(true)
    expect(island.classes()).toContain('has-ws')
    expect(island.classes()).toContain('has-thread')
    expect(island.find('.agent-badge-pill').exists()).toBe(false)
    expect(island.text()).not.toContain('Antigravity')
    expect(island.find('.ws-rebind-name').text()).toBe('临时')
    expect(island.find('.title-sep').exists()).toBe(true)
    expect(island.find('.thread-heading').text()).toBe('研读前端代码')

    studio.activeThreadId = ''
    await flushPromises()
    expect(island.classes()).not.toContain('has-ws')
    expect(island.classes()).not.toContain('has-thread')
    expect(island.find('.ws-rebind-trigger').exists()).toBe(false)
    expect(island.find('.title-sep').exists()).toBe(false)
    expect(island.find('.thread-heading').text()).toBe('工作台')

    wrapper.unmount()
  })

  it('folds files, terminal, and server monitor into the desktop overflow orb while omitting personal tools', async () => {
    const studio = seedRunningThread()
    studio.isMobile = false
    const stage = useStageStore()
    const wrapper = mount(TopBar, {
      global: {
        stubs: {
          MonitorPopover: {
            template: '<div class="mon-pop-stub"><button class="open-detail" @click="$emit(\'open-detail\')" /></div>',
          },
        },
      },
    })
    try {
      expect(wrapper.find('.personal-tools').exists()).toBe(false)
      expect(wrapper.find('.lens-seg').exists()).toBe(false)
      expect(wrapper.find('.mon-trigger').exists()).toBe(false)
      expect(wrapper.find('.desktop-tools-menu').exists()).toBe(false)

      await wrapper.get('.tools-trigger').trigger('click')
      const menu = wrapper.get('.desktop-tools-menu')
      const items = menu.findAll('.desktop-tool-item')
      expect(items.map(i => i.find('.tool-item-label').text())).toEqual(['文件', '终端', '服务器监测'])

      await items[2].trigger('click')
      await flushPromises()
      expect(wrapper.find('.desktop-tools-menu').exists()).toBe(false)
      expect(wrapper.find('.mon-pop-stub').exists()).toBe(true)

      await wrapper.get('.tools-trigger').trigger('click')
      expect(wrapper.find('.mon-pop-stub').exists()).toBe(false)

      await wrapper.get('.tools-trigger').trigger('click')
      await wrapper.findAll('.desktop-tool-item')[1].trigger('click')
      expect(stage.activeSpoke).toBe('canvas')
      expect(stage.canvasLens).toBe('terminal')
      expect(wrapper.find('.desktop-tools-menu').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('omits personal tools from mobile more menu and shows rail badge dot when rail is collapsed with agenda updates', async () => {
    const studio = seedRunningThread()
    studio.railOpen = false
    studio.projected.agenda.items['ag-1'] = {
      id: 'ag-1',
      version: 1,
      title: '提醒',
      owner: 'assistant',
      position: 0,
      done: false,
      updatedAt: new Date().toISOString(),
      schedule: { slot: {}, timezone: 'Asia/Shanghai', every: 1 },
      actions: [],
    }
    studio.projected.agenda.runs['ag-1'] = [{
      id: 'run-1',
      itemId: 'ag-1',
      actionId: 'a1',
      name: '提醒',
      version: 1,
      revision: 1,
      trigger: 'scheduled',
      key: 'k1',
      attempt: 1,
      position: -1,
      startedAt: new Date().toISOString(),
      expiresAt: new Date().toISOString(),
      status: 'uncertain',
    } as any]

    studio.isMobile = false
    const desktop = mount(TopBar)
    try {
      const dot = desktop.find('.rail-badge-dot')
      expect(dot.exists()).toBe(true)
      expect(dot.classes()).toContain('warn')
      studio.railOpen = true
      await flushPromises()
      expect(desktop.find('.rail-badge-dot').exists()).toBe(false)
    } finally {
      desktop.unmount()
    }

    studio.isMobile = true
    studio.railOpen = false
    const mobile = mount(TopBar)
    try {
      expect(mobile.find('.rail-badge-dot').exists()).toBe(true)
      await mobile.get('.mobile-more-btn').trigger('click')
      expect(mobile.find('.mobile-more-menu .personal-tools').exists()).toBe(false)
    } finally {
      mobile.unmount()
    }
  })

  it('shows overlapping member avatars in desktop share pill, top share row on mobile, and hides terminal for view-only threads', async () => {
    const studio = seedRunningThread()
    studio.ownShares.threads['th-1'] = {
      isShared: true,
      sharedWith: [
        { userId: 2, username: 'bob', displayName: 'Bob', permission: 'view' },
        { userId: 3, username: 'carol', displayName: 'Carol', permission: 'collaborate' },
      ],
    }

    studio.isMobile = false
    const desktop = mount(TopBar)
    try {
      const sharePill = desktop.get('.top-share-pill')
      expect(sharePill.classes()).toContain('shared')
      expect(sharePill.findAll('.member-avatar')).toHaveLength(2)
    } finally {
      desktop.unmount()
    }

    // View-only shared thread on mobile: share row sits at top of action sheet, terminal tile hidden
    studio.sharedState.threads = [
      {
        id: 'th-shared-ro',
        workspaceId: 'ws-ext',
        workspaceName: '家庭账本',
        title: '只读会话',
        kind: 'direct',
        agentId: 'antigravity',
        model: '',
        thinkingEffort: '',
        autoApprove: false,
        pinned: false,
        archived: false,
        running: false,
        queue: [],
        updatedAt: '',
        createdAt: '',
        ownerUserId: 9,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'view',
        shareSource: 'thread',
        isShared: true,
      },
    ] as any
    studio.activeThreadId = 'th-shared-ro'
    studio.isMobile = true
    const mobile = mount(TopBar)
    try {
      await mobile.get('.mobile-more-btn').trigger('click')
      const menu = mobile.get('.mobile-more-menu')
      expect(menu.find('.mobile-share-row').text()).toContain('由 Alice 共享')
      expect(menu.text()).not.toContain('终端')
    } finally {
      mobile.unmount()
    }
  })
})
