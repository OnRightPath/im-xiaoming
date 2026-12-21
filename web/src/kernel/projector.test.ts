import { describe, expect, it } from 'vitest'
import { createEmptyState, recomputeUsageWindows, reduceEvent } from './projector'
import { renderMarkdown } from './markdown'

describe('Event-Sourced Client Projector', () => {
  it('replays approval profiles and clears them on legacy approval updates', () => {
    const state = createEmptyState()
    const base = { threadId: 'th', ts: new Date().toISOString() }
    reduceEvent(state, { ...base, seq: 1, id: '1', kind: 'thread.created',
      payload: { id: 'th', workspaceId: 'ws', agentId: 'a', kind: 'direct', permissionProfile: 'daily' } })
    expect(state.threads[0].permissionProfile).toBe('daily')
    reduceEvent(state, { ...base, seq: 2, id: '2', kind: 'thread.updated',
      payload: { autoApprove: false, permissionProfile: 'trusted' } })
    expect(state.threads[0].permissionProfile).toBe('trusted')
    reduceEvent(state, { ...base, seq: 3, id: '3', kind: 'thread.updated', payload: { autoApprove: false } })
    expect(state.threads[0].permissionProfile).toBeUndefined()
  })

  it('keeps background output live until completion and ignores stale activity', () => {
    const state = createEmptyState()
    let seq = 0
    const base = { threadId: 'th', turnId: 'reply', actorId: 'agent', ts: '2026-12-16T00:00:00Z' }
    function nextEvent() {
      return { ...base, seq: ++seq, id: String(seq) }
    }
    reduceEvent(state, { ...nextEvent(), kind: 'thread.created', payload: { id: 'th', workspaceId: 'ws', kind: 'direct', agentId: 'agent', queue: [] } })
    reduceEvent(state, { ...nextEvent(), kind: 'turn.started', payload: {} })
    reduceEvent(state, { ...nextEvent(), kind: 'turn.background', payload: {} })
    reduceEvent(state, { ...nextEvent(), kind: 'turn.text_delta', payload: { text: 'late' } })
    const turn = state.turnsByThread.th[0]
    expect(turn).toMatchObject({ background: true, status: 'streaming', content: 'late' })
    expect(state.threads[0].running).toBe(true)
    reduceEvent(state, { ...nextEvent(), kind: 'turn.completed', payload: { status: 'paused' } })
    reduceEvent(state, { ...nextEvent(), kind: 'turn.background', payload: {} })
    expect(turn).toMatchObject({ background: false, status: 'paused' })
    expect(state.threads[0]).toMatchObject({ running: false, lastCompletedStatus: 'paused' })
  })

  it('keeps the latest context reading when a reply is interrupted', () => {
    const state = createEmptyState()
    const base = { threadId: 'thread', turnId: 'reply', actorId: 'agent', ts: new Date().toISOString() }
    reduceEvent(state, { ...base, seq: 0, id: 'thread-created', kind: 'thread.created', payload: { id: 'thread', workspaceId: 'ws', title: 'Thread', kind: 'direct', agentId: 'agent', queue: [] } })
    reduceEvent(state, { ...base, seq: 1, id: 'start', kind: 'turn.started', payload: {} })
    reduceEvent(state, { ...base, seq: 2, id: 'reading', kind: 'turn.context', payload: { contextUsed: 64, contextSize: 100 } })
    expect(state.turnsByThread.thread[0]).toMatchObject({ status: 'streaming', contextUsed: 64 })
    reduceEvent(state, { ...base, seq: 3, id: 'stop', kind: 'turn.completed', payload: { status: 'cancelled' } })
    expect(state.turnsByThread.thread[0]).toMatchObject({ status: 'cancelled', contextUsed: 64, contextSize: 100 })
    expect(state.usage.tokensTotal).toBe(0)
  })

  it('deterministically projects thread, streaming turn, snapshot, anchor, and learn events', () => {
    const state = createEmptyState()
    const ts = new Date().toISOString()

    expect(
      reduceEvent(state, {
        seq: 1,
        id: 'e1',
        kind: 'workspace.registered',
        workspaceId: 'ws-1',
        payload: { id: 'ws-1', name: 'Demo', path: '/tmp/demo' },
        ts,
      }),
    ).toBe('applied')

    reduceEvent(state, {
      seq: 2,
      id: 'e2',
      kind: 'thread.created',
      workspaceId: 'ws-1',
      threadId: 'th-1',
      payload: { id: 'th-1', workspaceId: 'ws-1', title: 'Test', kind: 'group', agentId: 'pilot', groupMembers: ['pilot', 'critic'] },
      ts,
    })

    reduceEvent(state, {
      seq: 3,
      id: 'e3',
      kind: 'thread.updated',
      threadId: 'th-1',
      payload: { groupMode: 'host', groupHostId: 'pilot', acpSessions: { pilot: 's1', critic: 's2' } },
      ts,
    })

    reduceEvent(state, {
      seq: 4,
      id: 'e4',
      kind: 'turn.started',
      threadId: 'th-1',
      turnId: 't-1',
      actorId: 'pilot',
      payload: { actorName: 'Studio Pilot', model: 'studio-pro' },
      ts,
    })

    reduceEvent(state, {
      seq: 5,
      id: 'e5',
      kind: 'turn.text_delta',
      threadId: 'th-1',
      turnId: 't-1',
      payload: { text: 'Hello ' },
      ts,
    })

    reduceEvent(state, {
      seq: 6,
      id: 'e6',
      kind: 'turn.permission.resolved',
      threadId: 'th-1',
      turnId: 't-1',
      payload: { requestId: 'req-auto', toolCallId: 'tc-1', title: 'Read file', optionId: 'allow_once', auto: true },
      ts,
    })

    reduceEvent(state, {
      seq: 7,
      id: 'e7',
      kind: 'turn.completed',
      threadId: 'th-1',
      turnId: 't-1',
      payload: { status: 'done', outputTokens: 120, contextUsed: 3000, contextSize: 10000, costUsd: 0.002 },
      ts,
    })

    expect(state.lastSeq).toBe(7)
    expect(state.turnsByThread['th-1'][0]).toMatchObject({ contextUsed: 3000, contextSize: 10000 })
    expect(state.threads[0].groupMode).toBe('host')
    expect(state.threads[0].acpSessions).toEqual({ pilot: 's1', critic: 's2' })
    expect(state.threads[0].lastCompletedSeq).toBe(7)
    expect(state.threads[0].lastCompletedAt).toBe(ts)
    expect(state.threads[0].lastCompletedStatus).toBe('done')
    expect(state.turnsByThread['th-1'][0].permissions?.[0].status).toBe('approved')

    // Duplicate seq is ignored
    expect(reduceEvent(state, { seq: 7, id: 'dup', kind: 'turn.text_delta', payload: { text: '!' }, ts })).toBe('ignored')

    // Seq gap (7 -> 9) triggers explicit resync instead of silent data loss
    expect(reduceEvent(state, { seq: 9, id: 'gap', kind: 'turn.text_delta', payload: { text: '!' }, ts })).toBe('gap')
    expect(state.lastSeq).toBe(7)

    // Control resync frame also signals gap
    expect(reduceEvent(state, { seq: 99, id: 'r', kind: '__resync__', payload: {}, ts })).toBe('gap')
  })

  it('decays 2h and 24h rolling usage windows cleanly', () => {
    const state = createEmptyState()
    const now = Date.now()
    const threeHoursAgo = new Date(now - 3 * 60 * 60 * 1000).toISOString()
    const fiveMinAgo = new Date(now - 5 * 60 * 1000).toISOString()

    reduceEvent(state, {
      seq: 1,
      id: 'u1',
      kind: 'usage.recorded',
      payload: { costUsd: 1.5, costSource: 'estimated', tokensReported: true, inputTokens: 100, outputTokens: 50 },
      ts: threeHoursAgo,
    })
    reduceEvent(state, {
      seq: 2,
      id: 'u2',
      kind: 'usage.recorded',
      payload: { costUsd: 0.5, costSource: 'reported', tokensReported: true, inputTokens: 100, outputTokens: 50 },
      ts: fiveMinAgo,
    })
    recomputeUsageWindows(state, now)
    expect(state.usage.cost2hUsd).toBeCloseTo(0.5)
    expect(state.usage.costDailyUsd).toBeCloseTo(2.0)
    expect(state.usage.costTotalUsd).toBeCloseTo(2.0)
  })

  it('does not count legacy estimated costs or unknown token totals', () => {
    const state = createEmptyState()
    reduceEvent(state, {
      seq: 1,
      id: 'legacy-usage',
      kind: 'usage.recorded',
      payload: { costUsd: 25, inputTokens: 100, outputTokens: 50 },
      ts: new Date().toISOString(),
    })
    reduceEvent(state, {
      seq: 2,
      id: 'unknown-usage',
      kind: 'usage.recorded',
      payload: { costUsd: 10, costSource: 'unavailable' },
      ts: new Date().toISOString(),
    })
    expect(state.usage.costTotalUsd).toBe(0)
    expect(state.usage.tokensTotal).toBe(150)
    expect(state.usage.unpricedTurns).toBe(2)
    expect(state.usage.unknownTokenTurns).toBe(1)
  })

  it('projects workspace.updated archive and rename transitions deterministically', () => {
    const state = createEmptyState()
    const ts = new Date().toISOString()

    reduceEvent(state, {
      seq: 1,
      id: 'w1',
      kind: 'workspace.registered',
      workspaceId: 'ws-1',
      payload: { id: 'ws-1', name: 'Old Project', path: '/tmp/old' },
      ts,
    })
    expect(state.workspaces[0].archived).toBe(false)

    reduceEvent(state, {
      seq: 2,
      id: 'w2',
      kind: 'workspace.updated',
      workspaceId: 'ws-1',
      payload: { archived: true },
      ts,
    })
    expect(state.workspaces[0].archived).toBe(true)

    reduceEvent(state, {
      seq: 3,
      id: 'w3',
      kind: 'workspace.updated',
      workspaceId: 'ws-1',
      payload: { name: 'Revived Project', archived: false },
      ts,
    })
    expect(state.workspaces[0].name).toBe('Revived Project')
    expect(state.workspaces[0].archived).toBe(false)
  })

  it('preserves thread updatedAt on auto-archive and refreshes it on restore', () => {
    const state = createEmptyState()
    const oldTs = '2026-11-10T08:00:00.000Z'
    const archiveTs = '2026-12-08T09:00:00.000Z'
    const restoreTs = '2026-12-08T09:05:00.000Z'

    reduceEvent(state, {
      seq: 1,
      id: 't1',
      kind: 'thread.created',
      workspaceId: 'ws-1',
      threadId: 'th-1',
      payload: { id: 'th-1', workspaceId: 'ws-1', title: 'Old Thread', createdAt: oldTs, updatedAt: oldTs },
      ts: oldTs,
    })
    expect(state.threads[0].archived).toBeFalsy()
    expect(state.threads[0].updatedAt).toBe(oldTs)

    reduceEvent(state, {
      seq: 2,
      id: 't2',
      kind: 'thread.updated',
      workspaceId: 'ws-1',
      threadId: 'th-1',
      payload: { archived: true, autoArchived: true, preserveUpdatedAt: true },
      ts: archiveTs,
    })
    expect(state.threads[0].archived).toBe(true)
    expect(state.threads[0].updatedAt).toBe(oldTs)

    reduceEvent(state, {
      seq: 3,
      id: 't3',
      kind: 'thread.updated',
      workspaceId: 'ws-1',
      threadId: 'th-1',
      payload: { archived: false },
      ts: restoreTs,
    })
    expect(state.threads[0].archived).toBe(false)
    expect(state.threads[0].updatedAt).toBe(restoreTs)
  })

  it('does not corrupt $ variables inside fenced or inline code blocks', () => {
    const html = renderMarkdown('Run `echo $HOME and $PATH` and:\n```bash\nPRICE=$100\nTAX=$20\n```')
    expect(html).toContain('echo $HOME and $PATH')
    expect(html).toContain('PRICE=$100')
    expect(html).not.toContain('katex')
  })

  it('projects reviewedSeq monotonically and prioritizes queued items cleanly', () => {
    const state = createEmptyState()
    const ts1 = '2026-12-10T09:00:00.000Z'
    const ts2 = '2026-12-10T09:05:00.000Z'

    reduceEvent(state, {
      seq: 1,
      id: 'c1',
      kind: 'thread.created',
      workspaceId: 'ws-1',
      threadId: 'th-q',
      payload: { id: 'th-q', workspaceId: 'ws-1', title: 'Queue Test', createdAt: ts1, updatedAt: ts1 },
      ts: ts1,
    })
    reduceEvent(state, {
      seq: 2,
      id: 'q1',
      kind: 'turn.queued',
      threadId: 'th-q',
      payload: { id: 'item-1', content: 'first' },
      ts: ts1,
    })
    reduceEvent(state, {
      seq: 3,
      id: 'q2',
      kind: 'turn.queued',
      threadId: 'th-q',
      payload: { id: 'item-2', content: 'second' },
      ts: ts1,
    })
    reduceEvent(state, {
      seq: 4,
      id: 'q3',
      kind: 'turn.queued',
      threadId: 'th-q',
      payload: { id: 'item-3', content: 'third' },
      ts: ts1,
    })
    reduceEvent(state, {
      seq: 5,
      id: 'qp',
      kind: 'turn.queue_prioritized',
      threadId: 'th-q',
      payload: { id: 'item-3' },
      ts: ts2,
    })
    expect(state.threads[0].queue.map((i) => i.id)).toEqual(['item-3', 'item-1', 'item-2'])

    reduceEvent(state, {
      seq: 6,
      id: 'r1',
      kind: 'thread.updated',
      threadId: 'th-q',
      payload: { reviewedSeq: 5, preserveUpdatedAt: true },
      ts: ts2,
    })
    expect(state.threads[0].reviewedSeq).toBe(5)
    expect(state.threads[0].updatedAt).toBe(ts1)

    // Smaller reviewedSeq must not regress
    reduceEvent(state, {
      seq: 7,
      id: 'r2',
      kind: 'thread.updated',
      threadId: 'th-q',
      payload: { reviewedSeq: 3, preserveUpdatedAt: true },
      ts: ts2,
    })
    expect(state.threads[0].reviewedSeq).toBe(5)
  })

  it('deduplicates optimistic queued and user turns when live WS events arrive with matching id', () => {
    const state = createEmptyState()
    const ts = '2026-04-06T00:00:00Z'
    reduceEvent(state, {
      seq: 1,
      id: 'e1',
      kind: 'thread.created',
      threadId: 'th-opt',
      payload: { id: 'th-opt', workspaceId: 'ws-1', title: 'Opt', kind: 'direct', agentId: 'a1' },
      ts,
    })

    // Simulate optimistic local inserts before WS frames arrive
    state.turnsByThread['th-opt'] = [
      {
        id: 'cid-user-1',
        threadId: 'th-opt',
        role: 'user',
        actorId: 'u1',
        content: 'hello',
        status: 'done',
        createdAt: ts,
      },
    ]
    state.threads[0].queue.push({ id: 'cid-queue-1', content: 'queued msg' })

    reduceEvent(state, {
      seq: 2,
      id: 'e2',
      kind: 'turn.user_message',
      threadId: 'th-opt',
      turnId: 'cid-user-1',
      actorId: 'u1',
      payload: { content: 'hello', isolatedTargets: ['isolated-test'] },
      ts,
    })
    reduceEvent(state, {
      seq: 3,
      id: 'e3',
      kind: 'turn.queued',
      threadId: 'th-opt',
      payload: { id: 'cid-queue-1', content: 'queued msg', isolatedTargets: ['isolated-test'] },
      ts,
    })

    expect(state.turnsByThread['th-opt']).toHaveLength(1)
    expect(state.turnsByThread['th-opt'][0].isolatedTargets).toEqual(['isolated-test'])
    expect(state.threads[0].queue[0].isolatedTargets).toEqual(['isolated-test'])
    expect(state.threads[0].queue).toHaveLength(1)
    expect(state.threads[0].queue[0].id).toBe('cid-queue-1')
  })

  it('excludes high-frequency text/thought deltas from recentEvents while keeping lifecycle events', () => {
    const state = createEmptyState()
    const ts = new Date().toISOString()

    reduceEvent(state, {
      seq: 1,
      id: 'e1',
      kind: 'turn.started',
      threadId: 'th-1',
      turnId: 't-1',
      actorId: 'codex',
      payload: {},
      ts,
    })
    reduceEvent(state, {
      seq: 2,
      id: 'e2',
      kind: 'turn.text_delta',
      threadId: 'th-1',
      turnId: 't-1',
      payload: { text: 'abc' },
      ts,
    })
    reduceEvent(state, {
      seq: 3,
      id: 'e3',
      kind: 'turn.thought_delta',
      threadId: 'th-1',
      turnId: 't-1',
      payload: { text: 'think' },
      ts,
    })
    reduceEvent(state, {
      seq: 4,
      id: 'e4',
      kind: 'turn.completed',
      threadId: 'th-1',
      turnId: 't-1',
      payload: { status: 'done' },
      ts,
    })

    expect(state.turnsByThread['th-1'][0].content).toBe('abc')
    expect(state.turnsByThread['th-1'][0].thinking).toBe('think')
    expect(state.recentEvents.map((e) => e.kind)).toEqual(['turn.completed', 'turn.started'])
  })

  it('builds chronological turn blocks with phase separators and keeps tool updates non-splitting', () => {
    const state = createEmptyState()
    const ts = new Date().toISOString()

    reduceEvent(state, { seq: 1, id: 'e1', kind: 'turn.started', threadId: 'th-p', turnId: 't-p', actorId: 'claude', payload: {}, ts })
    reduceEvent(state, { seq: 2, id: 'e2', kind: 'turn.thought_delta', threadId: 'th-p', turnId: 't-p', payload: { text: '先思考' }, ts })
    reduceEvent(state, { seq: 3, id: 'e3', kind: 'turn.text_delta', threadId: 'th-p', turnId: 't-p', payload: { text: '我先查看配置。' }, ts })
    reduceEvent(state, { seq: 4, id: 'e4', kind: 'turn.tool', threadId: 'th-p', turnId: 't-p', payload: { toolCallId: 'tc-1', title: 'read_file', kind: 'read', status: 'in_progress' }, ts })
    reduceEvent(state, { seq: 5, id: 'e5', kind: 'turn.tool', threadId: 'th-p', turnId: 't-p', payload: { toolCallId: 'tc-2', title: 'grep', kind: 'search', status: 'in_progress' }, ts })
    reduceEvent(state, { seq: 6, id: 'e6', kind: 'turn.tool', threadId: 'th-p', turnId: 't-p', payload: { toolCallId: 'tc-1', status: 'completed' }, ts })
    reduceEvent(state, { seq: 7, id: 'e7', kind: 'turn.text_delta', threadId: 'th-p', turnId: 't-p', payload: { text: '### 结论\n' }, ts })
    // Late tool update for an existing toolCallId must not split the active text block.
    reduceEvent(state, { seq: 8, id: 'e8', kind: 'turn.tool', threadId: 'th-p', turnId: 't-p', payload: { toolCallId: 'tc-2', status: 'completed' }, ts })
    reduceEvent(state, { seq: 9, id: 'e9', kind: 'turn.text_delta', threadId: 'th-p', turnId: 't-p', payload: { text: '全部修复。' }, ts })
    reduceEvent(state, { seq: 10, id: 'e10', kind: 'turn.completed', threadId: 'th-p', turnId: 't-p', payload: { status: 'done' }, ts })

    const turn = state.turnsByThread['th-p'][0]
    expect(turn.content).toBe('我先查看配置。\n\n### 结论\n全部修复。')
    expect(turn.blocks).toEqual([
      { kind: 'thought', text: '先思考' },
      { kind: 'text', text: '我先查看配置。' },
      { kind: 'tool_group', toolCallIds: ['tc-1', 'tc-2'] },
      { kind: 'text', text: '### 结论\n全部修复。' },
    ])
  })

  it('preserves per-agent sessions across direct agent hot-swaps and clears on workspace switch', () => {
    const state = createEmptyState()
    const ts = new Date().toISOString()

    reduceEvent(state, {
      seq: 1,
      id: 't1',
      kind: 'thread.created',
      workspaceId: 'ws-1',
      threadId: 'th-hot',
      payload: { id: 'th-hot', workspaceId: 'ws-1', title: 'Hot Swap', kind: 'direct', agentId: 'codex' },
      ts,
    })
    reduceEvent(state, {
      seq: 2,
      id: 't2',
      kind: 'thread.updated',
      threadId: 'th-hot',
      payload: { acpSessions: { codex: 'sid-codex' } },
      ts,
    })
    expect(state.threads[0].acpSessionId).toBe('sid-codex')

    // Hot-swap codex -> antigravity
    reduceEvent(state, {
      seq: 3,
      id: 't3',
      kind: 'thread.updated',
      threadId: 'th-hot',
      payload: { agentId: 'antigravity' },
      ts,
    })
    expect(state.threads[0].agentId).toBe('antigravity')
    expect(state.threads[0].acpSessionId).toBe('')
    expect(state.threads[0].acpSessions).toEqual({ codex: 'sid-codex' })

    // Antigravity establishes session, then hot-swap back to codex
    reduceEvent(state, {
      seq: 4,
      id: 't4',
      kind: 'thread.updated',
      threadId: 'th-hot',
      payload: { acpSessions: { antigravity: 'sid-ag' } },
      ts,
    })
    reduceEvent(state, {
      seq: 5,
      id: 't5',
      kind: 'thread.updated',
      threadId: 'th-hot',
      payload: { agentId: 'codex' },
      ts,
    })
    expect(state.threads[0].acpSessionId).toBe('sid-codex')
    expect(state.threads[0].acpSessions).toEqual({ codex: 'sid-codex', antigravity: 'sid-ag' })

    // Switching workspace clears all agent sessions
    reduceEvent(state, {
      seq: 6,
      id: 't6',
      kind: 'thread.updated',
      threadId: 'th-hot',
      payload: { workspaceId: 'ws-2' },
      ts,
    })
    expect(state.threads[0].workspaceId).toBe('ws-2')
    expect(state.threads[0].acpSessionId).toBe('')
    expect(state.threads[0].acpSessions).toEqual({})
  })

  it.each([
    ['turn.completed', 'cancelled'],
    ['turn.interrupted', 'interrupted'],
    ['turn.completed', 'error'],
    ['turn.interrupted', 'failed'],
  ] as const)('marks remaining pending permissions as cancelled when %s ends with %s', (kind, status) => {
    const state = createEmptyState()
    const ts = new Date().toISOString()

    reduceEvent(state, { seq: 1, id: 'e1', kind: 'thread.created', threadId: 'th-1', payload: { id: 'th-1', workspaceId: 'ws-1', title: 'T', kind: 'direct', agentId: 'a1' }, ts })
    reduceEvent(state, { seq: 2, id: 'e2', kind: 'turn.started', threadId: 'th-1', turnId: 't-1', actorId: 'a1', payload: {}, ts })
    reduceEvent(state, { seq: 3, id: 'e3', kind: 'turn.permission.requested', threadId: 'th-1', turnId: 't-1', payload: { requestId: 'p-approved', title: 'Read', options: [] }, ts })
    reduceEvent(state, { seq: 4, id: 'e4', kind: 'turn.permission.resolved', threadId: 'th-1', turnId: 't-1', payload: { requestId: 'p-approved', optionId: 'allow_once' }, ts })
    reduceEvent(state, { seq: 5, id: 'e5', kind: 'turn.permission.requested', threadId: 'th-1', turnId: 't-1', payload: { requestId: 'p-pending', title: 'Write', options: [] }, ts })
    reduceEvent(state, { seq: 6, id: 'e6', kind, threadId: 'th-1', turnId: 't-1', payload: { status }, ts })

    const perms = state.turnsByThread['th-1'][0].permissions || []
    expect(perms.find((p) => p.requestId === 'p-approved')?.status).toBe('approved')
    expect(perms.find((p) => p.requestId === 'p-pending')?.status).toBe('cancelled')
  })

  it('merges non-empty kind on turn.tool updates and recomputes askCards accordingly', () => {
    const state = createEmptyState()
    const ts = new Date().toISOString()

    reduceEvent(state, { seq: 1, id: 'e1', kind: 'thread.created', threadId: 'th-ask', payload: { id: 'th-ask', workspaceId: 'ws-1', title: 'Ask', kind: 'direct', agentId: 'claude' }, ts })
    // Turn 1 has a prior ask_question tool call that should not bleed into turn 2.
    reduceEvent(state, { seq: 2, id: 'e2', kind: 'turn.started', threadId: 'th-ask', turnId: 't-1', actorId: 'claude', payload: {}, ts })
    reduceEvent(state, {
      seq: 3, id: 'e3', kind: 'turn.tool', threadId: 'th-ask', turnId: 't-1',
      payload: {
        toolCallId: 'tc-prior',
        title: 'ask_question',
        kind: '',
        status: 'in_progress',
        rawInput: { questions: [{ question: 'Old?', options: ['Yes', 'No'] }] },
      },
      ts,
    })
    expect(state.turnsByThread['th-ask'][0].askCards).toHaveLength(1)
    reduceEvent(state, { seq: 4, id: 'e4', kind: 'turn.completed', threadId: 'th-ask', turnId: 't-1', payload: { status: 'done' }, ts })

    // Turn 2: initial tool event has empty kind & no rawInput; update supplies kind + rawInput.
    reduceEvent(state, { seq: 5, id: 'e5', kind: 'turn.started', threadId: 'th-ask', turnId: 't-2', actorId: 'claude', payload: {}, ts })
    reduceEvent(state, {
      seq: 6, id: 'e6', kind: 'turn.tool', threadId: 'th-ask', turnId: 't-2',
      payload: { toolCallId: 'tc-2', title: 'prompt', kind: '', status: 'in_progress' },
      ts,
    })
    expect(state.turnsByThread['th-ask'][1].askCards).toBeUndefined()

    reduceEvent(state, {
      seq: 7, id: 'e7', kind: 'turn.tool', threadId: 'th-ask', turnId: 't-2',
      payload: {
        toolCallId: 'tc-2',
        kind: 'ask_question',
        status: 'completed',
        rawInput: { questions: [{ question: 'Pick env?', options: ['Staging', 'Prod'] }] },
      },
      ts,
    })
    const turn2 = state.turnsByThread['th-ask'][1]
    expect(turn2.tools?.[0].kind).toBe('ask_question')
    expect(turn2.askCards).toEqual([
      { header: '', multiSelect: false, question: 'Pick env?', options: [{ label: 'Staging' }, { label: 'Prod' }] },
    ])

    // If a follow-up update reclassifies the tool to a non-ask kind (e.g. 'read'), askCards clears.
    reduceEvent(state, {
      seq: 8, id: 'e8', kind: 'turn.tool', threadId: 'th-ask', turnId: 't-2',
      payload: { toolCallId: 'tc-2', kind: 'read' },
      ts,
    })
    expect(turn2.tools?.[0].kind).toBe('read')
    expect(turn2.askCards).toBeUndefined()

    // Re-closing a prior turn's ask_question toolCallId on turn 2 must not resurface stale askCards.
    reduceEvent(state, {
      seq: 9, id: 'e9', kind: 'turn.tool', threadId: 'th-ask', turnId: 't-2',
      payload: {
        toolCallId: 'tc-prior',
        title: 'ask_question',
        kind: 'ask_question',
        status: 'completed',
        rawInput: { questions: [{ question: 'Old?', options: ['Yes', 'No'] }] },
      },
      ts,
    })
    expect(turn2.askCards).toBeUndefined()
  })

  it('routes session IDs to their owner even after the active agent changed', () => {
    const state = createEmptyState()
    const base = { threadId: 'th', id: 'ev', ts: '' }
    reduceEvent(state, { ...base, seq: 1, kind: 'thread.created', payload: { id: 'th', agentId: 'new', acpSessionId: 's2' } })
    reduceEvent(state, { ...base, seq: 2, kind: 'thread.updated', payload: { acpSessionAgentId: 'old', acpSessionId: 's1' } })
    expect(state.threads[0]).toMatchObject({ acpSessionId: 's2', acpSessions: { old: 's1' } })
    reduceEvent(state, { ...base, seq: 3, kind: 'thread.updated', payload: { acpSessions: { old: '' } } })
    expect(state.threads[0].acpSessions).toEqual({})
  })

  it('matches journal defaults for an interrupted turn and a denied automatic decision', () => {
    const state = createEmptyState()
    const base = { threadId: 'th', id: 'ev', turnId: 't', ts: '' }
    reduceEvent(state, { ...base, seq: 1, kind: 'thread.created', payload: { id: 'th' } })
    reduceEvent(state, { ...base, seq: 2, kind: 'turn.started', payload: {} })
    reduceEvent(state, { ...base, seq: 3, kind: 'turn.permission.resolved', payload: { requestId: 'a', auto: true, optionId: 'reject_once' } })
    reduceEvent(state, { ...base, seq: 4, kind: 'turn.permission.requested', payload: { requestId: 'b', title: 'Approve', options: [] } })
    reduceEvent(state, { ...base, seq: 5, kind: 'turn.interrupted', payload: {} })
    expect(state.turnsByThread.th[0].permissions?.map(p => p.status)).toEqual(['denied', 'cancelled'])
    expect(state.threads[0].lastCompletedStatus).toBe('cancelled')
    expect(state.turnsByThread.th[0].status).toBe('cancelled')
  })

  it('updates actionContext and parentToolCallId on turn.tool updates and allows turn.queue_revised to clear the queue', () => {
    const state = createEmptyState()
    const ts = new Date().toISOString()
    reduceEvent(state, { seq: 1, id: 'e1', kind: 'thread.created', threadId: 'th-1', payload: { id: 'th-1' }, ts })
    reduceEvent(state, { seq: 2, id: 'e2', kind: 'turn.started', threadId: 'th-1', turnId: 't-1', actorId: 'a1', payload: {}, ts })
    reduceEvent(state, {
      seq: 3, id: 'e3', kind: 'turn.tool', threadId: 'th-1', turnId: 't-1',
      payload: { toolCallId: 'tc-1', title: 'bash', kind: 'execute', status: 'in_progress' }, ts,
    })
    reduceEvent(state, {
      seq: 4, id: 'e4', kind: 'turn.tool', threadId: 'th-1', turnId: 't-1',
      payload: {
        toolCallId: 'tc-1',
        status: 'completed',
        parentToolCallId: 'tc-parent',
        actionContext: { workdir: '/tmp/ws', command: 'npm test', paths: [{ path: 'src/a.ts', write: false }] },
      },
      ts,
    })
    expect(state.turnsByThread['th-1'][0].tools?.[0]).toMatchObject({
      parentToolCallId: 'tc-parent',
      actionContext: { workdir: '/tmp/ws', command: 'npm test', paths: [{ path: 'src/a.ts', write: false }] },
    })

    reduceEvent(state, { seq: 5, id: 'e5', kind: 'turn.queued', threadId: 'th-1', payload: { id: 'q1', content: 'first' }, ts })
    expect(state.threads[0].queue).toHaveLength(1)
    reduceEvent(state, { seq: 6, id: 'e6', kind: 'turn.queue_revised', threadId: 'th-1', payload: { items: [] }, ts })
    expect(state.threads[0].queue).toEqual([])
  })
})
