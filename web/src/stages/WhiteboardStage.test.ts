// @vitest-environment jsdom
import { flushPromises, shallowMount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { expect, it, vi } from 'vitest'
import { apiGet, dispatchCommand } from '@/kernel/protocol'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import WhiteboardStage from './WhiteboardStage.vue'

vi.mock('@/kernel/protocol', async (load) => ({
  ...await load<typeof import('@/kernel/protocol')>(),
  apiGet: vi.fn().mockResolvedValue({ seq: 1, turns: [] }),
  dispatchCommand: vi.fn(),
}))

it('keeps early and failed follow-ups, and preserves typing while sending', async () => {
  setActivePinia(createPinia())
  useStageStore().openWhiteboard({ quote: 'seed' })
  const studio = useStudioStore()
  studio.draftAgentId = 'codex'
  let created!: (id: string) => void
  vi.spyOn(studio, 'createThread').mockImplementation(() => new Promise(resolve => { created = resolve }))
  const send = vi.mocked(dispatchCommand)
  send.mockReset()
  send.mockResolvedValueOnce({}).mockRejectedValueOnce(new Error('offline'))
  const wrapper = shallowMount(WhiteboardStage)
  const input = wrapper.get('textarea')
  await input.setValue('question')
  await input.trigger('keydown', { key: 'Enter' })
  expect(send).not.toHaveBeenCalled()
  expect(input.element.value).toBe('question')
  created('thread')
  await flushPromises()
  await wrapper.get('.wb-send-btn').trigger('click')
  await flushPromises()
  expect(input.element.value).toBe('question')
  expect(studio.lastError).toBe('offline')
  let done!: (data: unknown) => void
  send.mockImplementationOnce(() => new Promise(resolve => { done = resolve }))
  await wrapper.get('.wb-send-btn').trigger('click')
  await input.trigger('keydown', { key: 'Enter' })
  await input.setValue('another')
  done({})
  await flushPromises()
  expect(send).toHaveBeenCalledTimes(3)
  expect(send.mock.calls[1][1]?.clientId).toBeTruthy()
  expect(send.mock.calls[2][1]?.clientId).toBe(send.mock.calls[1][1]?.clientId)
  expect(input.element.value).toBe('another')
  wrapper.unmount()
})

it('stays open when launching its own thread and closes when jumping to another thread', async () => {
  setActivePinia(createPinia())
  const stage = useStageStore()
  const studio = useStudioStore()
  studio.projected.workspaces = [{ id: 'ws-1', name: 'demo', path: '/tmp/demo', archived: false, createdAt: '' }]
  studio.projected.threads = [
    { id: 'th-other', workspaceId: 'ws-1', kind: 'direct', title: '其他会话', agentId: 'codex', updatedAt: '' } as any,
  ]
  studio.activeWorkspaceId = 'ws-1'
  studio.activeThreadId = 'th-other'

  const send = vi.mocked(dispatchCommand)
  send.mockReset()
  send
    .mockResolvedValueOnce({
      seq: 2,
      thread: { id: 'th-wb', workspaceId: 'ws-1', kind: 'direct', title: '白板讲解：seed', agentId: 'codex', updatedAt: '' },
    })
    .mockResolvedValueOnce({})
  vi.mocked(apiGet).mockResolvedValue({ seq: 2, turns: [] })

  stage.openWhiteboard({ quote: 'seed' })
  const wrapper = shallowMount(WhiteboardStage)
  await flushPromises()

  expect(stage.activeSpoke).toBe('whiteboard')
  expect(studio.activeThreadId).toBe('th-wb')

  await studio.jumpToThread('th-other')
  expect(stage.activeSpoke).toBe('none')
  expect(studio.activeThreadId).toBe('th-other')
  wrapper.unmount()
})

it('guides a selected passage and restores the original file and thread without submitting a grade', async () => {
  setActivePinia(createPinia())
  const stage = useStageStore()
  const studio = useStudioStore()
  const thread = { workspaceId: 'ws', kind: 'direct', agentId: 'codex', title: 'paper' }
  studio.projected.workspaces = [{ id: 'ws', name: 'demo', path: '/tmp/project', createdAt: '' }]
  studio.projected.threads = [{ ...thread, id: 'src' } as any]
  studio.activeWorkspaceId = 'ws'
  studio.activeThreadId = 'src'
  const origin = { threadId: 'src', path: 'paper.pdf', line: 17 }
  studio.openWhiteboardExplain('B × T × 2', undefined, origin)
  const send = vi.mocked(dispatchCommand).mockReset()
  const episode = { id: 'ep1', revision: 1, origin }
  send.mockResolvedValueOnce({ seq: 2, thread: { ...thread, id: 'board' } })
    .mockResolvedValueOnce({ episode, decision: { action: 'explain' } })
    .mockResolvedValueOnce({})
  vi.mocked(apiGet).mockResolvedValue({ seq: 2, turns: [] })
  const wrapper = shallowMount(WhiteboardStage)
  await flushPromises()
  expect(send).toHaveBeenCalledWith('learn.episode', expect.objectContaining({ action: 'start', origin, workspaceId: 'ws', board: 'board' }))
  studio.projected.turnsByThread.board = [
    { id: 'm1', role: 'user', content: 'prompt' }, { id: 'm2', role: 'assistant', content: 'definition' },
  ] as any
  await flushPromises()
  send.mockResolvedValueOnce({ episode: { ...episode, revision: 2 }, decision: { action: 'guide' }, prompt: '先不要给答案' })
    .mockResolvedValueOnce({})
  await wrapper.findAll('button').find(b => b.text() === '让我推一步')!.trigger('click')
  await flushPromises()
  expect(send).toHaveBeenLastCalledWith('thread.send', expect.objectContaining({ threadId: 'board', content: expect.stringContaining('先不要给答案') }))
  send.mockResolvedValueOnce({ episode: { ...episode, revision: 3 }, decision: { action: 'return' } })
  await wrapper.get('.wb-task button').trigger('click')
  await flushPromises()
  expect(studio.activeThreadId).toBe('src')
  expect(stage.activeSpoke).toBe('canvas')
  expect(studio.fileOpenRequest).toMatchObject({ path: 'paper.pdf', line: 17, workspaceId: 'ws' })
  wrapper.unmount()
  expect(stage.taskSession?.episode.id).toBe('ep1')
  expect(send).toHaveBeenLastCalledWith('learn.episode', expect.objectContaining({ action: 'resume', id: 'ep1', revision: 2 }))
})

it('pins an exercise preview to the reviewed workspace and recipient', async () => {
  setActivePinia(createPinia())
  const studio = useStudioStore()
  studio.draftAgentId = 'tutor'
  const create = vi.spyOn(studio, 'createThread').mockResolvedValue('board')
  const send = vi.mocked(dispatchCommand).mockReset().mockResolvedValue({})
  const stage = useStageStore()
  stage.openWhiteboard({ quote: '解释轴序', workspaceId: 'ws-default', practiceAgent: 'other' })
  const wrapper = shallowMount(WhiteboardStage)
  try {
    await flushPromises()
    expect(create).not.toHaveBeenCalled()
    expect(send).not.toHaveBeenCalled()
    stage.openWhiteboard({ quote: '解释轴序', workspaceId: 'ws-default', practiceAgent: 'tutor' })
    await flushPromises()
    expect(send).toHaveBeenLastCalledWith('thread.send', expect.objectContaining({
      threadId: 'board', practiceWorkspace: 'ws-default', practiceAgent: 'tutor', interrupt: false,
    }))
  } finally { wrapper.unmount() }
})
