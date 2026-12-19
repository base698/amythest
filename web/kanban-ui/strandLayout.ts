import { ancestors, isPrerequisite, type Bead, type Hierarchy } from './strandViews.ts'

const width = 242, height = 112, gapX = 72, gapY = 28, margin = 24
type Point = { x: number; y: number }
type Edge = { from: string; to: string; kind: 'blocks' | 'related' | 'handoff'; type: string }

// The current parent, or undefined for the implicit root of a forest.
// A selection deeper than the scope shows the level that contains it.
export function levelOwner({ nodes, root }: Hierarchy, scope: string, selected: string) {
  const focus = scope ? nodes.get(scope) : root
  if (!focus) return scope ? undefined : ancestors(nodes, selected).at(-2)
  const path = ancestors(nodes, selected)
  const at = path.indexOf(focus)
  return at === -1 || at === path.length - 1 ? focus : path.at(-2)!
}

// Draw one level at a time. Project cross-branch inputs
// onto those branches, leaving the underlying task links intact for drill-in.
export function workgraphScene(tree: Hierarchy, scope: string, selected: string, list: Bead[], searching: boolean) {
  const owner = levelOwner(tree, scope, selected)
  if (searching || (!owner && scope)) return { beads: list, scope }
  const visible = new Set(list.map(n => n.id))
  const branches = (tree.children.get(owner?.id || '') || []).filter(n => visible.has(n.id))
  const branch = new Map<string, string>()
  const cards = new Map(branches.map(n => [n.id, { ...n, dependencies: [] as NonNullable<Bead['dependencies']>, inputs: [] as string[] }]))
  for (const n of list) {
    const id = cards.has(n.id) ? n.id : branch.get(n.parent || '')
    if (id) branch.set(n.id, id)
  }
  for (const n of list) {
    const target = cards.get(branch.get(n.id) || '')
    if (!target) continue
    for (const dep of n.dependencies || []) {
      const from = branch.get(dep.depends_on_id)
      if (from && from !== target.id) target.dependencies.push({ ...dep, depends_on_id: from })
    }
    for (const input of n.inputs || []) {
      const from = branch.get(input)
      if (from && from !== target.id) target.inputs.push(from)
    }
  }
  return { beads: [...cards.values()], scope: owner?.id || '' }
}

