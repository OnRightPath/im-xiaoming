import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import type { JournalEvent, TurnView } from '@/kernel/types'
import { useStudioStore } from './studio'

const get = vi.fn()
const command = vi.fn()
let receive: (event: JournalEvent) => void

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: unknown[]) => get(...args),
  dispatchCommand: (...args: unknown[]) => command(...args),
  SeqEventStream: vi.fn().mockImplementation((_seq, onEvent) => {
    receive = onEvent
    return { connect: vi.fn(), disconnect: vi.fn() }
  }),
}))

const ts = '2026-12-11T10:00:00Z'
const turn: TurnView = {
  id: 'reply', threadId: 'th', role: 'assistant', actorId: 'agent',
  status: 'streaming', content: '', createdAt: ts,
}

function history(seq: number, turns: TurnView[], bootstrapSeq = 2) {
  get.mockImplementation(async (path: string) => {
    if (path === '/api/query/bootstrap') {
      return { bootstrap: {
        seq: bootstrapSeq,
        workspaces: [{ id: 'ws', name: 'Workspace', createdAt: ts }],
        threads: [{ id: 'th', workspaceId: 'ws', kind: 'direct', title: 'T', updatedAt: ts }],
      } }
    }
    if (path.startsWith('/api/query/thread?')) return { seq, turns }
    return {}
  })
}

function emit(seq: number, kind: 'turn.text_delta' | 'turn.thought_delta' | 'turn.completed' | '__resync__' | 'turn.started' | 'thread.updated' | 'thread.deleted', text = '') {
  const base = { seq, id: String(seq), turnId: 'reply', threadId: 'th', ts }
  if (kind === 'turn.text_delta' || kind === 'turn.thought_delta') receive({ ...base, kind, payload: { text } })
  else receive({ ...base, kind, payload: {} })
}

