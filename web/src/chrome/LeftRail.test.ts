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
})
