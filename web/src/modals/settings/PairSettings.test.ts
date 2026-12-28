// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import PairSettings from './PairSettings.vue'

const apiPostMock = vi.fn()
vi.mock('@/kernel/protocol', () => ({
  apiPost: (...args: any[]) => apiPostMock(...args),
}))

it('issues one-time codes, lists devices and revokes a selected node', async () => {
  apiPostMock
    .mockResolvedValueOnce({ pair: null, nodes: [] })
    .mockResolvedValueOnce({
      pair: { code: 'ABCDEFGHJKLM', expiresAt: '2026-12-28T12:00:00Z' },
      nodes: [{ id: 'node-1', name: '救援电脑', hostname: 'host-1', os: 'linux', arch: 'amd64', username: 'ops', online: true, confirm: true }],
    })
    .mockResolvedValueOnce({ pair: null, nodes: [] })
  const page = mount(PairSettings)
  try {
    await flushPromises()
    expect(apiPostMock).toHaveBeenCalledWith('/api/remote/manage', { action: 'status', nodeId: undefined })
    await page.get('.generate-button').trigger('click')
    await flushPromises()
    expect(apiPostMock).toHaveBeenCalledWith('/api/remote/manage', { action: 'issue', nodeId: undefined })
    expect(page.get('.pair-code').text()).toBe('ABCDEFGHJKLM')
    expect(page.text()).toContain('救援电脑')
    expect(page.text()).toContain('在线 · 本机逐项确认')
    await page.get('.revoke-button').trigger('click')
    await flushPromises()
    expect(apiPostMock).toHaveBeenCalledWith('/api/remote/manage', { action: 'revoke', nodeId: 'node-1' })
    expect(page.find('.node-row').exists()).toBe(false)
  } finally {
    page.unmount()
  }
})
