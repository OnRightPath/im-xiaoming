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

  it('explains when a conversation cannot include its folder', () => {
    const wrapper = mount(SharePopover, {
      props: { targetType: 'thread', targetId: 'th-1', inline: true, canShareWorkspace: false },
    })
    try {
      expect(wrapper.get('.sp-opt-status').text()).toContain('仅共享对话')
      expect(wrapper.find('[aria-label="同时共享目录"]').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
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
      const includeWsSwitch = wrapper.get('[role="switch"][aria-label="同时共享目录"]')
      expect(includeWsSwitch.attributes('aria-checked')).toBe('false')

      await wrapper.get('[role="switch"][aria-label="共享给 Bob"]').trigger('click')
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
      const optIn = wrapper.get('[role="switch"][aria-label="含历史对话"]')
      expect(optIn.attributes('aria-checked')).toBe('false')
      await optIn.trigger('click')

      await wrapper.get('[role="switch"][aria-label="共享给 Bob"]').trigger('click')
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

  it('shows empty contacts CTA and pending requests pill that open ContactsModal', async () => {
    const studio = useStudioStore()
    studio.familyMembers = []
    studio.incomingContactRequests = [
      { userId: 2, username: 'bob', displayName: 'Bob', note: '', createdAt: '' },
      { userId: 3, username: 'carol', displayName: 'Carol', note: '', createdAt: '' },
    ]

    const wrapper = mount(SharePopover, {
      props: {
        targetType: 'thread',
        targetId: 'th-empty',
        title: '新对话',
        inline: true,
        canShareWorkspace: true,
        workspaceName: 'im-xiaoming',
      },
    })
    try {
      expect(wrapper.text()).toContain('暂无联系人')
      expect(wrapper.text()).toContain('2 条待处理')
      // Never show dangling workspace share toggle when no contacts exist
      expect(wrapper.find('.sp-opt-strip').exists()).toBe(false)
      expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)

      await wrapper.get('.sp-add-contact-btn').trigger('click')
      expect(wrapper.emitted('close')).toHaveLength(1)
      expect(studio.contactsModalOpen).toBe(true)
    } finally {
      wrapper.unmount()
    }
  })

  it('shows manage contacts footer with pending count badge when contacts exist', async () => {
    const studio = useStudioStore()
    studio.incomingContactRequests = [
      { userId: 3, username: 'carol', displayName: 'Carol', note: '', createdAt: '' },
    ]

    const wrapper = mount(SharePopover, {
      props: {
        targetType: 'thread',
        targetId: 'th-1',
        title: '周末计划',
        inline: true,
      },
    })
    try {
      const manageBtn = wrapper.get('.sp-manage-contacts-btn')
      expect(manageBtn.text()).toContain('联系人')
      expect(wrapper.get('.sp-manage-badge').text()).toBe('1')

      await manageBtn.trigger('click')
      expect(wrapper.emitted('close')).toHaveLength(1)
      expect(studio.contactsModalOpen).toBe(true)
    } finally {
      wrapper.unmount()
    }
  })
})
