// @vitest-environment jsdom
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setLocale } from '@/i18n'
import SettingsUsagePane from './SettingsUsagePane.vue'

const apiGetMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: any[]) => apiGetMock(...args),
}))

const totals = (costUsd: number, turns: number) => ({
  costUsd,
  inputTokens: 1000 * turns,
  outputTokens: 100 * turns,
  cachedReadTokens: 0,
  turns,
  unpricedTurns: 0,
  unknownTokenTurns: 0,
  durationMs: 1000,
  lastActiveAt: '2026-05-10T07:00:00Z',
})

const report = {
  range: '24h',
  since: '2026-05-09T08:00:00Z',
  until: '2026-05-10T08:00:00Z',
  generatedAt: '2026-05-10T08:00:00Z',
  totals: totals(3.5, 3),
  users: [
    {
      userId: 2,
      username: 'bob',
      displayName: 'Bob',
      role: 'user',
      disabled: false,
      quotaLimitDay: 5,
      totals: totals(3, 2),
      byAgent: [{ ...totals(3, 2), key: 'codex', name: 'Codex Shared' }],
      byModel: [{ ...totals(3, 2), key: 'gpt-5' }],
      daily: [],
    },
    {
      userId: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      quotaLimitDay: 0,
      totals: totals(0.5, 1),
      byAgent: [],
      byModel: [],
      daily: [],
    },
  ],
  daily: [
    { ...totals(1, 1), date: '2026-05-09' },
    { ...totals(2.5, 2), date: '2026-05-10' },
  ],
}

describe('SettingsUsagePane', () => {
  afterEach(() => setLocale('zh-CN'))
  beforeEach(() => {
    apiGetMock.mockReset()
    apiGetMock.mockResolvedValue(report)
  })

  it('renders window totals, daily bars and ranked user rows', async () => {
    const wrapper = mount(SettingsUsagePane)
    await flushPromises()

    expect(apiGetMock).toHaveBeenCalledWith('/api/query/admin/usage?range=24h')
    expect(wrapper.findAll('.usage-stat-v')[0].text()).toBe('$3.50')
    expect(wrapper.findAll('.usage-stat-v')[1].text()).toBe('3.3k')
    expect(wrapper.findAll('.usage-bar')).toHaveLength(2)
    expect(wrapper.findAll('.usage-bar-fill')[0].attributes('style')).toContain('height: 40%')

    const rows = wrapper.findAll('.usage-user-row')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('@bob')
    expect(rows[0].text()).toContain('$3.00')
    expect(rows[1].text()).toContain('@alice')
    wrapper.unmount()
  })

  it('refetches on range change and expands per-agent and per-model breakdowns', async () => {
    const wrapper = mount(SettingsUsagePane)
    await flushPromises()

    await wrapper.findAll('.set-seg-chip')[1].trigger('click')
    await flushPromises()
    expect(apiGetMock).toHaveBeenLastCalledWith('/api/query/admin/usage?range=7d')

    expect(wrapper.find('.usage-detail').exists()).toBe(false)
    await wrapper.findAll('.usage-user-row')[0].trigger('click')
    const detail = wrapper.get('.usage-detail')
    expect(detail.text()).toContain('Codex Shared')
    expect(detail.text()).toContain('gpt-5')
    expect(wrapper.findAll('.usage-user-row')[0].attributes('aria-expanded')).toBe('true')

    await wrapper.findAll('.usage-user-row')[0].trigger('click')
    expect(wrapper.find('.usage-detail').exists()).toBe(false)
    wrapper.unmount()
  })

  it('surfaces a load failure with a retry action', async () => {
    apiGetMock.mockRejectedValueOnce(new Error('boom'))
    const wrapper = mount(SettingsUsagePane)
    await flushPromises()

    expect(wrapper.get('.usage-error').text()).toContain('boom')
    await wrapper.get('.usage-error button').trigger('click')
    await flushPromises()
    expect(wrapper.find('.usage-error').exists()).toBe(false)
    expect(wrapper.findAll('.usage-user-row')).toHaveLength(2)
    wrapper.unmount()
  })

  it('shows an empty state when the window has no usage', async () => {
    apiGetMock.mockResolvedValue({ ...report, users: [], daily: [], totals: totals(0, 0) })
    const wrapper = mount(SettingsUsagePane)
    await flushPromises()

    expect(wrapper.get('.set-empty-title').text()).toBe('所选时间范围内没有用量')
    expect(wrapper.findAll('.usage-bar')).toHaveLength(0)
    wrapper.unmount()
  })
})
