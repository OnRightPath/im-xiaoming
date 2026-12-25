// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import LeftRail from './LeftRail.vue'

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({}),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: vi.fn().mockResolvedValue({}),
  SeqEventStream: vi.fn(),
}))

describe('LeftRail personal tools', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('hosts learning and agenda buttons directly below the rail head without scratchpad', async () => {
    const studio = useStudioStore()
    const stage = useStageStore()
    studio.projected.workspaces = [
      { id: 'ws-1', name: '项目A', path: '/tmp/a', createdAt: '' },
    ]
    studio.activeWorkspaceId = 'ws-1'
    studio.isMobile = true
    studio.railOpen = true

    const wrapper = mount(LeftRail)
    try {
      const tools = wrapper.get('.personal-tools')
      const buttons = tools.findAll('button')
      expect(buttons.map(b => b.text())).toEqual(['学习', '日程'])

      await tools.get('button[title="日程"]').trigger('click')
      expect(stage.activeSpoke).toBe('schedule')
      expect(studio.railOpen).toBe(false)

      studio.railOpen = true
      await tools.get('button[title="学习"]').trigger('click')
      expect(stage.practiceSeed?.workspaceId).toBe('ws-1')
      expect(studio.railOpen).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('shows Shared With Me projects in ws-menu, guards ws-default share button, and badges shared threads', async () => {
    const studio = useStudioStore()
    studio.projected.workspaces = [
      { id: 'ws-default', name: '默认工作区', path: '/home/bob', createdAt: '' },
      { id: 'ws-own', name: '我的项目', path: '/home/bob/p1', createdAt: '' },
    ]
    studio.ownShares.workspaces['ws-own'] = { isShared: false, canShare: true, sharedWith: [] }
    studio.sharedState.workspaces = [
      {
        id: 'ws-family',
        key: 'shared:1:ws-family',
        name: '家庭旅行',
        path: '',
        createdAt: '',
        ownerUserId: 1,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'collaborate',
        isShared: true,
        canShare: false,
      },
    ] as any
    studio.sharedState.threads = [
      {
        id: 'th-shared-1',
        workspaceId: 'ws-family',
        workspaceName: '家庭旅行',
        title: '行程讨论',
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
        updatedAt: '2026-01-02T00:00:00Z',
        ownerUserId: 1,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'collaborate',
        shareSource: 'workspace',
        isShared: true,
      },
    ] as any
    studio.isMobile = false
    studio.railOpen = true

    const wrapper = mount(LeftRail)
    try {
      // Shared thread in "All" list shows sharer avatar & hides owner Pin/Archive
      const row = wrapper.get('.session-row')
      expect(row.text()).toContain('行程讨论')
      expect(row.text()).toContain('Alice · 家庭旅行')
      expect(row.find('.member-avatar').exists()).toBe(true)
      expect(row.find('.thread-ops').exists()).toBe(false)

      // Open project filter popover -> check "与我共享" section & share triggers
      await wrapper.get('.ws-trigger').trigger('click')
      const menu = wrapper.get('.ws-menu')
      expect(menu.text()).toContain('与我共享')
      expect(menu.text()).toContain('家庭旅行')
      const defaultShareBtn = menu.get('button[aria-label="共享项目 默认工作区"]')
      expect(defaultShareBtn.attributes('disabled')).toBeDefined()
      const ownShareBtn = menu.get('button[aria-label="共享项目 我的项目"]')
      expect(ownShareBtn.attributes('disabled')).toBeUndefined()
    } finally {
      wrapper.unmount()
    }
  })

  it('shows pending contact dot on user trigger and opens ContactsModal from user menu', async () => {
    const studio = useStudioStore()
    studio.isMobile = true
    studio.railOpen = true

    const wrapper = mount(LeftRail)
    try {
      expect(wrapper.find('.user-pending-dot').exists()).toBe(false)

      studio.incomingContactRequests = [
        { userId: 2, username: 'bob', displayName: 'Bob', note: 'hi', createdAt: '' },
      ]
      await wrapper.vm.$nextTick()
      expect(wrapper.find('.user-pending-dot').exists()).toBe(true)

      await wrapper.get('.user-trigger').trigger('click')
      const contactsBtn = wrapper.get('.user-contacts-item')
      expect(contactsBtn.text()).toContain('联系人')
      expect(wrapper.get('.user-contacts-badge').text()).toBe('1')

      await contactsBtn.trigger('click')
      expect(studio.contactsModalOpen).toBe(true)
      expect(studio.railOpen).toBe(false)
      expect(wrapper.find('.user-menu').exists()).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })
})
