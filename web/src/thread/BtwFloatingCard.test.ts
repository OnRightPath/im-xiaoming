// @vitest-environment jsdom
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from '@/stores/auth'
import { useBtwStore } from '@/stores/btwStore'
import { useStudioStore } from '@/stores/studio'
import BtwFloatingCard from './BtwFloatingCard.vue'

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({}),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: vi.fn().mockResolvedValue({}),
  SeqEventStream: vi.fn(),
}))

describe('BtwFloatingCard', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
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
    studio.agents = [{ id: 'codex', name: 'Codex', backend: 'codex', enabled: true }]
  })

  it('renders private badge, supports minimize/restore, and submits questions', async () => {
    const btw = useBtwStore()
    const askSpy = vi.spyOn(btw, 'ask').mockResolvedValue()
    btw.open()

    const wrapper = mount(BtwFloatingCard)
    try {
      expect(wrapper.text()).toContain('仅自己可见 · 不写入对话')
      await wrapper.get('textarea').setValue('这个术语啥意思？')
      await wrapper.get('.btw-send-btn').trigger('click')
      expect(askSpy).toHaveBeenCalledTimes(1)

      await wrapper.get('button[aria-label="最小化"]').trigger('click')
      expect(wrapper.find('.btw-mini-pill').exists()).toBe(true)

      await wrapper.get('.btw-mini-pill').trigger('click')
      expect(wrapper.find('.btw-card').exists()).toBe(true)

      await wrapper.get('button[aria-label="关闭"]').trigger('click')
      expect(btw.isOpen).toBe(false)
    } finally {
      wrapper.unmount()
    }
  })

  it('pre-selects effectiveAgent in the agent <select> when multiple callable agents exist', async () => {
    const studio = useStudioStore()
    studio.agents = [
      { id: 'codex', name: 'Codex', backend: 'codex', enabled: true },
      { id: 'claude', name: 'Claude', backend: 'claude', enabled: true },
    ]
    const btw = useBtwStore()
    btw.selectedAgentId = ''
    btw.open()

    const wrapper = mount(BtwFloatingCard)
    try {
      const select = wrapper.get<HTMLSelectElement>('select.btw-agent-select')
      expect(select.element.value).toBe('codex')
      expect(select.element.selectedIndex).toBe(0)

      await select.setValue('claude')
      expect(btw.selectedAgentId).toBe('claude')
      expect(btw.effectiveAgent?.id).toBe('claude')
    } finally {
      wrapper.unmount()
    }
  })
})
