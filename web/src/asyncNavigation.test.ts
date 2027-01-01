// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import { useAuthStore } from '@/stores/auth'
import { useStudioStore } from '@/stores/studio'
import { useStageStore } from '@/stores/stageStore'
import ComposerBar from '@/thread/ComposerBar.vue'
import WhiteboardStage from '@/stages/WhiteboardStage.vue'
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
const shared = {
  id: 'project',
  name: 'Project',
  path: '',
  createdAt: '',
  ownerUserId: 1,
  ownerName: 'Other',
  ownerUsername: 'other',
  isShared: true,
  sharePermission: 'view',
}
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
it('explains shared selections in a named personal project', async () => {
  useAuthStore().user = { id: 2, username: 'self', role: 'user' } as any
  const studio = useStudioStore()
  get.mockImplementation(async (url: string) =>
    url === '/api/query/bootstrap'
      ? {
          bootstrap: { seq: 2, workspaces: [own], threads: [] },
          agents: [{ id: 'codex', enabled: true }],
          kernel: { tenantUserId: 2 },
          shared: {
            workspaces: [shared],
            threads: [
              {
                ...th,
                id: 'shared-thread',
                workspaceId: 'project',
                ownerUserId: 1,
                sharePermission: 'view',
                shareSource: 'workspace',
                isShared: true,
              },
            ],
          },
        }
      : { seq: 4, turns: [], hasMore: false },
  )
  await studio.boot()
  await studio.jumpToThread('shared-thread')
  expect(studio.activeWorkspace?.id).toBe('project')
  studio.openWhiteboardExplain('为什么？')
  const stage = useStageStore()
  expect(stage.whiteboardSeed?.workspaceId).toBe('personal')
  send.mockResolvedValueOnce({ thread: { ...th, id: 'board' }, seq: 5 })
  const view = shallowMount(WhiteboardStage)
  await flushPromises()
  expect(stage.activeSpoke).toBe('whiteboard')
  expect(send.mock.calls.map((c) => c[0])).toEqual(['thread.create', 'thread.send'])
  expect(send.mock.calls[0][1]?.workspaceId).toBe('personal')
  expect(view.text()).toContain('Personal')
  expect(studio.lastError).toBeFalsy()
  view.unmount()
  studio.reset()
})
it('returns from a preview to the same board without resending', async () => {
  const studio = seed()
  const stage = useStageStore()
  send.mockImplementation(async (kind, params) =>
    kind === 'thread.create' ? { seq: 2, thread: { ...th, id: 'wb-' + send.mock.calls.length } } : {},
  )
  studio.openWhiteboardExplain('原问题')
  const view = shallowMount(WhiteboardStage)
  await flushPromises()
  expect(send.mock.calls.map((c) => c[0])).toEqual(['thread.create', 'thread.send'])
  studio.openFile('notes.md')
  expect(stage.activeSpoke).toBe('canvas')
  view.unmount()
  stage.closePreview()
  expect(stage.activeSpoke).toBe('whiteboard')
  const reopened = shallowMount(WhiteboardStage)
  await flushPromises()
  expect(send.mock.calls.map((c) => c[0])).toEqual(['thread.create', 'thread.send'])
  expect(stage.whiteboardSeed?.threadId).toBe('wb-1')
  reopened.unmount()
})
it('keeps an interrupted first draft with the newly created thread', async () => {
  const studio = seed()
  studio.activeThreadId = ''
  studio.draftAgentId = 'codex'
  studio.railFilterWorkspaceId = 'personal'
  let resolve: any
  send.mockImplementationOnce(
    () =>
      new Promise((r) => {
        resolve = r
      }),
  )
  const view = shallowMount(ComposerBar)
  const input = view.get<HTMLTextAreaElement>('textarea')
  await input.setValue('新会话专用草稿')
  await view.get('.send-btn').trigger('click')
  await flushPromises()
  expect(send.mock.calls[0][0]).toBe('thread.create')
  await studio.jumpToThread('src')
  await input.setValue('原会话新草稿')
  resolve({ thread: { ...th, id: 'new' }, seq: 2 })
  await flushPromises()
  expect(studio.activeThreadId).toBe('src')
  expect(send.mock.calls.map((c) => c[0])).toEqual(['thread.create'])
  expect(input.element.value).toBe('原会话新草稿')
  await studio.jumpToThread('new')
  expect(input.element.value).toBe('新会话专用草稿')
  view.unmount()
})
it('uses the original ID after sending elsewhere', async () => {
  const studio = seed()
  studio.projected.threads.push({ ...th, id: 'second' } as any)
  send.mockRejectedValueOnce(new Error('reply lost'))
  const view = shallowMount(ComposerBar)
  const input = view.get<HTMLTextAreaElement>('textarea')
  await input.setValue('执行一次')
  await view.get('.send-btn').trigger('click')
  await flushPromises()
  expect(input.element.value).toBe('执行一次')
  studio.activeThreadId = 'second'
  await input.setValue('其他会话')
  await view.get('.send-btn').trigger('click')
  await flushPromises()
  studio.activeThreadId = 'src'
  await nextTick()
  expect(input.element.value).toBe('执行一次')
  await view.get('.send-btn').trigger('click')
  await flushPromises()
  expect(send.mock.calls.map((c) => c[0])).toEqual(['thread.send', 'thread.send', 'thread.send'])
  const [a, b, c] = send.mock.calls.map((c) => c[1]!)
  expect(a.content).toBe(c.content)
  expect(a.threadId).toBe(c.threadId)
  expect(a.clientId).toBe(c.clientId)
  view.unmount()
})
it('unchanged immediate retry uses the same ID', async () => {
  const studio = seed()
  send.mockRejectedValueOnce(new Error('reply lost'))
  await expect(studio.sendMessage('执行一次')).rejects.toThrow()
  await studio.sendMessage('执行一次')
  expect(send.mock.calls[0][1]!.clientId).toBe(send.mock.calls[1][1]!.clientId)
})

