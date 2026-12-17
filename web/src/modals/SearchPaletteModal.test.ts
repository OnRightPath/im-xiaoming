// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { mount, flushPromises } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import SearchPaletteModal from './SearchPaletteModal.vue'
import { apiPost } from '@/kernel/protocol'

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
  const wrapper = mount(SearchPaletteModal)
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
