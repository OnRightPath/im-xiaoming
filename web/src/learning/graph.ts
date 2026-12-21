import type { LessonPlan } from './lesson'

export interface Application { industry: string; task: string; points: string[] }
export interface StudyNote {
  id: string; point: string; text: string; source: string
  kind?: string; also?: string[]; edge?: string; method?: string
  experiences?:string[]; ref?: string; result?: string; reuse?: boolean; explain?: boolean
}
export interface GraphEdit {
  id: string; action: string; mention?: Mention; note?: StudyNote
  relation?: Relation; mapping?: Mapping; allow?: boolean
}
export interface GraphVersion { seq: number; at: string; count: number; restore?: number }
export interface GraphSource { ref: string; kind: string; text: string; point?: string; result: string; at: string; method?: string }
export interface GraphDraft { source?: GraphSource; changes?: GraphEdit[]; focus: string; layer: boolean }

export interface Mention {
  scale?: string
  subject?: string
  chapter?: string
  id: string
  name: string
  statement: string
  question?: string
  answer?: string
  condition?: string
  source: string
  domain?: boolean
}
export interface Relation {
  undirected?: boolean
  network?: string
  id: string
  from: string
  to: string
  kind: string
  condition?: string
  source: string
  domain?: boolean
}
interface Mapping { id: string; left: string; right: string; reason: string }
export interface Graph {
  notes?: Record<string,StudyNote>
  mentions: Record<string, Mention>
  mappings: Record<string, Mapping>
  relations: Record<string, Relation>
}
export interface Network {
  lesson?: LessonPlan
  candidate?: GraphSource
  versions?: GraphVersion[] | null
  catalog: string
  applications: Application[]
  showDomain: boolean
  seq: number
  revision: number
  graph: Graph
  domain: Graph
  evidence: Record<string, string>
  contrasts: Record<string, string>
  route: { focus: string; members: string[]; links: Relation[] | null; method: string; reason: string; prompt: string; next?: string; practice?: string }
}

export function edges(graph: Graph): Relation[] {
  return [...Object.values(graph.relations ?? {}), ...Object.values(graph.mappings ?? {}).map(m => ({
    id: m.id, from: m.left, to: m.right, source: m.reason, kind: '同指',
  }))]
}

// Board IDs are local to the drawing. Never accept a server ID, layer or
// assessment from a model, even if it happens to match an existing concept.
export function parseDiagram(obj: Record<string, unknown>, file = false): Graph | undefined {
  if (!Array.isArray(obj.nodes) || !Array.isArray(obj.edges) ||
    obj.nodes.length < 2 || obj.nodes.length > (file ? 100 : 16) || !obj.edges.length || obj.edges.length > (file ? 192 : 32)) return
  const text = (s: unknown, max: number) => typeof s === 'string' && s.length <= max ? s.trim() : ''
  const invalidMetadata = (item: {condition?: unknown; source?: unknown}) =>
    [item.condition, item.source].some(s => s != null && (typeof s !== 'string' || s.length > 160))
  const graph: Graph = { mentions: {}, mappings: {}, relations: {} }
  const ids = new Map<string, string>()
  for (const item of obj.nodes) {
    const key = text(item?.id, 64)
    const name = text(item?.name, 80)
    const statement = text(item?.statement, 360)
    if (!key || ids.has(key) || !name || !statement || invalidMetadata(item)) return
    const id = 'n' + ids.size
    ids.set(key, id)
    graph.mentions[id] = { id, name, statement, subject: text(item.subject, 48), chapter: text(item.chapter, 64), question: text(item.question, 360), answer: text(item.answer, 360), condition: text(item.condition, 160), source: text(item.source, 160) }
  }
  for (const [i, item] of obj.edges.entries()) {
    const from = ids.get(text(item?.from, 64))
    const to = ids.get(text(item?.to, 64))
    const kind = text(item?.kind, 24)
    if (!from || !to || from === to || !kind || kind === '同指' || invalidMetadata(item) || /\p{Cc}/u.test(kind)) return
    const id = 'e' + i
    graph.relations[id] = { id, from, to, kind, condition: text(item.condition, 160), source: text(item.source, 160) }
  }
  return graph
}

