import { defineComponent, h, nextTick, ref } from 'vue'
import { createPinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import type { TurnView } from '@/kernel/types'
import { lessonPath, provideWhiteboardLesson } from '@/kernel/whiteboardLesson'
import { buildInitialWhiteboardPrompt } from '@/kernel/whiteboardSpec'
import { splitTurnSegments, type WhiteboardData } from '@/kernel/whiteboard'
import WhiteboardCard from './WhiteboardCard.vue'
import WhiteboardPath from './WhiteboardPath.vue'

const data: WhiteboardData = {
  title: '一天填几格', kind: 'steps', topics: ['维度', '投影', '查表'], topic: '维度',
  steps: [{ say: '放大一天的记录' }, { say: '数一数格子' }, { say: '改变数值' }],
  svg: '<svg viewBox="0 0 600 320"><text x="100" y="80">血糖</text></svg>',
}
function turn(id: string, role: string, content: string): TurnView {
  return { id, role, content, status: 'done', threadId: 'test', actorId: 'test', createdAt: '' }
}
const reply = (id: string, view = data) => turn(id, 'assistant', JSON.stringify({ t: 'view', ...view }))

function studio(send: (prompt: string) => Promise<void>) {
  const turns = ref([turn('q', 'user', '维度、投影、查表'), reply('a')])
  const busy = ref(false)
  const host = defineComponent({
    setup() {
      provideWhiteboardLesson(turns, busy, send, () => {})
      return () => [h(WhiteboardPath), ...turns.value.filter(t => t.role === 'assistant').map(t =>
        h(WhiteboardCard, { key: t.id, data, cardKey: t.id + ':0' }))]
    },
  })
  return { turns, busy, wrapper: mount(host, { global: { plugins: [createPinia()] } }) }
}

describe('whiteboard learning path', () => {
  it('keeps progress metadata separate from slide steps and validates model output', () => {
    expect(buildInitialWhiteboardPrompt({ quote: '维度与投影' })).toContain('"topics"')
    const raw = JSON.stringify({ t: 'view', ...data, topics: [null, ' 维度 ', 4, '维度', '投影', ''] })
    const [seg] = splitTurnSegments(raw, false)
    expect(seg).toMatchObject({ type: 'whiteboard', data: { topics: ['维度', '投影'], topic: '维度' } })
  })

  it('uses old titles and ignores incomplete, failed, quiz and retell turns', () => {
    const legacy = reply('original', { ...data, topics: undefined, topic: undefined })
    const path = lessonPath([legacy, { ...reply('stream'), status: 'streaming' },
      { ...reply('failed'), status: 'error' }, turn('u', 'user', '【当前模式：反事实考考我】'),
      reply('quiz'), turn('r', 'user', '【学习者凭记忆的复述】'), reply('grade')])
    expect(path.topics).toEqual([{ name: data.title, key: 'original:0' }])
  })

  it('links the topic to the worked example in either order and keeps a standalone map accessible', () => {
    const map = JSON.stringify({
      t: 'view', kind: 'graph', title: '维度的关系图',
      nodes: [{ id: 'a', name: '字段数', statement: '记录有几栏' }, { id: 'b', name: '输入宽度', statement: '特征个数' }],
      edges: [{ from: 'a', to: 'b', kind: '决定' }],
    })
    const example = reply('lesson').content
    for (const cards of [[map, example], [example, map]]) {
      const path = lessonPath([turn('lesson', 'assistant', cards.join('\n'))])
      expect(path.topics[0]).toEqual({ name: data.topic, key: 'lesson:' + cards.indexOf(example) })
      expect(path.cardTopics.get('lesson:' + cards.indexOf(map))).toBe(data.topic)
    }
    expect(lessonPath([turn('map', 'assistant', map)]).topics).toEqual([{ name: '维度的关系图', key: 'map:0' }])
  })

  it('records tapped label, stops playback and restores two nested pages from history', async () => {
    const send = vi.fn(async (_prompt: string) => {})
    const { wrapper, turns } = studio(send)
    const root = wrapper.get('.wb-card')
    await root.get('.wb-nav-btn.primary').trigger('click')
    await root.get('button[title="自动分步播放"]').trigger('click')
    await root.get('.wb-stage text').trigger('click')
    expect(root.find('button[title="自动分步播放"]').exists()).toBe(true)
    await root.get('.tools button:nth-child(2)').trigger('click')
    const first = send.mock.calls[0][0]
    expect(first).toContain('第 2 步，重点看「血糖」')
    expect(first).toContain('数一数格子')
    turns.value.push(turn('q2', 'user', first), reply('branch', { ...data, topic: '不应新增' }))
    await flushPromises()
    await root.get('.wb-nav-btn.primary').trigger('click')
    const branch = wrapper.findAll('.wb-card')[1]
    await branch.get('.tools button:last-child').trigger('click')
    const second = send.mock.calls[1][0]
    expect(second).toContain('kind="interactive"')
    turns.value.push(turn('q3', 'user', second), reply('detail'))
    await flushPromises()
    const restored = lessonPath(turns.value)
    expect(restored.current).toBe('维度')
    expect(restored.topics).toHaveLength(3)
    expect(restored.parents.get('branch:0')).toMatchObject({ key: 'a:0', step: 2 })
    expect(wrapper.get('.back').text()).toContain('1')
    await wrapper.get('.back').trigger('click')
    expect(wrapper.get('.back').text()).toContain('2')
    await wrapper.get('.back').trigger('click')
    expect(root.get('.wb-step-counter').text()).toBe('2 / 3')
    expect(wrapper.find('.back').exists()).toBe(false)
    wrapper.unmount()
  })

  it('jumps to existing cards locally and only advances on a completed response', async () => {
    const send = vi.fn(async (_prompt: string) => {})
    const { wrapper, turns, busy } = studio(send)
    const items = wrapper.findAll('.track button')
    await items[0].trigger('click')
    busy.value = true
    await nextTick()
    await items[1].trigger('click')
    expect(send).not.toHaveBeenCalled()
    busy.value = false
    await nextTick()
    await items[1].trigger('click')
    const prompt = send.mock.calls[0][0]
    expect(prompt).toContain('【进入主线概念】投影')
    expect(wrapper.get('[aria-current]').text()).toBe('维度')
    turns.value.push(turn('next', 'user', prompt), reply('new', { ...data, topic: undefined }))
    await nextTick()
    expect(wrapper.get('[aria-current]').text()).toBe('投影')
    await items[0].trigger('click')
    expect(wrapper.get('[aria-current]').text()).toBe('维度')
    expect(send).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('blocks repeat requests while sending and allows retry after a failure', async () => {
    let fail!: () => void
    const send = vi.fn(() => new Promise<void>((_, reject) => { fail = () => reject(new Error()) }))
    const { wrapper } = studio(send)
    const button = wrapper.get('.tools button')
    await button.trigger('click')
    await button.trigger('click')
    expect(send).toHaveBeenCalledTimes(1)
    fail()
    await flushPromises()
    expect(wrapper.get('[role=alert]').text()).toContain('重试')
    await button.trigger('click')
    expect(send).toHaveBeenCalledTimes(2)
    fail()
    await flushPromises()
    wrapper.unmount()
  })

  it('prefills the main chat composer without sending the studio protocol', async () => {
    const askHandler = vi.fn()
    const wrapper = mount(WhiteboardCard, { global: { plugins: [createPinia()] }, props: { data, askHandler } })
    await wrapper.findAll('.track button')[1].trigger('click')
    expect(askHandler).toHaveBeenCalledWith('继续主线，讲讲「投影」。')
    await wrapper.get('.tools button').trigger('click')
    expect(askHandler.mock.calls[1][0]).toContain('第 1 步')
    expect(askHandler.mock.calls[1][0]).not.toContain('NDJSON')
    wrapper.unmount()
  })
})

it('keeps feedback on the displayed step and separates material checks from a new example', async () => {
  const send = vi.fn(async (_prompt: string) => {})
  const { wrapper } = studio(send)
  try {
    const root = wrapper.get('.wb-card')
    await root.get('.wb-nav-btn.primary').trigger('click')
    await root.get('.wb-stage text').trigger('click')
    for (const name of ['换个例子', '核对图文']) {
      await root.findAll('button').find(b => b.text() === name)!.trigger('click')
      await flushPromises()
      const prompt = send.mock.calls.at(-1)![0]
      expect(prompt).toContain('第 2 步，重点看「血糖」')
      expect(prompt).toContain('数一数格子')
      expect(prompt).toContain('【白板定位】{"key":"a:0","step":2')
      expect(prompt).not.toContain('这里跳步了')
    }
    expect(send.mock.calls[0][0]).toContain('换一个更熟悉的例子')
    expect(send.mock.calls[1][0]).toContain('暂缓判断我的理解')
  } finally { wrapper.unmount() }
})
