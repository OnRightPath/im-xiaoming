// @vitest-environment jsdom
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useAuthStore } from './auth'
import { useBtwStore } from './btwStore'
import { isSharedWsKey, parseSharedWsKey, sharedWsKey } from './shareModule'
import { useStageStore } from './stageStore'
import { useStudioStore } from './studio'

const apiGetMock = vi.fn()
const dispatchCommandMock = vi.fn()
let capturedStatus: (connected: boolean) => void
let capturedOnEvent: ((ev: any) => void) | null = null

vi.mock('@/kernel/protocol', () => ({
  apiGet: (...args: any[]) => apiGetMock(...args),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: any[]) => dispatchCommandMock(...args),
  SeqEventStream: vi.fn().mockImplementation((_getSeq, onEvent, onStatus) => {
    capturedStatus = onStatus
    capturedOnEvent = onEvent
    return { connect: vi.fn(), disconnect: vi.fn(), catchUpTo: vi.fn() }
  }),
}))

describe('shareModule & studio cross-tenant isolation', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    apiGetMock.mockReset()
    dispatchCommandMock.mockReset()
    capturedOnEvent = null
  })

  it('constructs and parses shared workspace keys without colliding with ws-default', () => {
    const key = sharedWsKey(2, 'ws-proj')
    expect(isSharedWsKey(key)).toBe(true)
    expect(isSharedWsKey('ws-default')).toBe(false)
    expect(parseSharedWsKey(key)).toEqual({ ownerUserId: 2, workspaceId: 'ws-proj' })
    expect(parseSharedWsKey('ws-default')).toBeNull()
  })

  it('routes relayed shared events without mutating own projected.lastSeq or usage', async () => {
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
    apiGetMock.mockImplementation((url: string) => {
      if (url === '/api/query/bootstrap') {
        return Promise.resolve({
          bootstrap: {
            seq: 10,
            workspaces: [{ id: 'ws-default', name: '默认工作区', path: '/home/bob', createdAt: '2026-01-01T00:00:00Z' }],
            threads: [],
          },
          familyMembers: [
            { id: 1, username: 'alice', displayName: 'Alice', role: 'admin' },
            { id: 2, username: 'bob', displayName: 'Bob', role: 'user' },
          ],
          ownShares: { threads: {}, workspaces: {} },
          shared: {
            workspaces: [
              {
                id: 'ws-alpha',
                name: '家庭计划',
                path: '',
                createdAt: '2026-01-01T00:00:00Z',
                ownerUserId: 1,
                ownerUsername: 'alice',
                ownerName: 'Alice',
                sharePermission: 'collaborate',
                isShared: true,
                canShare: false,
              },
            ],
            threads: [
              {
                id: 'th-shared-1',
                workspaceId: 'ws-alpha',
                workspaceName: '家庭计划',
                title: '周末旅行',
                kind: 'direct',
                agentId: 'codex',
                model: '',
                thinkingEffort: 'medium',
                autoApprove: false,
                pinned: false,
                archived: false,
                running: false,
                lastCompletedSeq: 400,
                queue: [],
                createdAt: '2026-01-01T00:00:00Z',
                updatedAt: '2026-01-01T00:00:00Z',
                ownerUserId: 1,
                ownerUsername: 'alice',
                ownerName: 'Alice',
                sharePermission: 'collaborate',
                shareSource: 'workspace',
                isShared: true,
              },
            ],
          },
          agents: [{ id: 'codex', name: 'Codex', backend: 'codex', enabled: true }],
          kernel: { tenantUserId: 2 },
        })
      }
      if (url.startsWith('/api/query/thread?')) {
        return Promise.resolve({ seq: 400, turns: [], hasMore: false })
      }
      return Promise.resolve({})
    })

    const studio = useStudioStore()
    await studio.boot()

    expect(studio.projected.lastSeq).toBe(10)
    expect(studio.familyMembers).toHaveLength(2)
    expect(studio.sharedWorkspaces).toHaveLength(1)
    expect(studio.sharedThreads).toHaveLength(1)
    expect(studio.isOwnWorkspace('ws-default')).toBe(true)
    expect(studio.isOwnWorkspace(sharedWsKey(1, 'ws-alpha'))).toBe(false)

    // Pre-existing shared thread should NOT flash as unreviewed against own lastSeq=10
    expect(studio.isThreadUnreviewed(studio.sharedThreads[0])).toBe(false)

    await studio.jumpToThread('th-shared-1')
    expect(apiGetMock).toHaveBeenCalledWith(
      expect.stringContaining('/api/query/thread?id=th-shared-1&limit=80&ownerUserId=1'),
      expect.anything(),
    )
    expect(studio.activeOwnerUserId).toBe(1)
    expect(studio.activeThreadPermission).toBe('collaborate')
    expect(studio.isActiveThreadShared).toBe(true)
    expect(studio.isActiveThreadReadOnly).toBe(false)
    expect(studio.isActiveCanvasReadOnly).toBe(false)
    expect(studio.canOpenTerminal).toBe(true)

    // Relay a shared human brainstorming message from owner's journal seq=405
    capturedOnEvent?.({
      seq: 405,
      id: 'ev-405',
      kind: 'turn.user_message',
      ownerUserId: 1,
      threadId: 'th-shared-1',
      turnId: 'turn-u1',
      actorId: 'alice',
      ts: '2026-01-02T00:00:00Z',
      payload: {
        content: '大家想去哪里玩？',
        senderUserId: 1,
        senderUsername: 'alice',
        senderName: 'Alice',
        humanOnly: true,
      },
    })

    expect(studio.projected.lastSeq).toBe(10)
    expect(studio.activeTurns).toHaveLength(1)
    expect(studio.activeTurns[0].senderName).toBe('Alice')
    expect(studio.activeTurns[0].humanOnly).toBe(true)

    // Relayed usage.recorded must be ignored and never pollute recipient's usage
    capturedOnEvent?.({
      seq: 406,
      id: 'ev-406',
      kind: 'usage.recorded',
      ownerUserId: 1,
      threadId: 'th-shared-1',
      ts: '2026-01-02T00:00:01Z',
      payload: { costUsd: 9.99, costSource: 'reported', inputTokens: 1000, outputTokens: 500 },
    })
    expect(studio.projected.usage.costTotalUsd).toBe(0)
  })

  it('enforces read-only canvas & terminal guards for view-only and thread-only shares', () => {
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
    studio.projected.workspaces = [{ id: 'ws-default', name: '默认工作区', path: '/home/bob', createdAt: '' }]
    studio.sharedState.threads = [
      {
        id: 'th-ro',
        workspaceId: 'ws-default',
        workspaceName: 'Alice 的工作区',
        title: '只读会话',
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
      {
        id: 'th-collab-thread-only',
        workspaceId: 'ws-proj-unshared',
        workspaceName: '未共享目录',
        title: '仅对话协作',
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
        sharePermission: 'collaborate',
        shareSource: 'thread',
        isShared: true,
      },
    ] as any

    studio.activeThreadId = 'th-ro'
    expect(studio.activeThreadPermission).toBe('view')
    expect(studio.isActiveThreadReadOnly).toBe(true)
    expect(studio.isActiveCanvasReadOnly).toBe(true)
    expect(studio.canOpenTerminal).toBe(false)
    expect(studio.activeWorkspace?.name).toBe('Alice 的工作区')
    expect(studio.activeWorkspace?.threadOnlyShare).toBe(true)

    studio.activeThreadId = 'th-collab-thread-only'
    expect(studio.activeThreadPermission).toBe('collaborate')
    expect(studio.isActiveThreadReadOnly).toBe(false)
    // Workspace itself is NOT shared -> canvas writes & terminal stay read-only!
    expect(studio.isActiveCanvasReadOnly).toBe(true)
    expect(studio.canOpenTerminal).toBe(false)
  })

  it('handles share.granted, share.summary.updated, and graceful share.revoked exit', async () => {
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
    apiGetMock.mockResolvedValue({
      bootstrap: {
        seq: 1,
        workspaces: [{ id: 'ws-default', name: '默认工作区', path: '/home/bob', createdAt: '' }],
        threads: [],
      },
      agents: [],
      kernel: { tenantUserId: 2 },
    })

    const studio = useStudioStore()
    const stage = useStageStore()
    const btw = useBtwStore()
    await studio.boot()

    // 1. share.granted pushes notice & inserts thread
    capturedOnEvent?.({
      seq: 0,
      id: 'ctrl-1',
      kind: 'share.granted',
      ts: '2026-01-02T00:00:00Z',
      payload: {
        targetType: 'thread',
        targetId: 'th-new',
        ownerUserId: 1,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        title: '装修预算',
        permission: 'view',
        summary: { status: 'generating', summary: '', highlights: [] },
        thread: {
          id: 'th-new',
          workspaceId: 'ws-1',
          workspaceName: '新家',
          title: '装修预算',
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
      },
    })
    expect(studio.sharedThreads.map((t) => t.id)).toContain('th-new')
    expect(studio.shareNotices[0]?.kind).toBe('granted')
    expect(studio.shareNotices[0]?.summary?.status).toBe('generating')

    // 2. share.summary.updated updates thread summary AND open notice snippet live
    capturedOnEvent?.({
      seq: 0,
      id: 'ctrl-2',
      kind: 'share.summary.updated',
      ts: '2026-01-02T00:00:05Z',
      payload: {
        targetType: 'thread',
        targetId: 'th-new',
        ownerUserId: 1,
        summary: { status: 'ready', summary: '总预算 20 万，硬装优先。', highlights: ['硬装 12 万'] },
      },
    })
    expect(studio.sharedThreadById.get('th-new')?.summary?.summary).toBe('总预算 20 万，硬装优先。')
    expect(studio.shareNotices[0]?.summary?.summary).toBe('总预算 20 万，硬装优先。')

    // 3. Open the shared thread + canvas + btw, then revoke
    studio.activeThreadId = 'th-new'
    stage.openCanvas('files')
    btw.open()
    expect(btw.isOpen).toBe(true)

    capturedOnEvent?.({
      seq: 0,
      id: 'ctrl-3',
      kind: 'share.revoked',
      ts: '2026-01-02T00:01:00Z',
      payload: {
        targetType: 'thread',
        targetId: 'th-new',
        ownerUserId: 1,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        title: '装修预算',
      },
    })
    expect(studio.sharedThreadById.has('th-new')).toBe(false)
    expect(studio.activeThreadId).toBe('')
    expect(stage.activeSpoke).toBe('none')
    expect(btw.isOpen).toBe(false)
    expect(studio.shareNotices.some((n) => n.kind === 'revoked')).toBe(true)
    // Urgent share.revoked must jump to index 0 and drop stale granted/updated notice for the same target
    expect(studio.shareNotices[0]?.kind).toBe('revoked')
    expect(studio.shareNotices.filter((n) => n.targetId === 'th-new')).toHaveLength(1)
  })

  it('sends human-only brainstorming messages without queueing behind a running agent turn', async () => {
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
    studio.sharedState.threads = [
      {
        id: 'th-brainstorm',
        workspaceId: 'ws-1',
        title: '讨论',
        kind: 'direct',
        agentId: 'codex',
        model: '',
        thinkingEffort: '',
        autoApprove: false,
        pinned: false,
        archived: false,
        running: true,
        queue: [],
        createdAt: '',
        updatedAt: '',
        ownerUserId: 1,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'collaborate',
        shareSource: 'thread',
        isShared: true,
      },
    ] as any
    studio.activeThreadId = 'th-brainstorm'
    dispatchCommandMock.mockResolvedValueOnce({ ok: true, turnId: 'u-1', humanOnly: true, queued: false })

    await studio.sendMessage('我觉得可以先看方案 A')
    expect(dispatchCommandMock).toHaveBeenCalledWith(
      'thread.send',
      expect.objectContaining({ ownerUserId: 1, threadId: 'th-brainstorm', content: '我觉得可以先看方案 A' }),
    )
    // Should be in turns directly (NOT queued) even while thread.running === true
    expect(studio.activeThread?.queue).toHaveLength(0)
    expect(studio.activeTurns.some((t) => t.content === '我觉得可以先看方案 A' && t.senderName === 'Bob')).toBe(true)
  })

  it('closes active canvas/terminal spoke when revoking an active shared workspace', async () => {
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
    apiGetMock.mockResolvedValue({
      bootstrap: {
        seq: 1,
        workspaces: [{ id: 'ws-default', name: '默认工作区', path: '/home/bob', createdAt: '' }],
        threads: [],
      },
      familyMembers: [],
      ownShares: { threads: {}, workspaces: {} },
      shared: {
        workspaces: [
          {
            id: 'ws-proj',
            name: '共享目录',
            path: '',
            createdAt: '',
            ownerUserId: 1,
            ownerUsername: 'alice',
            ownerName: 'Alice',
            sharePermission: 'collaborate',
            isShared: true,
            canShare: false,
          },
        ],
        threads: [],
      },
      agents: [],
      kernel: { tenantUserId: 2 },
    })
    const studio = useStudioStore()
    const stage = useStageStore()
    await studio.boot()

    const wsKey = sharedWsKey(1, 'ws-proj')
    studio.activeWorkspaceId = wsKey
    stage.openCanvas('terminal')
    expect(stage.activeSpoke).toBe('canvas')

    capturedOnEvent?.({
      seq: 0,
      id: 'ctrl-ws-revoke',
      kind: 'share.revoked',
      ts: '2026-01-02T00:02:00Z',
      payload: {
        targetType: 'workspace',
        targetId: 'ws-proj',
        ownerUserId: 1,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        title: '共享目录',
      },
    })

    expect(studio.activeWorkspaceId).toBe('ws-default')
    expect(stage.activeSpoke).toBe('none')
  })

  it('does not falsely mark unshared historical threads in a shared workspace as actively shared, and seeds newly created threads', async () => {
    const auth = useAuthStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      workspaceRoot: '/home/alice',
      skillsRoot: '/home/alice/.skills',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 0,
    }
    const studio = useStudioStore()
    studio.agents = [{ id: 'codex', name: 'Codex', backend: 'codex', enabled: true }]
    studio.projected.workspaces = [{ id: 'ws-proj', name: '项目', path: '/home/alice/proj', createdAt: '' }]
    studio.projected.threads = [
      {
        id: 'th-old-unshared',
        workspaceId: 'ws-proj',
        title: '历史私有会话',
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
      },
    ]
    studio.ownShares.workspaces['ws-proj'] = {
      isShared: true,
      canShare: true,
      sharedWith: [
        { userId: 2, username: 'bob', displayName: 'Bob', permission: 'collaborate', includeExistingThreads: false },
      ],
    }

    // Historical thread NOT in ownShares.threads must NOT be marked actively shared
    studio.activeThreadId = 'th-old-unshared'
    expect(studio.isThreadActivelyShared(studio.activeThread)).toBe(false)
    expect(studio.isActiveThreadShared).toBe(false)

    // Newly created thread in that already-shared workspace IS seeded as shared
    dispatchCommandMock.mockResolvedValueOnce({
      seq: 50,
      thread: {
        id: 'th-new-shared',
        workspaceId: 'ws-proj',
        title: '新对话',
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
      },
    })
    const createdId = await studio.createThread({ workspaceId: 'ws-proj' })
    expect(createdId).toBe('th-new-shared')
    expect(studio.isThreadActivelyShared(studio.threadById.get('th-new-shared'))).toBe(true)
    expect(studio.ownShares.threads['th-new-shared']?.sharedWith?.[0]?.viaWorkspace).toBe(true)

    // upsertWorkspaceShare & revokeWorkspaceShare trigger resyncShared to keep ownShares.threads exact
    apiGetMock.mockResolvedValue({
      familyMembers: [],
      ownShares: { threads: {}, workspaces: {} },
      shared: { workspaces: [], threads: [] },
    })
    dispatchCommandMock.mockResolvedValueOnce({
      ok: true,
      sharedWith: [{ userId: 2, username: 'bob', displayName: 'Bob', permission: 'view', includeExistingThreads: true }],
    })
    await studio.upsertWorkspaceShare({ workspaceId: 'ws-proj', targetUserId: 2, permission: 'view', includeExistingThreads: true })
    expect(apiGetMock).toHaveBeenCalledWith('/api/query/shared')
  })

  it('resyncs and exits removed historical thread when workspace share.updated turns includeExistingThreads off', async () => {
    vi.useFakeTimers()
    try {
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
      apiGetMock.mockImplementation((url: string) => {
        if (url === '/api/query/bootstrap') {
          return Promise.resolve({
            bootstrap: {
              seq: 1,
              workspaces: [{ id: 'ws-default', name: '默认工作区', path: '/home/bob', createdAt: '' }],
              threads: [],
            },
            familyMembers: [],
            ownShares: { threads: {}, workspaces: {} },
            shared: {
              workspaces: [
                {
                  id: 'ws-proj',
                  name: '共享目录',
                  path: '',
                  createdAt: '',
                  ownerUserId: 1,
                  ownerUsername: 'alice',
                  ownerName: 'Alice',
                  sharePermission: 'collaborate',
                  isShared: true,
                  canShare: false,
                },
              ],
              threads: [
                {
                  id: 'th-hist',
                  workspaceId: 'ws-proj',
                  title: '历史会话',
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
                  sharePermission: 'collaborate',
                  shareSource: 'workspace',
                  isShared: true,
                },
              ],
            },
            agents: [],
            kernel: { tenantUserId: 2 },
          })
        }
        if (url === '/api/query/shared') {
          return Promise.resolve({
            familyMembers: [],
            ownShares: { threads: {}, workspaces: {} },
            shared: {
              workspaces: [
                {
                  id: 'ws-proj',
                  name: '共享目录',
                  path: '',
                  createdAt: '',
                  ownerUserId: 1,
                  ownerUsername: 'alice',
                  ownerName: 'Alice',
                  sharePermission: 'collaborate',
                  isShared: true,
                  canShare: false,
                },
              ],
              threads: [],
            },
          })
        }
        return Promise.resolve({})
      })

      const studio = useStudioStore()
      const stage = useStageStore()
      await studio.boot()
      studio.activeThreadId = 'th-hist'
      stage.openCanvas('files')

      // Owner toggles includeExistingThreads from true -> false (workspace object present, includeExistingThreads: false)
      capturedOnEvent?.({
        seq: 0,
        id: 'ctrl-ws-upd',
        kind: 'share.updated',
        ts: '2026-01-02T00:05:00Z',
        payload: {
          targetType: 'workspace',
          targetId: 'ws-proj',
          ownerUserId: 1,
          ownerUsername: 'alice',
          ownerName: 'Alice',
          title: '共享目录',
          permission: 'collaborate',
          includeExistingThreads: false,
          workspace: {
            id: 'ws-proj',
            name: '共享目录',
            path: '',
            createdAt: '',
            ownerUserId: 1,
            ownerUsername: 'alice',
            ownerName: 'Alice',
            sharePermission: 'collaborate',
            isShared: true,
            canShare: false,
          },
        },
      })

      await vi.advanceTimersByTimeAsync(200)
      expect(apiGetMock).toHaveBeenCalledWith('/api/query/shared')
      expect(studio.sharedThreadById.has('th-hist')).toBe(false)
      expect(studio.activeThreadId).toBe('')
      expect(stage.activeSpoke).toBe('none')
    } finally {
      vi.useRealTimers()
    }
  })

  it('deduplicates same-target granted/updated notices and prioritizes urgent revoked notices to index 0', async () => {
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
    apiGetMock.mockResolvedValue({
      bootstrap: { seq: 1, workspaces: [{ id: 'ws-default', name: '默认工作区', path: '/home/bob', createdAt: '' }], threads: [] },
      familyMembers: [],
      ownShares: { threads: {}, workspaces: {} },
      shared: { workspaces: [], threads: [] },
      agents: [],
      kernel: { tenantUserId: 2 },
    })
    const studio = useStudioStore()
    await studio.boot()

    // 1. Grant workspace ws-1
    capturedOnEvent?.({
      seq: 0,
      id: 'n1',
      kind: 'share.granted',
      ts: '2026-01-02T00:00:00Z',
      payload: { targetType: 'workspace', targetId: 'ws-1', ownerUserId: 1, ownerName: 'Alice', title: '项目', permission: 'collaborate' },
    })
    // 2. Grant thread th-1, then update thread th-1 -> must replace in-place, not stack
    capturedOnEvent?.({
      seq: 0,
      id: 'n2',
      kind: 'share.granted',
      ts: '2026-01-02T00:00:01Z',
      payload: { targetType: 'thread', targetId: 'th-1', ownerUserId: 1, ownerName: 'Alice', title: '会话', permission: 'view' },
    })
    capturedOnEvent?.({
      seq: 0,
      id: 'n3',
      kind: 'share.updated',
      ts: '2026-01-02T00:00:02Z',
      payload: { targetType: 'thread', targetId: 'th-1', ownerUserId: 1, ownerName: 'Alice', title: '会话', permission: 'collaborate' },
    })
    expect(studio.shareNotices).toHaveLength(2)
    expect(studio.shareNotices[1]?.kind).toBe('updated')

    // 3. Revoke thread th-1 -> drops stale updated notice for th-1 and jumps to index 0 ahead of ws-1
    capturedOnEvent?.({
      seq: 0,
      id: 'n4',
      kind: 'share.revoked',
      ts: '2026-01-02T00:00:03Z',
      payload: { targetType: 'thread', targetId: 'th-1', ownerUserId: 1, ownerName: 'Alice', title: '会话' },
    })
    expect(studio.shareNotices).toHaveLength(2)
    expect(studio.shareNotices[0]).toMatchObject({ kind: 'revoked', targetId: 'th-1' })
    expect(studio.shareNotices[1]).toMatchObject({ kind: 'granted', targetId: 'ws-1' })
  })

  it('never regresses a ready share summary back to generating when fast WS summary beats HTTP response', async () => {
    const auth = useAuthStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      workspaceRoot: '/home/alice',
      skillsRoot: '/home/alice/.skills',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 0,
    }
    apiGetMock.mockResolvedValue({
      bootstrap: { seq: 10, workspaces: [{ id: 'ws-proj', name: '项目', path: '/home/alice/proj', createdAt: '' }], threads: [] },
      familyMembers: [{ id: 2, username: 'bob', displayName: 'Bob', role: 'user' }],
      ownShares: { threads: {}, workspaces: {} },
      shared: { workspaces: [], threads: [] },
      agents: [],
      kernel: { tenantUserId: 1 },
    })
    const studio = useStudioStore()
    await studio.boot()

    // 1. upsertThreadShare: WS `share.summary.updated` (`ready`, sourceSeq: 10) arrives BEFORE HTTP resolves with `generating`
    let resolveUpsert!: (v: any) => void
    dispatchCommandMock.mockImplementationOnce(
      () => new Promise((resolve) => { resolveUpsert = resolve }),
    )
    const upsertPromise = studio.upsertThreadShare({ threadId: 'th-fast', targetUserId: 2, permission: 'view' })
    capturedOnEvent?.({
      seq: 0,
      id: 'sum-fast-1',
      kind: 'share.summary.updated',
      ts: '2026-01-02T00:00:00Z',
      payload: {
        targetType: 'thread',
        targetId: 'th-fast',
        ownerUserId: 1,
        summary: { status: 'ready', summary: '快速生成的摘要', highlights: ['要点 A'], sourceSeq: 10 },
      },
    })
    resolveUpsert({
      ok: true,
      sharedWith: [{ userId: 2, username: 'bob', displayName: 'Bob', permission: 'view' }],
      summary: { status: 'generating', summary: '', highlights: [], sourceSeq: 10 },
    })
    await upsertPromise
    expect(studio.ownShares.threads['th-fast']?.summary?.status).toBe('ready')
    expect(studio.ownShares.threads['th-fast']?.summary?.summary).toBe('快速生成的摘要')

    // 2. Late owner share.granted control frame carrying `generating` must also not regress `ready`
    capturedOnEvent?.({
      seq: 0,
      id: 'ctrl-late-1',
      kind: 'share.granted',
      ts: '2026-01-02T00:00:00Z',
      payload: {
        targetType: 'thread',
        targetId: 'th-fast',
        ownerUserId: 1,
        sharedWith: [{ userId: 2, username: 'bob', displayName: 'Bob', permission: 'view' }],
        summary: { status: 'generating', summary: '', highlights: [], sourceSeq: 10 },
      },
    })
    expect(studio.ownShares.threads['th-fast']?.summary?.status).toBe('ready')

    // 3. regenerateShareSummary: optimistically flips to generating before HTTP, preserves fast WS ready over HTTP generating
    let resolveRegen!: (v: any) => void
    dispatchCommandMock.mockImplementationOnce(
      () => new Promise((resolve) => { resolveRegen = resolve }),
    )
    const regenPromise = studio.regenerateShareSummary({ targetType: 'thread', targetId: 'th-fast' })
    expect(studio.ownShares.threads['th-fast']?.summary?.status).toBe('generating')
    capturedOnEvent?.({
      seq: 0,
      id: 'sum-regen-1',
      kind: 'share.summary.updated',
      ts: '2026-01-02T00:00:01Z',
      payload: {
        targetType: 'thread',
        targetId: 'th-fast',
        ownerUserId: 1,
        summary: { status: 'ready', summary: '重新生成后的摘要', highlights: ['新要点'], sourceSeq: 10 },
      },
    })
    resolveRegen({
      ok: true,
      summary: { status: 'generating', summary: '', highlights: [], sourceSeq: 10 },
    })
    await regenPromise
    expect(studio.ownShares.threads['th-fast']?.summary?.status).toBe('ready')
    expect(studio.ownShares.threads['th-fast']?.summary?.summary).toBe('重新生成后的摘要')
  })

  it('never passes foreign shared workspaceId/threadId to /api/query/agent/meta and switches activeWorkspaceId on fork for brand-new users', async () => {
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
    apiGetMock.mockImplementation((url: string) => {
      if (url === '/api/query/bootstrap') {
        return Promise.resolve({
          bootstrap: { seq: 1, workspaces: [], threads: [] },
          familyMembers: [],
          ownShares: { threads: {}, workspaces: {} },
          shared: {
            workspaces: [
              {
                id: 'ws-admin',
                name: '家庭项目',
                path: '',
                createdAt: '',
                ownerUserId: 1,
                ownerUsername: 'alice',
                ownerName: 'Alice',
                sharePermission: 'view',
                isShared: true,
                canShare: false,
              },
            ],
            threads: [
              {
                id: 'th-admin',
                workspaceId: 'ws-admin',
                workspaceName: '家庭项目',
                title: '计划',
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
                shareSource: 'workspace',
                isShared: true,
              },
            ],
          },
          agents: [{ id: 'codex', name: 'Codex', backend: 'codex', enabled: true }],
          kernel: { tenantUserId: 2 },
        })
      }
      if (url.startsWith('/api/query/thread?')) {
        return Promise.resolve({ seq: 5, turns: [], hasMore: false })
      }
      return Promise.resolve({ meta: { agentId: 'codex' } })
    })

    const studio = useStudioStore()
    await studio.boot()

    // 1. Viewing shared thread/workspace as brand-new user with 0 own workspaces:
    // loadAgentMeta must NOT leak foreign ws-admin / th-admin into /api/query/agent/meta
    await studio.jumpToThread('th-admin')
    apiGetMock.mockClear()
    await studio.loadAgentMeta('codex', true)
    const metaCall = apiGetMock.mock.calls.find(([u]) => String(u).startsWith('/api/query/agent/meta'))
    expect(metaCall).toBeTruthy()
    expect(String(metaCall![0])).not.toContain('ws-admin')
    expect(String(metaCall![0])).not.toContain('th-admin')

    // 2. Forking shared thread before WS delivers workspace.registered for ws-default
    // must still switch activeWorkspaceId out of shared:1:ws-admin to ws-default
    dispatchCommandMock.mockResolvedValueOnce({
      seq: 2,
      thread: {
        id: 'th-bob-fork',
        workspaceId: 'ws-default',
        title: '计划 (副本)',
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
      },
    })
    const forkedId = await studio.forkSharedThread({ ownerUserId: 1, threadId: 'th-admin' })
    expect(forkedId).toBe('th-bob-fork')
    expect(studio.activeWorkspaceId).toBe('ws-default')
  })

  it('hydrates contactRequests, handles contact.* WS control frames, and clears on reset', async () => {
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
    apiGetMock.mockResolvedValue({
      bootstrap: {
        seq: 5,
        workspaces: [{ id: 'ws-default', name: '默认工作区', path: '/home/bob', createdAt: '' }],
        threads: [],
      },
      familyMembers: [],
      contactRequests: [
        { userId: 3, username: 'carol', displayName: 'Carol', note: '你好', createdAt: '2026-01-01T00:00:00Z' },
      ],
      ownShares: { threads: {}, workspaces: {} },
      shared: { workspaces: [], threads: [] },
      agents: [],
      kernel: { tenantUserId: 2 },
    })

    const studio = useStudioStore()
    await studio.boot()
    expect(studio.familyMembers).toEqual([])
    expect(studio.incomingContactRequests).toHaveLength(1)
    expect(studio.pendingContactCount).toBe(1)

    // 1. Incoming contact.requested upserts request and pushes interactive toast
    capturedOnEvent?.({
      seq: 0,
      id: 'ct-1',
      kind: 'contact.requested',
      ts: '2026-01-02T00:00:00Z',
      payload: {
        request: { userId: 1, username: 'alice', displayName: 'Alice', note: '来协作吧', createdAt: '2026-01-02T00:00:00Z' },
      },
    })
    expect(studio.pendingContactCount).toBe(2)
    expect(studio.shareNotices[0]).toMatchObject({
      kind: 'contact_request',
      ownerUserId: 1,
      ownerName: 'Alice',
    })

    // 2. contact.rejected removes request and dismisses matching toast
    capturedOnEvent?.({
      seq: 0,
      id: 'ct-2',
      kind: 'contact.rejected',
      ts: '2026-01-02T00:00:10Z',
      payload: { userId: 1 },
    })
    expect(studio.incomingContactRequests.map((r) => r.userId)).toEqual([3])
    expect(studio.shareNotices.some((n) => n.kind === 'contact_request' && n.ownerUserId === 1)).toBe(false)

    // 3. contact.accepted by OTHER user adds contact and pushes calm toast
    capturedOnEvent?.({
      seq: 0,
      id: 'ct-3',
      kind: 'contact.accepted',
      ts: '2026-01-02T00:01:00Z',
      payload: {
        contact: { id: 1, username: 'alice', displayName: 'Alice', role: 'admin' },
        acceptedByUserId: 1,
      },
    })
    expect(studio.familyMembers.map((m) => m.id)).toEqual([1])
    expect(studio.shareNotices.some((n) => n.kind === 'contact_accepted' && n.ownerName === 'Alice')).toBe(true)

    // 4. contact.accepted by SELF adds contact & removes request without pushing a self-toast
    studio.shareNotices.splice(0, studio.shareNotices.length)
    capturedOnEvent?.({
      seq: 0,
      id: 'ct-4',
      kind: 'contact.accepted',
      ts: '2026-01-02T00:01:10Z',
      payload: {
        contact: { id: 3, username: 'carol', displayName: 'Carol', role: 'user' },
        acceptedByUserId: 2,
      },
    })
    expect(studio.familyMembers.map((m) => m.id)).toEqual([1, 3])
    expect(studio.pendingContactCount).toBe(0)
    expect(studio.shareNotices).toHaveLength(0)

    // 5. contact.removed by OTHER user removes contact, strips ownShares, and pushes calm toast with captured name
    studio.ownShares.threads['th-own'] = {
      isShared: true,
      sharedWith: [{ userId: 1, username: 'alice', displayName: 'Alice', permission: 'view' }],
    }
    capturedOnEvent?.({
      seq: 0,
      id: 'ct-5',
      kind: 'contact.removed',
      ts: '2026-01-02T00:02:00Z',
      payload: { userId: 1, removedByUserId: 1 },
    })
    expect(studio.familyMembers.map((m) => m.id)).toEqual([3])
    expect(studio.ownShares.threads['th-own']?.isShared).toBe(false)
    expect(studio.shareNotices[0]).toMatchObject({
      kind: 'contact_removed',
      ownerUserId: 1,
      ownerName: 'Alice',
    })

    // 6. reset clears contacts & incoming requests
    studio.incomingContactRequests = [
      { userId: 4, username: 'dave', displayName: 'Dave', note: '', createdAt: '' },
    ]
    studio.reset()
    expect(studio.familyMembers).toEqual([])
    expect(studio.incomingContactRequests).toEqual([])
    expect(studio.pendingContactCount).toBe(0)
  })

  it('dispatches contact.request/accept/reject/remove actions and updates local state cleanly', async () => {
    const auth = useAuthStore()
    auth.user = {
      id: 1,
      username: 'alice',
      displayName: 'Alice',
      role: 'admin',
      disabled: false,
      workspaceRoot: '/home/alice',
      skillsRoot: '/home/alice/.skills',
      allowedAgents: ['*'],
      quotaLimit2h: 0,
      quotaLimitDay: 0,
    }
    apiGetMock.mockResolvedValue({})
    const studio = useStudioStore()
    studio.incomingContactRequests = [
      { userId: 2, username: 'bob', displayName: 'Bob', note: '加个联系人', createdAt: '' },
    ]

    // Auto-accepted request upserts contact and removes incoming request
    dispatchCommandMock.mockResolvedValueOnce({
      ok: true,
      autoAccepted: true,
      contact: { id: 2, username: 'bob', displayName: 'Bob', role: 'user' },
    })
    const reqRes = await studio.requestContact('bob', '好呀')
    expect(reqRes.autoAccepted).toBe(true)
    expect(studio.familyMembers.map((m) => m.id)).toEqual([2])
    expect(studio.incomingContactRequests).toEqual([])

    // Accept & reject commands apply authoritative response arrays
    studio.incomingContactRequests = [
      { userId: 3, username: 'carol', displayName: 'Carol', note: '', createdAt: '' },
      { userId: 4, username: 'dave', displayName: 'Dave', note: '', createdAt: '' },
    ]
    dispatchCommandMock.mockResolvedValueOnce({
      ok: true,
      contact: { id: 3, username: 'carol', displayName: 'Carol', role: 'user' },
      contacts: [
        { id: 2, username: 'bob', displayName: 'Bob', role: 'user' },
        { id: 3, username: 'carol', displayName: 'Carol', role: 'user' },
      ],
      incomingRequests: [{ userId: 4, username: 'dave', displayName: 'Dave', note: '', createdAt: '' }],
    })
    await studio.acceptContact(3)
    expect(studio.familyMembers.map((m) => m.id)).toEqual([2, 3])
    expect(studio.incomingContactRequests.map((r) => r.userId)).toEqual([4])

    dispatchCommandMock.mockResolvedValueOnce({ ok: true, incomingRequests: [] })
    await studio.rejectContact(4)
    expect(studio.incomingContactRequests).toEqual([])

    // Remove contact removes from list and strips mutual ownShares
    studio.ownShares.workspaces['ws-1'] = {
      isShared: true,
      canShare: true,
      sharedWith: [{ userId: 2, username: 'bob', displayName: 'Bob', permission: 'collaborate' }],
    }
    dispatchCommandMock.mockResolvedValueOnce({
      ok: true,
      contacts: [{ id: 3, username: 'carol', displayName: 'Carol', role: 'user' }],
      revokedCount: 1,
    })
    const rmRes = await studio.removeContact(2)
    expect(rmRes.revokedCount).toBe(1)
    expect(studio.familyMembers.map((m) => m.id)).toEqual([3])
    expect(studio.ownShares.workspaces['ws-1']?.isShared).toBe(false)
  })
  it('restores thread-only selection across cold starts and reloads active and inactive histories after reconnect', async () => {
    const user = { id: 2, username: 'reopen-reader', role: 'user' } as any
    useAuthStore().user = user
    const own = { id: 'personal', name: 'Home', path: '/home/bob', createdAt: '' }
    const shared = {
      workspaces: [],
      threads: ['one', 'two', 'archived'].map((id) => ({
        id, workspaceId: 'ws-default', ownerUserId: 1, shareSource: 'thread',
        sharePermission: 'collaborate', title: id, archived: id === 'archived', queue: [],
      })),
    }
    let seq = 5
    apiGetMock.mockImplementation(async (url: string) => {
      if (url === '/api/query/bootstrap') {
        return {
          bootstrap: {
            seq: 10,
            workspaces: [own, { ...own, id: 'ws-default' }, { ...own, id: 'old', archived: true }],
            threads: [{ id: 'mine', workspaceId: 'personal' }, { id: 'stranded', workspaceId: 'old' }],
          },
          shared, kernel: { tenantUserId: 2 },
        }
      }
      if (url === '/api/query/shared') return { shared }
      if (url.startsWith('/api/query/thread?')) {
        const params = new URL(url, 'https://example.org').searchParams
        const id = params.get('id')
        if (id === 'mine') return { seq: 10, turns: [] }
        expect(params.get('ownerUserId')).toBe('1')
        return { seq, turns: [{ id: id + '-msg', threadId: id, role: 'user', content: id + '-' + seq }] }
      }
      return {}
    })
    const studio = useStudioStore()
    await studio.boot()
    await studio.jumpToThread('one')
    expect(studio.activeWorkspaceId).toBe('personal')
    await studio.boot()
    expect(studio.activeThreadId).toBe('one')
    expect(studio.activeWorkspaceId).toBe('personal')
    studio.shutdown()
    setActivePinia(createPinia())
    useAuthStore().user = user
    const reopened = useStudioStore()
    await reopened.boot()
    expect(reopened.activeThreadId).toBe('one')
    expect(reopened.activeWorkspace?.threadOnlyShare).toBe(true)
    expect(reopened.allArchivedThreads.map(t => t.id)).toEqual(expect.arrayContaining(['archived', 'stranded']))
    expect(reopened.archivedWorkspaceThreads.map(t => t.id)).toEqual(['archived'])
    await reopened.jumpToThread('two')
    expect(reopened.activeTurns[0].content).toBe('two-5')
    capturedStatus(false)
    seq = 620
    capturedStatus(true)
    await vi.waitFor(() => expect(reopened.activeTurns[0].content).toBe('two-620'))
    await reopened.jumpToThread('one')
    expect(reopened.activeTurns[0].content).toBe('one-620')
    // A delta can arrive while the history GET is pending and still be queued for rendering.
    const frame = { ownerUserId: 1, threadId: 'one', turnId: 'answer', ts: '2026-01-02T00:00:00Z' }
    apiGetMock.mockImplementationOnce(async () => {
      capturedOnEvent?.({ ...frame, seq: 622, kind: 'turn.text_delta', payload: { text: ' rest' } })
      return { seq: 621, turns: [{ id: 'answer', threadId: 'one', role: 'assistant', status: 'streaming', content: 'first' }] }
    })
    await reopened.selectThread('one', { force: true })
    capturedOnEvent?.({ ...frame, seq: 623, kind: 'turn.completed', payload: { status: 'done' } })
    expect(reopened.activeTurns[0].content).toBe('first rest')
    expect(reopened.projected.lastSeq).toBe(10)
    await reopened.jumpToThread('mine')
    expect(reopened.activeThreadId).toBe('mine')
  })
})
