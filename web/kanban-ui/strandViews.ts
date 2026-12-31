import type { Card, Comment, Priority, Status } from './BoardView'
import { KANBAN_MOUNT, PROJECT_PATH } from './mount.ts'

export type StrandRoute = { project: string; view: 'board' | 'graph'; scope: string; bead: string; source?: string }
export const strandAPI = KANBAN_MOUNT + '/api/strand'

export function strandRoute(location: Pick<Location, 'pathname' | 'search'>): StrandRoute | null {
  if (location.pathname !== PROJECT_PATH && location.pathname + '/' !== PROJECT_PATH) return null
  const params = new URLSearchParams(location.search)
  const project = params.get('project')
  if (!project) return null
  return {
    project, view: params.get('view') === 'graph' ? 'graph' : 'board',
    ...(params.get('source') ? { source: params.get('source')! } : {}),
    scope: params.get('scope') || '', bead: params.get('bead') || '',
  }
}

export function strandPath({ project, view, scope, bead, source }: StrandRoute): string {
  const params = new URLSearchParams({ project, view })
  if (source) params.set('source', source)
  if (scope) params.set('scope', scope)
  if (bead) params.set('bead', bead)
  return PROJECT_PATH + '?' + params
}

export type Dependency = { type: string; depends_on_id: string }
export type Bead = {
  areaState?: { column: string; active: number; blocked: number; remaining?: number }
  id: string; title: string; type: string; status: string; column: Status; priority: number
  description?: string; acceptance?: string; assignee?: string; labels?: string[]
  parent?: string; blocked?: boolean; archived?: boolean; dependencies?: Dependency[]
  provider?: string; role?: string; controller_bead?: string; outputs?: { path: string; size: number; goal?: boolean }[]
  workgraph?: boolean; inputs?: string[]; waiting?: { kind: string; bead?: string }[]
  childProgress?: Card['childProgress']
  card?: { board: string; id: string; doneAt?: string; comments?: Comment[] }
  related?: { project: string; bead: string; title: string; state: string; note?: string }[]
}
export type StrandSnapshot = { project: string; nodes: Bead[] }
export type Draft = Partial<Pick<Bead, 'title' | 'description' | 'parent' | 'type' | 'dependencies'>>
export type Drafts = Map<string, Draft>

export function asCard(node: Bead): Card {
  const text = [node.description, node.acceptance && '## Acceptance criteria\n' + node.acceptance].filter(Boolean).join('\n\n')
  return {
    id: node.id, title: node.title || node.id, description: text, labels: node.labels || [],
    priority: ('p' + node.priority) as Priority, status: node.column, assignee: node.assignee,
    blocked: node.blocked, childProgress: node.childProgress, comments: node.card?.comments || [], createdAt: '', updatedAt: '',
  }
}

export function isPrerequisite(type: string) {
  return ['blocks', 'conditional-blocks', 'waits-for', 'depends-on', 'blocked-by'].includes(type)
}

// Follow containment or blocking edges independently. A dependency never
// establishes ownership, even when the two beads have different roots.
export function reaches(nodes: Map<string, Bead>, from: string, to: string, relation: 'parent' | 'blocks') {
  const seen = new Set<string>()
  const queue = [from]
  while (queue.length) {
    const id = queue.pop()!
    if (id === to) return true
    if (seen.has(id)) continue
    seen.add(id)
    const node = nodes.get(id)
    if (relation === 'parent') {
      if (node?.parent) queue.push(node.parent)
    } else {
      for (const d of node?.dependencies || []) if (isPrerequisite(d.type)) queue.push(d.depends_on_id)
    }
  }
  return false
}

export function linkError(nodes: Map<string, Bead>, node: Bead, target: string, type: string) {
  if (!nodes.has(target)) return 'Choose a bead in this project.'
  if (target === node.id) return 'A bead cannot link to itself.'
  if (target === node.parent || node.dependencies?.some(d => d.depends_on_id === target)) return 'Already linked to this bead.'
  if (isPrerequisite(type) && reaches(nodes, target, node.id, 'blocks')) return 'This prerequisite would make a cycle.'
  return ''
}

export function ancestors(nodes: Map<string, Bead>, id: string): Bead[] {
  const chain: Bead[] = []
  let current = nodes.get(id)
  while (current && chain.length < nodes.size) {
    chain.push(current)
    current = nodes.get(current.parent || '')
  }
  return chain.reverse()
}

