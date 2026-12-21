// @vitest-environment jsdom
import { nextTick } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { loadWhiteboardSeed, storeWhiteboardSeed, saveUserPrefs } from '@/utils/userPrefs'
import { useAuthStore } from './auth'
import { useScratchStore } from './scratchStore'
import { useStageStore } from './stageStore'
import { useStudioStore } from './studio'
import { useUiStore } from './uiStore'

const apiGetMock = vi.fn()
const dispatchCommandMock = vi.fn()
let lastStreamOnEvent: ((ev: any) => void) | null = null
let lastStreamOnStatus: ((ok: boolean) => void) | null = null
const streamConnectMock = vi.fn()
const streamDisconnectMock = vi.fn()
const seqEventStreamCtor = vi.fn().mockImplementation((_getSeq: any, onEvent: (ev: any) => void, onStatus: (ok: boolean) => void) => {
  lastStreamOnEvent = onEvent
  lastStreamOnStatus = onStatus
  return { connect: streamConnectMock, disconnect: streamDisconnectMock }
})

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: any[]) => apiGetMock(...args),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: any[]) => dispatchCommandMock(...args),
  SeqEventStream: vi.fn().mockImplementation((...args: any[]) => seqEventStreamCtor(...args)),
}))

describe('useStudioStore + useUiStore decomposition', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    apiGetMock.mockReset()
    dispatchCommandMock.mockReset()
    streamConnectMock.mockReset()
    streamDisconnectMock.mockReset()
    seqEventStreamCtor.mockClear()
    lastStreamOnEvent = null
    lastStreamOnStatus = null
    apiGetMock.mockResolvedValue({ seq: 1, turns: [] })
    dispatchCommandMock.mockResolvedValue({})
  })

  it('keeps UI refs synchronized bidirectionally between studio facade and uiStore', () => {
    const studio = useStudioStore()
    const ui = useUiStore()
    const stage = useStageStore()

    studio.settingsOpen = true
    expect(ui.settingsOpen).toBe(true)

    ui.searchOpen = true
    expect(studio.searchOpen).toBe(true)

    studio.canvasOpen = true
    expect(stage.activeSpoke).toBe('canvas')
    expect(ui.canvasOpen).toBe(true)

    studio.activeLens = 'diff'
    expect(stage.canvasLens).toBe('diff')
    expect(ui.activeLens).toBe('diff')

    studio.canvasOpen = false
    expect(stage.activeSpoke).toBe('none')
  })

  it('opens a whiteboard from the current selection and falls back to chat when a popup is blocked', () => {
    const studio = useStudioStore()
    const stage = useStageStore()
    useAuthStore().user = { id: 8, username: 'popup' } as any
    studio.activeThreadId = 'th-1'
    studio.isMobile = true
    studio.railOpen = true
    studio.selectionDraft = { quote: 'example', sourceKind: 'thread', sourceLabel: 'Thread', artifactId: '', x: 0, y: 0 }

    studio.openWhiteboardExplain('  example  ', 'context')
    expect(stage.whiteboardSeed).toMatchObject({ quote: 'example', surroundingContext: 'context' })
    expect(studio.selectionDraft).toBeNull()
    expect(studio.railOpen).toBe(false)

    const popup = vi.spyOn(window, 'open').mockReturnValue(null)
    try {
      studio.openWhiteboardInNewTab('example', 'context')
      expect(dispatchCommandMock).toHaveBeenCalledWith('thread.send', expect.objectContaining({
        threadId: 'th-1', content: expect.stringContaining('example'), interrupt: false,
      }))
      dispatchCommandMock.mockClear()
      studio.openWhiteboardInNewTab('', '', 'existing')
      expect(dispatchCommandMock).not.toHaveBeenCalled()
    } finally {
      popup.mockRestore()
    }
  })

  it('preserves skipRestoreThread across WebSocket resync so standalone views never hijack thread selection', async () => {
    const studio = useStudioStore()
    const ts = '2026-12-12T10:00:00Z'
    let threadFetches = 0
    apiGetMock.mockImplementation((path: string) => {
      if (path === '/api/query/bootstrap') {
        return Promise.resolve({
          bootstrap: {
            seq: 1,
            workspaces: [{ id: 'ws-1', name: 'Demo', path: '/tmp/ws-1', archived: false, createdAt: ts }],
            threads: [{ id: 'th-1', workspaceId: 'ws-1', kind: 'direct', title: 'T1', agentId: 'codex', updatedAt: ts }],
          },
          agents: [{ id: 'codex', name: 'Codex' }],
        })
      }
      if (path.startsWith('/api/query/thread')) threadFetches++
      return Promise.resolve({ seq: 1, turns: [] })
    })

    await studio.boot({ skipRestoreThread: true })
    expect(studio.activeThreadId).toBe('')
    expect(threadFetches).toBe(0)

    const bootCallsBefore = apiGetMock.mock.calls.filter(([p]) => p === '/api/query/bootstrap').length
    lastStreamOnEvent!({ seq: 2, id: 'resync', kind: '__resync__', payload: {}, ts })
    await vi.waitFor(() =>
      expect(apiGetMock.mock.calls.filter(([p]) => p === '/api/query/bootstrap').length).toBe(bootCallsBefore + 1),
    )
    expect(studio.activeThreadId).toBe('')
    expect(threadFetches).toBe(0)

    studio.shutdown()
  })

  it('closes overlays in strict visual z-order via uiStore.closeTopOverlay', () => {
    const studio = useStudioStore()
    const ui = useUiStore()
    const stage = useStageStore()

    studio.searchOpen = true
    studio.settingsOpen = true
    studio.isMobile = true
    studio.railOpen = true
    stage.openCanvas('files')

    expect(ui.closeTopOverlay()).toBe(true)
    expect(studio.searchOpen).toBe(false)
    expect(studio.settingsOpen).toBe(true)

    expect(ui.closeTopOverlay()).toBe(true)
    expect(studio.settingsOpen).toBe(false)
    expect(studio.railOpen).toBe(true)

    expect(ui.closeTopOverlay()).toBe(true)
    expect(studio.railOpen).toBe(false)

    // Compact viewport closes spoke
    Object.defineProperty(window, 'innerWidth', { value: 720, configurable: true })
    expect(ui.closeTopOverlay()).toBe(true)
    expect(stage.activeSpoke).toBe('none')

    expect(ui.closeTopOverlay()).toBe(false)
  })

  it('auto-closes scratch stage when switching or creating conversations while preserving unsent draft', async () => {
    const studio = useStudioStore()
    const stage = useStageStore()
    const scratch = useScratchStore()
    const auth = useAuthStore()

    auth.user = { username: 'alice', role: 'admin' } as any
    studio.projected.workspaces = [
      { id: 'ws-1', name: 'im-xiaoming', path: '/tmp/ws-1', archived: false, createdAt: '' },
    ]
    studio.projected.threads = [
      {
        id: 'th-1',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '对话一',
        agentId: 'codex',
        updatedAt: '2026-12-11T00:00:00Z',
      } as any,
      {
        id: 'th-2',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '对话二',
        agentId: 'codex',
        updatedAt: '2026-12-11T00:01:00Z',
      } as any,
    ]
    studio.activeWorkspaceId = 'ws-1'
    studio.activeThreadId = 'th-1'

    stage.openScratch()
    scratch.composerDraft = '写了一半的灵感草稿'
    await studio.jumpToThread('th-2')

    expect(studio.activeThreadId).toBe('th-2')
    expect(stage.activeSpoke).toBe('none')
    expect(scratch.composerDraft).toBe('写了一半的灵感草稿')

    // Reopening scratch keeps the draft; clicking the already-active thread also returns to dialogue
    stage.openScratch()
    expect(scratch.composerDraft).toBe('写了一半的灵感草稿')
    await studio.jumpToThread('th-2')
    expect(stage.activeSpoke).toBe('none')
    expect(scratch.composerDraft).toBe('写了一半的灵感草稿')

    // Canvas spoke (files / terminal / diff / monitor) also closes when switching threads
    for (const lens of ['files', 'terminal', 'diff', 'monitor'] as const) {
      stage.openCanvas(lens)
      await studio.jumpToThread('th-1')
      expect(studio.activeThreadId).toBe('th-1')
      expect(stage.activeSpoke).toBe('none')
    }

    // Creating a new thread from scratch or canvas closes the spoke and preserves unsent draft
    stage.openScratch()
    dispatchCommandMock.mockResolvedValueOnce({
      thread: {
        id: 'th-3',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '新对话',
        agentId: 'codex',
        updatedAt: '2026-12-11T00:02:00Z',
      },
    })
    const createdId = await studio.createThread({ workspaceId: 'ws-1', kind: 'direct' })
    expect(createdId).toBe('th-3')
    expect(stage.activeSpoke).toBe('none')
    expect(scratch.composerDraft).toBe('写了一半的灵感草稿')

    stage.openCanvas('files')
    dispatchCommandMock.mockResolvedValueOnce({
      thread: {
        id: 'th-4',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '新对话2',
        agentId: 'codex',
        updatedAt: '2026-12-11T00:03:00Z',
      },
    })
    const createdFromCanvas = await studio.createThread({ workspaceId: 'ws-1', kind: 'direct' })
    expect(createdFromCanvas).toBe('th-4')
    expect(studio.activeThreadId).toBe('th-4')
    expect(stage.activeSpoke).toBe('none')

    // Logging out / switching account clears the unsent scratch draft
    auth.user = null
    await nextTick()
    expect(scratch.composerDraft).toBe('')
  })

  it('auto-closes all spokes (canvas, scratch, whiteboard) on thread switch, create, workspace switch, fork, or archive unless preserveSpoke is set', async () => {
    const studio = useStudioStore()
    const stage = useStageStore()

    studio.projected.workspaces = [
      { id: 'ws-1', name: 'im-xiaoming', path: '/tmp/ws-1', archived: false, createdAt: '' },
      { id: 'ws-2', name: 'other', path: '/tmp/ws-2', archived: false, createdAt: '' },
    ]
    studio.projected.threads = [
      {
        id: 'th-1',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '对话一',
        agentId: 'codex',
        updatedAt: '2026-12-11T00:00:00Z',
      } as any,
      {
        id: 'th-2',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '对话二',
        agentId: 'codex',
        updatedAt: '2026-12-11T00:01:00Z',
      } as any,
      {
        id: 'th-w2',
        workspaceId: 'ws-2',
        kind: 'direct',
        title: '其他项目对话',
        agentId: 'codex',
        updatedAt: '2026-12-11T00:02:00Z',
      } as any,
    ]
    studio.activeWorkspaceId = 'ws-1'
    studio.activeThreadId = 'th-1'

    // Clicking another conversation (same or cross-workspace) exits whiteboard, canvas, and scratch back to dialogue
    stage.openWhiteboard({ quote: '解释这个机制' })
    expect(stage.activeSpoke).toBe('whiteboard')
    await studio.jumpToThread('th-2')
    expect(studio.activeThreadId).toBe('th-2')
    expect(stage.activeSpoke).toBe('none')

    stage.openCanvas('files')
    await studio.jumpToThread('th-w2')
    expect(studio.activeWorkspaceId).toBe('ws-2')
    expect(studio.activeThreadId).toBe('th-w2')
    expect(stage.activeSpoke).toBe('none')

    // Clicking the already-active conversation also exits whiteboard or canvas back to dialogue
    stage.openWhiteboard({ quote: '再看一次' })
    await studio.jumpToThread('th-w2')
    expect(studio.activeThreadId).toBe('th-w2')
    expect(stage.activeSpoke).toBe('none')

    stage.openCanvas('files')
    await studio.jumpToThread('th-w2')
    expect(studio.activeThreadId).toBe('th-w2')
    expect(stage.activeSpoke).toBe('none')

    // Whiteboard's own backing thread creation keeps whiteboard open
    studio.activeWorkspaceId = 'ws-1'
    studio.activeThreadId = 'th-1'
    stage.openWhiteboard({ quote: '白板内部创建' })
    dispatchCommandMock.mockResolvedValueOnce({
      thread: {
        id: 'th-wb',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '白板讲解：白板内部创建',
        agentId: 'codex',
        updatedAt: '2026-12-11T00:03:00Z',
      },
    })
    const wbId = await studio.createThread({
      workspaceId: 'ws-1',
      title: '白板讲解：白板内部创建',
      persistSelection: false,
      preserveSpoke: 'whiteboard',
    })
    expect(wbId).toBe('th-wb')
    expect(studio.activeThreadId).toBe('th-wb')
    expect(stage.activeSpoke).toBe('whiteboard')

    // Clicking "new conversation" while in whiteboard exits whiteboard to the new thread
    dispatchCommandMock.mockResolvedValueOnce({
      thread: {
        id: 'th-new',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '新对话',
        agentId: 'codex',
        updatedAt: '2026-12-11T00:04:00Z',
      },
    })
    const newId = await studio.createThread({ workspaceId: 'ws-1', kind: 'direct' })
    expect(newId).toBe('th-new')
    expect(studio.activeThreadId).toBe('th-new')
    expect(stage.activeSpoke).toBe('none')

    // Switching workspace closes whiteboard, scratch, and canvas unless preserveSpoke is explicitly passed
    stage.openWhiteboard({ quote: '跨目录测试' })
    await studio.selectWorkspace('ws-2')
    expect(studio.activeWorkspaceId).toBe('ws-2')
    expect(studio.activeThreadId).toBe('th-w2')
    expect(stage.activeSpoke).toBe('none')

    stage.openScratch()
    await studio.selectWorkspace('ws-1')
    expect(studio.activeWorkspaceId).toBe('ws-1')
    expect(stage.activeSpoke).toBe('none')

    stage.openCanvas('files')
    await studio.selectWorkspace('ws-2')
    expect(studio.activeWorkspaceId).toBe('ws-2')
    expect(stage.activeSpoke).toBe('none')

    stage.openCanvas('files')
    await studio.selectWorkspace('ws-1', { preserveSpoke: 'canvas' })
    expect(studio.activeWorkspaceId).toBe('ws-1')
    expect(stage.activeSpoke).toBe('canvas')

    // Forking a thread closes any open spoke (canvas, scratch, whiteboard)
    stage.openCanvas('files')
    dispatchCommandMock.mockResolvedValueOnce({
      thread: {
        id: 'th-fork',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '分支对话',
        agentId: 'codex',
        updatedAt: '2026-12-11T00:05:00Z',
      },
    })
    expect(await studio.forkThread('turn-1')).toBe('th-fork')
    expect(studio.activeThreadId).toBe('th-fork')
    expect(stage.activeSpoke).toBe('none')

    // Archiving the active thread closes whiteboard, scratch, and canvas
    stage.openScratch()
    await studio.setThreadArchived(studio.activeThreadId, true)
    expect(stage.activeSpoke).toBe('none')

    stage.openCanvas('files')
    await studio.setThreadArchived(studio.activeThreadId, true)
    expect(stage.activeSpoke).toBe('none')

    // Clicking back to the original thread while whiteboard creation is in flight prevents focus hijack
    studio.activeThreadId = 'th-1'
    stage.openWhiteboard({ quote: '未完成的白板' })
    let finishWbCreate!: (value: unknown) => void
    dispatchCommandMock.mockReturnValueOnce(new Promise((resolve) => { finishWbCreate = resolve }))
    const pendingWb = studio.createThread({
      workspaceId: 'ws-1',
      title: '白板讲解：未完成的白板',
      persistSelection: false,
      keepWhiteboard: true,
    })
    await studio.jumpToThread('th-1')
    expect(stage.activeSpoke).toBe('none')
    finishWbCreate({
      thread: { id: 'th-wb-late', workspaceId: 'ws-1', kind: 'direct', title: '白板讲解：未完成的白板', agentId: 'codex' },
      seq: 10,
    })
    expect(await pendingWb).toBe('')
    expect(studio.activeThreadId).toBe('th-1')
    expect(stage.activeSpoke).toBe('none')

    // Starting a user "new conversation" while whiteboard creation is in flight prevents the earlier whiteboard response from hijacking focus
    studio.activeThreadId = 'th-1'
    stage.openWhiteboard({ quote: '竞态白板' })
    let finishWbRace!: (value: unknown) => void
    let finishUserCreate!: (value: unknown) => void
    dispatchCommandMock
      .mockReturnValueOnce(new Promise((resolve) => { finishWbRace = resolve }))
      .mockReturnValueOnce(new Promise((resolve) => { finishUserCreate = resolve }))
    const wbRace = studio.createThread({
      workspaceId: 'ws-1',
      title: '白板讲解：竞态白板',
      persistSelection: false,
      preserveSpoke: 'whiteboard',
    })
    const userCreate = studio.createThread({ workspaceId: 'ws-1', kind: 'direct' })
    finishWbRace({
      thread: { id: 'th-wb-race', workspaceId: 'ws-1', kind: 'direct', title: '白板讲解：竞态白板', agentId: 'codex' },
      seq: 11,
    })
    expect(await wbRace).toBe('')
    finishUserCreate({
      thread: { id: 'th-user-race', workspaceId: 'ws-1', kind: 'direct', title: '新对话', agentId: 'codex' },
      seq: 12,
    })
    expect(await userCreate).toBe('th-user-race')
    expect(studio.activeThreadId).toBe('th-user-race')
    expect(stage.activeSpoke).toBe('none')
  })

  it('coalesces WS streaming deltas per frame, flushes before turn.completed, and aborts stale thread selects', async () => {
    const studio = useStudioStore()
    lastStreamOnEvent = null
    apiGetMock.mockImplementation((path: string) => {
      if (path === '/api/query/bootstrap') {
        return Promise.resolve({
          bootstrap: {
            seq: 1,
            workspaces: [{ id: 'ws-1', name: 'Demo', path: '/tmp/ws-1', archived: false, createdAt: '' }],
            threads: [{ id: 'th-1', workspaceId: 'ws-1', kind: 'direct', title: 'T1', agentId: 'codex', updatedAt: '' }],
          },
          agents: [{ id: 'codex', name: 'Codex' }],
        })
      }
      return Promise.resolve({ seq: 1, turns: [] })
    })

    await studio.boot()
    expect(lastStreamOnEvent).toBeTruthy()
    const ts = new Date().toISOString()

    lastStreamOnEvent!({ seq: 2, id: 'e2', kind: 'turn.started', threadId: 'th-1', turnId: 't-1', actorId: 'codex', payload: {}, ts })
    lastStreamOnEvent!({ seq: 3, id: 'e3', kind: 'turn.text_delta', threadId: 'th-1', turnId: 't-1', payload: { text: 'Hello ' }, ts })
    lastStreamOnEvent!({ seq: 4, id: 'e4', kind: 'turn.text_delta', threadId: 'th-1', turnId: 't-1', payload: { text: 'world!' }, ts })
    // Buffered until rAF or next non-delta event
    expect(studio.projected.turnsByThread['th-1'][0].content).toBe('')

    // Non-delta event synchronously flushes buffered deltas in exact seq order
    lastStreamOnEvent!({ seq: 5, id: 'e5', kind: 'turn.completed', threadId: 'th-1', turnId: 't-1', payload: { status: 'done' }, ts })
    expect(studio.projected.turnsByThread['th-1'][0].content).toBe('Hello world!')
    expect(studio.projected.lastSeq).toBe(5)

    // Rapid selectThread aborts the earlier request and ignores its stale resolution
    let resolveA!: (v: any) => void
    const signals: AbortSignal[] = []
    apiGetMock.mockImplementation((path: string, opts?: { signal?: AbortSignal }) => {
      if (opts?.signal) signals.push(opts.signal)
      if (path.includes('id=th-a')) {
        return new Promise((r) => {
          resolveA = r
        })
      }
      return Promise.resolve({
        seq: 6,
        turns: [{ id: 'turn-b', threadId: 'th-b', role: 'user', actorId: 'u', content: 'from B', status: 'done', createdAt: ts }],
      })
    })
    const pA = studio.selectThread('th-a', { persist: false })
    const pB = studio.selectThread('th-b', { persist: false })
    await pB
    resolveA({
      seq: 5,
      turns: [{ id: 'turn-a', threadId: 'th-a', role: 'user', actorId: 'u', content: 'stale A', status: 'done', createdAt: ts }],
    })
    await pA
    expect(signals[0]?.aborted).toBe(true)
    expect(studio.activeThreadId).toBe('th-b')
    expect(studio.projected.turnsByThread['th-a']).toBeUndefined()
    expect(studio.projected.turnsByThread['th-b'][0].content).toBe('from B')

    studio.shutdown()
  })

  it('exposes shared store contracts (agentById, stabilized activeThreadPulse, lastTurnCompleted) and preserves cached TurnView refs', async () => {
    const studio = useStudioStore()
    lastStreamOnEvent = null
    const ts = '2026-12-11T10:00:00Z'

    apiGetMock.mockImplementation((path: string) => {
      if (path === '/api/query/bootstrap') {
        return Promise.resolve({
          bootstrap: {
            seq: 1,
            workspaces: [{ id: 'ws-1', name: 'Demo', path: '/tmp/ws-1', archived: false, createdAt: ts }],
            threads: [{ id: 'th-1', workspaceId: 'ws-1', kind: 'direct', title: 'T1', agentId: 'codex', updatedAt: ts }],
          },
          agents: [{ id: 'codex', name: 'Codex', backend: 'codex', enabled: true }],
        })
      }
      return Promise.resolve({
        seq: 1,
        turns: [{ id: 'turn-0', threadId: 'th-1', role: 'user', actorId: 'u', content: 'hi', status: 'done', createdAt: ts }],
      })
    })

    await studio.boot()

    // agentById Map<string, Agent>
    expect(studio.agentById.get('codex')?.backend).toBe('codex')

    // Re-selecting an already-hydrated thread with unchanged turns keeps exact TurnView object refs
    const initialTurnRef = studio.projected.turnsByThread['th-1'][0]
    await studio.selectThread('th-1', { persist: false })
    expect(studio.projected.turnsByThread['th-1'][0]).toBe(initialTurnRef)

    // Streaming deltas keep activeThreadPulse referentially identical once hasContent flips true
    lastStreamOnEvent!({ seq: 2, id: 'e2', kind: 'turn.started', threadId: 'th-1', turnId: 't-1', actorId: 'codex', payload: {}, ts })
    lastStreamOnEvent!({ seq: 3, id: 'e3', kind: 'turn.text_delta', threadId: 'th-1', turnId: 't-1', payload: { text: 'Hello ' }, ts })
    lastStreamOnEvent!({ seq: 4, id: 'e4', kind: 'turn.text_delta', threadId: 'th-1', turnId: 't-1', payload: { text: 'world' }, ts })
    // Trigger flush via non-delta tool event then compare pulse across more text
    lastStreamOnEvent!({ seq: 5, id: 'e5', kind: 'turn.completed', threadId: 'th-1', turnId: 't-1', payload: { status: 'done' }, ts })

    expect(studio.projected.turnsByThread['th-1'][1].hasContent).toBe(true)
    expect(studio.lastTurnCompleted).toEqual({
      seq: 5, threadId: 'th-1', workspaceId: 'ws-1', turnId: 't-1', status: 'done',
    })

    studio.reset()
    expect(studio.lastTurnCompleted).toBeNull()
  })

  it('optimistically inserts created threads without extra thread fetch, reuses hydrated cache, deduplicates agent meta, and surfaces load errors', async () => {
    const studio = useStudioStore()
    const ts = '2026-12-11T10:00:00Z'
    let metaCalls = 0
    let threadFetchCount = 0

    apiGetMock.mockImplementation((path: string) => {
      if (path === '/api/query/bootstrap') {
        return Promise.resolve({
          bootstrap: {
            seq: 10,
            workspaces: [{ id: 'ws-1', name: 'Demo', path: '/tmp/ws-1', archived: false, createdAt: ts }],
            threads: [
              { id: 'th-1', workspaceId: 'ws-1', kind: 'direct', title: 'T1', agentId: 'codex', updatedAt: ts },
              { id: 'th-err', workspaceId: 'ws-1', kind: 'direct', title: 'Broken', agentId: 'codex', updatedAt: ts },
            ],
          },
          agents: [{ id: 'codex', name: 'Codex', backend: 'codex', enabled: true }],
        })
      }
      if (path.startsWith('/api/query/agent/meta')) {
        metaCalls++
        return new Promise((resolve) =>
          setTimeout(() => resolve({ meta: { configOptions: [], modes: [], commands: [] } }), 10),
        )
      }
      if (path.includes('id=th-err')) {
        return Promise.reject(new Error('响应数据不完整，请重试'))
      }
      threadFetchCount++
      return Promise.resolve({
        seq: 10,
        turns: [{ id: 'turn-1', threadId: 'th-1', role: 'user', actorId: 'u', content: 'hello', status: 'done', createdAt: ts }],
      })
    })

    await studio.boot()
    expect(threadFetchCount).toBe(1)

    // Re-selecting already-hydrated thread reuses cache with zero network requests
    await studio.selectThread('th-1', { persist: false })
    expect(threadFetchCount).toBe(1)

    // Concurrent loadAgentMeta calls deduplicate to 1 request
    await Promise.all([studio.loadAgentMeta('codex'), studio.loadAgentMeta('codex')])
    expect(metaCalls).toBe(1)

    // Creating a new thread inserts it locally immediately and avoids redundant GET /api/query/thread
    dispatchCommandMock.mockResolvedValueOnce({
      seq: 11,
      thread: {
        id: 'th-new',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '新对话',
        agentId: 'codex',
        createdAt: '0001-01-01T00:00:00Z',
        updatedAt: '0001-01-01T00:00:00Z',
      },
    })
    const createdId = await studio.createThread({ workspaceId: 'ws-1' })
    expect(createdId).toBe('th-new')
    expect(studio.activeThreadId).toBe('th-new')
    expect(studio.activeThread?.title).toBe('新对话')
    expect(studio.projected.threads.some((t) => t.id === 'th-new')).toBe(true)
    expect(studio.projected.turnsByThread['th-new']).toEqual([])
    expect(threadFetchCount).toBe(1)

    // Failed thread load surfaces threadLoadError instead of silently showing blank welcome stage
    await studio.selectThread('th-err', { persist: false })
    expect(studio.threadLoadError).toBe('响应数据不完整，请重试')
    expect(studio.lastError).toContain('响应数据不完整')

    studio.shutdown()
  })

  it('persists per-agent defaults via user.agent_defaults.set and applies them to new threads', async () => {
    const studio = useStudioStore()
    studio.agents = [
      { id: 'codex', name: 'Codex', backend: 'codex', enabled: true, defaultModel: 'gpt-5', defaultEffort: 'medium' },
    ]
    studio.activeWorkspaceId = 'ws-1'

    dispatchCommandMock.mockResolvedValueOnce({
      ok: true,
      agentId: 'codex',
      defaultModel: 'gpt-6',
      defaultEffort: 'xhigh',
    })
    await studio.setAgentDefaults('codex', { defaultModel: 'gpt-6', defaultEffort: 'xhigh' })
    expect(dispatchCommandMock).toHaveBeenCalledWith('user.agent_defaults.set', {
      agentId: 'codex',
      defaultModel: 'gpt-6',
      defaultEffort: 'xhigh',
    })
    expect(studio.agentById.get('codex')?.defaultModel).toBe('gpt-6')
    expect(studio.agentById.get('codex')?.defaultEffort).toBe('xhigh')

    dispatchCommandMock.mockResolvedValueOnce({
      seq: 2,
      thread: {
        id: 'th-def',
        workspaceId: 'ws-1',
        kind: 'direct',
        title: '新对话',
        agentId: 'codex',
        model: 'gpt-6',
        thinkingEffort: 'xhigh',
      },
    })
    saveUserPrefs("default", { lastAutoApprove: false, agentPrefs: { codex: { autoApprove: false } } })
    await studio.createThread({ workspaceId: 'ws-1', agentId: 'codex' })
    expect(dispatchCommandMock).toHaveBeenLastCalledWith('thread.create', expect.objectContaining({
      agentId: 'codex',
      model: 'gpt-6',
      thinkingEffort: 'xhigh',
      permissionProfile: 'auto',
    }))

    saveUserPrefs("default", { workspaceApprovals: { "ws-1": "strict" } })
    dispatchCommandMock.mockResolvedValueOnce({ seq: 3 })
    await studio.createThread({ workspaceId: 'ws-1', agentId: 'codex' })
    expect(dispatchCommandMock).toHaveBeenLastCalledWith('thread.create', expect.objectContaining({
      permissionProfile: 'auto',
    }))

    studio.shutdown()
  })

  it('aborts stale boot() calls on reset/shutdown and prevents overlapping boot() from leaking streams or overwriting state', async () => {
    const studio = useStudioStore()
    const ts = '2026-12-12T10:00:00Z'

    // 1. Late bootstrap after reset() must neither mutate state nor spawn a SeqEventStream.
    let resolveUserA!: (v: any) => void
    apiGetMock.mockImplementationOnce(() => new Promise((r) => { resolveUserA = r }))
    const bootA = studio.boot()
    studio.reset()
    resolveUserA({
      bootstrap: {
        seq: 9,
        workspaces: [{ id: 'ws-a', name: 'User A', path: '/tmp/a', archived: false, createdAt: ts }],
        threads: [{ id: 'th-a', workspaceId: 'ws-a', kind: 'direct', title: 'Secret A', agentId: 'codex', updatedAt: ts }],
      },
      agents: [{ id: 'codex', name: 'Codex' }],
    })
    await bootA
    expect(studio.projected.workspaces).toEqual([])
    expect(studio.projected.threads).toEqual([])
    expect(studio.projected.lastSeq).toBe(0)
    expect(seqEventStreamCtor).not.toHaveBeenCalled()

    // 2. Overlapping boot() calls: slow boot #1 resolving after boot #2 must abort cleanly.
    let resolveFirstBoot!: (v: any) => void
    let resolveSecondBoot!: (v: any) => void
    let bootCallCount = 0
    apiGetMock.mockImplementation((path: string) => {
      if (path === '/api/query/bootstrap') {
        bootCallCount++
        if (bootCallCount === 1) return new Promise((r) => { resolveFirstBoot = r })
        return new Promise((r) => { resolveSecondBoot = r })
      }
      return Promise.resolve({ seq: 20, turns: [] })
    })

    const p1 = studio.boot()
    const p2 = studio.boot()

    resolveSecondBoot({
      bootstrap: {
        seq: 20,
        workspaces: [{ id: 'ws-2', name: 'Newer', path: '/tmp/2', archived: false, createdAt: ts }],
        threads: [{ id: 'th-2', workspaceId: 'ws-2', kind: 'direct', title: 'Current', agentId: 'codex', updatedAt: ts }],
      },
      agents: [{ id: 'codex', name: 'Codex' }],
    })
    await p2
    expect(seqEventStreamCtor).toHaveBeenCalledTimes(1)
    expect(studio.projected.lastSeq).toBe(20)
    expect(studio.projected.workspaces.map((w) => w.id)).toEqual(['ws-2'])

    resolveFirstBoot({
      bootstrap: {
        seq: 10,
        workspaces: [{ id: 'ws-1', name: 'Stale', path: '/tmp/1', archived: false, createdAt: ts }],
        threads: [{ id: 'th-1', workspaceId: 'ws-1', kind: 'direct', title: 'Stale', agentId: 'codex', updatedAt: ts }],
      },
      agents: [{ id: 'stale-agent', name: 'Stale' }],
    })
    await p1

    expect(seqEventStreamCtor).toHaveBeenCalledTimes(1)
    expect(studio.projected.lastSeq).toBe(20)
    expect(studio.projected.workspaces.map((w) => w.id)).toEqual(['ws-2'])
    expect(studio.agents.map((a) => a.id)).toEqual(['codex'])

    // 3. Shutdown while selectThread inside boot() is still awaiting must prevent stream creation.
    let resolveThreadFetch!: (v: any) => void
    apiGetMock.mockImplementation((path: string) => {
      if (path === '/api/query/bootstrap') {
        return Promise.resolve({
          bootstrap: {
            seq: 25,
            workspaces: [{ id: 'ws-2', name: 'Newer', path: '/tmp/2', archived: false, createdAt: ts }],
            threads: [{ id: 'th-2', workspaceId: 'ws-2', kind: 'direct', title: 'Current', agentId: 'codex', updatedAt: ts }],
          },
          agents: [{ id: 'codex', name: 'Codex' }],
        })
      }
      return new Promise((r) => { resolveThreadFetch = r })
    })
    const p3 = studio.boot()
    await vi.waitFor(() => expect(resolveThreadFetch).toBeTypeOf('function'))
    studio.shutdown()
    resolveThreadFetch({ seq: 25, turns: [] })
    await p3
    expect(seqEventStreamCtor).toHaveBeenCalledTimes(1)
  })

  it('invalidates stale cached threads on fresh bootstrap so WS reconnect never treats them as cacheFresh', async () => {
    const studio = useStudioStore()
    const ts = '2026-12-12T10:00:00Z'
    let serverSeq = 5
    let th2Content = 'old th-2'
    let th2Fetches = 0

    apiGetMock.mockImplementation((path: string) => {
      if (path === '/api/query/bootstrap') {
        return Promise.resolve({
          bootstrap: {
            seq: serverSeq,
            workspaces: [{ id: 'ws-1', name: 'Demo', path: '/tmp/ws-1', archived: false, createdAt: ts }],
            threads: [
              { id: 'th-1', workspaceId: 'ws-1', kind: 'direct', title: 'T1', agentId: 'codex', updatedAt: ts },
              { id: 'th-2', workspaceId: 'ws-1', kind: 'direct', title: 'T2', agentId: 'codex', updatedAt: ts },
              { id: 'th-3', workspaceId: 'ws-1', kind: 'direct', title: 'T3', agentId: 'codex', updatedAt: ts },
            ],
          },
          agents: [{ id: 'codex', name: 'Codex' }],
        })
      }
      if (path.includes('id=th-2')) {
        th2Fetches++
        return Promise.resolve({
          seq: serverSeq,
          turns: [{ id: 'u2', threadId: 'th-2', role: 'user', actorId: 'u', content: th2Content, status: 'done', createdAt: ts }],
        })
      }
      if (path.includes('id=th-3')) {
        return Promise.resolve({
          seq: 15,
          turns: [{ id: 'u3', threadId: 'th-3', role: 'user', actorId: 'u', content: 'newer th-3', status: 'done', createdAt: ts }],
        })
      }
      return Promise.resolve({
        seq: serverSeq,
        turns: [{ id: 'u1', threadId: 'th-1', role: 'user', actorId: 'u', content: 'th-1', status: 'done', createdAt: ts }],
      })
    })

    await studio.boot()
    lastStreamOnStatus?.(true)
    expect(studio.wsConnected).toBe(true)

    // Hydrate th-2 at seq 5, then switch back to th-1.
    await studio.selectThread('th-2', { persist: false })
    expect(th2Fetches).toBe(1)
    expect(studio.projected.turnsByThread['th-2'][0].content).toBe('old th-2')
    await studio.selectThread('th-1', { persist: false })

    // Simulate a thread hydrated strictly after the upcoming bootstrap cursor (seq 15 > 10).
    await studio.selectThread('th-3', { persist: false })
    await studio.selectThread('th-1', { persist: false })

    // Server advances to seq 10 with new content in th-2; direct boot() runs and WS connects.
    serverSeq = 10
    th2Content = 'fresh th-2 after reconnect'
    await studio.boot()
    lastStreamOnStatus?.(true)

    expect(studio.projected.hydratedSeqByThread['th-2']).toBeUndefined()
    expect(studio.projected.turnsByThread['th-2']).toBeUndefined()
    // th-3 was hydrated at seq 15 (> bootstrap seq 10), so it stays cached.
    expect(studio.projected.hydratedSeqByThread['th-3']).toBe(15)
    expect(studio.projected.turnsByThread['th-3'][0].content).toBe('newer th-3')

    // Selecting th-2 must refetch instead of hitting cacheFresh.
    await studio.selectThread('th-2', { persist: false })
    expect(th2Fetches).toBe(2)
    expect(studio.projected.turnsByThread['th-2'][0].content).toBe('fresh th-2 after reconnect')

    studio.shutdown()
  })

  it('clears session-local UI and ignores late command, metadata and scratch results after reset', async () => {
    const auth = useAuthStore()
    const studio = useStudioStore()
    const scratch = useScratchStore()
    auth.user = { id: 1, username: 'old' } as any
    studio.quoteInsert = 'secret'
    scratch.composerDraft = 'secret'
    studio.agentAuthNeeded.a = true
    studio.settingsAgentAuthId = 'a'
    studio.draftModel = 'model-a'
    let resolveOld!: (v: unknown) => void
    apiGetMock.mockReturnValueOnce(new Promise(resolve => { resolveOld = resolve }))
    const oldProbe = studio.loadAgentMeta('a')
    dispatchCommandMock.mockResolvedValueOnce({ thread: { id: 'old' } })
    const create = studio.createThread({ workspaceId: 'ws' })
    const promote = scratch.promoteToDialogue({ id: 's', content: 'private', status: 'open' } as any, true)
    const defaults = studio.setAgentDefaults('a', { defaultModel: 'private' })
    studio.reset()
    auth.user = { id: 2, username: 'new' } as any
    let resolveNew!: (v: unknown) => void
    apiGetMock.mockReturnValueOnce(new Promise(resolve => { resolveNew = resolve }))
    const newProbe = studio.loadAgentMeta('a')
    resolveOld({ meta: { agentId: 'a', currentMode: 'old' } })
    await Promise.all([oldProbe, create, promote, defaults])
    expect(studio.probingAgent).toBe(true)
    expect(studio.agentMetaById).toEqual({})
    expect(studio.agentAuthNeeded).toEqual({})
    expect(studio.settingsAgentAuthId).toBe('')
    expect(studio.quoteInsert).toBe('')
    expect(studio.draftModel).toBe('')
    expect(studio.getAgentPref('a')).toEqual({})
    expect(studio.projected.threads).toEqual([])
    expect(scratch.composerDraft).toBe('')
    expect(dispatchCommandMock).toHaveBeenCalledTimes(3)
    resolveNew({ meta: { agentId: 'a', currentMode: 'new' } })
    await newProbe
    expect(studio.probingAgent).toBe(false)
    expect(studio.agentMetaById.a.currentMode).toBe('new')
  })

  it('does not restore a user from a delayed auth hydration after logout', async () => {
    const auth = useAuthStore()
    apiGetMock.mockResolvedValueOnce({ user: { id: 9, username: 'old' } })
    const hydration = auth.hydrate()
    await auth.logout()
    await hydration
    expect(auth.user).toBeNull()
    expect(auth.ready).toBe(true)
  })

  it('isolates whiteboard seeds by signed-in account and enforces expiry on read', () => {
    const auth = useAuthStore()
    auth.user = { id: 5, username: 'first' } as any
    const seed = { quote: 'private', workspaceId: 'ws', agentId: 'a', createdAt: Date.now() }
    const sid = storeWhiteboardSeed(seed)
    expect(loadWhiteboardSeed(sid)?.quote).toBe('private')
    expect(loadWhiteboardSeed(storeWhiteboardSeed({ ...seed, createdAt: 1 }))).toBeNull()
    auth.user = { id: 6, username: 'second' } as any
    expect(loadWhiteboardSeed(sid)).toBeNull()
  })

  it('probes the selected model and ignores late reasoning options from another model', async () => {
    const studio = useStudioStore()
    studio.agents = [{ id: 'relay', name: 'Relay', backend: 'codex', enabled: true, defaultModel: 'model-a' }]
    studio.draftAgentId = 'relay'
    let finish!: (v: unknown) => void
    apiGetMock.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    const old = studio.loadAgentMeta('relay')
    expect(apiGetMock.mock.calls[0][0]).toContain('&model=model-a')

    studio.draftModel = 'model-b'
    const effort = { id: 'reasoning_effort', currentValue: 'high', options: [{ value: 'high', name: 'High' }] }
    apiGetMock.mockResolvedValueOnce({ meta: { agentId: 'relay', configOptions: [effort] } })
    await studio.loadAgentMeta('relay')
    expect(apiGetMock.mock.calls[1][0]).toContain('&model=model-b')
    finish({ meta: { agentId: 'relay', configOptions: [] } })
    await old
    expect(studio.activeAgentMeta?.configOptions).toEqual([effort])
    await studio.loadAgentMeta('relay')
    expect(apiGetMock).toHaveBeenCalledTimes(2)

    studio.draftModel = ''
    expect(studio.activeAgentMeta).toBeNull()
    apiGetMock.mockResolvedValueOnce({ meta: { agentId: 'relay', configOptions: [] } })
    await studio.loadAgentMeta('relay')
    expect(apiGetMock).toHaveBeenCalledTimes(3)
    expect(studio.activeAgentMeta?.configOptions).toEqual([])
  })

  it('keeps model choices visible across switches and refreshes older threads without reusing commands', async () => {
    const studio = useStudioStore()
    studio.draftAgentId = 'agent'
    studio.draftModel = 'm1'
    const meta = (model: string) => ({
      agentId: 'agent',
      configOptions: [{ id: 'model', currentValue: model, options: [{ value: 'm1' }, { value: 'm2' }] }],
      commands: [{ name: 'only-' + model }],
    })
    apiGetMock.mockResolvedValueOnce({ meta: meta('m1') })
    await studio.loadAgentMeta('agent')
    studio.draftModel = 'm2'
    let resolve!: (v: unknown) => void
    apiGetMock.mockReturnValueOnce(new Promise(r => { resolve = r }))
    const switching = studio.loadAgentMeta('agent')
    expect(studio.activeAgentMeta?.configOptions?.[0]?.options).toHaveLength(2)
    expect(studio.activeAgentMeta?.commands).toBeUndefined()
    expect(studio.probingAgent).toBe(false)
    resolve({ meta: meta('m2') })
    await switching
    studio.draftModel = 'm1'
    await studio.loadAgentMeta('agent')
    expect(apiGetMock).toHaveBeenCalledTimes(2)
    expect(studio.activeAgentMeta?.commands?.[0]?.name).toBe('only-m1')
    apiGetMock.mockResolvedValueOnce({ meta: meta('m1') })
    await studio.loadAgentMeta('agent', false, true)
    expect(apiGetMock.mock.lastCall?.[0]).not.toContain('force=1')
    apiGetMock.mockResolvedValueOnce({ meta: meta('m1') })
    await studio.loadAgentMeta('agent', true)
    expect(apiGetMock.mock.lastCall?.[0]).toContain('force=1')
  })

  it('shows soft-expired models while awaiting the server refresh and expires hard-old options', async () => {
    const studio = useStudioStore()
    studio.draftAgentId = 'agent'
    let resolve!: (v: unknown) => void
    apiGetMock.mockResolvedValueOnce({ meta: { agentId: 'agent', refreshing: true, currentMode: 'stale' } })
      .mockReturnValueOnce(new Promise(r => { resolve = r }))
    const refreshing = studio.loadAgentMeta('agent')
    await nextTick()
    expect(studio.activeAgentMeta?.currentMode).toBe('stale')
    expect(studio.probingAgent).toBe(false)
    expect(apiGetMock.mock.lastCall?.[0]).toContain('wait=1')
    resolve({ meta: { agentId: 'agent', currentMode: 'fresh' } })
    await refreshing
    expect(studio.activeAgentMeta?.currentMode).toBe('fresh')
    const now = Date.now()
    const spy = vi.spyOn(Date, 'now').mockReturnValue(now + 61 * 60_000)
    try {
      apiGetMock.mockResolvedValueOnce({ meta: { agentId: 'agent', currentMode: 'new' } })
      const expired = studio.loadAgentMeta('agent')
      expect(studio.probingAgent).toBe(true)
      await expired
      expect(studio.activeAgentMeta?.currentMode).toBe('new')
    } finally {
      spy.mockRestore()
    }
  })

  it('reloads the selected model when a manual refresh finishes after a switch', async () => {
    const studio = useStudioStore()
    studio.draftAgentId = 'agent'
    studio.draftModel = 'm2'
    apiGetMock.mockResolvedValueOnce({ meta: { agentId: 'agent', currentMode: 'old' } })
    await studio.loadAgentMeta('agent')
    studio.draftModel = 'm1'
    let finish!: (v: unknown) => void
    apiGetMock.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    const refresh = studio.loadAgentMeta('agent', true)
    studio.draftModel = 'm2'
    apiGetMock.mockResolvedValueOnce({ meta: { agentId: 'agent', currentMode: 'updated' } })
    finish({ meta: { agentId: 'agent', currentMode: 'other-model' } })
    await refresh
    await nextTick()
    expect(apiGetMock.mock.lastCall?.[0]).toContain('model=m2')
    expect(studio.activeAgentMeta?.currentMode).toBe('updated')
  })

  it('keeps the latest force refresh and discards old workspace metadata', async () => {
    const studio = useStudioStore()
    studio.projected.workspaces = ['a', 'b'].map(id => ({ id, name: id, path: '/', createdAt: '' }))
    studio.activeWorkspaceId = 'a'
    studio.draftAgentId = 'agent'
    let finish!: (v: unknown) => void
    apiGetMock.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    const old = studio.loadAgentMeta('agent')
    apiGetMock.mockResolvedValueOnce({ meta: { agentId: 'agent', currentMode: 'latest' } })
    await studio.loadAgentMeta('agent', true)
    finish({ authRequired: true })
    await old
    expect(studio.activeAgentMeta?.currentMode).toBe('latest')
    studio.activeWorkspaceId = 'b'
    expect(studio.activeAgentMeta).toBeNull()
  })

  it('drops a workspace-specific authentication warning when switching workspaces', async () => {
    const studio = useStudioStore()
    studio.projected.workspaces = ['a', 'b'].map(id => ({ id, name: id, path: '/' + id, createdAt: '' }))
    studio.activeWorkspaceId = 'a'
    apiGetMock.mockResolvedValueOnce({ authRequired: true })
    await studio.loadAgentMeta('agent')
    expect(studio.agentAuthNeeded.agent).toBe(true)
    studio.activeWorkspaceId = 'b'
    expect(studio.agentAuthNeeded.agent).toBeUndefined()
  })

  it('retains a completed creation without reselecting the workspace the user left', async () => {
    const studio = useStudioStore()
    studio.projected.workspaces = ['a', 'b'].map(id => ({ id, name: id, path: '/' + id, createdAt: '' }))
    studio.activeWorkspaceId = 'a'
    let finish!: (value: unknown) => void
    dispatchCommandMock.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
    const pending = studio.createThread({ workspaceId: 'a' })
    await studio.selectWorkspace('b')
    finish({ thread: { id: 'late', workspaceId: 'a' }, seq: 1 })
    expect(await pending).toBe('')
    expect(studio.activeWorkspaceId).toBe('b')
    expect(studio.activeThreadId).toBe('')
    expect(studio.threadById.get('late')?.workspaceId).toBe('a')
  })

  it('refuses bootstrap data for another account after a cookie switch', async () => {
    const studio = useStudioStore()
    const auth = useAuthStore()
    auth.user = { id: 5, username: 'first' } as any
    apiGetMock.mockResolvedValueOnce({
      bootstrap: { seq: 11, workspaces: [{ id: 'other' }] }, kernel: { tenantUserId: 6 },
    })
    await studio.boot()
    expect(auth.user).toBeNull()
    expect(studio.projected.workspaces).toEqual([])
    expect(streamConnectMock).not.toHaveBeenCalled()
    auth.user = { id: 5, username: 'first' } as any
    apiGetMock.mockResolvedValueOnce({ bootstrap: { seq: 11 }, kernel: { tenantUserId: 6 } })
    await expect(studio.boot({ skipRestoreThread: true })).rejects.toMatchObject({ name: 'AbortError' })
  })
})
