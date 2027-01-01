// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import { useStudioStore } from '@/stores/studio'
import { useScheduleStore } from '@/stores/scheduleStore'
import { newAction, newItem } from '@/stages/schedule/planning'
import Inspector from '@/stages/schedule/ItemInspector.vue'
import ScratchEditor from '@/components/ScratchEditor.vue'
vi.mock('@/kernel/protocol', async (orig) => ({
  ...(await orig<typeof import('@/kernel/protocol')>()),
  apiGet: vi.fn(),
  dispatchCommand: vi.fn(),
  apiPost: vi.fn(),
  SeqEventStream: vi.fn().mockImplementation(() => ({ connect: vi.fn(), disconnect: vi.fn() })),
}))
const send = vi.mocked(dispatchCommand),
  get = vi.mocked(apiGet)
const own = { id: 'personal', name: 'Personal', path: '/demo', createdAt: '' }
const th = {
  id: 'src',
  workspaceId: 'personal',
  kind: 'direct',
  title: 'Title',
  agentId: 'codex',
  running: false,
  updatedAt: '',
}
beforeEach(() => {
  setActivePinia(createPinia())
  localStorage.clear()
  send.mockReset().mockResolvedValue({ receipt: { itemId: 'item', version: 3 } })
  get.mockReset().mockResolvedValue({ entries: [], seq: 1, turns: [] })
})
function seed() {
  const studio = useStudioStore()
  studio.projected.workspaces = [own]
  studio.activeWorkspaceId = own.id
  studio.projected.threads = [th as any]
  studio.activeThreadId = th.id
  return studio
}
it('does not save an untouched title over a remote edit', async () => {
  const item = { ...newItem({ text: '原题' }), id: 'item', version: 1 }
  const view = mount(Inspector, { props: { item, todayKey: '2026-12-30' }, attachTo: document.body })
  const title = view.get<HTMLTextAreaElement>('.sch-title-edit')
  title.element.focus()
  await view.setProps({ item: { ...item, title: '另一端已修订', version: 2 } })
  expect(title.element.value).toBe('原题')
  title.element.blur()
  await flushPromises()
  expect(send).not.toHaveBeenCalled()
  expect(title.element.value).toBe('另一端已修订')
  view.unmount()
})
it('does not revert a remote reschedule from an untouched popover', async () => {
  const item = {
    ...newItem({ text: '开会' }),
    id: 'item',
    version: 1,
    schedule: { timezone: 'UTC', slot: { start: '2030-02-22T09:00' }, every: 1, repeat: '' },
  }
  const view = mount(Inspector, { props: { item, todayKey: '2026-12-30' } })
  await view.get('.sch-date-trigger').trigger('click')
  await view.setProps({
    item: { ...item, version: 2, schedule: { ...item.schedule, slot: { start: '2030-02-22T14:00' } } },
  })
  await view.get('.sch-popover-schedule .sch-primary-btn').trigger('click')
  await flushPromises()
  expect(send).not.toHaveBeenCalled()
  view.unmount()
})
it('does not write untouched notes on unmount', async () => {
  seed()
  const item = { id: 'a', content: '旧正文', title: '题目', status: 'open', createdAt: '', updatedAt: '' }
  const view = mount(ScratchEditor, { props: { item } })
  await view.setProps({ item: { ...item, content: '另一端已保存' } })
  view.unmount()
  await flushPromises()
  expect(send).not.toHaveBeenCalled()
})
it('queues owner changes behind a pending title save', async () => {
  seed()
  const item = { ...newItem({ text: '初始' }), id: 'item', version: 1, owner: 'me' }
  const view = mount(Inspector, { props: { item, todayKey: '2026-12-30' }, attachTo: document.body })
  let release: any
  send.mockImplementationOnce(
    () =>
      new Promise((res) => {
        release = res
      }),
  )
  const title = view.get<HTMLTextAreaElement>('.sch-title-edit')
  await title.setValue('新标题')
  await title.trigger('blur')
  expect(useScheduleStore().busy).toBe(true)
  await view.get('.sch-seg-owner button:last-child').trigger('click')
  release({ receipt: { itemId: 'item', version: 2 } })
  await flushPromises()
  expect(send).toHaveBeenCalledTimes(2)
  expect(send.mock.calls[0][1]).toMatchObject({ version: 1, fields: ['title'] })
  expect(send.mock.calls[0][1]?.item).toEqual({ title: '新标题' })
  expect(send.mock.calls[1][1]).toMatchObject({ version: 2, fields: ['owner'] })
  expect(send.mock.calls[1][1]?.item).toEqual({ owner: 'assistant' })
  expect(view.text()).toContain('已保存')
  view.unmount()
})

it('keeps a conflicting local scratch and only submits changed fields after review', async () => {
  seed()
  const item = {
    id: 'a',
    version: 1,
    content: '旧正文',
    title: '原题',
    status: 'open',
    createdAt: '',
    updatedAt: '',
  }
  const view = mount(ScratchEditor, { props: { item } })
  await view.get('textarea').setValue('本地')
  await view.setProps({ item: { ...item, version: 2, content: '另一端', title: '新题' } })
  await view.get('.btn-primary').trigger('click')
  expect(send).not.toHaveBeenCalled()
  expect(view.text()).toContain('另一端')
  await view.get('.scratch-edit div button').trigger('click')
  await view.get('.btn-primary').trigger('click')
  expect(send).toHaveBeenCalledWith('scratch.update', { id: 'a', version: 2, content: '本地' })
  view.unmount()
})
it('retains local and remote titles on a same-field conflict', async () => {
  const item = { ...newItem({ text: '原题' }), id: 'item', version: 1 }
  const view = mount(Inspector, { props: { item, todayKey: '2026-12-30' } })
  const title = view.get<HTMLTextAreaElement>('.sch-title-edit')
  await title.setValue('本地')
  await view.setProps({ item: { ...item, title: '远端', version: 2 } })
  await title.trigger('blur')
  expect(send).not.toHaveBeenCalled()
  expect(title.element.value).toBe('本地')
  expect(view.get('[role=alert]').text()).toContain('远端')
  view.unmount()
})

it('offers older retries only when the server confirms the attempt is still eligible', async () => {
  const studio = seed()
  const item = {
    ...newItem({ text: '检查' }),
    id: 'item',
    version: 1,
    actions: [{ ...newAction('reminder', {}), id: 'act' }],
  }
  studio.projected.agenda.items.item = item
  const run = {
    id: 'old',
    itemId: item.id,
    actionId: 'act',
    key: 'key',
    name: 'older',
    status: 'failed',
    version: 1,
    revision: 0,
    attempt: 1,
    startedAt: new Date().toISOString(),
  }
  const recent = Array.from({ length: 20 }, (_, i) => ({ ...run, key: 'k' + i, id: 'r' + i, status: 'succeeded' }))
  studio.projected.agenda.runs.item = recent as any
  const view = mount(Inspector, { props: { item, todayKey: '2026-12-30' } })
  get.mockResolvedValueOnce({ runs: recent, before: 10 }).mockResolvedValueOnce({
    runs: [run, { ...run, id: 'ineligible', key: 'older' }],
    before: 0,
    retryable: { old: true, ineligible: false },
  })
  await view
    .findAll('button')
    .find((button) => button.text() === '更早记录')!
    .trigger('click')
  await flushPromises()
  const buttons = view.findAll('button').filter((button) => button.text() === '重试')
  expect(buttons).toHaveLength(1)
  await buttons[0].trigger('click')
  expect(send).toHaveBeenCalledWith('agenda.retry', expect.objectContaining({ runId: 'old' }))
  view.unmount()
})