export function projectBeads(source: Bead[], drafts: Drafts) {
  const nodes = new Map(source.map(n => [n.id, { ...n, ...drafts.get(n.id), workgraph: n.workgraph === true }]))
  const children = new Map<string, Bead[]>()
  for (const node of nodes.values()) {
    const parent = node.parent && nodes.has(node.parent) ? node.parent : ''
    if (!children.has(parent)) children.set(parent, [])
    children.get(parent)!.push(node)
  }
  const ordered: Bead[] = []
  const stack = [...(children.get('') || [])].reverse()
  while (stack.length) {
    const n = stack.pop()!
    ordered.push(n)
    const next = children.get(n.id) || []
    for (let i = next.length - 1; i >= 0; i--) stack.push(next[i])
  }
  // An incoming change may conflict with a previously legal local move.
  if (ordered.length !== nodes.size) throw new Error('Parent cycle')
  if ([...drafts.values()].some(d => d.parent !== undefined || d.type !== undefined)) {
    // Preview structural changes only. Unedited reads use Strand's counts.
    const archived = new Set<string>()
    for (const n of ordered) {
      if (n.archived || archived.has(n.parent || '')) archived.add(n.id)
      n.childProgress = undefined
    }
    for (let i = ordered.length - 1; i >= 0; i--) {
      const n = ordered[i], parent = nodes.get(n.parent || '')
      if (!parent || archived.has(n.id)) continue
      const task = n.type !== 'gate' && n.type !== 'epic'
      const total = (n.childProgress?.total || 0) + Number(task)
      if (total) {
        const sum = parent.childProgress ||= { total: 0, completed: 0 }
        sum.total += total
        sum.completed += (n.childProgress?.completed || 0) + Number(task && n.status === 'closed')
      }
    }
  }
  const roots = children.get('') || []
  const root = roots.length === 1 && roots[0].type === 'epic' && !roots[0].parent &&
    (children.has(roots[0].id) || roots[0].childProgress || roots[0].workgraph) ? roots[0] : undefined
  const activity = new Map<string, { waiting: number; working: number }>()
  for (let i = ordered.length - 1; i >= 0; i--) {
    const n = ordered[i]
    if (!n.parent || n.archived) continue
    const own = activity.get(n.id)
    const parent = activity.get(n.parent) || { waiting: 0, working: 0 }
    parent.waiting += (own?.waiting || 0) + Number(!!n.blocked && n.column !== 'done')
    parent.working += (own?.working || 0) + Number(n.column === 'in_progress')
    activity.set(n.parent, parent)
  }
  return { nodes, children, ordered, root, activity }
}

export type Hierarchy = ReturnType<typeof projectBeads>

export function visibleBeads({ ordered, nodes, root }: Hierarchy, scope: string, filter: string) {
  const inside = new Set<string>()
  const query = filter.trim().toLowerCase()
  return ordered.filter(n => {
    if (scope && scope !== n.id && !inside.has(n.parent || '')) return false
    inside.add(n.id)
    if (n === root) return false
    return !query || [n.id, n.title, n.type, n.status, n.assignee, n.description, n.acceptance, ...(n.labels || []),
      nodes.get(n.parent || '')?.title].some(field => field?.toLowerCase().includes(query))
  })
}

// Unrelated bd edits can be displayed immediately. Hold the preview on its
// original source if applying it would replace a changed field, lose a bead,
// or validate a proposed graph edit against a different topology.
export function draftConflict(base: StrandSnapshot, next: StrandSnapshot, drafts: Drafts) {
  if (base === next) return false
  const incoming = new Map(next.nodes.map(n => [n.id, n]))
  const structural = [...drafts.values()].some(d => d.type || d.parent !== undefined || d.dependencies)
  if (structural && base.nodes.length !== next.nodes.length) return true
  for (const old of base.nodes) {
    const n = incoming.get(old.id), patch = drafts.get(old.id)
    if (!n) {
      if (patch || structural) return true
      continue
    }
    if (structural && (old.parent !== n.parent || old.type !== n.type ||
        JSON.stringify(old.dependencies) !== JSON.stringify(n.dependencies))) return true
    if (patch?.title !== undefined && old.title !== n.title) return true
    if (patch?.description !== undefined && old.description !== n.description) return true
  }
  return false
}

// Follow only confirmed correspondences from a board. Multiple workgraphs
// require choosing a link explicitly. A direct card URL stays on its board.
export function linkedGraph(snapshot?: StrandSnapshot) {
  const links = new Set(snapshot?.nodes.flatMap(n => n.card ? n.related?.map(r => r.project) || [] : []))
  return links.size === 1 ? [...links][0] : undefined
}

// Only a configured board can be the return destination for a standalone graph.
export function linkedBoard(snapshot: StrandSnapshot, bindings: ReadonlyMap<string, string>) {
  const boards = new Set<string>()
  for (const node of snapshot.nodes) {
    for (const { project } of node.related || []) {
      if (project !== snapshot.project && bindings.has(project)) boards.add(project)
    }
  }
  return boards.size === 1 ? [...boards][0] : undefined
}

export function waitReasons(node: Bead, nodes: Map<string, Bead>) {
  if (!node.blocked || node.column === 'done') return []
  const labels: Record<string, string> = {
    prerequisite: 'Waiting on', ancestor: 'Parent on hold', approval: 'Approval unconfirmed',
    review: 'Review pending', handoff: 'Waiting for handoff', unresolved: 'Handoff could not be resolved',
    cycle: 'Circular handoff', bd: 'Beads has not marked this task ready',
    status: 'Status in Beads is ' + node.status.replaceAll('_', ' '),
  }
  const items = node.waiting?.length ? node.waiting : [{ kind: node.card ? 'manual' : 'unknown', bead: undefined }]
  return items.map(({ kind, bead }) => {
    const source = bead && nodes.get(bead)
    const label = kind === 'manual' ? 'Marked blocked on the original card' : labels[kind] || 'No reason recorded'
    return { kind, id: source ? source.id : '', label, title: source ? source.title || source.id : bead || '' }
  })
}

export function waitSummary(node: Bead, nodes: Map<string, Bead>) {
  const items = waitReasons(node, nodes)
  if (!items.length) return ''
  const { label, title } = items[0]
  return [label, title, items.length > 1 ? '+' + (items.length - 1) + ' more' : ''].filter(Boolean).join(' ')
}
