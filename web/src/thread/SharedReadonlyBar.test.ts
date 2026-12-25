// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import { useBtwStore } from '@/stores/btwStore'
import { useStudioStore } from '@/stores/studio'
import SharedReadonlyBar from './SharedReadonlyBar.vue'

const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({ seq: 1, turns: [] }),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: any[]) => dispatchCommandMock(...args),
  SeqEventStream: vi.fn(),
}))

describe('SharedReadonlyBar', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    dispatchCommandMock.mockReset()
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
    studio.projected.workspaces = [{ id: 'ws-default', name: '默认工作区', path: '/home/bob', createdAt: '' }]
    studio.sharedState.threads = [
      {
        id: 'th-shared-ro',
        workspaceId: 'ws-1',
        title: '旅游攻略',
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
  })

  it('displays sharer status, opens private /btw, and forks shared thread on CTA click', async () => {
    dispatchCommandMock.mockResolvedValueOnce({
      thread: {
        id: 'th-forked-mine',
        workspaceId: 'ws-default',
        title: '旅游攻略',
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
      },
      copiedTurns: 4,
      seq: 2,
    })

    const btw = useBtwStore()
    const studio = useStudioStore()
    const wrapper = mount(SharedReadonlyBar)
    try {
      expect(wrapper.text()).toContain('由 Alice 共享（仅查看）')

      await wrapper.get('.ro-btw-btn').trigger('click')
      expect(btw.isOpen).toBe(true)

      await wrapper.get('.ro-fork-btn').trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenCalledWith('share.thread.fork', {
        ownerUserId: 1,
        threadId: 'th-shared-ro',
      })
      expect(studio.activeThreadId).toBe('th-forked-mine')
    } finally {
      wrapper.unmount()
    }
  })
})
