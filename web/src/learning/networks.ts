import { t } from '@/i18n'
import { noteMethodLabels, noteResultLabels, translateMapped } from './episode'
import type { Graph, GraphEdit, Mention, Network, Relation, StudyNote } from './graph'

export const exampleInstruction = () =>
  t('请核对材料，用白板演示一个具体例子，从已知条件一步步推出结果。再换一个条件，让我试着推导。')

export function graphExplanation(nodes: Graph['mentions'], focus: string, edge?: Relation) {
  const point = nodes[focus]
  const describe = (p?: Mention) => (p ? [p.name, p.statement, p.condition].filter(Boolean).join(' · ') : '')
  const fromNode = edge ? nodes[edge.from] : undefined
  const toNode = edge ? nodes[edge.to] : undefined
  const question = edge
    ? fromNode && toNode
      ? t('「{0} {1} {2}」在什么条件下成立？为什么？', [fromNode.name, edge.kind, toNode.name])
      : ''
    : point
      ? t('「{0}」是什么？怎么用？', [point.name])
      : ''
  const material = edge
    ? [[edge.condition, edge.source].filter(Boolean).join(' · '), describe(fromNode), describe(toNode)]
    : point
      ? [[point.subject, point.chapter, point.statement, point.condition, point.source].filter(Boolean).join(' · ')]
      : []
  return [question, exampleInstruction(), ...material].filter(Boolean).join('\n')
}

export const scales: Record<string, string> = { component: '知识成分', schema: '认知图式', model: '心智模型' }
export const noteKinds: Record<string, string> = {
  understanding: '我的理解',
  reflection: '元认知',
  teaching: '教学经验',
  task: '个人任务',
  practice: '已保存练习',
  episode: '真实任务',
}

export function methodLabel(n: Pick<StudyNote, 'kind' | 'method'>) {
  if (!n.method) return ''
  return n.kind === 'teaching' ? n.method : translateMapped(noteMethodLabels, n.method)
}

export const resultLabel = (result?: string) =>
  result ? translateMapped(noteResultLabels, result, '不能判断') : ''

export const belongs = (n: StudyNote, point: string) => n.point === point || n.also?.includes(point)
export const pointsOf = (n: StudyNote) => [n.point, ...(n.also ?? [])]
export const views: Record<string, string> = {
  prerequisite: '先修关系',
  path: '我的理解路径',
  structure: '组成与展开',
  schema: '认知图式',
  model: '心智模型',
  component: '知识成分',
  subjects: '学科与章节',
  chapters: '章节与知识点',
  understanding: '知识点与理解',
  reflection: '元认知',
  context: '理解与经历',
  task: '任务与知识点',
  together: '共同使用',
  experiences: '知识点与经历',
  teaching: '教法与经历',
}

