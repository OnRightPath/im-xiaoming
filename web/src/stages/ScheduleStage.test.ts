// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import { useScheduleStore } from '@/stores/scheduleStore'
import { useStudioStore } from '@/stores/studio'
import ScheduleStage from './ScheduleStage.vue'

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn(), dispatchCommand: vi.fn(), apiPost: vi.fn(), SeqEventStream: vi.fn(),
}))

beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  vi.mocked(apiGet).mockResolvedValue({ jobs: [] })
})

it('creates a blank task without templates or delivery settings', async () => {
  const view = mount(ScheduleStage)
  await flushPromises()
  expect(view.text()).toContain('暂无定时任务')
  expect(view.text()).not.toMatch(/通知渠道|从模板开始/)
  await view.get('header .primary').trigger('click')
  expect(view.text()).not.toMatch(/通知渠道|结果投递/)
  const name = view.get('form input')
  const prompt = view.get('textarea')
  expect(name.element).toHaveProperty('value', '')
  expect(prompt.element.value).toBe('')
  await name.setValue('检查进展')
  await prompt.setValue('总结今日工作')
  vi.mocked(dispatchCommand).mockResolvedValue({ job: { id: 'j1' } })
  await view.get('form').trigger('submit')
  await flushPromises()
  expect(dispatchCommand).toHaveBeenCalledWith('schedule.upsert', expect.objectContaining({
    name: '检查进展', executorKind: 'agent_turn',
    payload: expect.objectContaining({ prompt: '总结今日工作' }),
  }))
  expect(vi.mocked(dispatchCommand).mock.calls[0][1]).not.toHaveProperty('delivery')
  view.unmount()
})

it('shows saved results and a conversation link in run history', async () => {
  vi.mocked(apiGet).mockResolvedValueOnce({ jobs: [{ id: 'j1', name: '检查进展', enabled: true, executorKind: 'agent_turn' }] })
  const view = mount(ScheduleStage)
  await flushPromises()
  vi.mocked(apiGet).mockResolvedValueOnce({ runs: [{
    jobId: 'j1', id: 'r1', status: 'succeeded', threadId: 't1', outputSummary: '今日工作已完成',
    startedAt: '2026-12-15T09:00:00Z', triggerKind: 'scheduled',
  }] })
  await view.get('button[aria-expanded]').trigger('click')
  await flushPromises()
  expect(view.get('.run pre').text()).toBe('今日工作已完成')
  expect(view.get('.run button').text()).toBe('查看对话')
  view.unmount()
})

it('updates active runs and discards in-flight history on logout', async () => {
  const schedule = useScheduleStore()
  const studio = useStudioStore()
  vi.mocked(apiGet).mockResolvedValueOnce({ jobs: [{ id: 'j1' }], activeJobIds: ['j1'], recentRuns: [{ jobId: 'j1', id: 'r1', status: 'running' }] })
  await schedule.load()
  expect(schedule.activeJobIdSet.has('j1')).toBe(true)
  vi.mocked(apiGet).mockResolvedValueOnce({ runs: [{ jobId: 'j1', id: 'r1', status: 'succeeded' }] })
  const pending = schedule.loadJobRuns('j1')
  studio.reset()
  await pending
  expect(schedule.runsByJobId).toEqual({})
  expect(schedule.jobs).toEqual([])
})
