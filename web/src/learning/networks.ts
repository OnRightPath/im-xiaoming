import { t } from '@/i18n'
import type { Graph, GraphEdit, Mention, Network, Relation, StudyNote } from './graph'

export const exampleInstruction = () => t('请核对材料，用白板演示一个具体例子，从已知条件一步步推出结果。再换一个条件，让我试着推导。')

export function graphExplanation(nodes: Graph['mentions'], focus: string, edge?: Relation) {
  const point = nodes[focus]
  const describe = (p: Mention) => [p.name, p.statement, p.condition].filter(Boolean).join(' · ')
  const question = edge
    ? t('「{0} {1} {2}」在什么条件下成立？为什么？', [nodes[edge.from].name, edge.kind, nodes[edge.to].name])
    : t('「{0}」是什么？怎么用？', [point.name])
  const material = edge
    ? [[edge.condition, edge.source].filter(Boolean).join(' · '), describe(nodes[edge.from]), describe(nodes[edge.to])]
    : [[point.subject, point.chapter, point.statement, point.condition, point.source].filter(Boolean).join(' · ')]
  return [
    question,
    exampleInstruction(),
    ...material,
  ].filter(Boolean).join('\n')
}

export const scales: Record<string,string> = {component:'知识成分', schema:'认知图式', model:'心智模型'}
export const noteKinds: Record<string,string> = {
  understanding:'我的理解', reflection:'元认知', teaching:'教学经验', task:'个人任务', practice:'已保存练习', episode:'真实任务',
}
const methods: Record<string,string> = {
  hint:'提示', example:'示范', reveal:'揭晓', ask:'对话求助', mixed:'多种帮助', guide:'引导推导',
  review:'变式核对', probe:'变式核对', solve:'直接给结论', clarify:'核对前提', explore:'共同探索', explain:'白板讲解',
}
export function methodLabel(n: Pick<StudyNote,'kind'|'method'>) {
  if (!n.method) return ''
  return n.kind==='teaching' ? n.method : t(methods[n.method] ?? n.method)
}
export const resultLabel = (result?:string) => result ? t(({
  unaided:'本次首次独立完成', assisted:'有帮助或见过同题', conflict:'首次尝试与要求不符',
  recognition:'选项辨认', demonstration:'固定示例', ambiguous:'思路仍有歧义', unknown:'不能判断',
} as Record<string,string>)[result] ?? '不能判断') : ''
export const belongs = (n: StudyNote, point: string) => n.point===point || n.also?.includes(point)
export const pointsOf = (n: StudyNote) => [n.point, ...n.also ?? []]
export const views: Record<string,string> = {
  prerequisite:'先修关系', path:'我的理解路径', structure:'组成与展开', schema:'认知图式', model:'心智模型', component:'知识成分',
  subjects:'学科与章节', chapters:'章节与知识点', understanding:'知识点与理解', reflection:'元认知',
  context:'理解与经历', task:'任务与知识点', together:'共同使用', experiences:'知识点与经历', teaching:'教法与经历',
}