export function diagramChanges(graph: Graph, domain: boolean, source: string, makeId: () => string) {
  const ids = new Map<string, string>()
  const mentions = Object.values(graph.mentions).map(node => {
    const id = makeId()
    ids.set(node.id, id)
    return { id, action: 'mention', mention: { ...node, id, domain, source: [source, node.source].filter(Boolean).join(' · ') } }
  })
  const relations = Object.values(graph.relations).flatMap(edge => {
    const from = ids.get(edge.from)
    const to = ids.get(edge.to)
    if (!from || !to) return []
    const id = makeId()
    return [{ id, action: 'relation', relation: { ...edge, id, domain, from, to,
      source: [source, edge.source].filter(Boolean).join(' · ') } }]
  })
  return { ids, changes: [...mentions, ...relations] }
}

// Self-check is a transient view. It does not change a source or an assessment.
export function rehearsal(graph: Graph, focus: string, reveal: boolean): Graph {
  const mentions: Graph['mentions'] = {}
  if (graph.mentions[focus]) mentions[focus] = graph.mentions[focus]
  const relations: Graph['relations'] = {}
  for (const link of edges(graph)) {
    if (link.from !== focus && link.to !== focus) continue
    const fromNode = graph.mentions[link.from]
    const toNode = graph.mentions[link.to]
    if (!fromNode || !toNode) continue
    mentions[link.from] = fromNode
    mentions[link.to] = toNode
    relations[link.id] = reveal ? link : { ...link, kind: '？', condition: '', source: '' }
  }
  return { mentions, relations, mappings: {} }
}

// Catalog imports attach only private statements. Resolve every reference
// against the installed curriculum, never through a name or a file-supplied definition.
export function readStudyNotes(doc: Record<string,unknown>, data: Pick<Network, 'domain' | 'catalog'>): Graph | undefined {
  if (doc.layer !== 'personal' || !data.catalog || doc.catalog !== data.catalog || !Array.isArray(doc.notes) ||
      !doc.notes.length || doc.notes.length > 292) return
  const graph: Graph = { mentions: {}, relations: {}, mappings: {} }
  const notes: Record<string, StudyNote> = {}
  const anchors = new Set<string>()
  for (const [i,n] of doc.notes.entries()) {
    if (!n || typeof n.point !== 'string' || !n.point.startsWith('base:') || !data.domain.mentions[n.point] ||
        typeof n.text !== 'string' || !n.text.trim() || typeof n.source !== 'string' || !n.source.trim()) return
    const id = 'note-' + i
    notes[id] = { id, point: n.point, text: n.text.trim(), source: n.source.trim() }
    anchors.add(n.point)
    graph.mentions[n.point] = data.domain.mentions[n.point]
  }
  const links = Object.values(data.domain.relations).filter(r => r.id.startsWith('base:'))
  for (const r of links) {
    if (!anchors.has(r.from) && !anchors.has(r.to)) continue
    graph.mentions[r.from] = data.domain.mentions[r.from]
    graph.mentions[r.to] = data.domain.mentions[r.to]
  }
  for (const r of links) {
    if (graph.mentions[r.from] && graph.mentions[r.to]) graph.relations[r.id] = r
  }
  graph.notes = notes
  return graph
}

export function noteChanges(graph: Graph, existing: Graph, makeId: () => string) {
  const key = (n: StudyNote) => JSON.stringify([n.point,n.text,n.source])
  const saved = new Set(Object.values(existing.notes ?? {}).map(key))
  const changes = []
  for (const n of Object.values(graph.notes ?? {})) {
    if (saved.has(key(n))) continue
    saved.add(key(n))
    const id = makeId()
    changes.push({ id, action: 'note', note: { ...n, id } })
  }
  return changes
}
