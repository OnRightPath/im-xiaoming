// @vitest-environment jsdom
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { expect, it, vi } from 'vitest'
import { dispatchCommand } from '@/kernel/protocol'
import { useStudioStore } from '@/stores/studio'
import { useStageStore } from '@/stores/stageStore'
import WhiteboardCard from '@/thread/WhiteboardCard.vue'
import PracticeDialog from './PracticeDialog.vue'
import { newItem } from './schedule/planning'

vi.mock('@/kernel/protocol', async (load) => ({
  ...await load<typeof import('@/kernel/protocol')>(),
  dispatchCommand: vi.fn(),
}))

it('keeps an explanation private through self-review and sends only an edited question to its original agent', async () => {
  setActivePinia(createPinia())
  const studio = useStudioStore()
  const cmd = vi.mocked(dispatchCommand).mockReset()
  studio.projected.threads = [{
    id: 'thread', workspaceId: 'ws', kind: 'direct', agentId: 'a', title: 'lesson',
    running: false, queue: [], updatedAt: '', createdAt: '', model: '', thinkingEffort: '',
    autoApprove: false, pinned: false, archived: false,
  }]
  studio.agents = [{ id: 'a', name: 'Tutor', enabled: true, backend: 'acp' }]
  studio.activeThreadId = 'thread'
  const wrapper = mount(PracticeDialog, { props: { seed: {
    workspaceId: 'ws', threadId: 'thread', topic: '轴序', reflection: {
      question: '哪个数会变？', reference: '原解只改第二位', source: 't:2',
    },
  } } })
  const click = async (name: string) => {
    await wrapper.findAll('button').find(b => b.text() === name)!.trigger('click')
    await flushPromises()
  }
  try {
    expect(wrapper.text()).not.toContain('原解只改第二位')
    await wrapper.get('textarea').setValue('我猜是第一位')
    await click('对照原讲解')
    expect(wrapper.text()).toContain('原解只改第二位')
    expect(cmd).not.toHaveBeenCalled()
    cmd.mockResolvedValueOnce({ scratch: { id: 'note' } })
    await click('存入随记')
    expect(cmd).toHaveBeenCalledWith('scratch.create', expect.objectContaining({ workspaceId: 'ws', content: '我猜是第一位' }))
    await click('问当前 Agent')
    await wrapper.get('textarea').setValue('')
    expect(wrapper.find('textarea').exists()).toBe(true)
    await wrapper.get('textarea').setValue('如何理解轴序？')
    await click('发送给 Tutor')
    expect(cmd).toHaveBeenCalledTimes(2)
    expect(cmd).toHaveBeenLastCalledWith('thread.send', expect.objectContaining({
      threadId: 'thread', content: '如何理解轴序？', practiceAgent: 'a', practiceWorkspace: 'ws',
    }))
  } finally { wrapper.unmount() }
})

it('creates a five minute reminder without a model job or the content of the exercise', () => {
  const item = newItem({ text: '留五分钟练习', source: { kind: 'learn', ref: 'goal/v1/abc', workspaceId: 'ws' } }, new Date(2026, 1, 27))
  expect(item.schedule.slot).toEqual({ start: '2026-02-28T19:00', end: '2026-02-28T19:05' })
  expect(item.actions).toHaveLength(1)
  expect(item.actions[0]).toMatchObject({ executorKind: 'reminder', anchor: 'start', misfirePolicy: 'skip', payload: {} })
})

it('offers the first evening after a suggested review time and lets the user edit it', () => {
  const item = newItem({
    text: '留五分钟练习', reviewAt: new Date(2026, 2, 6, 20).toISOString(),
    source: { kind: 'learn', ref: 'goal/v1/abc', workspaceId: 'ws' },
  }, new Date(2026, 1, 27))
  expect(item.schedule.slot).toEqual({ start: '2026-03-07T19:00', end: '2026-03-07T19:05' })
  expect(item.description).toBe('')
})

