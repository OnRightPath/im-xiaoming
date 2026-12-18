// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import { useScheduleStore } from '@/stores/scheduleStore'
import { useStudioStore } from '@/stores/studio'
import { useStageStore } from '@/stores/stageStore'
import { createEmptyState, reduceEvent } from '@/kernel/projector'
import { conflicts, localTime, newItem, parsePlan, suggestSlot } from './schedule/planning'
import type { AgendaEntry, AgendaRun } from '@/kernel/journal.generated'
import ScheduleStage from './ScheduleStage.vue'

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn(), dispatchCommand: vi.fn(), apiPost: vi.fn(), SeqEventStream: vi.fn(),
}))

beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  vi.mocked(apiGet).mockResolvedValue({ entries: [], seq: 0 })
  vi.mocked(dispatchCommand).mockResolvedValue({ receipt: { itemId: 'created', version: 1 } })
})

it('creates a personal inbox item without a model or session', async () => {
  const view = mount(ScheduleStage)
  await flushPromises()
  expect(view.text()).toContain('今天没有安排')
  expect(view.text()).not.toMatch(/通知渠道|从模板开始|Cron/)
  await view.get('header .primary').trigger('click')
  await view.get('form input').setValue('准备材料')
  await view.get('form').trigger('submit')
  await flushPromises()
  expect(dispatchCommand).toHaveBeenCalledWith('agenda.save', expect.objectContaining({
    version: 0, requestId: expect.any(String), item: expect.objectContaining({ title: '准备材料', actions: [], owner: 'me' }),
  }))
  expect(JSON.stringify(vi.mocked(dispatchCommand).mock.calls)).not.toMatch(/threadId|updatedAt|nextAt|contextId/)
  view.unmount()
})

it('offers a source-linked meeting with two independent actions before saving', async () => {
  useStageStore().openSchedule({ text: '明天下午三点提醒我组会', source: { kind: 'scratch', ref: 'sc' } })
  const view = mount(ScheduleStage)
  await flushPromises()
  expect(dispatchCommand).not.toHaveBeenCalled()
  expect(view.get('form input').element).toHaveProperty('value', '组会')
  await view.get('select[aria-label="动作类型"]').setValue('agent_turn')
  await view.get('button.add-action').trigger('click')
  await view.get('.action-edit textarea').setValue('汇总进展')
  await view.get('form').trigger('submit')
  await flushPromises()
  expect(dispatchCommand).toHaveBeenCalledWith('agenda.save', expect.objectContaining({
    item: expect.objectContaining({
      title: '组会', source: { kind: 'scratch', ref: 'sc' },
      actions: [expect.objectContaining({ executorKind: 'reminder', anchor: 'start' }),
        expect.objectContaining({ executorKind: 'agent_turn', payload: expect.objectContaining({ prompt: '汇总进展' }) })],
    }),
  }))
  view.unmount()
})

it('shows a result independently, never linking the background thread', async () => {
  const studio = useStudioStore()
  const item = { ...newItem({ text: '检查公示' }), id: 'item', owner: 'assistant', version: 1 }
  studio.projected.agenda.items.item = item
  studio.projected.agenda.runs.item = [{
    id: 'run', itemId: item.id, name: '检查', status: 'succeeded', summary: '今日工作已完成',
    threadId: 'hidden', version: 1, startedAt: new Date().toISOString(), result: true,
  } as AgendaRun]
  const view = mount(ScheduleStage)
  await flushPromises()
  await view.get('.open-item').trigger('click')
  expect(view.get('.run pre').text()).toBe('今日工作已完成')
  expect(view.text()).not.toMatch(/查看对话|hidden/)
  vi.mocked(apiGet).mockResolvedValueOnce({ body: '完整成果' })
  await view.get('.run button').trigger('click')
  await flushPromises()
  expect(view.text()).toContain('完整成果')
  view.unmount()
})

