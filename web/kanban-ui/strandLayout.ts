import { isPrerequisite, type Bead } from './strandViews.ts'

const width = 218, height = 104, gapX = 72, gapY = 34, margin = 24
type Point = { x: number; y: number }
type Edge = { from: string; to: string; kind: 'parent' | 'blocks' | 'related'; type: string }

// Rank by containment and prerequisites together. Keep disconnected roots,
// diamonds and even legacy cycles inspectable without cloning any bead.
export function layoutGraph(beads: Bead[]) {
  const incoming = new Map(beads.map(n => [n.id, 0]))
  const outgoing = new Map<string, string[]>()
  const edges: Edge[] = []
  function connect(from: string, to: string, kind: Edge['kind'], type: string) {
    if (!incoming.has(from)) return
    edges.push({ from, to, kind, type })
    if (kind === 'related') return
    incoming.set(to, incoming.get(to)! + 1)
    if (!outgoing.has(from)) outgoing.set(from, [])
    outgoing.get(from)!.push(to)
  }
  for (const n of beads) {
    if (n.parent) connect(n.parent, n.id, 'parent', 'parent')
    for (const d of n.dependencies || []) {
      connect(d.depends_on_id, n.id, isPrerequisite(d.type) ? 'blocks' : 'related', d.type)
    }
  }
  const queue = beads.filter(n => !incoming.get(n.id)).map(n => n.id)
  const rank = new Map<string, number>()
  for (const id of queue) {
    for (const to of outgoing.get(id) || []) {
      rank.set(to, Math.max(rank.get(to) || 0, (rank.get(id) || 0) + 1))
      incoming.set(to, incoming.get(to)! - 1)
      if (!incoming.get(to)) queue.push(to)
    }
  }
  const positions = new Map<string, Point>()
  const rows = new Map<number, number>()
  let right = 0, bottom = 0, rootY = margin
  for (const n of beads) {
    const parent = positions.get(n.parent || '')
    const level = rank.get(n.id) || 0
    const x = margin + level * (width + gapX)
    const y = Math.max(parent?.y ?? rootY, rows.get(level) || margin)
    positions.set(n.id, { x, y })
    rows.set(level, y + height + gapY)
    right = Math.max(right, x + width)
    bottom = Math.max(bottom, y + height)
    rootY = bottom + gapY
  }
  function path(edge: Edge) {
    const a = positions.get(edge.from)!, b = positions.get(edge.to)!
    const x = a.x + width, y = a.y + height / 2, end = b.y + height / 2
    if (b.x === x + gapX) return `M${x} ${y} C${x + 40} ${y},${b.x - 40} ${end},${b.x} ${end}`
    // Long, backward and same-column links travel in the gutters.
    const lane = a.y + height + gapY / 2
    return `M${x} ${y} h16 V${lane} H${b.x - 16} V${end} h16`
  }
  return { positions, edges, path, width, height, right: right + margin, bottom: bottom + margin }
}
