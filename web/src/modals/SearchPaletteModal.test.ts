// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { mount, flushPromises } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import SearchPaletteModal from './SearchPaletteModal.vue'
import { apiPost } from '@/kernel/protocol'
import { registerCommand } from '@/shortcuts/registry'

vi.mock('@/kernel/protocol', () => ({ apiPost: vi.fn() }))
vi.mock('@/stores/studio', () => ({
  useStudioStore() {
    const threads = [{ id: 'one', title: '服务器配置' }]
    return {
      allActiveThreads: threads, projected: { threads }, activeWorkspaces: [],
      archivedWorkspaces: [], isThreadUnreviewed: () => false, agents: [],
    }
  },
}))

it('keeps keyword results when an explicit semantic search fails', async () => {
  setActivePinia(createPinia())
  vi.useFakeTimers()
  const wrapper = mount(SearchPaletteModal, { attachTo: document.body })
  try {
    vi.mocked(apiPost).mockResolvedValueOnce({
      available: true, hits: [{ threadId: 'one', turnId: 'm', snippet: '配置 Docker' }],
    }).mockRejectedValueOnce(new Error())
    await wrapper.get('input').setValue('Docker')
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    expect(apiPost).toHaveBeenCalledTimes(1)
    expect(apiPost).toHaveBeenCalledWith('/api/query/search', { q: 'Docker', threads: ['one'], semantic: false }, expect.anything())
    expect(wrapper.get('.res-row').text()).toContain('配置 Docker')
    await wrapper.get('.search-status button').trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledTimes(2)
    expect(wrapper.get('.res-row').text()).toContain('配置 Docker')
  } finally {
    wrapper.unmount()
    vi.useRealTimers()
  }
})

it('filters registered commands with > and runs the active command without searching', async () => {
  setActivePinia(createPinia())
  vi.mocked(apiPost).mockClear()
  const run = vi.fn()
  const unregister = registerCommand('settings.shortcuts', run)
  const wrapper = mount(SearchPaletteModal, { attachTo: document.body })
  try {
    const input = wrapper.get('input')
    await input.setValue('>快捷键')
    expect(wrapper.findAll('.res-row')).toHaveLength(1)
    expect(wrapper.get('.res-row').text()).toContain('快捷键设置')
    expect(apiPost).not.toHaveBeenCalled()

    await input.trigger('keydown', { key: 'Enter' })
    expect(run).toHaveBeenCalledOnce()
    expect(wrapper.emitted('close')).toHaveLength(1)
  } finally {
    wrapper.unmount()
    unregister()
  }
})