it('shares the in-flight board launch across preview remounts', async () => {
  const studio = seed()
  const stage = useStageStore()
  let resolve!: (data: unknown) => void
  send.mockImplementationOnce(
    () =>
      new Promise((r) => {
        resolve = r
      }),
  )
  studio.openWhiteboardExplain('原问题')
  const first = shallowMount(WhiteboardStage)
  studio.openFile('a.md')
  first.unmount()
  stage.closePreview()
  const second = shallowMount(WhiteboardStage)
  resolve({ thread: { ...th, id: 'board' }, seq: 2 })
  await flushPromises()
  expect(send.mock.calls.map((c) => c[0])).toEqual(['thread.create', 'thread.send'])
  expect(stage.whiteboardSeed?.threadId).toBe('board')
  second.unmount()
})

it('restores drafts across composer remounts but clears them on session reset', async () => {
  const studio = seed()
  const first = shallowMount(ComposerBar)
  await first.get('textarea').setValue('草稿')
  first.unmount()
  const second = shallowMount(ComposerBar)
  expect(second.get('textarea').element.value).toBe('草稿')
  studio.sessionEpoch++
  await nextTick()
  expect(second.get('textarea').element.value).toBe('')
  second.unmount()
})

it('does not resend when a lost acknowledgement arrives through history', async () => {
  const studio = seed()
  send.mockRejectedValueOnce(new Error('offline'))
  await expect(studio.sendMessage('执行一次')).rejects.toThrow()
  const id = send.mock.calls[0][1]?.clientId as string
  studio.activeTurns.push({
    id,
    threadId: th.id,
    role: 'user',
    actorId: 'me',
    content: '执行一次',
    status: 'done',
    createdAt: '',
  })
  await studio.sendMessage('执行一次')
  expect(send).toHaveBeenCalledOnce()
})
