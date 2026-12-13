// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useStudioStore } from '@/stores/studio'
import CreateGroupModal from './CreateGroupModal.vue'

describe('CreateGroupModal V4 suspended crystal island dialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  function setupStudioWithAgents() {
    const studio = useStudioStore()
    studio.agents = [
      { id: 'antigravity', name: 'Antigravity', backend: 'antigravity', specialty: '全栈架构', enabled: true },
      { id: 'claude', name: 'Claude Code', backend: 'claude', specialty: '代码重构与审查', enabled: true },
      { id: 'codex', name: 'Codex', backend: 'codex', specialty: '实现与测试', enabled: true },
    ]
    const createThreadSpy = vi.spyOn(studio, 'createThread').mockResolvedValue('group-id')
    return { studio, createThreadSpy }
  }

  it('creates a free-parallel group with default top two members and emits close', async () => {
    const { createThreadSpy } = setupStudioWithAgents()
    const wrapper = mount(CreateGroupModal)

    expect(wrapper.findAll('.crystal-island')).toHaveLength(2)
    expect(wrapper.findAll('.member-card.picked')).toHaveLength(2)

    await wrapper.find('.grp-title-input').setValue('  核心架构评审组  ')
    await wrapper.find('.grp-submit-btn').trigger('click')
    await flushPromises()

    expect(createThreadSpy).toHaveBeenCalledWith({
      kind: 'group',
      title: '核心架构评审组',
      groupMode: 'free',
      groupHostId: 'antigravity',
      groupMembers: ['antigravity', 'claude'],
    })
    expect(wrapper.emitted('close')).toHaveLength(1)
  })

  it('keeps title and members for retry when creation returns no thread', async () => {
    const { createThreadSpy } = setupStudioWithAgents()
    createThreadSpy.mockResolvedValueOnce('')
    const wrapper = mount(CreateGroupModal)
    await wrapper.get('.grp-title-input').setValue('keep this')
    await wrapper.get('.grp-submit-btn').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.findAll('.member-card.picked')).toHaveLength(2)
    await wrapper.get('.grp-submit-btn').trigger('click')
    await flushPromises()
    expect(createThreadSpy).toHaveBeenLastCalledWith(expect.objectContaining({ title: 'keep this' }))
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('switches to host mode, promotes another member as host, and submits host first', async () => {
    const { createThreadSpy } = setupStudioWithAgents()
    const wrapper = mount(CreateGroupModal)

    const radios = wrapper.findAll('[role="radio"]')
    expect(radios).toHaveLength(2)
    await radios[1].trigger('click')
    expect(radios[1].attributes('aria-checked')).toBe('true')

    // Promote second picked member (Claude Code) to host
    const promoteBtn = wrapper.find('.host-promote-btn')
    expect(promoteBtn.exists()).toBe(true)
    await promoteBtn.trigger('click')

    // Also add third member (Codex)
    await wrapper.findAll('.member-card')[2].trigger('click')
    await wrapper.find('.grp-submit-btn').trigger('click')
    await flushPromises()

    expect(createThreadSpy).toHaveBeenCalledWith({
      kind: 'group',
      title: '架构评审与实现协作组',
      groupMode: 'host',
      groupHostId: 'claude',
      groupMembers: ['claude', 'antigravity', 'codex'],
    })
  })

  it('disables submit when all members are deselected and supports select-all toggle', async () => {
    setupStudioWithAgents()
    const wrapper = mount(CreateGroupModal)

    const cards = wrapper.findAll('.member-card')
    await cards[0].trigger('click')
    await cards[1].trigger('click')
    expect(wrapper.find('.grp-submit-btn').attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('请至少选择 1 位智能体成员')

    await wrapper.find('.grp-link-btn').trigger('click')
    expect(wrapper.findAll('.member-card.picked')).toHaveLength(3)
    expect(wrapper.find('.grp-submit-btn').attributes('disabled')).toBeUndefined()
  })
})
