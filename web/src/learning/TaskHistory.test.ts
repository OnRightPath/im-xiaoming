// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import { dispatchCommand } from '@/kernel/protocol'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { newItem } from '@/stages/schedule/planning'
import TaskHistory from './TaskHistory.vue'

vi.mock('@/kernel/protocol', async load => ({
  ...await load<typeof import('@/kernel/protocol')>(), dispatchCommand: vi.fn(),
}))

it('keeps a task private in a reminder and checks its source again before continuing in a new thread', async () => {
  setActivePinia(createPinia())
  const studio = useStudioStore()
  const stage = useStageStore()
  studio.activeThreadId = 'new'
  studio.activeWorkspaceId = 'ws'
  const e = { id: 'ep1', topic: '私人主题', origin: { path: 'private.py' }, created: '2026-01-01',
    attribution: 'unknown', next: { action: 'return', reason: '再试一次' } }
  const send = vi.mocked(dispatchCommand).mockResolvedValue({ seq: 1, history: [e] })
  const view = mount(TaskHistory, { props: { workspaceId: 'ws' } })
  expect(send).not.toHaveBeenCalled()
  const details = view.get('details')
  details.element.open = true
  await details.trigger('toggle')
  await flushPromises()
  await view.findAll('button').find(b => b.text() === '安排复习')!.trigger('click')
  const item = newItem(stage.scheduleSeed!, new Date(2026, 0, 2))
  expect(item.source?.ref).toBe('episode/v1/ep1')
  expect(JSON.stringify(item)).not.toMatch(/私人主题|private.py/)
  expect(item.actions.map(a => a.executorKind)).toEqual(['reminder'])
  view.unmount()
  const reminder = mount(TaskHistory, { props: { workspaceId: 'ws', agendaId: 'reminder', sourceId: 'ep1' } })
  await flushPromises()
  expect(send).toHaveBeenLastCalledWith('learn.episode', expect.objectContaining({
    action: 'review', agendaId: 'reminder', sourceId: 'ep1',
  }))
  send.mockResolvedValueOnce({ episode: { ...e, id: 'ep2', previous: 'ep1' }, decision: e.next })
  await reminder.findAll('button').find(b => b.text() === '在当前任务再试')!.trigger('click')
  await flushPromises()
  expect(send).toHaveBeenLastCalledWith('learn.episode', expect.objectContaining({
    action: 'start', previous: 'ep1', origin: { threadId: 'new' }, agendaId: 'reminder', sourceId: 'ep1',
  }))
  expect(stage.taskSession?.episode.id).toBe('ep2')
  expect(stage.activeSpoke).toBe('none')
  reminder.unmount()
})

it('loads metrics on demand, separates missing evidence from zero successes, and invalidates on withdrawal', async () => {
  setActivePinia(createPinia())
  const studio = useStudioStore()
  studio.activeWorkspaceId = 'ws'
  const history = [{ id: 'one', origin: {}, created: '2026-01-01', attribution: 'unknown', next: { reason: '' } }]
  const send = vi.mocked(dispatchCommand).mockReset().mockResolvedValue({ seq: 4, history })
  const view = mount(TaskHistory, { props: { workspaceId: 'ws' } })
  const details = view.get('details')
  details.element.open = true
  await details.trigger('toggle')
  await flushPromises()
  expect(send).not.toHaveBeenCalledWith('learn.episode', expect.objectContaining({ action: 'metrics' }))
  const empty = { total: 0, unaided: 0, conflict: 0, assisted: 0, unknown: 0 }
  const metrics = { saved: 3, first: { ...empty, total: 3, assisted: 2, unknown: 1 }, delayed: empty,
    otherThread: 0, pending: 1, missing: 1, excluded: 1 }
  send.mockResolvedValueOnce({ seq: 4, metrics })
  await view.get('button[aria-expanded]').trigger('click')
  await flushPromises()
  expect(view.text()).toContain('0/3 次（0%）')
  expect(view.text()).toContain('暂无可比较的记录')
  expect(view.text()).not.toContain('0/0')
  send.mockResolvedValue({ seq: 5, history: [] })
  studio.projected.recentEvents.unshift({ seq: 5, id: 'withdrawn', ts: '', kind: 'learn.episode.changed', workspaceId: 'ws', payload: {} })
  await flushPromises()
  expect(view.find('section').exists()).toBe(false)
  view.unmount()
})
