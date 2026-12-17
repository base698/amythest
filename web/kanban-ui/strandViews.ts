import type { Card, Comment, Priority, Status } from './BoardView'
import { KANBAN_MOUNT } from './mount.ts'

export type StrandRoute = { project: string; view: 'board' | 'graph'; scope: string; bead: string }
export const strandAPI = KANBAN_MOUNT + '/api/strand'
const path = KANBAN_MOUNT + '/_strand'

export function strandRoute(location: Pick<Location, 'pathname' | 'search'>): StrandRoute | null {
  if (location.pathname !== path) return null
  const params = new URLSearchParams(location.search)
  return {
    project: params.get('project') || '', view: params.get('view') === 'graph' ? 'graph' : 'board',
    scope: params.get('scope') || '', bead: params.get('bead') || '',
  }
}

export function strandPath({ project, view, scope, bead }: StrandRoute): string {
  const params = new URLSearchParams({ project, view })
  if (scope) params.set('scope', scope)
  if (bead) params.set('bead', bead)
  return path + '?' + params
}

export type Dependency = { type: string; depends_on_id: string }
export type Bead = {
  id: string; title: string; type: string; status: string; column: Status; priority: number
  description?: string; acceptance?: string; assignee?: string; labels?: string[]
  parent?: string; blocked?: boolean; archived?: boolean; dependencies?: Dependency[]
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
  const nodes = new Map(source.map(n => [n.id, { ...n, ...drafts.get(n.id) }]))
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
  return { nodes, children, ordered }
}

export type Hierarchy = ReturnType<typeof projectBeads>

export function visibleBeads({ ordered, nodes }: Hierarchy, scope: string, filter: string) {
  const inside = new Set<string>()
  const query = filter.trim().toLowerCase()
  return ordered.filter(n => {
    if (scope && scope !== n.id && !inside.has(n.parent || '')) return false
    inside.add(n.id)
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
