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

function setupTutor() {
  setActivePinia(createPinia())
  const studio = useStudioStore()
  studio.projected.threads = [{
    id: 'thread', workspaceId: 'ws', kind: 'direct', agentId: 'a', title: 'lesson',
    running: false, queue: [], updatedAt: '', createdAt: '', model: '', thinkingEffort: '',
    autoApprove: false, pinned: false, archived: false,
  }]
  studio.agents = [{ id: 'a', name: 'Tutor', enabled: true, backend: 'acp' }]
  studio.activeThreadId = 'thread'
  return vi.mocked(dispatchCommand).mockReset()
}

it('keeps an explanation private through self-review and sends only an edited question to its original agent', async () => {
  const cmd = setupTutor()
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

it('turns a selected concept or relation into an editable worked example in both whiteboard entry points', async () => {
  const cmd = setupTutor()
  const stage = useStageStore()
  const graph = {
    mentions: {
      a: { id: 'a', name: '树模型', statement: '按特征选择分支', subject: '机器学习', chapter: '决策树', source: '课程' },
      b: { id: 'b', name: '叶节点', statement: '输出预测', condition: '没有子节点', source: '教材' },
    },
    mappings: {}, relations: { r: { id: 'r', from: 'a', to: 'b', kind: '到达', condition: '判断结束', source: '课堂示例' } },
  }
  cmd.mockImplementation(async type => type === 'learn.graph'
    ? { graph, seq: 1, revision: 1, route: { focus: 'a', members: ['a'], links: [graph.relations.r] } }
    : { history: [] })
  const dialog = mount(PracticeDialog, { props: { seed: { workspaceId: 'ws', threadId: 'thread', graphView: 'personal' } } })
  const askHandler = vi.fn()
  const card = mount(WhiteboardCard, { props: { askHandler, data: { kind: 'graph', graph, title: '树模型', steps: [], svg: '' } } })
  try {
    await flushPromises()
    for (const relation of [false, true]) {
      if (relation) {
        await dialog.get('button[aria-label="返回"]').trigger('click')
        await flushPromises()
        await dialog.get('.predicate').trigger('click')
        await card.get('.predicate').trigger('click')
      }
      await dialog.findAll('button').find(b => b.text() === '白板讲解')!.trigger('click')
      const question = dialog.get<HTMLTextAreaElement>('textarea').element.value
      expect(question).toContain('具体例子')
      expect(question).not.toMatch(/kind|知识图谱/)
      if (relation) {
        expect(question).toContain('树模型 到达 叶节点')
        expect(question).toContain('判断结束 · 课堂示例')
        expect(question).toContain('叶节点 · 输出预测 · 没有子节点')
      } else {
        expect(question).toContain('「树模型」是什么')
        expect(question).toContain('机器学习 · 决策树 · 按特征选择分支 · 课程')
        expect(question).not.toContain('叶节点')
      }
      await card.findAll('button').find(b => b.text() === '继续追问')!.trigger('click')
      expect(askHandler).toHaveBeenLastCalledWith(question)
      await card.get('button[title="围绕此处继续追问"]').trigger('click')
      expect(askHandler).toHaveBeenLastCalledWith(question)
    }
    expect(askHandler).toHaveBeenCalledTimes(4)
    expect(stage.whiteboardSeed).toBeNull()
    await dialog.get('textarea').setValue('用一封邮件演示分类')
    await dialog.get('.primary').trigger('click')
    expect(stage.whiteboardSeed?.quote).toBe('用一封邮件演示分类')
    expect(cmd.mock.calls.some(([name, p]) => name === 'thread.send' || p?.confirmed)).toBe(false)
  } finally { dialog.unmount(); card.unmount() }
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

const lesson = {
  version: 'lesson-v1', goal: 'base:compose', focus: 'axes', action: 'locate',
  instruction: '先只画出轴名和空格。', reason: '数量都出现了，但位置不同。',
  steps: [{ topic: 'compose', title: '判断输入形状', state: 'conflict',
    basis: [{ task: 'private-id', version: 'relations-v2', step: 'private-step', at: '2026-03-03T00:00:00Z', result: 'conflict' }] }],
}
const attempt = {
  task: { id: 'saved', topic: 'compose', title: '判断输入形状', context: '红绿蓝', question: '加红外后形状怎么写？' },
  saved: true, judgement: 'conflict', next: { topic: 'axes', reason: '看轴序' },
  steps: [{ id: 'answer', kind: 'submit', answer: '6, 4, 5', result: 'conflict', at: '2026-03-03T00:00:00Z' }],
}
function lessonDialog(graph = false) {
  const wrapper = mount(PracticeDialog, { props: { seed: {
    workspaceId: 'ws', threadId: 'thread', graphView: graph ? 'domain' : undefined,
  } } })
  const click = async (text: string) => {
    await wrapper.findAll('button').find(b => b.text() === text)!.trigger('click')
    await flushPromises()
  }
  return { wrapper, click }
}
const shape = { id: 'base:compose', domain: true, name: '张量形状', statement: '按轴序填数', source: '教材' }
const emptyGraph = { mentions: {}, relations: {}, mappings: {} }
const domain = { ...emptyGraph, mentions: { [shape.id]: shape } }
const network = { seq: 4, revision: 3, graph: emptyGraph, domain, route: { focus: shape.id, members: [shape.id], links: [] } }

it('keeps the graph recommendation local until selected and drops a preview on revocation', async () => {
  const cmd = setupTutor()
  const studio = useStudioStore()
  cmd.mockImplementation(async type => type === 'learn.graph' ? { ...network, showDomain: true, lesson } : { history: [] })
  const { wrapper, click } = lessonDialog(true)
  try {
    await flushPromises()
    await click('白板讲解')
    expect(wrapper.text()).toContain(lesson.reason)
    expect(wrapper.get('textarea').element.value).not.toContain(lesson.instruction)
    await click('把建议加入问题')
    expect(wrapper.get('textarea').element.value).toContain(lesson.instruction)
    expect(wrapper.get('textarea').element.value).not.toContain(lesson.reason)
    studio.projected.recentEvents.unshift({ seq: 5, id: 'updated', ts: '', kind: 'learn.graph.revised', workspaceId: 'ws', payload: {} })
    await flushPromises()
    expect(wrapper.text()).not.toContain(lesson.instruction)
    expect(wrapper.text()).toContain('学习资料已变化')
    expect(useStageStore().whiteboardSeed).toBeNull()
    expect(cmd.mock.calls.some(([name, p]) => name === 'thread.send' || p?.confirmed)).toBe(false)
  } finally { wrapper.unmount() }
})

it('requests a lesson for the observed step and shares only the reviewed question with the board', async () => {
  const cmd = setupTutor()
  cmd.mockResolvedValueOnce({ history: [attempt] }).mockResolvedValue({ lesson, seq: 5 })
  const { wrapper, click } = lessonDialog()
  try {
    await flushPromises()
    await wrapper.get('.resume').trigger('click')
    await click('白板讲解')
    expect(cmd).toHaveBeenLastCalledWith('learn.practice', expect.objectContaining({ action: 'lesson', id: 'saved', lastStep: 'answer' }))
    await click('把建议加入问题')
    const prompt = wrapper.get('textarea').element.value
    expect(prompt).toContain(attempt.task.question)
    expect(prompt).toContain(lesson.instruction)
    expect(prompt).not.toMatch(/private-|6, 4, 5|数量都出现了|再换一个条件/)
    await wrapper.get('textarea').setValue(prompt + '只讲第一步')
    await click('发送给 Tutor')
    expect(useStageStore().whiteboardSeed).toMatchObject({ quote: prompt + '只讲第一步', practiceAgent: 'a' })
    expect(cmd).toHaveBeenCalledTimes(3)
  } finally { wrapper.unmount() }
})

it('marks help only when launching a temporary exercise explanation', async () => {
  const cmd = setupTutor()
  const practice = { ...attempt, saved: false }
  cmd.mockResolvedValueOnce({ history: [attempt] }).mockResolvedValueOnce({ practice })
    .mockResolvedValueOnce({ lesson, seq: 5 }).mockResolvedValueOnce({ lesson, seq: 5 })
    .mockResolvedValueOnce({ lesson, seq: 5 })
    .mockResolvedValueOnce({ practice: { ...practice, steps: [...practice.steps, { id: 'help', kind: 'ask' }] } })
    .mockResolvedValue({})
  const { wrapper, click } = lessonDialog()
  try {
    await flushPromises()
    await click('接着试')
    await click('白板讲解')
    await wrapper.get('button[aria-label=返回]').trigger('click')
    expect(cmd.mock.calls.some(([,p]) => p?.action === 'ask')).toBe(false)
    await click('白板讲解')
    await click('发送给 Tutor')
    expect(cmd).toHaveBeenLastCalledWith('learn.practice', expect.objectContaining({ action: 'ask', id: 'saved' }))
    expect(useStageStore().whiteboardSeed?.quote).not.toContain(lesson.instruction)
  } finally { wrapper.unmount() }
})

it('reviews the host source, links it without explanation permission and grants that permission separately', async () => {
  const cmd = setupTutor()
  const candidate = { kind: 'practice', point: shape.id, ref: attempt.task.id, at: attempt.steps[0].at, result: 'conflict', text: '已验证的练习' }
  cmd.mockResolvedValueOnce({ history: [attempt] }).mockResolvedValueOnce({ ...network, candidate })
  const { wrapper, click } = lessonDialog()
  try {
    await flushPromises()
    await wrapper.get('.resume').trigger('click')
    await click('加入知识图谱')
    expect(cmd).toHaveBeenLastCalledWith('learn.graph', expect.objectContaining({ practiceRef: 'saved' }))
    expect(wrapper.text()).toContain(candidate.text)
    expect(cmd.mock.calls.some(([,p])=>p?.confirmed)).toBe(false)
    const graph = { ...domain, notes: { n: { id: 'n', point: shape.id, ref: 'saved', text: candidate.text, kind: 'practice' } } }
    cmd.mockResolvedValue({ ...network, graph, revision: 5, seq: 5 })
    await click('确认更新')
    const edit = cmd.mock.calls.at(-1)![1]!
    expect(edit).toMatchObject({ confirmed: true, revision: 3, reviewedAt: 4, change: { action: 'note',
      note: { point: shape.id, ref: 'saved', text: '', source: '' } } })
    expect(JSON.stringify(edit)).not.toMatch(/explain|6, 4, 5|已验证的练习/)
    await click('允许用于讲解')
    expect(wrapper.text()).toContain('作答记录不会自动发给')
    await click('取消')
    expect(cmd.mock.calls.at(-1)![1]).toBe(edit)
    await click('允许用于讲解')
    await click('确认更新')
    expect(cmd).toHaveBeenLastCalledWith('learn.graph', expect.objectContaining({
      confirmed: true, revision: 5, reviewedAt: 5, change: { id: 'n', action: 'explain', allow: true },
    }))
  } finally { wrapper.unmount() }
})

it('rechecks permission before sending even when the withdrawal event was missed', async () => {
  const cmd = setupTutor()
  let active = true
  cmd.mockImplementation(async type => type === 'learn.graph'
    ? { ...network, showDomain: true, lesson: active ? lesson : undefined }
    : { history: [] })
  const { wrapper, click } = lessonDialog(true)
  try {
    await flushPromises()
    await click('白板讲解')
    await click('把建议加入问题')
    active = false
    await click('发送给 Tutor')
    expect(useStageStore().whiteboardSeed).toBeNull()
    expect(wrapper.text()).toContain('学习资料已变化')
    expect(cmd.mock.calls.some(([name]) => name === 'thread.send')).toBe(false)
  } finally { wrapper.unmount() }
})
