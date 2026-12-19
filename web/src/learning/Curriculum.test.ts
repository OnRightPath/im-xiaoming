// @vitest-environment jsdom
import { expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import BackpropLab from './BackpropLab.vue'
import PointNavigator from './PointNavigator.vue'
import { noteChanges, readStudyNotes } from './graph'

const nodes = [
  { id: 'base:backprop', subject: '机器学习', chapter: '神经网络', name: '反向传播' },
  { id: 'base:chain', subject: '微积分', chapter: '导数', name: '链式法则' },
  { id: 'base:gradient', subject: '微积分', chapter: '多元函数微分学', name: '梯度' },
].map(n => ({...n, source: n.subject, statement: n.name, domain: true}))
const mentions = Object.fromEntries(nodes.map(n => [n.id, n]))

it('navigates by subject, chapter and knowledge point', async () => {
  const nav = mount(PointNavigator, { props: { nodes: mentions, focus: nodes[0].id } })
  const [subject, chapter, concept] = nav.findAll('select')
  await subject.setValue('微积分')
  expect(nav.emitted('select')![0]).toEqual(['base:chain'])
  await nav.setProps({focus: nodes[1].id})
  await chapter.setValue('多元函数微分学')
  expect(nav.emitted('select')![1]).toEqual(['base:gradient'])
  await nav.setProps({focus: nodes[2].id})
  expect(concept.text()).toBe('梯度')
})

it('previews private notes on canonical points and imports each once', () => {
  const data = { catalog: 'v1', domain: { mentions, mappings: {}, relations: {
    'base:r': {id: 'base:r', from: nodes[0].id, to: nodes[1].id, source: '课程', kind: '需要先理解'},
  } } }
  const n = {point: nodes[0].id, text: '为什么？', source: '白板'}
  const doc = { layer: 'personal', catalog: 'v1', nodes: [{...nodes[0], name: '替换'}], notes: [n, n] }
  const graph = readStudyNotes(doc, data)!
  expect(Object.values(graph.mentions)).toEqual(nodes.slice(0, 2))
  expect(noteChanges(graph, data.domain, () => 'id')).toEqual([{id:'id', action:'note',note:{...n,id:'id'}}])
  expect(noteChanges(graph, graph, () => 'id')).toHaveLength(0)
  expect(readStudyNotes({...doc, catalog: 'v2'}, data)).toBeUndefined()
  expect(readStudyNotes({...doc, notes: [n,{...n,point:'base:missing'}]}, data)).toBeUndefined()
})

it('resets the reverse pass when a parameter changes and computes signed gradients', async () => {
  const lab = mount(BackpropLab)
  const step = () => lab.get('button').trigger('click')
  await step()
  expect(lab.get('[aria-live]').text()).toContain('∂L/∂z = z = 6')
  await step()
  expect(lab.get('[aria-live]').text()).toContain('= 18')
  await lab.get('input[aria-label="w"]').setValue('-1')
  expect(lab.get('[aria-live]').text()).not.toContain('= 18')
  await step()
  await step()
  expect(lab.get('[aria-live]').text()).toContain('= -9')
})