// Each projection builds a separate read model. No generated node or edge can
// be passed back as a persistent ID. A task contributes at most once per pair.
export function projectNetwork(data:Network, view:string):Graph {
  const g:Graph={mentions:{},relations:{},mappings:{}}
  const personal=data.graph
  const points={...data.domain.mentions,...personal.mentions}
  const links={...data.domain.relations,...personal.relations}
  function put(p:Mention) { g.mentions[p.id]=p; return p.id }
  function node(id:string,name:string,statement:string,source='') {
    return put({id,name,statement,source})
  }
  function point(id:string){ return put(points[id]) }
  let edgeCount=0
  function connect(from:string,to:string,kind:string,source:string) {
    const id='@'+edgeCount++
    g.relations[id]={id,from,to,kind,source,undirected:view==='together'}
  }
  if (view==='subjects'||view==='chapters') {
    const seen=new Set<string>()
    for(const p of Object.values(points)){
      if (!p.subject || !p.chapter) continue
      const cid='@c'+JSON.stringify([p.subject,p.chapter])
      if(view==='subjects' && seen.has(cid)) continue
      seen.add(cid)
      const chapter=node(cid,p.chapter,p.subject)
      if(view==='subjects') connect(node('@s'+p.subject,p.subject,t('学科')),chapter,t('包含'),p.subject)
      else connect(chapter,point(p.id),t('包含'),p.subject)
    }
    return g
  }
  if (view in scales || ['structure','path','prerequisite'].includes(view)) {
    if (view in scales) for (const p of Object.values(points)) {
      if ((p.scale||'component')===view) put(p)
    }
    for (const r of Object.values(links)) {
      if (view==='prerequisite' ? !r.network && r.kind==='需要先理解' :
        view in scales ? g.mentions[r.from] && g.mentions[r.to] :
        r.network===view || view==='structure' && !r.network && r.kind==='包含') {
        point(r.from); point(r.to); g.relations[r.id]=r
      }
    }
    return g
  }
  const pairs=new Map<string,{from:string;to:string;names:string[]}>()
  for (const n of Object.values(personal.notes??{})){
    const kind=n.kind||'understanding'
    const task=['task','episode'].includes(kind)
    const exp=['practice','episode','teaching','task'].includes(kind)
    const ids=[...new Set(pointsOf(n))].filter(id=>points[id])
    if(view==='together' && task) {
      ids.sort()
      ids.forEach((from,i)=>ids.slice(i+1).forEach(to=>{
        const key=JSON.stringify([from,to])
        const pair=pairs.get(key) ?? {from,to,names:[] as string[]}
        pair.names.push(n.text)
        pairs.set(key,pair)
      }))
      continue
    }
    if(view==='context'){
      for(const id of n.experiences??[]){
        const e=personal.notes?.[id]
        if(!e)continue
        const entry=node('@n'+n.id,n.text.slice(0,22),n.text,n.source)
        const exp=node('@n'+e.id,e.text.slice(0,22),[e.text,methodLabel(e),resultLabel(e.result)].filter(Boolean).join(' · '),e.source)
        connect(entry,exp,t('引用经历'),n.source)
      }
      continue
    }
    const match=view==='task'?task:view==='experiences'?exp:view==='teaching'?exp && n.method:kind===view
    if(!match) continue
    const statement=[n.text, resultLabel(n.result), n.edge && links[n.edge]?.kind].filter(Boolean).join(' · ')
    const entry=node('@n'+n.id,n.text.slice(0,22),statement,n.source)
    if(view==='teaching') {
      const label=methodLabel(n)
      const method=node('@m'+label,label,t('教学方法'))
      connect(method,entry,t('用过'),n.source)
    }else for(const id of ids) connect(entry,point(id),t(task?'用到':'涉及'),n.source)
  }
  for(const {from,to,names} of pairs.values()) {
    connect(point(from),point(to),t('共同使用 {0} 次',[names.length]),names.join(' · '))
  }
  return g
}

export function revisionItems(d:Network) {
  const pts={...d.domain?.mentions,...d.graph.mentions}
  const out=new Map<string,string>()
  const line=(...words:(string|undefined)[])=>words.filter(Boolean).join(' · ')
  for(const p of Object.values(pts))if(!p.id.startsWith('base:'))
    out.set(p.id,line(p.name,t(scales[p.scale||'component']),p.subject,p.chapter,p.statement,p.condition,p.source,p.question,p.answer))
  for(const r of Object.values({...d.domain?.relations,...d.graph.relations}))if(!r.id.startsWith('base:'))
    out.set(r.id,line(pts[r.from]?.name,r.kind,pts[r.to]?.name,r.condition,r.source,r.network && t(views[r.network])))
  for(const m of Object.values(d.graph.mappings??{}))out.set(m.id,line(pts[m.left]?.name,t('同指'),pts[m.right]?.name,m.reason))
  for(const n of Object.values(d.graph.notes??{}))out.set(n.id,line(t(noteKinds[n.kind||'understanding']),
    ...pointsOf(n).map(id=>pts[id]?.name),n.text,methodLabel(n),n.source,...(n.experiences??[]).map(id=>d.graph.notes?.[id]?.text),n.reuse?t('允许图谱教学使用'):'',n.explain?t('允许用于讲解'):''))
  return out
}

export function selectedEdits(edits:GraphEdit[], excluded:Set<string>) {
  const unavailable = new Set(excluded)
  for (const { id, relation, mapping } of edits) {
    if (relation && (excluded.has(relation.from) || excluded.has(relation.to))) unavailable.add(id)
    if (mapping && (excluded.has(mapping.left) || excluded.has(mapping.right))) unavailable.add(id)
  }
  return edits.filter(({ id, note }) => {
    if (unavailable.has(id)) return false
    if (!note) return true
    return ![...pointsOf(note), ...note.experiences ?? [], note.edge ?? ''].some(ref => unavailable.has(ref))
  })
}
