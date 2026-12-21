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

it('hands scheduling requests to dialogue without saving or opening a form', async () => {
  useStageStore().openSchedule({ text: '明天下午三点提醒我组会' })
  const view = mount(ScheduleStage)
  await flushPromises()
  expect(useStudioStore().quoteInsert).toContain('明天下午三点提醒我组会')
  expect(view.find('input,textarea,select').exists()).toBe(false)
  expect(view.text()).not.toContain('新建事项')
  expect(dispatchCommand).not.toHaveBeenCalled()
  view.unmount()
})

it('handles items with null actions safely and clears unread agenda indicators on open', async () => {
  const studio = useStudioStore()
  const item = {
    ...newItem({ text: '定时检查' }),
    id: 'item-null-actions',
    owner: 'assistant',
    version: 1,
    actions: null as unknown as [],
  }
  studio.projected.agenda.items[item.id] = item
  studio.projected.agenda.runs[item.id] = [{
    id: 'run-unread',
    itemId: item.id,
    actionId: 'act-1',
    name: '定时检查',
    status: 'succeeded',
    changed: true,
    summary: '检查完成',
    version: 1,
    startedAt: new Date().toISOString(),
    finishedAt: new Date().toISOString(),
  } as AgendaRun]
  expect(studio.unreadAgendaItemIds.has(item.id)).toBe(true)
  const view = mount(ScheduleStage)
  await flushPromises()
  expect(view.text()).toContain('定时检查')
  expect(studio.unreadAgendaItemIds.has(item.id)).toBe(false)
  view.unmount()
})
