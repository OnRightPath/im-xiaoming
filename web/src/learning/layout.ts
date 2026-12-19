import { edges, type Graph, type Relation } from './graph'

export type Point = { x: number; y: number }
export type Vertex = Point & { id: string; radius: number; title: string }
export type Arc = Point & { relation: Relation; path: string; label: string }

function short(text: string, max: number) {
  const chars = Array.from(text)
  return chars.length <= max ? text : chars.slice(0, max - 1).join('') + '…'
}

// Keep the overview stable when focus changes. For large graphs, draw a
// bounded breadth-first slice, with the rest reachable by search or a new focus.
export function layout(graph: Graph, focus: string, depth: 0 | 1 | 2, compact = false) {
  const local = depth === 1
  const ids = Object.keys(graph.mentions).sort()
  const links = edges(graph).sort((a, b) => a.id.localeCompare(b.id))
  const neighbors = new Map(ids.map(id => [id, new Set<string>()]))
  for (const { from, to } of links) {
    neighbors.get(from)?.add(to)
    neighbors.get(to)?.add(from)
  }
  const limit = 110
  const seen = new Set<string>()
  const clusters: string[][] = []
  const roots = depth || ids.length > limit ? [focus, ...ids] : ids
  for (const root of roots) {
    if (seen.size >= limit || (depth && clusters.length)) break
    if (seen.has(root) || !neighbors.has(root)) continue
    const group = [root]
    seen.add(root)
    for (const id of group) {
      if (depth && id !== root && (depth === 1 || !neighbors.get(root)!.has(id))) break
      for (const next of neighbors.get(id)!) {
        if (seen.size >= limit) break
        if (!seen.has(next)) { seen.add(next); group.push(next) }
      }
    }
    clusters.push(group)
  }

  // Approximate graph distances by relaxing pairwise springs. Components
  // are packed separately so disconnected concepts never imply a relation.
  const components = clusters.map(group => {
    // Keep adjacent neighbors next to each other around the focus.
    if (local && group.length > 3) {
      for (let i = 2; i < group.length; i++) {
        const next = group.findIndex((id,j) => j >= i && neighbors.get(group[i-1])!.has(id))
        if (next > i) group.splice(i, 0, group.splice(next, 1)[0])
      }
    }
    const n = group.length
    const d = group.map(a => group.map(b => a === b ? 0 : neighbors.get(a)!.has(b) ? 1 : Infinity))
    for (let k = 0; k < n; k++) for (let i = 0; i < n; i++) for (let j = 0; j < n; j++)
      d[i][j] = Math.min(d[i][j], d[i][k] + d[k][j])
    const points = group.map((id, i) => ({
      id, radius: 11 + Math.min(7, neighbors.get(id)!.size * 2),
      title: short(graph.mentions[id].name, 11),
      x: Math.cos(i * 2 * Math.PI / n) * 100,
      y: Math.sin(i * 2 * Math.PI / n) * 100,
    }))
    for (let step = 0; !local && step < 125; step++) {
      for (let i = 0; i < n; i++) for (let j = i + 1; j < n; j++) {
        const a = points[i], b = points[j]
        const dx = a.x - b.x, dy = a.y - b.y
        const distance = Math.max(.1, Math.hypot(dx, dy))
        const target = 208 * Math.pow(d[i][j], .72)
        const shift = (target - distance) / distance * (.25 - step * .0017) /
          (distance < 174 ? 1 : d[i][j] ** 2)
        a.x += dx * shift; b.x -= dx * shift
        a.y += dy * shift; b.y -= dy * shift
      }
    }
    // Align the longest axis with the reading direction.
    const mean = (fn: (p: Point) => number) => points.reduce((s,p) => s + fn(p), 0) / n
    const angle = .5 * Math.atan2(mean(p => 2 * p.x * p.y), mean(p => p.x ** 2 - p.y ** 2))
    for (const p of points) {
      const { x, y } = p
      p.x = x * Math.cos(angle) + y * Math.sin(angle)
      p.y = (y * Math.cos(angle) - x * Math.sin(angle)) * .88
    }
    if (local) {
      const count = n - 1
      const radius = Math.max(compact ? 162 : 210, count * (compact ? 24 : 29))
      points.forEach((p, i) => {
        const theta = (i - 1) * 2 * Math.PI / count + (count === 4 ? Math.PI / 4 : 0)
        p.x = i ? radius * Math.cos(theta) : 0
        p.y = i ? radius * Math.sin(theta) * .88 : 0
        if (compact) p.title = short(p.title, 6)
      })
    }
    const minX = Math.min(...points.map(p => p.x)), minY = Math.min(...points.map(p => p.y))
    const pad = compact && local ? 64 : 100
    for (const p of points) { p.x += pad - minX; p.y += 48 - minY }
    return { points, width: Math.max(...points.map(p => p.x)) + pad, height: Math.max(...points.map(p => p.y)) + 66 }
  }).sort((a, b) => b.points.length - a.points.length)
  const rowLimit = Math.max(1, ...components.map(c => c.width), Math.sqrt(components.reduce((s,c) => s + c.width * c.height, 0) * 1.55))
  let x = 0, y = 0, width = 0, height = 0
  const vertices = new Map<string, Vertex>()
  for (const c of components) {
    if (x + c.width > rowLimit) { x = 0; y = height }
    for (const p of c.points) vertices.set(p.id, { ...p, x: p.x + x, y: p.y + y })
    x += c.width
    width = Math.max(width, x)
    height = Math.max(height, y + c.height)
  }
  const visible = links.filter(r => seen.has(r.from) && seen.has(r.to))
  return { vertices, width, height, visible: visible.slice(0, 220), total: ids.length, links: links.length }
}

