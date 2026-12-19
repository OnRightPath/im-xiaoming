import { expect, it } from 'vitest'
import { splitTurnSegments } from '@/kernel/whiteboard'
import { diagramChanges, parseDiagram, rehearsal } from './graph'
import { drawArcs, layout } from './layout'

const diagram = {
  t: 'view', kind: 'graph',
  nodes: [
    { id: 'base:axes', name: '联合分布', statement: '成对观察', domain: true },
    { id: 'b', name: '边缘分布', statement: '分别观察' },
    { id: 'c', name: '均值', statement: '按概率加权' },
  ],
  edges: [
    { from: 'base:axes', to: 'b', kind: '决定', condition: '同一总体' },
    { from: 'b', to: 'base:axes', kind: '一般无法确定' },
    { from: 'b', to: 'c', kind: '可计算', condition: '期望存在' },
  ],
}

it('parses a complete graph in either board format and never trusts model IDs or layers', () => {
  const body = JSON.stringify(diagram)
  for (const input of [body, '<im-xiaoming-whiteboard>' + body + '</im-xiaoming-whiteboard>']) {
    const seg = splitTurnSegments(input, false)[0]
    if (seg.type !== 'whiteboard') throw new Error('missing graph')
    expect(seg.data.alt).toContain('联合分布 决定 边缘分布 同一总体')
    const graph = seg.data.graph!
    expect(graph.mentions['base:axes']).toBeUndefined()
    let serial = 0
    const { changes } = diagramChanges(graph, false, '白板', () => 'id' + ++serial)
    expect(changes[0]).toMatchObject({ mention: { id: 'id1', domain: false } })
    expect(changes[3]).toMatchObject({ relation: { from: 'id1', to: 'id2', condition: '同一总体', source: '白板' } })
  }
  expect(splitTurnSegments(body.slice(0, -6), true).some(s => s.type === 'whiteboard')).toBe(false)
})

it('rejects ambiguous endpoints, invalid predicates and partial diagrams', () => {
  expect(parseDiagram({ ...diagram, nodes: [...diagram.nodes, diagram.nodes[0]] })).toBeUndefined()
  expect(parseDiagram({ ...diagram, nodes: diagram.nodes.slice(0, 2) })).toBeUndefined()
  expect(parseDiagram({ ...diagram, edges: [{ ...diagram.edges[0], kind: '同指' }] })).toBeUndefined()
  expect(parseDiagram({ ...diagram, edges: [null] })).toBeUndefined()
})

it('handles cycles, parallel arrows, disconnected nodes, two hops and a reversible self-check', () => {
  const graph = parseDiagram(diagram)!
  graph.mentions.extra = { ...graph.mentions.n1, id: 'extra' }
  const near = layout(graph, 'n0', 1)
  expect([...near.vertices.keys()]).toEqual(['n0','n1'])
  const arcs = drawArcs(near.vertices, near.visible)
  expect(arcs[0].y).not.toBe(arcs[1].y)
  expect(layout(graph, 'n0', 2).vertices.size).toBe(3)
  expect(layout(graph, 'n0', 0).vertices.size).toBe(4)
  expect(layout(graph, 'extra', 1).vertices.get('extra')!.x).toBeGreaterThan(0)
  expect(rehearsal(graph, 'n0', false).relations.e0).toMatchObject({ kind: '？', condition: '' })
  expect(rehearsal(graph, 'n0', true).relations.e0.kind).toBe('决定')
})
