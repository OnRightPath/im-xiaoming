// @vitest-environment jsdom
import { shallowMount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import { sharedWsKey } from '@/stores/shareModule'
import { useStudioStore } from '@/stores/studio'
import FocusThread from './FocusThread.vue'

describe('FocusThread sharing & brainstorming starters', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('prefixes prompt starters with a callable non-isolated @agent on shared workspaces and hides workspace file starter on thread-only shares', async () => {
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
    studio.agents = [
      { id: 'isolated-box', name: 'Isolated', backend: 'isolated', enabled: true },
      { id: 'codex', name: 'Codex', backend: 'codex', enabled: true },
    ]
    studio.sharedState.workspaces = [
      {
        id: 'ws-shared',
        key: sharedWsKey(1, 'ws-shared'),
        name: '共享项目',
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
        id: 'th-shared-empty',
        workspaceId: 'ws-shared',
        title: '空白协作',
        kind: 'direct',
        agentId: 'isolated-box',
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
      {
        id: 'th-only-empty',
        workspaceId: 'ws-private',
        workspaceName: '未共享目录',
        title: '仅对话共享',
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
        shareSource: 'thread',
        isShared: true,
      },
    ] as any

    const sendSpy = vi.spyOn(studio, 'sendMessage').mockResolvedValue()
    studio.activeWorkspaceId = sharedWsKey(1, 'ws-shared')
    studio.activeThreadId = 'th-shared-empty'

    const wrapper = shallowMount(FocusThread, {
      global: {
        stubs: {
          ComposerBar: true,
          SharedReadonlyBar: true,
          ShareSummaryCard: true,
          ThreadScrollControls: true,
          ThreadGuide: true,
        },
      },
    })
    try {
      const archBtn = wrapper.findAll('button.starter-chip').find((b) => b.text().includes('梳理项目架构'))
      expect(archBtn).toBeTruthy()
      await archBtn!.trigger('click')
      expect(sendSpy).toHaveBeenCalledTimes(1)
      // Must skip isolated-box and prepend callable @codex
      expect(sendSpy.mock.calls[0][0]).toMatch(/^@codex /)
      expect(wrapper.findAll('button.starter-chip').some((b) => b.text().includes('浏览工作区文件'))).toBe(true)

      // Switch to thread-only share: workspace file starter must be hidden
      studio.activeThreadId = 'th-only-empty'
      await wrapper.vm.$nextTick()
      expect(wrapper.findAll('button.starter-chip').some((b) => b.text().includes('浏览工作区文件'))).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })
})