// Each projection builds a separate read model. No generated node or edge can
// be passed back as a persistent ID. A task contributes at most once per pair.
export function projectNetwork(data: Network, view: string): Graph {
  const g: Graph = { mentions: {}, relations: {}, mappings: {} }
  const personal = data.graph
  const points = { ...data.domain.mentions, ...personal.mentions }
  const links = { ...data.domain.relations, ...personal.relations }
  function put(p: Mention) {
    g.mentions[p.id] = p
    return p.id
  }
  function node(id: string, name: string, statement: string, source = '') {
    return put({ id, name, statement, source })
  }
  function point(id: string) {
    return points[id] ? put(points[id]) : ''
  }
  let edgeCount = 0
  function connect(from: string, to: string, kind: string, source: string) {
    if (!from || !to) return
    const id = '@' + edgeCount++
    g.relations[id] = { id, from, to, kind, source, undirected: view === 'together' }
  }
  if (view === 'subjects' || view === 'chapters') {
    const seen = new Set<string>()
    for (const p of Object.values(points)) {
      if (!p.subject || !p.chapter) continue
      const cid = '@c' + JSON.stringify([p.subject, p.chapter])
      if (view === 'subjects' && seen.has(cid)) continue
      seen.add(cid)
      const chapter = node(cid, p.chapter, p.subject)
      if (view === 'subjects') connect(node('@s' + p.subject, p.subject, t('学科')), chapter, t('包含'), p.subject)
      else connect(chapter, point(p.id), t('包含'), p.subject)
    }
    return g
  }
  if (view in scales || ['structure', 'path', 'prerequisite'].includes(view)) {
    if (view in scales) {
      for (const p of Object.values(points)) {
        if ((p.scale || 'component') === view) put(p)
      }
    }
    for (const r of Object.values(links)) {
      if (!points[r.from] || !points[r.to]) continue
      if (
        view === 'prerequisite'
          ? !r.network && r.kind === '需要先理解'
          : view in scales
            ? g.mentions[r.from] && g.mentions[r.to]
            : r.network === view || (view === 'structure' && !r.network && r.kind === '包含')
      ) {
        point(r.from)
        point(r.to)
        g.relations[r.id] = r
      }
    }
    return g
  }
  const pairs = new Map<string, { from: string; to: string; names: string[] }>()
  for (const n of Object.values(personal.notes ?? {})) {
    const kind = n.kind || 'understanding'
    const task = ['task', 'episode'].includes(kind)
    const exp = ['practice', 'episode', 'teaching', 'task'].includes(kind)
    const ids = [...new Set(pointsOf(n))].filter((id) => points[id])
    if (view === 'together' && task) {
      ids.sort()
      ids.forEach((from, i) =>
        ids.slice(i + 1).forEach((to) => {
          const key = JSON.stringify([from, to])
          const pair = pairs.get(key) ?? { from, to, names: [] as string[] }
          pair.names.push(n.text)
          pairs.set(key, pair)
        }),
      )
      continue
    }
    if (view === 'context') {
      for (const id of n.experiences ?? []) {
        const e = personal.notes?.[id]
        if (!e) continue
        const entry = node('@n' + n.id, n.text.slice(0, 22), n.text, n.source)
        const expNode = node(
          '@n' + e.id,
          e.text.slice(0, 22),
          [e.text, methodLabel(e), resultLabel(e.result)].filter(Boolean).join(' · '),
          e.source,
        )
        connect(entry, expNode, t('引用经历'), n.source)
      }
      continue
    }
    const match =
      view === 'task' ? task : view === 'experiences' ? exp : view === 'teaching' ? exp && n.method : kind === view
    if (!match) continue
    const statement = [n.text, resultLabel(n.result), n.edge && links[n.edge]?.kind].filter(Boolean).join(' · ')
    const entry = node('@n' + n.id, n.text.slice(0, 22), statement, n.source)
    if (view === 'teaching') {
      const label = methodLabel(n)
      const method = node('@m' + label, label, t('教学方法'))
      connect(method, entry, t('用过'), n.source)
    } else {
      for (const id of ids) connect(entry, point(id), t(task ? '用到' : '涉及'), n.source)
    }
  }
  for (const { from, to, names } of pairs.values()) {
    connect(point(from), point(to), t('共同使用 {0} 次', [names.length]), names.join(' · '))
  }
  return g
}

export function revisionItems(d: Network) {
  const pts = { ...d.domain?.mentions, ...d.graph.mentions }
  const out = new Map<string, string>()
  const line = (...words: (string | undefined)[]) => words.filter(Boolean).join(' · ')
  for (const p of Object.values(pts)) {
    if (!p.id.startsWith('base:')) {
      out.set(
        p.id,
        line(
          p.name,
          translateMapped(scales, p.scale || 'component'),
          p.subject,
          p.chapter,
          p.statement,
          p.condition,
          p.source,
          p.question,
          p.answer,
        ),
      )
    }
  }
  for (const r of Object.values({ ...d.domain?.relations, ...d.graph.relations })) {
    if (!r.id.startsWith('base:')) {
      out.set(
        r.id,
        line(
          pts[r.from]?.name,
          r.kind,
          pts[r.to]?.name,
          r.condition,
          r.source,
          r.network ? translateMapped(views, r.network) : undefined,
        ),
      )
    }
  }
  for (const m of Object.values(d.graph.mappings ?? {})) {
    out.set(m.id, line(pts[m.left]?.name, t('同指'), pts[m.right]?.name, m.reason))
  }
  for (const n of Object.values(d.graph.notes ?? {})) {
    out.set(
      n.id,
      line(
        translateMapped(noteKinds, n.kind || 'understanding'),
        ...pointsOf(n).map((id) => pts[id]?.name),
        n.text,
        methodLabel(n),
        n.source,
        ...(n.experiences ?? []).map((id) => d.graph.notes?.[id]?.text),
        n.reuse ? t('允许图谱教学使用') : '',
        n.explain ? t('允许用于讲解') : '',
      ),
    )
  }
  return out
}

export function selectedEdits(edits: GraphEdit[], excluded: Set<string>) {
  const unavailable = new Set(excluded)
  let changed = true
  while (changed) {
    changed = false
    for (const { id, relation, mapping, note } of edits) {
      if (unavailable.has(id)) continue
      const blocked =
        (relation && (unavailable.has(relation.from) || unavailable.has(relation.to))) ||
        (mapping && (unavailable.has(mapping.left) || unavailable.has(mapping.right))) ||
        (note &&
          [...pointsOf(note), ...(note.experiences ?? []), note.edge ?? ''].some(
            (ref) => Boolean(ref) && unavailable.has(ref),
          ))
      if (blocked) {
        unavailable.add(id)
        changed = true
      }
    }
  }
  return edits.filter(({ id }) => !unavailable.has(id))
}