it('continues from the latest saved exercise and lets the learner correct an answer without overwriting the first attempt', async () => {
  setActivePinia(createPinia())
  const cmd = vi.mocked(dispatchCommand).mockReset()
  const next = { topic: 'axes', reason: '换一组条件' }
  const history = [{ task: { id: 'saved', title: '轴与位置' }, next, saved: true, judgement: 'ambiguous',
    steps: [{ id: 'original', kind: 'submit', at: '2026-02-01T00:00:00Z' }] }]
  const task = { id: 'new', topic: 'axes', title: '轴与位置', question: '按通道、设备、次数填写形状。' }
  const first = { id: 'first', kind: 'submit', answer: '4,4,5', result: 'conflict', text: '先看第 2 位。' }
  const second = { id: 'second', kind: 'submit', answer: '4,6,5', result: 'correct', text: '设备放在第二位。' }
  cmd.mockResolvedValueOnce({ history })
    .mockResolvedValueOnce({ practice: { task, next, steps: [], judgement: 'unknown' } })
    .mockResolvedValueOnce({ practice: { task, next, steps: [first], judgement: 'conflict' } })
    .mockResolvedValueOnce({ practice: { task, next, steps: [first, second], judgement: 'conflict' } })
    .mockResolvedValue({})
  const wrapper = mount(PracticeDialog, { props: { seed: { workspaceId: 'ws' } } })
  const submit = async (answer: string) => {
    await wrapper.get('input[aria-label="我的答案"]').setValue(answer)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
  }
  try {
    await flushPromises()
    await wrapper.findAll('button').find(b => b.text() === '接着试')!.trigger('click')
    await flushPromises()
    expect(cmd).toHaveBeenLastCalledWith('learn.practice', expect.objectContaining({ action: 'start', id: 'saved', topic: '' }))
    await submit(first.answer)
    expect(wrapper.get<HTMLInputElement>('input[aria-label="我的答案"]').element.value).toBe(first.answer)
    await submit(second.answer)
    expect(cmd).toHaveBeenLastCalledWith('learn.practice', expect.objectContaining({ action: 'submit', id: 'new', value: second.answer }))
    expect(wrapper.get('[role="status"]').text()).toContain(second.text)
    expect(wrapper.text()).toContain('首次作答与题目条件不符')
    expect(wrapper.find('form').exists()).toBe(false)
    await wrapper.findAll('button').find(b => b.text() === '再答一次')!.trigger('click')
    expect(wrapper.get<HTMLInputElement>('input[aria-label="我的答案"]').element.value).toBe('')
  } finally { wrapper.unmount() }
})

it('starts without sample exercises and supports adding and withdrawing the first idea without an agent', async () => {
  setActivePinia(createPinia())
  const cmd = vi.mocked(dispatchCommand).mockReset()
  const empty = { graph: { mentions: {}, mappings: {} }, route: { focus: '', members: null, links: null } }
  cmd.mockResolvedValueOnce({ history: [] }).mockResolvedValueOnce({ ...empty, seq: 0, revision: 0 })
  const wrapper = mount(PracticeDialog, { props: { seed: { workspaceId: 'ws' } } })
  const click = async (label: string) => {
    await wrapper.findAll('button').find(b => b.text() === label)!.trigger('click')
    await flushPromises()
  }
  try {
    await flushPromises()
    expect(wrapper.text()).toContain('还没有保存的练习')
    expect(wrapper.findAll('button').map(b => b.text()).filter(Boolean)).toEqual(['我的知识图谱'])
    await click('我的知识图谱')
    expect(wrapper.find('select[aria-label=认知尺度]').exists()).toBe(true)
    await wrapper.get('input[placeholder="知识点名称"]').setValue('我的问题')
    await wrapper.get('textarea').setValue('我的原话')
    cmd.mockImplementationOnce(async (_, payload) => {
      const { mention } = payload?.change as { mention: { id: string } }
      return { seq: 1, revision: 1, graph: { mentions: { [mention.id]: mention }, mappings: {} },
        route: { focus: mention.id, members: [mention.id], links: null } }
    })
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(cmd.mock.calls.some(([,p])=>p?.confirmed)).toBe(false)
    await click('确认更新')
    expect(cmd.mock.calls.at(-1)?.[1]?.confirmed).toBe(true)
    expect(wrapper.get('select').text()).toContain('我的问题')
    expect(wrapper.text()).not.toContain('建立联系')
    cmd.mockResolvedValueOnce({ ...empty, seq: 2, revision: 2 })
    await click('撤回知识点')
    await click('确认更新')
    expect(wrapper.text()).toContain('添加第一个知识点')
    expect(wrapper.get('textarea').element.value).toBe('')
    expect(wrapper.find('select[aria-label=认知尺度]').exists()).toBe(true)
  } finally { wrapper.unmount() }
})

