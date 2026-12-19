// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { expect, it, vi } from 'vitest'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import WorkspaceShell from './WorkspaceShell.vue'

it('shows saved notes and the input as soon as the dialogue is hidden', async () => {
  setActivePinia(createPinia())
  const studio = useStudioStore()
  vi.spyOn(studio, 'boot').mockResolvedValue(undefined)
  studio.projected.scratches = [{
    id: 'note', content: '待整理', sourceKind: 'thread', sourceRef: 'old-thread',
    status: 'open', createdAt: '', updatedAt: '',
  }]
  const wrapper = mount(WorkspaceShell, {
    global: { stubs: { FocusThread: true, LeftRail: true, TopBar: true, AgendaNotice: true, ChatSelectionBar: true } },
  })
  try {
    useStageStore().openScratch(true)
    await nextTick()
    expect(wrapper.get('.dialogue-pane').isVisible()).toBe(false)
    expect(wrapper.get('.sc-card').text()).toContain('待整理')
    expect(wrapper.get('.sc-input').isVisible()).toBe(true)
  } finally {
    wrapper.unmount()
  }
})
