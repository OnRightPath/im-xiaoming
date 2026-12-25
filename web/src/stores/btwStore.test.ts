// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from './auth'
import { useBtwStore } from './btwStore'
import { useStudioStore } from './studio'

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({}),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: vi.fn().mockResolvedValue({}),
  SeqEventStream: vi.fn(),
}))

function makeSseResponse(chunks: string[]) {
  const encoder = new TextEncoder()
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk))
      }
      controller.close()
    },
  })
  return new Response(stream, {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream' },
  })
}

describe('btwStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('filters callableAgents to exclude isolated, adminOnly, and disallowed agents for non-admin', () => {
    const auth = useAuthStore()
    auth.user = {
      id: 2,
      username: 'bob',
      displayName: 'Bob',
      role: 'user',
      disabled: false,
      workspaceRoot: '/home/bob',
      skillsRoot: '/home/bob/.skills',
      allowedAgents: ['codex', 'claude'],
      quotaLimit2h: 0,
      quotaLimitDay: 0,
    }
    const studio = useStudioStore()
    studio.agents = [
      { id: 'codex', name: 'Codex', backend: 'codex', enabled: true },
      { id: 'claude', name: 'Claude', backend: 'claude', enabled: true, adminOnly: true },
      { id: 'iso', name: 'IsolatedSandbox', backend: 'codex', enabled: true, sandboxId: 'kvm-1' },
      { id: 'iso-backend', name: 'IsolatedBackend', backend: 'isolated', enabled: true },
      { id: 'isolated-vm1', name: 'IsolatedPrefix', backend: 'acp', enabled: true },
      { id: 'other', name: 'Other', backend: 'gemini', enabled: true },
    ]
    const btw = useBtwStore()
    expect(btw.callableAgents.map((a) => a.id)).toEqual(['codex'])
  })

  it('streams SSE meta/delta/done without touching studio.projected', async () => {
    const auth = useAuthStore()
    auth.user = {
      id: 2,
      username: 'bob',
      displayName: 'Bob',
      role: 'user',
      disabled: false,
      workspaceRoot: '/home/bob',
      skillsRoot: '/home/bob/.skills',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 0,
    }
    const studio = useStudioStore()
    studio.agents = [{ id: 'codex', name: 'Codex', backend: 'codex', enabled: true, defaultModel: 'gpt-5' }]
    studio.projected.lastSeq = 5
    studio.sharedState.threads = [
      {
        id: 'th-view',
        workspaceId: 'ws-1',
        title: '只读',
        kind: 'direct',
        agentId: 'codex',
        model: '',
        thinkingEffort: '',
        autoApprove: false,
        pinned: false,
        archived: false,
        running: false,
        queue: [],
        createdAt: '',
        updatedAt: '',
        ownerUserId: 1,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'view',
        shareSource: 'thread',
        isShared: true,
      },
    ] as any
    studio.activeThreadId = 'th-view'

    const fetchMock = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(
      makeSseResponse([
        'event: meta\ndata: {"agentId":"codex","agentName":"Codex","model":"gpt-5"}\n\n',
        'event: delta\ndata: {"text":"这是"}\n\n',
        'event: delta\ndata: {"text":"私密回答"}\n\n',
        'event: done\ndata: {"text":"这是私密回答","durationMs":420}\n\n',
      ]),
    )

    const btw = useBtwStore()
    btw.open()
    await btw.ask('这段代码是什么意思？')

    expect(fetchMock).toHaveBeenCalledWith(
      '/api/btw/ask',
      expect.objectContaining({
        method: 'POST',
        body: expect.stringContaining('"ownerUserId":1'),
      }),
    )
    expect(btw.messages).toHaveLength(2)
    expect(btw.messages[1].content).toBe('这是私密回答')
    expect(btw.messages[1].durationMs).toBe(420)
    expect(btw.streaming).toBe(false)
    // Zero pollution of main thread journal or projection
    expect(studio.projected.lastSeq).toBe(5)
    expect(studio.activeTurns).toHaveLength(0)
  })
})