export function drawArcs(vertices: Map<string, Vertex>, relations: Relation[]) {
  const arcs: Arc[] = []
  const points = [...vertices.values()]
  for (const relation of relations) {
    const a = vertices.get(relation.from)!, b = vertices.get(relation.to)!
    const dx = b.x - a.x, dy = b.y - a.y
    const length = Math.max(1, Math.hypot(dx, dy))
    // Try both sides of the chord for parallel links and label collisions.
    const bends = [0, 36, -36, 66, -66, 94, -94, 120, -120]
    const options = bends.map(bend => {
      const x = (a.x + b.x) / 2 - dy / length * bend
      const y = (a.y + b.y) / 2 + dx / length * bend
      const blocked = points.some(p =>
        (p !== a && p !== b && Math.abs(x - p.x) < 52 && Math.abs(y - p.y) < 26) ||
        (Math.abs(x - p.x) < (p.title.length * 8 + relation.kind.length * 7 + 8) && Math.abs(y - p.y - p.radius - 18) < 22))
      const count = arcs.filter(p => Math.abs(x - p.x) < (Math.min(p.label.length, 9) + Math.min(relation.kind.length, 9)) * 7 + 8 && Math.abs(y - p.y) < 24).length
      const behindNode = points.some(p => p !== a && p !== b && Math.hypot(x-p.x,y-p.y) < 50)
      return { x, y, cost: (behindNode ? 10 : 0) + (blocked ? 5 : 0) + count + Math.abs(bend) / 150 }
    })
    const { x, y } = options.sort((l, r) => l.cost - r.cost)[0]
    const cx = 2 * x - (a.x + b.x) / 2, cy = 2 * y - (a.y + b.y) / 2
    const stop = (p: Vertex) => {
      const ratio = (p.radius + 4) / Math.max(1, Math.hypot(cx - p.x, cy - p.y))
      return [p.x + (cx - p.x) * ratio, p.y + (cy - p.y) * ratio].join(',')
    }
    arcs.push({ x, y, relation, label: short(relation.kind, 9), path: 'M' + stop(a) + ' Q' + cx + ',' + cy + ' ' + stop(b) })
  }
  return arcs
}
