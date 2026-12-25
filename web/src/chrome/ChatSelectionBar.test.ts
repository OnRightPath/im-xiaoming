// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import { sharedWsKey } from '@/stores/shareModule'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import ChatSelectionBar from './ChatSelectionBar.vue'

describe('ChatSelectionBar sharing guards', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.useFakeTimers()
  })

  it('omits foreign composite workspaceId when scheduling from a shared thread and hides quote in view mode', async () => {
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
    const stage = useStageStore()
    const openScheduleSpy = vi.spyOn(stage, 'openSchedule').mockImplementation(() => {})
    studio.sharedState.workspaces = [
      {
        id: 'ws-proj',
        key: sharedWsKey(1, 'ws-proj'),
        name: '家庭项目',
        path: '',
        createdAt: '',
        ownerUserId: 1,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'view',
        isShared: true,
        canShare: false,
      },
    ] as any
    studio.sharedState.threads = [
      {
        id: 'th-shared',
        workspaceId: 'ws-proj',
        title: '计划',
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
        shareSource: 'workspace',
        isShared: true,
      },
    ] as any
    studio.activeWorkspaceId = sharedWsKey(1, 'ws-proj')
    studio.activeThreadId = 'th-shared'
    studio.selectionDraft = {
      quote: '周末一起整理清单',
      fullText: '周末一起整理清单',
      turnId: 't1',
      artifactId: 'thread:th-shared',
      sourceLabel: '计划',
      sourceKind: 'thread',
      x: 300,
      y: 200,
    }

    const wrapper = mount(ChatSelectionBar, {
      attachTo: document.body,
      global: { stubs: { teleport: true } },
    })
    try {
      expect(wrapper.find('button[title="引用到对话框追问"]').exists()).toBe(false)
      vi.advanceTimersByTime(500)
      const scheduleBtn = wrapper.findAll('button.pop-btn').find((b) => b.text().includes('加入日程'))
      expect(scheduleBtn).toBeTruthy()
      await scheduleBtn!.trigger('click')
      expect(openScheduleSpy).toHaveBeenCalledWith(
        {
          text: '周末一起整理清单',
          source: { kind: 'thread', ref: 'th-shared', workspaceId: '' },
        },
        false,
      )
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })
})