it('releases earlier temporary examples even when closed while changing questions', async () => {
  setActivePinia(createPinia())
  const cmd = vi.mocked(dispatchCommand).mockReset()
  cmd.mockResolvedValueOnce({ history: [{ task: { id: 'saved' }, next: { topic: 'axes' }, judgement: 'unaided', steps: [{ at: '2026-02-01T00:00:00Z' }] }] })
  const wrapper = mount(PracticeDialog, { props: { seed: { workspaceId: 'ws' } } })
  await flushPromises()
  const practice = { task: { id: 'first' }, steps: [] }
  cmd.mockResolvedValueOnce({ practice })
  await wrapper.findAll('button').find(b => b.text() === '接着试')!.trigger('click')
  await flushPromises()
  let finish!: (value: unknown) => void
  cmd.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
  cmd.mockResolvedValue({})
  await wrapper.findAll('button').find(b => b.text() === '换一题')!.trigger('click')
  wrapper.unmount()
  finish({ practice: { task: { id: 'second' }, steps: [] } })
  await flushPromises()
  const requests = cmd.mock.calls.map(([, data]) => data).filter(v => v?.action === 'discard')
  expect(requests.map(v => v?.ids)).toEqual([['first'], ['second']])
})

it('turns a formula on a real board into a local self-check with visible symbols and hidden reasoning', async () => {
  setActivePinia(createPinia())
  const studio = useStudioStore()
  const stage = useStageStore()
  const cmd = vi.mocked(dispatchCommand).mockReset()
  studio.projected.threads = [{
    id: 'th', workspaceId: 'ws', kind: 'direct', agentId: 'a', title: 'board',
    running: false, queue: [], updatedAt: '', createdAt: '', model: '', thinkingEffort: '',
    autoApprove: false, pinned: false, archived: false,
  }]
  studio.activeThreadId = 'th'
  const card = mount(WhiteboardCard, { props: { cardKey: 'lesson:1', data: {
    title: '平均速度', kind: 'formula', svg: '', steps: [], tex: 'v=s/t',
    parts: [{ sym: 't', means: '用时' }, { sym: 's', means: '路程' }], read: '路程除以用时',
  } } })
  try {
    await card.get('.reflection-action button').trigger('click')
    expect(stage.practiceSeed).toMatchObject({ workspaceId: 'ws', threadId: 'th', reflection: { source: 'lesson:1' } })
    const dialog = mount(PracticeDialog, { props: { seed: stage.practiceSeed! } })
    try {
      expect(dialog.text()).toContain('用时')
      expect(dialog.text()).not.toContain('路程除以用时')
      await dialog.get('.actions .primary').trigger('click')
      expect(dialog.text()).toContain('路程除以用时')
      expect(cmd).not.toHaveBeenCalled()
    } finally { dialog.unmount() }
  } finally { card.unmount() }
})

it('carries only the displayed whiteboard step into an editable graph draft', async () => {
  setActivePinia(createPinia())
  const studio = useStudioStore()
  const stage = useStageStore()
  const cmd = vi.mocked(dispatchCommand).mockReset()
  studio.projected.threads = [{
    id: 'th', workspaceId: 'ws', kind: 'direct', agentId: 'a', title: 'lesson',
    running: false, queue: [], updatedAt: '', createdAt: '', model: '', thinkingEffort: '',
    autoApprove: false, pinned: false, archived: false,
  }]
  studio.activeThreadId = 'th'
  const card = mount(WhiteboardCard, { props: { cardKey: 'board42', data: {
    kind: 'steps', title: '翻页', steps: [{ say: '旧说法' }, { say: '只改设备数' }],
    svg: '<svg viewBox="0 0 600 320"><text x="20" y="40">图</text></svg>',
  } } })
  try {
    await card.get('.wb-nav-btn.primary').trigger('click')
    await card.findAll('button').find(b => b.text() === '加入知识图谱')!.trigger('click')
    expect(stage.practiceSeed?.graphDraft?.statement).toBe('只改设备数')
    expect(stage.practiceSeed?.graphDraft?.source).toContain('第 2 步')
    expect(cmd).not.toHaveBeenCalled()
  } finally { card.unmount() }
})