describe('thread history and live event reconciliation', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    command.mockReset().mockResolvedValue({})
  })

  it('consumes scheduled runs without dialogue or completion notices', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    history(2, [])
    await studio.boot()
    onTestFinished(() => studio.shutdown())
    const base = { threadId: 'task', ts }
    receive({ ...base, id: '3', seq: 3, kind: 'thread.created', payload: { id: 'task', scheduledJobId: 'job' } })
    receive({ ...base, id: '4', seq: 4, turnId: 'run', kind: 'turn.started', payload: {} })
    receive({ ...base, id: '5', seq: 5, turnId: 'run', kind: 'turn.completed', payload: { status: 'done' } })
    expect(studio.projected.lastSeq).toBe(5)
    expect(studio.threadById.has('task')).toBe(false)
    expect(studio.projected.turnsByThread.task).toBeUndefined()
    expect(studio.lastTurnCompleted).toBeNull()
  })

  it.for([true, false])('opens a fork from one page without announcing its history (stream first: %s)', async (streamFirst, { onTestFinished }) => {
    const studio = useStudioStore()
    history(2, [{ ...turn, status: 'done', content: 'original' }])
    await studio.boot()
    onTestFinished(() => studio.shutdown())
    const branch = { id: 'branch', workspaceId: 'ws', title: 'Branch', parentThreadId: 'th', forkedFromTurnId: 'reply' }
    const created: JournalEvent<'thread.forked'> = { id: '3', seq: 3, threadId: branch.id, kind: 'thread.forked', ts, payload: { ...branch, copiedTurns: 1000 } }
    const page = Array.from({ length: 80 }, (_, i) => ({
      ...turn, id: 'b' + i, threadId: branch.id, status: 'done', content: 'history ' + i,
    }))
    command.mockResolvedValueOnce({ thread: branch, seq: 3 })
    let finish!: () => void
    get.mockImplementationOnce(() => new Promise(resolve => {
      finish = () => resolve({ seq: 3, turns: page, hasMore: true, before: '900' })
    }))
    const fork = studio.forkThread('reply')
    if (streamFirst) {
      receive(created)
      expect(studio.projected.threads.find(t => t.id === branch.id)).toMatchObject(branch)
      expect(studio.projected.turnsByThread.branch).toBeUndefined()
      expect(studio.activeThreadId).toBe('th')
    }
    await vi.waitFor(() => expect(studio.loadingThreadId).toBe(branch.id))
    expect(studio.activeThreadId).toBe('th')
    expect(studio.activeTurns[0].content).toBe('original')
    finish()
    expect(await fork).toBe(branch.id)
    if (!streamFirst) receive(created)
    expect(studio.activeThread?.running).toBe(false)
    expect(studio.activeThread?.lastCompletedSeq).toBeUndefined()
    expect(studio.activeTurns).toHaveLength(80)
    expect(studio.activeTurns.at(-1)?.id).toBe('b79')
    expect(studio.hasEarlierTurns).toBe(true)
    expect(studio.projected.lastSeq).toBe(3)
    expect(studio.lastTurnCompleted).toBeNull()
    expect(command).toHaveBeenCalledTimes(1)
    for (const [i, kind] of (['turn.started', 'turn.completed'] as const).entries()) {
      receive({ seq: i + 4, id: String(i + 4), threadId: branch.id, turnId: 'new', kind, ts, payload: {} })
    }
    expect(studio.lastTurnCompleted).toMatchObject({ seq: 5, threadId: 'branch', turnId: 'new' })
    expect(studio.activeTurns.at(-1)?.status).toBe('done')
  })

  it('keeps a newer selection when the edited fork finishes loading', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    history(2, [{ ...turn, status: 'done' }])
    await studio.boot()
    onTestFinished(() => studio.shutdown())
    command.mockResolvedValueOnce({ thread: { id: 'branch', parentThreadId: 'th' } })
    let finish!: () => void
    get.mockImplementationOnce(() => new Promise(resolve => {
      finish = () => resolve({ seq: 3, turns: [] })
    }))
    const fork = studio.forkThread('reply', true)
    await vi.waitFor(() => expect(studio.loadingThreadId).toBe('branch'))
    await studio.selectThread('other')
    finish()
    expect(await fork).toBe('')
    expect(studio.activeThreadId).toBe('other')
    expect(studio.projected.turnsByThread.branch).toBeUndefined()
    expect(studio.lastError).toBe('')
  })

  it.each([
    [2, ''], [3, '你'], [4, '你好'],
  ] as const)('applies only text after the history cursor %d', async (seq, content) => {
    const studio = useStudioStore()
    history(seq, [{ ...turn, content }])
    await studio.boot()
    emit(3, 'turn.text_delta', '你')
    emit(4, 'turn.text_delta', '好')
    emit(5, 'turn.completed')
    expect(studio.activeTurns[0].content).toBe('你好')
    expect(studio.projected.lastSeq).toBe(5)
    studio.shutdown()
  })

  it('keeps recovery metadata when only another thread advanced past the response cursor', async () => {
    const studio = useStudioStore()
    history(2, [{ ...turn, content: 'unchanged' }])
    await studio.boot()
    history(3, [{ ...turn, content: 'unchanged', status: 'interrupted', recoveryForTurnId: 'original' }])
    const loading = studio.selectThread('th', { force: true })
    for (const seq of [3, 4]) {
      receive({ seq, id: String(seq), threadId: 'other', kind: 'turn.queued', payload: { id: 'q' + seq, content: 'queued' }, ts })
    }
    await loading
    expect(studio.activeTurns[0]).toMatchObject({ status: 'interrupted', recoveryForTurnId: 'original' })
    studio.shutdown()
  })

  async function bootPagedThread() {
    const studio = useStudioStore()
    history(2, [])
    await studio.boot()
    get.mockResolvedValueOnce({ seq: 2, turns: [{ ...turn, content: 'now' }], hasMore: true, before: '25' })
    await studio.selectThread('th', { force: true })
    expect(studio.hasEarlierTurns).toBe(true)
    return studio
  }

  it('does not skip live deltas or restore deleted rows when loading older history', async ({ onTestFinished }) => {
    const studio = await bootPagedThread()
    onTestFinished(() => studio.shutdown())
    const old = { ...turn, id: 'old', content: 'earlier', status: 'done' }
    get.mockResolvedValueOnce({ seq: 6, turns: [old, { ...old, id: 'deleted' }], hasMore: false })
    const loading = studio.loadEarlierTurns()
    receive({ seq: 3, kind: 'turn.deleted', id: '3', threadId: 'th', turnId: 'deleted', payload: {}, ts })
    await loading
    emit(4, 'turn.text_delta', '!')
    emit(5, 'turn.completed')
    expect(studio.activeTurns.map(t => t.id)).toEqual(['old', 'reply'])
    expect(studio.activeTurns[1].content).toBe('now!')
    expect(studio.hasEarlierTurns).toBe(false)
  })

  it('discards a late page after selecting a different thread', async ({ onTestFinished }) => {
    const studio = await bootPagedThread()
    onTestFinished(() => studio.shutdown())
    get.mockResolvedValueOnce({ seq: 2, turns: [{ ...turn, id: 'old' }] })
    const loading = studio.loadEarlierTurns()
    await studio.selectThread('other')
    expect(await loading).toBe(false)
    expect(studio.projected.turnsByThread.th.map(t => t.id)).toEqual(['reply'])
    expect(studio.loadingEarlierTurns).toBe(false)
  })

  it('retries failed pages and loads a search result beyond the previous page', async ({ onTestFinished }) => {
    const studio = await bootPagedThread()
    onTestFinished(() => studio.shutdown())
    get.mockRejectedValueOnce(new Error('offline'))
    expect(await studio.loadEarlierTurns()).toBe(false)
    expect(studio.hasEarlierTurns).toBe(true)
    get.mockResolvedValueOnce({ turns: [{ ...turn, id: 'middle' }], hasMore: true, before: '12' })
      .mockResolvedValueOnce({ turns: [{ ...turn, id: 'match' }] })
    expect(await studio.ensureTurnLoaded('th', 'match')).toBe(true)
    expect(studio.activeTurns.map(t => t.id)).toEqual(['match', 'middle', 'reply'])
    expect(studio.hasEarlierTurns).toBe(false)
  })

  it('ignores history errors after switching to a workspace without a thread', async () => {
    const studio = useStudioStore()
    history(2, [])
    await studio.boot()
    studio.projected.workspaces.push({ id: 'empty', name: 'Empty', path: '/empty', createdAt: ts })
    get.mockRejectedValueOnce(new Error('old history failed'))
    const loading = studio.selectThread('th', { force: true })
    await studio.selectWorkspace('empty')
    await loading
    expect(studio.activeThreadId).toBe('')
    expect(studio.threadLoadError).toBe('')
    expect(studio.lastError).toBe('')
    studio.shutdown()
  })

  it('checks the history cursor at flush time, even if a fetch finished mid-frame', async () => {
    const studio = useStudioStore()
    history(2, [{ ...turn }])
    await studio.boot()
    emit(3, 'turn.thought_delta', 'a')
    emit(4, 'turn.thought_delta', 'b')
    history(3, [{ ...turn, thinking: 'a' }])
    await studio.selectThread('th', { force: true })
    emit(5, 'turn.completed')
    expect(studio.activeTurns[0].thinking).toBe('ab')
    studio.shutdown()
  })

  it('removes deleted turns after a gap and keeps unconfirmed sends', async () => {
    const studio = useStudioStore()
    history(2, [{ ...turn, content: 'deleted', status: 'done' }])
    await studio.boot()
    let finish!: () => void
    command.mockImplementationOnce(() => new Promise<void>((resolve) => { finish = resolve }))
    const pending = studio.sendMessage('pending')
    history(4, [], 4)
    emit(4, '__resync__')
    await vi.waitFor(() => expect(studio.projected.hydratedSeqByThread.th).toBe(4))
    expect(studio.activeTurns.map((t) => t.content)).toEqual(['pending'])
    finish()
    await pending
    studio.shutdown()
  })

  it.each([true, false])('ends an interrupted turn even when startFailed is %s', async (startFailed) => {
    const studio = useStudioStore()
    history(2, startFailed ? [] : [{ ...turn, content: 'partial' }])
    await studio.boot()
    receive({
      seq: 3, kind: 'turn.interrupted', id: '3', turnId: 'reply', threadId: 'th',
      payload: { status: 'error', error: 'write failed', startFailed }, ts,
    })
    expect(studio.activeTurns).toHaveLength(1)
    expect(studio.activeTurns[0].content).toBe(startFailed ? 'Error: write failed' : 'partial')
    expect(studio.activeTurns[0].status).toBe('error')
    expect(studio.activeThread?.running).toBe(false)
    expect(studio.lastTurnCompleted?.seq).toBe(3)
    studio.shutdown()
  })

  it('links a restart interruption to the accepted user message and only retries it on request', async () => {
    const studio = useStudioStore()
    history(2, [])
    await studio.boot()
    receive({ id: '3', seq: 3, ts, threadId: 'th', turnId: 'accepted', kind: 'turn.user_message',
      payload: { content: 'original', awaitingStart: true } })
    emit(4, 'turn.started')
    receive({ id: '5', seq: 5, ts, threadId: 'th', turnId: 'reply', kind: 'turn.interrupted',
      payload: { status: 'interrupted', error: '请重试', recoveryForTurnId: 'accepted' } })
    expect(studio.activeTurns[1]).toMatchObject({ status: 'interrupted', recoveryForTurnId: 'accepted' })
    expect(studio.activeThread).toMatchObject({ running: false, lastCompletedStatus: 'interrupted' })
    expect(command.mock.calls.some(([kind]) => kind === 'thread.send')).toBe(false)
    const unrelated = { ...studio.activeTurns[0], id: 'other', content: 'different' }
    studio.activeTurns.splice(1, 0, unrelated)
    await studio.regenerateFromTurn('reply')
    expect(command).toHaveBeenCalledWith('thread.send', expect.objectContaining({ content: 'original', retryTurnId: 'accepted' }))
    studio.shutdown()
  })

  it('picks up recovery metadata from history and never retries a different message if the original was deleted', async () => {
    const studio = useStudioStore()
    const reply = { ...turn, status: 'interrupted', content: 'Error: restart' }
    const other = { ...turn, id: 'other', role: 'user' as const, content: 'other', status: 'done' }
    history(2, [other, reply])
    await studio.boot()
    history(3, [other, { ...reply, recoveryForTurnId: 'gone' }])
    await studio.selectThread('th', { force: true })
    await studio.regenerateFromTurn('reply')
    expect(studio.lastError).toContain('原消息已不存在')
    expect(command.mock.calls.some(([kind]) => kind === 'thread.send')).toBe(false)
    studio.shutdown()
  })

  it('restores a pending queue entry when resync precedes its matching receipt', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(2, [])
    await studio.boot()
    studio.activeThread!.running = true
    let finish!: (value: unknown) => void
    command.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    const pending = studio.sendMessage('later')
    const id = studio.activeThread!.queue[0].id
    history(4, [], 4)
    emit(4, '__resync__')
    await vi.waitFor(() => expect(studio.projected.hydratedSeqByThread.th).toBe(4))
    finish({ queued: true, queueItemId: id })
    await pending
    expect(studio.activeThread?.queue).toEqual([{ id, content: 'later' }])
    receive({ seq: 5, kind: 'turn.queued', id: '5', threadId: 'th', payload: { id, content: 'later' }, ts })
    expect(studio.activeThread?.queue).toHaveLength(1)
  })

  it('moves an optimistic send to the queue when the receipt arrives after resync', async () => {
    const studio = useStudioStore()
    history(2, [])
    await studio.boot()
    let finish!: (value: unknown) => void
    command.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve }))
    const pending = studio.sendMessage('later')
    history(4, [], 4)
    emit(4, '__resync__')
    await vi.waitFor(() => expect(studio.projected.hydratedSeqByThread.th).toBe(4))
    finish({ queued: true, queueItemId: 'queued' })
    await pending
    expect(studio.activeTurns).toEqual([])
    expect(studio.activeThread?.queue).toEqual([{ id: 'queued', content: 'later' }])
    studio.shutdown()
  })

  it('rolls back a rejected optimistic message without affecting earlier turns', async () => {
    const studio = useStudioStore()
    history(2, [{ ...turn, content: 'earlier', status: 'done' }])
    await studio.boot()
    command.mockRejectedValueOnce(new Error('offline'))
    await expect(studio.sendMessage('failed')).rejects.toThrow('offline')
    expect(studio.activeTurns.map((t) => t.content)).toEqual(['earlier'])
    studio.shutdown()
  })

  it('keeps turns that arrived after a stale history response', async () => {
    const studio = useStudioStore()
    history(2, [])
    await studio.boot()
    emit(3, 'turn.started')
    emit(4, 'turn.text_delta', 'live')
    emit(5, 'turn.completed')
    await studio.selectThread('th', { force: true })
    expect(studio.activeTurns[0].content).toBe('live')
    studio.shutdown()
  })

  it('does not duplicate an approval already loaded in history', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    const request = {
      requestId: 'p1', title: 'demo',
      options: [{ optionId: 'allow', name: 'Allow', kind: 'allow_once' }],
    }
    history(3, [{ ...turn, permissions: [{ ...request, status: 'pending' }] }], 2)
    await studio.boot()
    receive({
      seq: 3, kind: 'turn.permission.requested', id: '3', threadId: 'th', turnId: 'reply',
      payload: request, ts,
    })
    receive({
      seq: 4, kind: 'turn.permission.resolved', id: '4', threadId: 'th', turnId: 'reply',
      payload: { requestId: 'p1', optionId: 'allow' }, ts,
    })
    expect(studio.projected.lastSeq).toBe(4)
    expect(studio.activeTurns[0].permissions?.map(p => p.status)).toEqual(['approved'])
  })

  it('keeps turns deleted while an older history request is in flight', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    const user: TurnView = { ...turn, id: 'user', role: 'user', status: 'done', content: 'hello' }
    const reply: TurnView = { ...turn, status: 'done', content: 'hi' }
    history(6, [{ ...user }, { ...reply }], 6)
    await studio.boot()
    history(6, [{ ...user }, { ...reply }], 6)
    const loading = studio.selectThread('th', { force: true })
    receive({
      seq: 7, kind: 'turn.deleted', id: '7', threadId: 'th',
      payload: { turnIds: ['reply', 'user'] }, ts,
    })
    expect(studio.activeTurns).toHaveLength(0)
    await loading
    expect(studio.activeTurns.map(t => t.id)).toEqual([])
  })

  it('refreshes plan progress after resync even when the step count stays the same', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(2, [{ ...turn, plan: [{ content: 'step', status: 'pending' }] }])
    await studio.boot()
    history(4, [{ ...turn, plan: [{ content: 'step', status: 'completed' }] }], 4)
    emit(4, '__resync__')
    await vi.waitFor(() => expect(studio.projected.hydratedSeqByThread.th).toBe(4))
    expect(studio.activeTurns[0].plan?.[0].status).toBe('completed')
  })

  it('reuses a failed send ID only until a receipt is received', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(2, [])
    await studio.boot()
    command.mockRejectedValueOnce(new Error('offline'))
    await expect(studio.sendMessage('same')).rejects.toThrow('offline')
    const id = command.mock.calls.at(-1)![1].clientId
    expect(id).toBeTruthy()
    const sent = { ...turn, id, role: 'user', status: 'done' as const, content: 'same' }
    history(3, [sent], 3)
    command.mockResolvedValueOnce({ queued: false, duplicate: true, turnId: id })
    await studio.sendMessage('same')
    expect(command.mock.calls.at(-1)![1].clientId).toBe(id)
    expect(studio.activeTurns.map(t => t.id)).toEqual([id])
    await studio.sendMessage('same')
    expect(command.mock.calls.at(-1)![1].clientId).not.toBe(id)
    expect(studio.activeTurns).toHaveLength(2)
  })

  it('keeps an acknowledged message if its HTTP response is lost', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(2, [])
    await studio.boot()
    command.mockImplementationOnce(async (_, payload) => {
      receive({
        seq: 3, kind: 'turn.user_message', id: '3', threadId: 'th', turnId: payload.clientId,
        payload: { content: payload.content }, ts,
      })
      throw new Error('lost response')
    })
    await studio.sendMessage('confirmed')
    expect(studio.activeTurns.map(t => t.content)).toEqual(['confirmed'])
  })

  it('handles an out-of-order queue receipt after the send has already started', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(2, [])
    await studio.boot()
    command.mockImplementationOnce(async (_, { clientId: id, content }) => {
      receive({ seq: 3, kind: 'turn.queued', id: '3', threadId: 'th', payload: { id, content }, ts })
      receive({ seq: 4, kind: 'turn.queue_popped', id: '4', threadId: 'th', payload: { id }, ts })
      receive({ seq: 5, kind: 'turn.user_message', id: '5', threadId: 'th', turnId: id, payload: { content }, ts })
      return { queued: true, queueItemId: id }
    })
    await studio.sendMessage('queued')
    expect(studio.activeThread?.queue).toEqual([])
    expect(studio.activeTurns.map(t => t.content)).toEqual(['queued'])
  })

  it('does not regress a plan on replay and still processes queue events', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(4, [{ ...turn, plan: [{ content: 'step', status: 'completed' }] }])
    await studio.boot()
    receive({
      seq: 3, id: '3', threadId: 'th', turnId: 'reply', kind: 'turn.plan',
      payload: [{ content: 'step', status: 'pending' }], ts,
    })
    receive({ seq: 4, id: '4', threadId: 'th', kind: 'turn.queued', payload: { id: 'q', content: 'next' }, ts })
    expect(studio.activeTurns[0].plan?.[0].status).toBe('completed')
    expect(studio.activeThread?.queue?.map(q => q.id)).toEqual(['q'])
    expect(studio.projected.lastSeq).toBe(4)
  })

  it('retains unaffected older history on the first load during a deletion', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(2, [])
    await studio.boot()
    const first = { ...turn, threadId: 'other', status: 'done' as const, id: 'kept' }
    history(2, [first, { ...first, id: 'removed' }])
    const loading = studio.selectThread('other')
    receive({ seq: 3, id: '3', kind: 'turn.deleted', threadId: 'other', turnId: 'removed', payload: {}, ts })
    for (let seq = 4; seq <= 100; seq++) emit(seq, 'thread.updated')
    await loading
    expect(studio.activeTurns.map(t => t.id)).toEqual(['kept'])
  })

  it('does not re-queue or drop a turn when a delayed queued receipt arrives after resync promoted it', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(2, [])
    await studio.boot()

    let finish!: (value: unknown) => void
    let sentClientId = ''
    command.mockImplementationOnce((_, payload: { clientId: string }) => {
      sentClientId = payload.clientId
      return new Promise((resolve) => { finish = resolve })
    })

    const pending = studio.sendMessage('promoted after resync')
    await vi.waitFor(() => expect(sentClientId).toBeTruthy())

    // Resync brings back the already-promoted user turn and empty queue.
    const committedUser: TurnView = {
      id: sentClientId, threadId: 'th', role: 'user', actorId: 'user',
      content: 'promoted after resync', status: 'done', createdAt: ts,
    }
    history(5, [committedUser], 5)
    emit(5, '__resync__')
    await vi.waitFor(() => expect(studio.projected.hydratedSeqByThread.th).toBe(5))

    // Delayed HTTP receipt still reports queued: true from the initial enqueue.
    finish({ queued: true, queueItemId: sentClientId })
    await pending

    expect(studio.activeThread?.queue || []).toEqual([])
    expect(studio.activeTurns.map((t) => t.id)).toEqual([sentClientId])
  })

  it('does not re-insert into queue when a delayed receipt has a server-assigned id already promoted or popped', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(2, [])
    await studio.boot()

    // Case 1: queued -> queue_popped -> user_message with server-assigned id !== clientId
    command.mockImplementationOnce(async (_, { content }) => {
      receive({ seq: 3, kind: 'turn.queued', id: '3', threadId: 'th', payload: { id: 'srv-q1', content }, ts })
      receive({ seq: 4, kind: 'turn.queue_popped', id: '4', threadId: 'th', payload: { id: 'srv-q1' }, ts })
      receive({ seq: 5, kind: 'turn.user_message', id: '5', threadId: 'th', turnId: 'srv-q1', payload: { content }, ts })
      return { queued: true, queueItemId: 'srv-q1' }
    })
    await studio.sendMessage('server promoted')
    expect(studio.activeThread?.queue).toEqual([])
    expect(studio.activeTurns.map((t) => t.id)).toEqual(['srv-q1'])

    // Case 2: queued item popped/cancelled before delayed HTTP receipt arrives
    command.mockImplementationOnce(async () => {
      receive({ seq: 6, kind: 'turn.queue_popped', id: '6', threadId: 'th', payload: { id: 'srv-q2' }, ts })
      return { queued: true, queueItemId: 'srv-q2' }
    })
    await studio.sendMessage('cancelled before receipt')
    expect(studio.activeThread?.queue).toEqual([])
    expect(studio.activeTurns.map((t) => t.id)).toEqual(['srv-q1'])
  })

  it('replays only the missing suffix when a first history load trails a live completion', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(2, [])
    await studio.boot()
    history(3, [{ ...turn, threadId: 'other', content: 'first' }])
    const load = studio.selectThread('other')
    const event = { ts, threadId: 'other', turnId: turn.id, id: 'event' }
    receive({ ...event, seq: 3, kind: 'turn.text_delta', payload: { text: 'first' } })
    receive({ ...event, seq: 4, kind: 'turn.text_delta', payload: { text: ' second' } })
    receive({ ...event, seq: 5, kind: 'turn.completed', payload: { status: 'done', inputTokens: 12 } })
    await load
    expect(studio.activeTurns).toHaveLength(1)
    expect(studio.activeTurns[0]).toMatchObject({ content: 'first second', status: 'done', inputTokens: 12 })
    expect(studio.projected.lastSeq).toBe(5)
    expect(studio.projected.recentEvents).toHaveLength(1)
  })

  it('drops future history cursors on journal rollback and detaches deleted threads', async ({ onTestFinished }) => {
    const studio = useStudioStore()
    onTestFinished(() => studio.shutdown())
    history(10, [{ ...turn, content: 'old' }], 10)
    await studio.boot()
    history(2, [{ ...turn, content: 'restored' }], 2)
    await studio.boot()
    expect(studio.activeTurns[0].content).toBe('restored')
    emit(3, 'thread.deleted')
    expect(studio.activeThreadId).toBe('')
    expect(studio.activeTurns).toEqual([])
  })

  it('invalidates a history GET even when its transport ignores shutdown cancellation', async () => {
    const studio = useStudioStore()
    history(2, [])
    await studio.boot()
    history(3, [{ ...turn }])
    const load = studio.selectThread('th', { force: true })
    studio.shutdown()
    await load
    expect(studio.activeTurns).toEqual([])
  })
})
