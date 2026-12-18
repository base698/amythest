import { linkError, strandAPI, type Dependency, type Draft, type StrandSnapshot } from './strandViews.ts'

export interface StrandEditSnapshot extends StrandSnapshot {
  revision?: string
  canEdit?: boolean
  review_project_id?: string
  canvas_project_id?: string
  project_id?: string
}

export type StrandSaved = {
  base: StrandEditSnapshot
  bead: string
  draft: Draft
}

export type StrandEditsProps = {
  csrf?: string
  base?: StrandEditSnapshot
  current?: StrandEditSnapshot
  bead: string
  draft?: Draft
  onSaved: (next: StrandEditSnapshot, saved: StrandSaved) => void
}

type Patch = {
  project_id: string
  revision: string
  bead: string
  title?: string
  description?: string
  add?: Dependency[]
}

const local: RequestInit = { credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error' }
const query = (project: string) => '?' + new URLSearchParams({ project })
const endpoint = (project: string) => strandAPI + '/edits' + query(project)

// A missing adapter or unconfigured alias uses the original export. Never
// substitute an export on an authorization, conflict, network or store error.
export async function fetchStrandProject(project: string, signal: AbortSignal, request = fetch): Promise<Response> {
  const response = await request(endpoint(project), { ...local, signal })
  if (response.status !== 404 || signal.aborted) return response
  return request(strandAPI + query(project), { ...local, signal })
}

type Input = Omit<StrandEditsProps, 'onSaved'>
type Plan = { problem: string } | { patch: Patch; saved: StrandSaved }
const stale = 'The project changed. Your draft is intact. Refresh and compare it before saving.'
const uncertain = 'Could not verify the save. Your draft is intact. Refresh and check the bead before retrying.'

// Diff against the unmodified, revision-bearing source captured at the first
// keystroke. Never borrow a newer revision from a poll or from another alias.
export function planStrandEdit({ base, current, bead, draft, csrf }: Input): Plan {
  if (!base || !draft || !bead) return { problem: 'Select a bead with a draft.' }
  if (!base.canEdit || !base.revision || !base.project_id) return { problem: 'This draft started in a read-only view.' }
  if (!current || current.project !== base.project || current.project_id !== base.project_id ||
      current.revision !== base.revision) return { problem: stale }
  if (!current.canEdit || !csrf) return { problem: 'Sign in with edit access to save this draft.' }
  const nodes = new Map(base.nodes.map(n => [n.id, n]))
  const node = nodes.get(bead)
  if (!node) return { problem: stale }
  if (node.archived || node.status === 'archived' || node.status === 'closed') {
    return { problem: 'Closed or archived beads cannot be edited here.' }
  }
  if (Object.keys(draft).some(k => !['title', 'description', 'dependencies', 'parent', 'type'].includes(k))) {
    return { problem: 'This draft contains unsupported changes. No part will be saved.' }
  }
  if ((draft.parent !== undefined && draft.parent !== (node.parent || '')) ||
      (draft.type !== undefined && draft.type !== node.type)) {
    return { problem: 'Moving or promoting a bead requires separate human confirmation. The whole draft stays in preview.' }
  }
  const patch: Patch = { project_id: base.project_id, revision: base.revision, bead }
  if (draft.title !== undefined && draft.title !== node.title) {
    if (!draft.title.trim() || /[\0\r\n]/.test(draft.title)) return { problem: 'Enter a nonempty, single-line title.' }
    patch.title = draft.title
  }
  if (draft.description !== undefined && draft.description !== (node.description || '')) {
    if (draft.description.includes('\0')) return { problem: 'Remove null characters from the description before saving.' }
    patch.description = draft.description
  }
  if (draft.dependencies !== undefined) {
    // Consume matching edges exactly once. Existing foreign kinds and
    // unresolved targets stay on the server, even on a mixed field edit.
    const additions = [...draft.dependencies]
    for (const edge of node.dependencies || []) {
      const i = additions.findIndex(d => d.type === edge.type && d.depends_on_id === edge.depends_on_id)
      if (i < 0) return { problem: 'Removing or replacing links requires separate human confirmation. The whole draft stays in preview.' }
      additions.splice(i, 1)
    }
    const seen = new Set<string>()
    for (const d of additions) {
      const target = d.depends_on_id
      if (d.type !== 'blocks' && d.type !== 'discovered-from') {
        return { problem: 'Only new prerequisite and discovered-from links can be saved.' }
      }
      const problem = linkError(nodes, node, target, d.type)
      if (problem || seen.has(target)) return { problem: problem || 'Choose each target only once.' }
      seen.add(target)
    }
    if (additions.length) patch.add = additions
  }
  if (patch.title === undefined && patch.description === undefined && !patch.add) return { problem: 'No changes to save.' }
  return { patch, saved: { base, bead, draft } }
}

export async function saveStrandEdit(input: Input, request = fetch) {
  const plan = planStrandEdit(input)
  if ('problem' in plan) throw new Error(plan.problem)
  const { saved, patch } = plan
  let response: Response
  try {
    response = await request(endpoint(saved.base.project), {
      ...local, method: 'PATCH',
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': input.csrf! },
      body: JSON.stringify(patch),
    })
  } catch {
    throw new Error(uncertain)
  }
  if (response.status === 409 || response.status === 412) throw new Error(stale)
  if (response.status === 401 || response.status === 403) throw new Error('Save denied. Check your session and project permissions.')
  if (response.status === 400 || response.status === 422) throw new Error('Check the text and new local links. This edit is unsupported.')
  if (!response.ok || response.redirected) throw new Error(uncertain)
  const next: StrandEditSnapshot | null = await response.json().catch(() => null)
  if (!next || next.project !== saved.base.project || next.project_id !== patch.project_id || next.canEdit !== true ||
      typeof next.revision !== 'string' || !next.revision || next.revision === patch.revision ||
      !Array.isArray(next.nodes)) throw new Error(uncertain)
  const node = next.nodes.find(n => n?.id === saved.bead)
  if (!node || (patch.title !== undefined && node.title !== patch.title) ||
      (patch.description !== undefined && (node.description || '') !== patch.description) ||
      patch.add?.some(d => !Array.isArray(node.dependencies) ||
        !node.dependencies.some(e => e?.type === d.type && e.depends_on_id === d.depends_on_id))) {
    throw new Error(uncertain)
  }
  return { next, saved }
}