it('drops a stale graph response when a newer withdrawal arrives during loading', async () => {
  setActivePinia(createPinia())
  const studio = useStudioStore()
  const cmd = vi.mocked(dispatchCommand).mockReset()
  cmd.mockResolvedValueOnce({ history: [] })
  const wrapper = mount(PracticeDialog, { props: { seed: { workspaceId: 'ws' } } })
  try {
    await flushPromises()
    let finish!: (value: unknown) => void
    cmd.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    await wrapper.findAll('button').find(b => b.text() === '我的知识图谱')!.trigger('click')
    studio.projected.recentEvents.unshift({ seq: 8, id: 'updated', ts: '', kind: 'learn.graph.revised', workspaceId: 'ws', payload: {} })
    await flushPromises()
    finish({ seq: 7, revision: 7, graph: { mentions: { x: { id: 'x', name: '撤回了' } }, mappings: {} },
      route: { focus: 'x', members: ['x'], reason: '失效建议' } })
    await flushPromises()
    expect(wrapper.text()).not.toContain('失效建议')
    expect(wrapper.text()).toContain('刷新图谱')
  } finally { wrapper.unmount() }
})

it('explores the domain, hides the predicate locally and collects a whole board only on confirmation', async () => {
  setActivePinia(createPinia())
  const graph = {
    mentions: { a: { id: 'a', name: '甲', statement: '甲的解释', source: '例子' }, b: { id: 'b', name: '乙', statement: '乙的解释', source: '例子' } },
    mappings: {}, relations: { r: { id: 'r', from: 'a', to: 'b', kind: '影响', source: '实测', condition: '条件一' } },
  }
  const cmd = vi.mocked(dispatchCommand).mockReset()
  cmd.mockImplementation(async type => type === 'learn.graph'
    ? { graph: { mentions: {}, mappings: {}, relations: {} }, domain: graph, seq: 1, revision: 1, showDomain: true,
        route: { focus: 'a', members: ['a'], links: [graph.relations.r] } } : { history: [] })
  const wrapper = mount(PracticeDialog, { props: { seed: {
    workspaceId: 'ws', diagram: { source: '某次白板', graph, focus: 'a' },
  } } })
  const click = async (label: string) => {
    await wrapper.findAll('button').find(b => b.text() === label)!.trigger('click')
    await flushPromises()
  }
  try {
    await flushPromises()
    expect(wrapper.findAll('[data-node]')).toHaveLength(2)
    await click('领域图谱')
    expect(cmd.mock.calls.some(([,p]) => p?.changes)).toBe(false)
    await click('保存到领域图谱')
    expect(cmd.mock.calls.some(([,p])=>p?.changes)).toBe(false)
    await click('取消')
    await click('保存到领域图谱')
    await click('确认更新')
    const changes = cmd.mock.calls.at(-1)![1]!.changes as { mention?: {id: string} }[]
    expect(changes).toHaveLength(3)
    expect(changes[2]).toMatchObject({ relation: { domain: true, from: changes[0].mention!.id, to: changes[1].mention!.id, condition: '条件一' } })
    await wrapper.get('.predicate').trigger('click')
    expect(wrapper.text()).toContain('条件一')
    await click('回到概念')
    await click('白板推演')
    expect(wrapper.text()).not.toContain('影响')
    expect(wrapper.text()).not.toContain('甲的解释')
    await click('对照原话和条件')
    expect(wrapper.text()).toContain('甲的解释')
    expect(wrapper.text()).toContain('影响')
    expect(cmd.mock.calls.filter(([type]) => type === 'learn.graph')).toHaveLength(2)
  } finally { wrapper.unmount() }
})
