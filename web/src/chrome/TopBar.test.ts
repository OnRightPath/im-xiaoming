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
})
