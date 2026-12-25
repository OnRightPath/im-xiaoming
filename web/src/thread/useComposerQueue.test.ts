// @vitest-environment jsdom
import { effectScope } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { dispatchCommand } from '@/kernel/protocol'
import { useAuthStore } from '@/stores/auth'
import { useScratchStore } from '@/stores/scratchStore'
import { useStudioStore } from '@/stores/studio'
import { useComposerQueue } from './useComposerQueue'

vi.mock('@/kernel/protocol', async (load) => ({
  ...await load<typeof import('@/kernel/protocol')>(),
  dispatchCommand: vi.fn(),
}))

describe('useComposerQueue sharing guards', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.mocked(dispatchCommand).mockReset()
  })

  it('forwards ownerUserId on collaborative shared threads and blocks mutations on view-only threads', async () => {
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
    const scratch = useScratchStore()
    const flashActions: (() => Promise<void>)[] = []
    vi.spyOn(scratch, 'flash').mockImplementation((_msg, undo) => {
      if (undo) flashActions.push(undo as () => Promise<void>)
    })

    const item = { id: 'q1', content: 'next', createdAt: '' } as any
    studio.sharedState.threads = [
      {
        id: 'th-collab',
        workspaceId: 'ws-1',
        title: '协作',
        kind: 'direct',
        agentId: 'codex',
        model: '',
        thinkingEffort: '',
        autoApprove: false,
        pinned: false,
        archived: false,
        running: true,
        queue: [item],
        createdAt: '',
        updatedAt: '',
        ownerUserId: 9,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'collaborate',
        shareSource: 'workspace',
        isShared: true,
      },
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
        running: true,
        queue: [item],
        createdAt: '',
        updatedAt: '',
        ownerUserId: 9,
        ownerUsername: 'alice',
        ownerName: 'Alice',
        sharePermission: 'view',
        shareSource: 'thread',
        isShared: true,
      },
    ] as any

    const restoreDraft = vi.fn()
    const scope = effectScope()
    const q = scope.run(() => useComposerQueue(restoreDraft))!

    // Collaborate thread forwards ownerUserId on all queue commands + undo
    studio.activeThreadId = 'th-collab'
    const cmd = vi.mocked(dispatchCommand)
    cmd.mockResolvedValueOnce({ ok: true })
    await q.reviseQueue('q1', 'updated', [item])
    expect(cmd).toHaveBeenLastCalledWith('thread.queue.revise', expect.objectContaining({
      ownerUserId: 9,
      threadId: 'th-collab',
      itemId: 'q1',
      content: 'updated',
    }))

    cmd.mockResolvedValueOnce({ ok: true })
    await q.prioritizeQueueItem('q1', true)
    expect(cmd).toHaveBeenLastCalledWith('thread.queue.prioritize', {
      ownerUserId: 9,
      threadId: 'th-collab',
      itemId: 'q1',
      interrupt: true,
    })

    cmd.mockResolvedValueOnce({ ok: true })
    await q.removeQueueItem('q1')
    expect(cmd).toHaveBeenLastCalledWith('thread.queue.remove', {
      ownerUserId: 9,
      threadId: 'th-collab',
      itemId: 'q1',
    })

    cmd.mockResolvedValueOnce({ seq: 42 })
    await q.clearQueue()
    expect(cmd).toHaveBeenLastCalledWith('thread.queue.clear', {
      ownerUserId: 9,
      threadId: 'th-collab',
    })

    cmd.mockResolvedValueOnce({ review: [item] })
    await flashActions[0]?.()
    expect(cmd).toHaveBeenLastCalledWith('thread.queue.undo', {
      ownerUserId: 9,
      threadId: 'th-collab',
      seq: 42,
    })

    // View-only thread blocks every queue command
    cmd.mockClear()
    studio.activeThreadId = 'th-view'
    await q.reviseQueue('q1', 'blocked', [item])
    await q.prioritizeQueueItem('q1', false)
    await q.removeQueueItem('q1')
    await q.clearQueue()
    expect(cmd).not.toHaveBeenCalled()

    scope.stop()
  })
})
