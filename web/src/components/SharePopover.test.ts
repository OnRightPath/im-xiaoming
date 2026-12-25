// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import SharePopover from './SharePopover.vue'

const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({ members: [] }),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: any[]) => dispatchCommandMock(...args),
  SeqEventStream: vi.fn(),
}))

describe('SharePopover', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    dispatchCommandMock.mockReset()
    const auth = useAuthStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      workspaceRoot: '/home/alice',
      skillsRoot: '/home/alice/.skills',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 0,
    }
    const studio = useStudioStore()
    studio.familyMembers = [
      { id: 1, username: 'alice', displayName: 'Alice', role: 'admin' },
      { id: 2, username: 'bob', displayName: 'Bob', role: 'user' },
    ]
  })

  it('toggles thread share with default-off includeWorkspace and upgrades to collaborate', async () => {
    dispatchCommandMock
      .mockResolvedValueOnce({
        ok: true,
        sharedWith: [{ userId: 2, username: 'bob', displayName: 'Bob', permission: 'view' }],
        summary: { status: 'generating', summary: '', highlights: [] },
        workspaceShared: false,
      })
      .mockResolvedValueOnce({
        ok: true,
        sharedWith: [{ userId: 2, username: 'bob', displayName: 'Bob', permission: 'collaborate' }],
        workspaceShared: false,
      })

    const wrapper = mount(SharePopover, {
      props: {
        targetType: 'thread',
        targetId: 'th-1',
        title: '周末计划',
        inline: true,
        canShareWorkspace: true,
        workspaceName: '家庭项目',
      },
    })
    try {
      const checkbox = wrapper.get('input[type="checkbox"]')
      expect((checkbox.element as HTMLInputElement).checked).toBe(false)

      await wrapper.get('[role="switch"]').trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenCalledWith('share.thread.upsert', {
        threadId: 'th-1',
        targetUserId: 2,
        permission: 'view',
        includeWorkspace: false,
      })

      const collabBtn = wrapper.findAll('.sp-seg-btn').find((b) => b.text() === '可协作')!
      await collabBtn.trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenLastCalledWith('share.thread.upsert', {
        threadId: 'th-1',
        targetUserId: 2,
        permission: 'collaborate',
        includeWorkspace: false,
      })
    } finally {
      wrapper.unmount()
    }
  })

  it('defaults includeExistingThreads off for workspace shares and respects opt-in', async () => {
    dispatchCommandMock.mockResolvedValueOnce({
      ok: true,
      sharedWith: [{ userId: 2, username: 'bob', displayName: 'Bob', permission: 'view' }],
      summary: { status: 'generating', summary: '', highlights: [] },
    })

    const wrapper = mount(SharePopover, {
      props: {
        targetType: 'workspace',
        targetId: 'ws-1',
        title: '家庭相册',
        inline: true,
      },
    })
    try {
      const optIn = wrapper.get('input[type="checkbox"]')
      expect((optIn.element as HTMLInputElement).checked).toBe(false)
      await optIn.setValue(true)

      await wrapper.get('[role="switch"]').trigger('click')
      await flushPromises()
      expect(dispatchCommandMock).toHaveBeenCalledWith('share.workspace.upsert', {
        workspaceId: 'ws-1',
        targetUserId: 2,
        permission: 'view',
        includeExistingThreads: true,
      })
    } finally {
      wrapper.unmount()
    }
  })

  it('shows read-only participant view with fork CTA for view-only recipients', async () => {
    const wrapper = mount(SharePopover, {
      props: {
        targetType: 'thread',
        targetId: 'th-9',
        title: '食谱',
        inline: true,
        readonly: true,
        ownerName: 'Alice',
        ownerUserId: 1,
        myPermission: 'view',
      },
    })
    try {
      expect(wrapper.text()).toContain('由 Alice 共享')
      expect(wrapper.text()).toContain('仅查看')
      await wrapper.get('.sp-fork-btn').trigger('click')
      expect(wrapper.emitted('fork')).toBeTruthy()
    } finally {
      wrapper.unmount()
    }
  })
})