// Containment belongs in breadcrumbs. Only prerequisites, handoffs and
// explicit links become wires. Each disconnected component gets its own ranks.
export function layoutGraph(beads: Bead[], columns = 4) {
  const incoming = new Map(beads.map(n => [n.id, 0]))
  const outgoing = new Map<string, string[]>()
  const neighbors = new Map(beads.map(n => [n.id, new Set<string>()]))
  const edges: Edge[] = []
  const seen = new Set<string>()
  function connect(from: string, to: string, kind: Edge['kind'], type: string) {
    const key = JSON.stringify([from, to, kind])
    if (!incoming.has(from) || seen.has(key)) return
    seen.add(key)
    edges.push({ from, to, kind, type })
    neighbors.get(from)!.add(to)
    neighbors.get(to)!.add(from)
    if (kind !== 'related') rankAfter(from, to)
  }
  function rankAfter(from: string, to: string) {
    incoming.set(to, incoming.get(to)! + 1)
    if (!outgoing.has(from)) outgoing.set(from, [])
    outgoing.get(from)!.push(to)
  }
  for (const n of beads) {
    for (const d of n.dependencies || []) {
      connect(d.depends_on_id, n.id, isPrerequisite(d.type) ? 'blocks' : 'related', d.type)
    }
    for (const input of n.inputs || []) connect(input, n.id, 'handoff', 'handoff')
  }
  // Discovery links describe session lineage. Use them only for placement,
  // after all required edges, and never invert a prerequisite or handoff.
  for (const { from, to, type } of edges) {
    if (type !== 'discovered-from') continue
    const reachable = new Set([to])
    for (const id of reachable) for (const next of outgoing.get(id) || []) reachable.add(next)
    if (!reachable.has(from)) rankAfter(from, to)
  }
  const outputs = new Map<string, Point>()
  const positions = new Map<string, Point>()
  const single: string[] = []
  const lanes = new Map<string, number>()
  const order = new Map(beads.map((n, i) => [n.id, i]))
  let right = 0, top = margin
  const dx = width + gapX, dy = height + gapY
  const owners = new Set(beads.filter(n => n.outputs?.length).map(n => n.id))
  // Put independent sessions with their own outputs above the larger trees.
  const independent = (id: string) => owners.has(id) && !neighbors.get(id)!.size
  for (const { id } of [...beads].sort((a,b) => Number(independent(b.id)) - Number(independent(a.id)))) {
    if (positions.has(id)) continue
    if (!neighbors.get(id)!.size && !owners.has(id)) { single.push(id); continue }
    const group = new Set([id])
    for (const member of group) for (const next of neighbors.get(member)!) group.add(next)
    const queue = [...group].filter(n => !incoming.get(n))
    const rank = new Map<string, number>()
    for (const from of queue) {
      for (const to of outgoing.get(from) || []) {
        rank.set(to, Math.max(rank.get(to) || 0, (rank.get(from) || 0) + 1))
        incoming.set(to, incoming.get(to)! - 1)
        if (!incoming.get(to)) queue.push(to)
      }
    }
    // Cycles and informational links do not imply an execution order.
    const levels = new Map<number, string[]>()
    for (const n of group) {
      const level = rank.get(n) || 0
      if (!levels.has(level)) levels.set(level, [])
      levels.get(level)!.push(n)
    }
    // A folded file group gets one slot directly beside its session.
    // It never contributes to task counts, dependency edges or readiness.
    const files = new Map<number, string[]>()
    for (const n of group) if (owners.has(n)) {
      const column = (rank.get(n) || 0) + 1
      if (!files.has(column)) files.set(column, [])
      files.get(column)!.push(n)
      if (!levels.has(column)) levels.set(column, [])
    }
    const rows = Math.max(...[...levels].map(([level, col]) => col.length + (files.get(level)?.length || 0)))
    for (const [level, col] of levels) {
      col.sort((a, b) => order.get(a)! - order.get(b)!)
      const x = margin + level * dx
      right = Math.max(right, x + width)
      const folded = files.get(level) || []
      const start = top + (rows - col.length - folded.length) * dy / 2
      col.forEach((n, i) => positions.set(n, { x, y: start + i * dy }))
      folded.forEach((n, i) => outputs.set(n, { x, y: start + (col.length + i) * dy }))
    }
    for (const n of group) lanes.set(n, top + rows * dy - gapY / 2)
    top += rows * dy + 12
  }
  const cols = Math.max(1, Math.floor(columns))
  single.forEach((id, i) => {
    const x = margin + i % cols * (width + gapY)
    positions.set(id, { x, y: top + Math.floor(i / cols) * dy })
    right = Math.max(right, x + width)
  })
  const bottom = top + Math.ceil(single.length / cols) * dy - gapY
  function path(edge: Pick<Edge, 'from' | 'to'>, output = false) {
    const a = positions.get(edge.from)!, b = (output ? outputs : positions).get(edge.to)!
    const x = a.x + width, y = a.y + height / 2, end = b.y + height / 2
    if (b.x === x + gapX) return `M${x} ${y} C${x + 40} ${y},${b.x - 40} ${end},${b.x} ${end}`
    if (a.x === b.x && a !== b) return `M${x} ${y} h8 q10 0 10 10 V${end} H${x}`
    // Route long wires between rows, outside the text of every card.
    const lane = lanes.get(edge.from)!
    return `M${x} ${y} h16 V${lane} H${b.x - 16} V${end} h16`
  }
  return { positions, outputs, edges, path, width, height, right: right + margin, bottom: bottom + margin }
}