it('skips the overlapping history page and keeps older retries read-only', async () => {
  const studio = useStudioStore()
  const item = { ...newItem({ text: '跟进' }), id: 'item', version: 1 }
  studio.projected.agenda.items.item = item
  const recent = Array.from({ length: 20 }, (_, index) => ({
    id: 'run' + index, itemId: item.id, key: 'key' + index, attempt: 1, name: '检查', status: 'succeeded',
    version: 1, startedAt: new Date().toISOString(),
  } as AgendaRun))
  studio.projected.agenda.runs.item = recent
  const view = mount(ScheduleStage)
  await flushPromises()
  await view.get('.open-item').trigger('click')
  const old = { ...recent[0], id: 'old', key: 'old', status: 'uncertain', summary: '旧的中断记录' }
  const retry = { ...old, id: 'retry', trigger: 'retry', attempt: 2, status: 'succeeded', summary: '重试成功' }
  vi.mocked(apiGet).mockResolvedValueOnce({ runs: recent, before: 100 })
    .mockResolvedValueOnce({ runs: [retry, old, old], before: 0 })
  await view.findAll('button').find(button => button.text() === '更早记录')!.trigger('click')
  await flushPromises()
  expect(apiGet).toHaveBeenCalledWith('/api/query/agenda/history?id=item&before=100')
  expect(view.findAll('.run')).toHaveLength(22)
  expect(view.text()).toContain('已确认未执行并重试')
  expect(view.text()).not.toMatch(/旧的中断记录|待核实|更早记录/)
  view.unmount()
})

it('discards stale windows after rescheduling or logout', async () => {
  const schedule = useScheduleStore()
  const studio = useStudioStore()
  const stale = { seq: 11, entries: [{ itemId: 'old' }] }
  vi.mocked(apiGet).mockResolvedValueOnce(stale)
  const loading = schedule.loadWindow(new Date(), new Date())
  studio.projected.agenda.seq = 12
  await loading
  expect(schedule.entries).toEqual([])
  vi.mocked(apiGet).mockResolvedValueOnce(stale)
  const pending = schedule.refresh()
  studio.reset()
  await pending
  expect(schedule.entries).toEqual([])
  expect(schedule.items).toEqual([])
})

it('projects approvals into the run, advancing the global cursor without dialogue', () => {
  const state = createEmptyState()
  const base = { workspaceId: 'workspace', id: 'id', threadId: 'private', turnId: 'turn', actorId: 'actor', ts: new Date().toISOString() }
  state.scheduledThreads.add('private')
  const run = { id: 'r', itemId: 'item', threadId: 'private', status: 'running' } as AgendaRun
  reduceEvent(state, { ...base, threadId: '', seq: 1, kind: 'agenda.run.bound', payload: { run } })
  reduceEvent(state, { ...base, seq: 2, kind: 'turn.permission.requested', payload: { requestId: 'req', options: [] } })
  expect(state.agenda.runs.item[0].approvals?.req.turnId).toBe('turn')
  reduceEvent(state, { ...base, seq: 3, kind: 'turn.permission.resolved', payload: { requestId: 'req' } })
  expect(state.agenda.runs.item[0].approvals).toEqual({})
  expect(state.lastSeq).toBe(3)
  expect(state.threads).toEqual([])
})

it('parses local plans, finds overlaps and suggests an unoccupied slot', () => {
  const now = new Date(2027, 0, 4, 8)
  expect(parsePlan('下周三下午三点半组会', now)?.slot.start).toBe('2027-01-13T15:30')
  expect(parsePlan('明天截止论文', now)?.slot.due).toBe('2027-01-05')
  const times = [[9, 11], [10, 12]].map(([from, until]) => ({
    at: new Date(2027, 0, 4, from).toISOString(), end: new Date(2027, 0, 4, until).toISOString(),
  })) as AgendaEntry[]
  expect(conflicts(times).size).toBe(2)
  expect(suggestSlot(times, now)?.start).toBe(localTime(new Date(2027, 0, 4, 12)))
  expect(suggestSlot(times, now, 30, '2027-01-04T11:30')).toBeUndefined()
})
