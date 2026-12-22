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
  Object.defineProperty(window, 'innerWidth', { writable: true, configurable: true, value: 1280 })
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

it('parses local plans with priority, tags, ranges, overlaps and free slots', () => {
  const now = new Date(2027, 0, 4, 8)
  expect(parsePlan('下周三下午三点半组会', now)?.slot.start).toBe('2027-01-13T15:30')
  expect(parsePlan('明天截止论文', now)?.slot.due).toBe('2027-01-05')
  const rich = parsePlan('明天 14:00-15:30 产品评审 !高 #工作 #迭代', now)
  expect(rich?.title).toBe('产品评审')
  expect(rich?.slot.start).toBe('2027-01-05T14:00')
  expect(rich?.slot.end).toBe('2027-01-05T15:30')
  expect(rich?.priority).toBe(3)
  expect(rich?.tags).toEqual(['工作', '迭代'])
  const times = [[9, 11], [10, 12]].map(([from, until]) => ({
    at: new Date(2027, 0, 4, from).toISOString(), end: new Date(2027, 0, 4, until).toISOString(),
  })) as AgendaEntry[]
  expect(conflicts(times).size).toBe(2)
  expect(suggestSlot(times, now)?.start).toBe(localTime(new Date(2027, 0, 4, 12)))
  expect(suggestSlot(times, now, 30, '2027-01-04T11:30')).toBeUndefined()
})

it('supports full manual CRUD via quick-add, checkbox complete, inline edit, and delete', async () => {
  const studio = useStudioStore()
  const item = {
    ...newItem({ text: '写周报' }),
    id: 'item-1',
    version: 1,
    priority: 1,
    tags: ['日常'],
    schedule: { timezone: 'Asia/Shanghai', repeat: '', every: 1, slot: { start: new Date().toISOString().slice(0, 10) } },
  }
  studio.projected.agenda.items[item.id] = item
  vi.mocked(apiGet).mockResolvedValue({
    seq: 1,
    entries: [{ itemId: item.id, position: 0, slot: item.schedule.slot, at: new Date().toISOString() }],
  })

  const view = mount(ScheduleStage)
  await flushPromises()

  // 1. Quick-add with NLP priority and tag
  const quickInput = view.get('.sch-quick-input')
  await quickInput.setValue('明天下午3点 产品评审 !高 #工作')
  await view.get('.sch-quick-box').trigger('submit')
  await flushPromises()
  expect(dispatchCommand).toHaveBeenCalledWith(
    'agenda.save',
    expect.objectContaining({
      item: expect.objectContaining({
        title: '产品评审',
        priority: 3,
        tags: ['工作'],
      }),
    }),
  )

  // 2. Complete via checkbox
  await view.get('.sch-row .prio-check').trigger('click')
  await flushPromises()
  expect(dispatchCommand).toHaveBeenCalledWith(
    'agenda.complete',
    expect.objectContaining({ itemId: 'item-1', version: 1 }),
  )

  // 3. Select item, edit title inline, and delete with confirmation
  await view.get('.open-item').trigger('click')
  const titleEdit = view.get('.sch-title-edit')
  await titleEdit.setValue('写完整周报')
  await titleEdit.trigger('blur')
  await flushPromises()
  expect(dispatchCommand).toHaveBeenCalledWith(
    'agenda.save',
    expect.objectContaining({
      itemId: 'item-1',
      item: expect.objectContaining({ title: '写完整周报' }),
    }),
  )

  await view.get('button[title="删除事项"]').trigger('click')
  await view.get('.sch-danger-pill').trigger('click')
  await flushPromises()
  expect(dispatchCommand).toHaveBeenCalledWith(
    'agenda.delete',
    expect.objectContaining({ itemId: 'item-1', version: 1 }),
  )
  view.unmount()
})

it('prefills quick-add on seed and opens desktop AI companion side-by-side without closing schedule', async () => {
  const stage = useStageStore()
  const studio = useStudioStore()
  stage.openSchedule({ text: '明天下午三点提醒我组会' })
  const view = mount(ScheduleStage)
  await flushPromises()

  expect((view.get('.sch-quick-input').element as HTMLInputElement).value).toContain('组会')
  expect(dispatchCommand).not.toHaveBeenCalled()

  // Trigger AI scheduling workflow -> opens companion dialogue while keeping schedule open
  await view.get('.sch-ai-pill').trigger('click')
  expect(studio.quoteInsert).toContain('agenda_list')
  expect(stage.activeSpoke).toBe('schedule')
  expect(stage.companionOpen).toBe(true)
  view.unmount()
})

it('switches between calendar month, week, day and agenda sub-views cleanly', async () => {
  const view = mount(ScheduleStage)
  await flushPromises()
  await view.get('[data-view-id="calendar"]').trigger('click')
  await flushPromises()
  expect(view.find('.sch-month-grid').exists()).toBe(true)

  const tabs = view.findAll('.sch-seg-cal button')
  await tabs[1].trigger('click') // week
  expect(view.find('.sch-hours-grid').exists()).toBe(true)
  await tabs[2].trigger('click') // day
  expect(view.find('.sch-hours-grid').exists()).toBe(true)
  await tabs[3].trigger('click') // agenda
  expect(view.find('.sch-agenda-stream').exists()).toBe(true)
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
