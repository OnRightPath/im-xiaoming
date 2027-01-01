// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises } from '@vue/test-utils'
import { nextTick } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import { describeAnchorTarget, parsePointTarget } from './types'
import { usePointing } from './usePointing'

const dispatchCommandMock = vi.fn()

vi.mock('@/kernel/protocol', () => ({
  apiGet: vi.fn().mockResolvedValue({ files: ['notes.md', 'doc.md'], diff: '@@ -1 +1 @@\n-q\n+edited' }),
  apiPost: vi.fn().mockResolvedValue({}),
  dispatchCommand: (...args: unknown[]) => dispatchCommandMock(...args),
  SeqEventStream: vi.fn().mockImplementation(() => ({ connect: vi.fn(), disconnect: vi.fn() })),
}))

describe('usePointing rollbackSnapshot workspace scoping', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    dispatchCommandMock.mockReset().mockResolvedValue({})
  })

  function seedStore() {
    const studio = useStudioStore()
    studio.projected.workspaces = [
      { id: 'ws-a', name: 'Workspace A', path: '/tmp/a', createdAt: '2026-12-12T00:00:00Z' },
      { id: 'ws-b', name: 'Workspace B', path: '/tmp/b', createdAt: '2026-12-12T00:00:00Z' },
    ]
    studio.activeWorkspaceId = 'ws-a'
    return studio
  }

  it('never restores an unlinked snapshot, including one in the active workspace', async () => {
    const studio = seedStore()
    studio.projected.snapshots = [
      { id: 'snap-a1', workspaceId: 'ws-a', beforeOid: 'aaaa111', afterOid: 'aaaa222', changedFiles: [], label: 'A', createdAt: '' },
      { id: 'snap-b1', workspaceId: 'ws-b', beforeOid: 'bbbb111', afterOid: 'bbbb222', changedFiles: [], label: 'B', createdAt: '' },
    ]

    const pointing = usePointing(() => 'notes.md', () => 'content')
    const ok = await pointing.rollbackSnapshot()
    expect(ok).toBe(false)
    expect(dispatchCommandMock).not.toHaveBeenCalled()
  })

  it('returns false when active workspace has no snapshots instead of falling back to another workspace', async () => {
    const studio = seedStore()
    studio.projected.snapshots = [
      { id: 'snap-b1', workspaceId: 'ws-b', beforeOid: 'bbbb111', afterOid: 'bbbb222', changedFiles: [], label: 'B', createdAt: '' },
    ]

    const pointing = usePointing(() => 'notes.md', () => 'content')
    const ok = await pointing.rollbackSnapshot()
    expect(ok).toBe(false)
    expect(pointing.batchError.value).toContain('未找到可撤回的快照')
    expect(dispatchCommandMock).not.toHaveBeenCalled()
  })

  it('refuses rollback when an explicit snapshotId does not exist or belongs to another workspace', async () => {
    const studio = seedStore()
    studio.projected.snapshots = [
      { id: 'snap-a1', workspaceId: 'ws-a', beforeOid: 'aaaa111', afterOid: 'aaaa222', changedFiles: [], label: 'A', createdAt: '' },
      { id: 'snap-b1', workspaceId: 'ws-b', beforeOid: 'bbbb111', afterOid: 'bbbb222', changedFiles: [], label: 'B', createdAt: '' },
    ]

    const pointing = usePointing(() => 'notes.md', () => 'content')

    expect(await pointing.rollbackSnapshot('snap-evicted')).toBe(false)
    expect(dispatchCommandMock).not.toHaveBeenCalled()

    expect(await pointing.rollbackSnapshot('snap-b1')).toBe(false)
    expect(dispatchCommandMock).not.toHaveBeenCalled()

    expect(await pointing.rollbackSnapshot('snap-a1')).toBe(false)
    expect(dispatchCommandMock).not.toHaveBeenCalled()
  })

  it('separates same-path files and keeps a legacy annotation only in its original workspace', async () => {
    const studio = seedStore()
    studio.projected.artifacts = [{ id: 'file:notes.md', workspaceId: 'ws-a', kind: 'file', title: 'notes', updatedAt: '' }]
    studio.projected.anchors = [{ id: 'first', artifactId: 'file:notes.md', kind: 'annotation', quote: 'text', status: 'open', messages: [], updatedAt: '' }]
    const pointing = usePointing(() => 'notes.md', () => 'original')
    expect(pointing.openAnchors.value).toHaveLength(1)
    studio.activeWorkspaceId = 'ws-b'
    expect(pointing.openAnchors.value).toEqual([])
    dispatchCommandMock.mockResolvedValueOnce({}).mockResolvedValueOnce({ anchor: { id: 'second' } })
    await pointing.createAnchorFromPick(
      { target: { kind: 'text', file: 'notes.md', quote: 'text' }, rect: { x: 0, y: 0 } },
      'edit',
      'edit',
    )
    expect(dispatchCommandMock).toHaveBeenLastCalledWith('anchor.create', expect.objectContaining({
      artifactId: pointing.artifactId.value,
    }))
    expect(pointing.artifactId.value).not.toBe('file:notes.md')
  })

  it('does not resolve a failed batch or attach an unrelated turn snapshot', async () => {
    const studio = seedStore()
    const pointing = usePointing(() => 'notes.md', () => 'original')
    studio.activeThreadId = 'th'
    studio.projected.anchors = [{ id: 'a', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'text', status: 'open', messages: [], updatedAt: '' }]
    studio.projected.snapshots = [{ id: 'old', threadId: 'th', turnId: 'old', workspaceId: 'ws-a', beforeOid: 'abc', afterOid: 'xyz', changedFiles: [], label: '', createdAt: '' }]
    await pointing.applyOpenBatch()
    studio.activeTurns.push({ id: 'failed', threadId: 'th', role: 'assistant', actorId: 'a', status: 'error', content: '', createdAt: '' })
    studio.lastTurnCompleted = { threadId: 'th', workspaceId: 'ws-a', turnId: 'failed', seq: 3, status: 'error', error: 'offline' }
    await nextTick()
    expect(pointing.batchError.value).toBe('offline')
    expect(dispatchCommandMock).toHaveBeenCalledTimes(1)
    await pointing.applyOpenBatch()
    studio.activeTurns.push({ id: 'new', threadId: 'th', role: 'assistant', actorId: 'a', status: 'done', content: '', createdAt: '' })
    studio.lastTurnCompleted = { threadId: 'th', workspaceId: 'ws-a', turnId: 'new', seq: 4, status: 'done' }
    await nextTick()
    expect(dispatchCommandMock.mock.calls.filter(c => c[0] === 'anchor.update')).toHaveLength(0)
    expect(pointing.beforeContent.value).toBeNull()
  })

  it('only resolves selections with matching file and removed text', async () => {
    const studio = seedStore()
    const p = usePointing(() => 'notes.md', () => 'q and keep')
    studio.activeThreadId = 'th'
    studio.projected.anchors = ['q', 'keep'].map(quote => ({
      id: quote, artifactId: p.artifactId.value, quote, kind: 'annotation', status: 'open', messages: [], updatedAt: '',
    }))
    for (const path of ['other.md', 'notes.md']) {
      await p.applyOpenBatch()
      studio.projected.snapshots = [{ id: path, threadId: 'th', turnId: path, workspaceId: 'ws-a', beforeOid: 'abc', afterOid: 'xyz', changedFiles: [path], label: '', createdAt: '' }]
      studio.activeTurns.push({ id: path, threadId: 'th', role: 'assistant', actorId: 'agent', status: 'done', content: '', createdAt: '' })
      await flushPromises()
      const updated = dispatchCommandMock.mock.calls.filter(c => c[0] === 'anchor.update')
      expect(updated.map(c => c[1].id)).toEqual(path === 'notes.md' ? ['q'] : [])
    }
  })

  it('keeps a reopened annotation open if a new edit cannot replace its old snapshot link', async () => {
    const studio = seedStore()
    studio.activeThreadId = 'th'
    const pointing = usePointing(() => 'notes.md', () => 'original')
    studio.projected.anchors = [{ id: 'a', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'text', status: 'open', snapshotId: 'old', messages: [], updatedAt: '' }]
    await pointing.applyOpenBatch()
    studio.activeTurns.push({ id: 'reply', threadId: 'th', role: 'assistant', actorId: 'a', status: 'done', content: '', createdAt: '' })
    await nextTick()
    expect(dispatchCommandMock).toHaveBeenCalledTimes(1)
    expect(pointing.batchError.value).toContain('没有新快照')
    expect(pointing.applyingBatch.value).toBe(false)
  })

  it('avoids restoring an unrelated workspace snapshot when the batch has none', async () => {
    const studio = seedStore()
    const pointing = usePointing(() => 'notes.md', () => 'content')
    studio.projected.anchors = [{ id: 'a', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'text', status: 'resolved', messages: [], updatedAt: '' }]
    studio.projected.snapshots = [{ id: 'old', workspaceId: 'ws-a', beforeOid: 'abc', afterOid: 'xyz', changedFiles: [], label: '', createdAt: '' }]
    expect(await pointing.rollbackSnapshot()).toBe(false)
    expect(dispatchCommandMock).not.toHaveBeenCalled()
  })

  it('does not resolve a queued edit on an earlier completion, and recognizes the reply in recovered history', async () => {
    const studio = seedStore()
    studio.activeThreadId = 'th'
    studio.projected.threads = [{ id: 'th', workspaceId: 'ws-a', queue: [], running: false } as any]
    const pointing = usePointing(() => 'notes.md', () => 'before')
    studio.projected.anchors = [{ id: 'edit', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'q', status: 'open', messages: [], updatedAt: '' }]
    dispatchCommandMock.mockImplementationOnce(async (_, args) => ({ queued: true, queueItemId: args.clientId }))
    await pointing.applyOpenBatch()
    const userId = dispatchCommandMock.mock.calls[0][1].clientId
    const earlier = { id: 'old', role: 'assistant', threadId: 'th', status: 'done', actorId: 'a', content: 'old', createdAt: '' }
    studio.projected.turnsByThread.th = [earlier]
    studio.lastTurnCompleted = { threadId: 'th', turnId: 'old', seq: 5, workspaceId: 'ws-a', status: 'done' }
    await nextTick()
    expect(pointing.applyingBatch.value).toBe(true)
    expect(dispatchCommandMock).toHaveBeenCalledTimes(1)
    studio.projected.snapshots = [{ id: 'correct', threadId: 'th', turnId: 'reply', workspaceId: 'ws-a', beforeOid: 'abc', afterOid: 'xyz', changedFiles: ['notes.md'], label: '', createdAt: '' }]
    studio.projected.turnsByThread.th = [earlier, { ...earlier, role: 'user', id: userId }, { ...earlier, id: 'reply' }]
    await flushPromises()
    expect(dispatchCommandMock).toHaveBeenLastCalledWith('anchor.update', { id: 'edit', status: 'resolved', snapshotId: 'correct' })
    expect(pointing.applyingBatch.value).toBe(false)
  })

  it('does not let a focused annotation roll back past a newer snapshot or restore twice', async () => {
    const studio = seedStore()
    const pointing = usePointing(() => 'notes.md', () => 'content')
    studio.projected.anchors = [{ id: 'a', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'text', status: 'resolved', snapshotId: 'old', messages: [], updatedAt: '' }]
    const old = { id: 'old', workspaceId: 'ws-a', beforeOid: 'abc', afterOid: 'xyz', changedFiles: ['notes.md', 'other.md'], label: '', createdAt: '' }
    studio.projected.snapshots = [old, { ...old, id: 'new' }]
    expect(await pointing.rollbackSnapshot('old')).toBe(false)
    expect(await pointing.rollbackSnapshot('new')).toBe(false)
    expect(dispatchCommandMock).not.toHaveBeenCalled()
    studio.projected.snapshots = [old]
    await flushPromises()
    const first = pointing.rollbackSnapshot('old')
    expect(await pointing.rollbackSnapshot('old')).toBe(false)
    expect(await first).toBe(true)
    expect(dispatchCommandMock.mock.calls[0][1].files).toEqual(['notes.md'])
    expect(dispatchCommandMock.mock.calls.map(c => c[0])).toEqual(['workspace.snapshot.restore', 'anchor.update'])
  })

  it('does not retry thread creation implicitly when starting an edit fails', async () => {
    const studio = seedStore()
    const pointing = usePointing(() => 'notes.md', () => 'content')
    studio.projected.anchors = [{ id: 'a', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'text', status: 'open', messages: [], updatedAt: '' }]
    dispatchCommandMock.mockRejectedValueOnce(new Error('offline'))
    await pointing.applyOpenBatch()
    expect(pointing.applyingBatch.value).toBe(false)
    expect(pointing.beforeContent.value).toBeNull()
    expect(dispatchCommandMock).toHaveBeenCalledTimes(1)
  })

  it('keeps the canvas open when creating a backing thread for annotations in an empty workspace', async () => {
    const studio = seedStore()
    const stage = useStageStore()
    stage.openCanvas('files')
    const pointing = usePointing(() => 'notes.md', () => 'content')
    studio.projected.anchors = [{ id: 'a', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'text', status: 'open', messages: [], updatedAt: '' }]
    dispatchCommandMock
      .mockResolvedValueOnce({ thread: { id: 'th-point', workspaceId: 'ws-a', kind: 'direct', title: '精修 · notes.md', agentId: 'codex' }, seq: 2 })
      .mockResolvedValueOnce({ queued: false, turnId: 'u-1' })
    await pointing.applyOpenBatch()
    expect(studio.activeThreadId).toBe('th-point')
    expect(stage.activeSpoke).toBe('canvas')
  })

  it('clears beforeContent and inline diff when cancelRunning aborts an active batch', async () => {
    const studio = seedStore()
    studio.activeThreadId = 'th'
    const pointing = usePointing(() => 'notes.md', () => 'before-cancel')
    studio.projected.anchors = [{ id: 'a', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'q', status: 'open', messages: [], updatedAt: '' }]
    await pointing.applyOpenBatch()
    pointing.showInlineDiff.value = true
    expect(pointing.beforeContent.value).toBe('before-cancel')

    await pointing.cancelRunning()
    expect(pointing.beforeContent.value).toBeNull()
    expect(pointing.showInlineDiff.value).toBe(false)
    expect(pointing.applyingBatch.value).toBe(false)
  })

  it('validates PointTarget variant fields strictly in parsePointTarget and localizes describeAnchorTarget', () => {
    expect(parsePointTarget({ id: '1', artifactId: 'a', kind: 'annotation', quote: 'q', status: 'open', messages: [], updatedAt: '', selector: { kind: 'text', file: 'a.ts', quote: 'hi', line: 3 } })).toEqual({ kind: 'text', file: 'a.ts', quote: 'hi', line: 3 })
    expect(parsePointTarget({ id: '2', artifactId: 'a', kind: 'annotation', quote: 'q', status: 'open', messages: [], updatedAt: '', selector: { kind: 'text', file: 'a.ts' } })).toBeNull()
    expect(parsePointTarget({ id: '3', artifactId: 'a', kind: 'annotation', quote: 'q', status: 'open', messages: [], updatedAt: '', selector: { kind: 'bbox', file: 'a.png', x: 0.1, y: 0.2, w: Number.NaN, h: 0.3 } })).toBeNull()
    expect(describeAnchorTarget({ id: '4', artifactId: 'a', kind: 'annotation', quote: 'q', status: 'open', messages: [], updatedAt: '' })).toBe('片段')
  })

  it('blocks all mutating pointing actions on view-only shared workspaces', async () => {
    const studio = seedStore()
    studio.sharedState.workspaces = [
      {
        id: 'ws-ro',
        key: 'shared:11:ws-ro',
        name: 'ReadOnly',
        path: '',
        createdAt: '',
        ownerUserId: 11,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'view',
        isShared: true,
        canShare: false,
      },
    ]
    studio.activeWorkspaceId = 'shared:11:ws-ro'
    const pointing = usePointing(() => 'doc.md', () => 'hello')
    studio.sharedState.anchors = [
      { id: 'a1', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'hello', status: 'open', messages: [], updatedAt: '' },
      { id: 'a2', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'hello', status: 'resolved', snapshotId: 's1', messages: [], updatedAt: '' },
    ]
    studio.sharedState.snapshots = [
      { id: 's1', workspaceId: 'ws-ro', beforeOid: 'aaa', afterOid: 'bbb', changedFiles: [], label: '', createdAt: '' },
    ]

    expect(await pointing.createAnchorFromPick(
      { target: { kind: 'text', file: 'doc.md', quote: 'hello' }, rect: { x: 0, y: 0 } },
      'edit',
      'try edit',
    )).toBeNull()
    await pointing.applyOpenBatch()
    await pointing.acceptAnchor('a2')
    await pointing.acceptAllResolved()
    await pointing.reopenAnchor('a2', 'again')
    await pointing.deleteAnchor('a1')
    expect(await pointing.rollbackSnapshot('s1')).toBe(false)
    expect(dispatchCommandMock).not.toHaveBeenCalled()
  })

  it('forwards ownerUserId and uses sharedState artifacts/anchors/snapshots on collaborative shared workspaces', async () => {
    const studio = seedStore()
    studio.sharedState.workspaces = [
      {
        id: 'ws-rw',
        key: 'shared:15:ws-rw',
        name: 'Collab',
        path: '',
        createdAt: '',
        ownerUserId: 15,
        ownerUsername: 'bob',
        ownerName: 'Bob',
        sharePermission: 'collaborate',
        isShared: true,
        canShare: false,
      },
    ]
    studio.activeWorkspaceId = 'shared:15:ws-rw'
    const pointing = usePointing(() => 'doc.md', () => 'hello')
    dispatchCommandMock.mockResolvedValueOnce({}).mockResolvedValueOnce({ anchor: { id: 'a-new' } })

    await pointing.createAnchorFromPick(
      { target: { kind: 'text', file: 'doc.md', quote: 'hello', line: 1 }, rect: { x: 0, y: 0 } },
      'edit',
      'polish',
    )
    expect(dispatchCommandMock).toHaveBeenNthCalledWith(1, 'artifact.upsert', expect.objectContaining({
      workspaceId: 'ws-rw',
      ownerUserId: 15,
    }))
    expect(dispatchCommandMock).toHaveBeenNthCalledWith(2, 'anchor.create', expect.objectContaining({
      ownerUserId: 15,
      note: 'polish',
    }))

    studio.sharedState.anchors = [
      { id: 'a-res', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'hello', status: 'resolved', snapshotId: 's-shared', messages: [], updatedAt: '' },
    ]
    studio.sharedState.snapshots = [
      { id: 's-shared', workspaceId: 'ws-rw', beforeOid: '111aaa', afterOid: '222bbb', changedFiles: ['doc.md'], label: '', createdAt: '' },
    ]
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    dispatchCommandMock.mockReset().mockResolvedValue({})
    await flushPromises()
    expect(await pointing.rollbackSnapshot('s-shared')).toBe(true)
    expect(dispatchCommandMock).toHaveBeenCalledWith('workspace.snapshot.restore', {
      workspaceId: 'ws-rw',
      snapshotId: 's-shared',
      targetOid: '111aaa',
      files: ['doc.md'],
      ownerUserId: 15,
    })
    expect(dispatchCommandMock).toHaveBeenCalledWith('anchor.update', {
      id: 'a-res',
      status: 'open',
      ownerUserId: 15,
    })
  })

  it('creates collaborative pointing threads in the shared workspace and prepends a callable non-isolated @agent mention in brainstorming mode', async () => {
    const studio = seedStore()
    const stage = useStageStore()
    stage.openCanvas('files')
    const auth = useAuthStore()
    auth.user = {
      id: 2,
      username: 'kid',
      displayName: 'Kid',
      role: 'user',
      disabled: false,
      workspaceRoot: '/home/kid',
      skillsRoot: '/home/kid/skills',
      allowedAgents: ['codex', 'isolated-kvm'],
      quotaLimit2h: 1,
      quotaLimitDay: 5,
    }
    studio.agents = [
      { id: 'isolated-kvm', name: 'KVM', backend: 'isolated', enabled: true },
      { id: 'claude-admin', name: 'Admin Claude', backend: 'claude', enabled: true, adminOnly: true },
      { id: 'codex', name: 'Codex', backend: 'codex', enabled: true },
    ]
    studio.sharedState.workspaces = [
      {
        id: 'ws-rw',
        key: 'shared:15:ws-rw',
        name: 'Collab',
        path: '',
        createdAt: '',
        ownerUserId: 15,
        ownerUsername: 'bob',
        ownerName: 'Bob',
        sharePermission: 'collaborate',
        isShared: true,
        canShare: false,
      },
    ]
    studio.activeWorkspaceId = 'shared:15:ws-rw'
    const pointing = usePointing(() => 'doc.md', () => 'hello')
    studio.sharedState.anchors = [
      { id: 'a-open', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'hello', status: 'open', note: 'polish', messages: [], updatedAt: '' },
    ]
    dispatchCommandMock
      .mockResolvedValueOnce({
        thread: {
          id: 'th-shared-point',
          workspaceId: 'ws-rw',
          kind: 'direct',
          title: '精修 · doc.md',
          agentId: 'codex',
          ownerUserId: 15,
          sharePermission: 'collaborate',
          isShared: true,
        },
        seq: 2,
      })
      .mockResolvedValueOnce({ queued: false, turnId: 'u-1' })

    await pointing.applyOpenBatch()

    expect(dispatchCommandMock).toHaveBeenNthCalledWith(1, 'thread.create', expect.objectContaining({
      ownerUserId: 15,
      workspaceId: 'ws-rw',
      agentId: 'codex',
    }))
    expect(dispatchCommandMock).toHaveBeenNthCalledWith(2, 'thread.send', expect.objectContaining({
      ownerUserId: 15,
      threadId: 'th-shared-point',
      content: expect.stringMatching(/^@codex /),
    }))
  })

  it('refuses to send an unmentioned pointing batch on a shared thread when no callable non-isolated agent exists', async () => {
    const studio = seedStore()
    const auth = useAuthStore()
    auth.user = {
      id: 2,
      username: 'kid',
      displayName: 'Kid',
      role: 'user',
      disabled: false,
      workspaceRoot: '/home/kid',
      skillsRoot: '/home/kid/skills',
      allowedAgents: ['isolated-kvm'],
      quotaLimit2h: 1,
      quotaLimitDay: 5,
    }
    studio.agents = [
      { id: 'isolated-kvm', name: 'KVM', backend: 'isolated', enabled: true },
      { id: 'claude-admin', name: 'Admin Claude', backend: 'claude', enabled: true, adminOnly: true },
    ]
    studio.sharedState.workspaces = [
      {
        id: 'ws-rw',
        key: 'shared:15:ws-rw',
        name: 'Collab',
        path: '',
        createdAt: '',
        ownerUserId: 15,
        ownerUsername: 'bob',
        ownerName: 'Bob',
        sharePermission: 'collaborate',
        isShared: true,
        canShare: false,
      },
    ]
    studio.sharedState.threads = [
      {
        id: 'th-shared-existing',
        workspaceId: 'ws-rw',
        title: 'Shared',
        kind: 'direct',
        agentId: 'isolated-kvm',
        model: '',
        thinkingEffort: '',
        autoApprove: false,
        pinned: false,
        archived: false,
        running: false,
        queue: [],
        updatedAt: '',
        createdAt: '',
        ownerUserId: 15,
        ownerUsername: 'bob',
        ownerName: 'Bob',
        workspaceName: 'Collab',
        sharePermission: 'collaborate',
        shareSource: 'workspace',
        isShared: true,
      },
    ]
    studio.activeWorkspaceId = 'shared:15:ws-rw'
    studio.activeThreadId = 'th-shared-existing'
    const pointing = usePointing(() => 'doc.md', () => 'hello')
    studio.sharedState.anchors = [
      { id: 'a-open', artifactId: pointing.artifactId.value, kind: 'annotation', quote: 'hello', status: 'open', note: 'polish', messages: [], updatedAt: '' },
    ]

    await pointing.applyOpenBatch()
    expect(dispatchCommandMock).not.toHaveBeenCalled()
    expect(pointing.applyingBatch.value).toBe(false)
    expect(pointing.batchError.value).toBe('提交批注失败')
  })
})
