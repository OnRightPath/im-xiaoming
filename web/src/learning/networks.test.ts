import { describe, expect, it } from 'vitest'
import { projectNetwork, revisionItems, selectedEdits } from './networks'
import type { Graph, GraphEdit, Network } from './graph'

function fixture() {
  const domain:Graph={mentions:{},relations:{},mappings:{}}
  const graph:Graph={mentions:{},relations:{},mappings:{},notes:{}}
  for (const id of ['x','y','z']) domain.mentions[id]={id,name:id,statement:id,source:'课程',domain:true,subject:'数学',chapter:'微积分'}
  domain.relations.pre={id:'pre',from:'y',to:'x',source:'课程',kind:'需要先理解',domain:true}
  graph.relations.path={id:'path',from:'x',to:'y',source:'本人',kind:'由此想到',network:'path'}
  graph.mentions.s={id:'s',name:'求导',statement:'找路径',source:'我',scale:'schema'}
  graph.relations.part={id:'part',from:'s',to:'x',source:'我',network:'structure',kind:'包含'}
  return {domain,graph} as Network
}

describe('graph projections',()=>{
  it('keeps personal paths, prerequisite directions and levels independent',()=>{
    const d=fixture()
    const project=(v:string)=>projectNetwork(d,v)
    expect(Object.keys(project('prerequisite').relations)).toEqual(['pre'])
    expect(Object.keys(project('path').relations)).toEqual(['path'])
    expect(Object.keys(project('structure').relations)).toEqual(['part'])
    expect(Object.keys(project('schema').mentions)).toEqual(['s'])
    expect(Object.keys(project('component').mentions)).toEqual(['x','y','z'])
    expect(Object.keys(project('subjects').relations)).toHaveLength(1)
    expect(Object.keys(project('chapters').relations)).toHaveLength(3)
  })
  it('projects a task once per unordered pair and removes its support on withdrawal',()=>{
    const d=fixture()
    const notes=d.graph.notes!
    notes.a={id:'a',kind:'task',point:'x',also:['z','y'],text:'项目一',source:'我的经历'}
    notes.b={id:'b',kind:'episode',point:'y',also:['x'],text:'项目二',source:'文件'}
    const project=()=>Object.values(projectNetwork(d,'together').relations)
    expect(project()).toHaveLength(3)
    expect(project().every(r=>r.undirected)).toBe(true)
    expect(project().find(r=>r.from==='x'&&r.to==='y')?.source).toBe('项目一 · 项目二')
    delete notes.a
    expect(project()).toHaveLength(1)
    notes.b.also=[]
    expect(project()).toHaveLength(0)
  })
  it('uses only explicit claims and keeps teaching experience separate from understanding',()=>{
    const d=fixture()
    const notes=d.graph.notes!
    notes.a={id:'a',kind:'teaching',point:'x',also:['y'],text:'先画图',method:'对比',source:'本人'}
    notes.b={id:'b',kind:'reflection',point:'x',text:'换个例子检查',source:'本人'}
    expect(Object.keys(projectNetwork(d,'teaching').relations)).toHaveLength(1)
    expect(Object.keys(projectNetwork(d,'experiences').relations)).toHaveLength(2)
    expect(Object.keys(projectNetwork(d,'context').relations)).toHaveLength(0)
    notes.b.experiences=['a']
    expect(Object.keys(projectNetwork(d,'context').relations)).toHaveLength(1)
    expect(Object.keys(projectNetwork(d,'reflection').relations)).toHaveLength(1)
    expect(Object.keys(projectNetwork(d,'understanding').relations)).toHaveLength(0)
    expect(revisionItems(d).get('b')).toContain('先画图')
  })
  it('excludes dependent changes without mutating the draft',()=>{
    const d=fixture()
    const changes:GraphEdit[]=[
      {id:'s',action:'mention',mention:d.graph.mentions.s},
      {id:'part',action:'relation',relation:d.graph.relations.part},
      {id:'n',action:'note',note:{id:'n',point:'x',also:['s'],source:'我',text:'测试'}},
      {id:'other',action:'withdraw'},
    ]
    expect(selectedEdits(changes,new Set(['s'])).map(c=>c.id)).toEqual(['other'])
    expect(selectedEdits(changes,new Set())).toHaveLength(4)
  })

  it('guards missing endpoints and unknown enums, and computes transitive closure in selectedEdits', () => {
    const d = fixture()
    d.graph.relations.dangling = { id: 'dangling', from: 'missing-a', to: 'x', source: '我', kind: '需要先理解' }
    expect(Object.keys(projectNetwork(d, 'prerequisite').relations)).toEqual(['pre'])

    d.graph.mentions.custom = { id: 'custom', name: '未知尺度', statement: '测试', source: '我', scale: 'future_scale' }
    d.graph.notes!.unknownKind = { id: 'unknownKind', point: 'x', kind: 'future_kind', text: '内容', source: '我' }
    const items = revisionItems(d)
    expect(items.get('custom')).toContain('future_scale')
    expect(items.get('unknownKind')).toContain('future_kind')

    const chained: GraphEdit[] = [
      { id: 'n1', action: 'note', note: { id: 'n1', point: 'x', text: '经历一', source: '我' } },
      { id: 'n2', action: 'note', note: { id: 'n2', point: 'x', experiences: ['n1'], text: '反思一', source: '我' } },
      { id: 'n3', action: 'note', note: { id: 'n3', point: 'x', experiences: ['n2'], text: '再反思', source: '我' } },
      { id: 'keep', action: 'note', note: { id: 'keep', point: 'y', text: '保留', source: '我' } },
    ]
    expect(selectedEdits(chained, new Set(['n1'])).map((c) => c.id)).toEqual(['keep'])
  })
})
