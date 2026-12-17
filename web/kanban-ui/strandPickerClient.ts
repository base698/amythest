import { strandAPI } from './strandViews.ts'
import {
  refKey, selected, spaceKey, type Change, type Intent, type PickerView, type Preview, type Space,
} from './strandPicker.ts'

export type Catalog = {
  spaces: PickerView['spaces']
  projects: { alias: string; project_id: string }[]
  view?: PickerView
}

export class PickerError extends Error {
  status: number
  constructor(status: number) {
    super('Workspace picker unavailable.')
    this.status = status
  }
}

async function request(csrf: string, signal: AbortSignal, suffix: string, body?: Change | Intent) {
  if (!csrf || !/^\/(?:[a-z0-9_~-][a-z0-9_.~-]*\/)*kanban\/api\/strand$/i.test(strandAPI)) throw new PickerError(403)
  const response = await fetch(strandAPI + '/picker' + suffix, {
    credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error', signal,
    method: !body ? 'GET' : 'op' in body ? 'PATCH' : 'POST',
    headers: { 'X-CSRF-Token': csrf, ...(body ? { 'Content-Type': 'application/json' } : {}) },
    body: body ? JSON.stringify(body) : undefined,
  })
  if (!response.ok || response.redirected) throw new PickerError(response.status)
  return response.json()
}

export function previewPicker(csrf: string, signal: AbortSignal, intent: Intent): Promise<Preview> {
  return request(csrf, signal, '/preview', intent)
}

// Only a verified project ID can be translated to the navigation alias.
// A poll never supplies navigation by itself.
export function activeProject(data: Catalog) {
  const current = data.view && selected(data.view)
  return current && data.projects.find(p => p.project_id === current.graph.project_id)?.alias
}

export async function readPicker(csrf: string, signal: AbortSignal, aliases: string[], space?: Space, change?: Change): Promise<Catalog> {
  const suffix = space && !change ? '?' + new URLSearchParams({ machine: space.machine, space: space.id }) : ''
  const data: Catalog = await request(csrf, signal, suffix, change)
  const { spaces, projects, view } = data
  const invalid = () => { throw new PickerError(503) }
  if (!Array.isArray(spaces) || !spaces.length || !Array.isArray(projects) || !projects.length ||
      spaces.some(d => !d.space.machine.trim() || !d.space.id.trim() || typeof d.online !== 'boolean') ||
      projects.some(p => !p.project_id.trim() || !aliases.includes(p.alias)) ||
      new Set(spaces.map(d => spaceKey(d.space))).size !== spaces.length ||
      new Set(projects.map(p => p.project_id)).size !== projects.length ||
      new Set(projects.map(p => p.alias)).size !== projects.length) invalid()
  if (!view) {
    if (change || space) invalid()
    return data
  }
  const known = (id: string) => projects.some(p => p.project_id === id)
  if (!view.revision || !Array.isArray(view.graphs) || !Array.isArray(view.spaces) ||
      !spaces.some(d => spaceKey(d.space) === spaceKey(view.space)) ||
      (space && spaceKey(view.space) !== spaceKey(space)) ||
      view.spaces.length !== spaces.length ||
      view.spaces.some(d => !spaces.some(s => spaceKey(s.space) === spaceKey(d.space) && s.online === d.online)) ||
      view.graphs.some(e => !known(e.graph.project_id) || !e.graph.bead)) invalid()
  if (view.current) {
    const c = view.current
    const row = view.graphs.find(e => refKey(e.graph) === refKey(c.graph))
    if (!row?.paired || !Array.isArray(c.beads) || typeof c.draft !== 'string' ||
        c.beads.some(b => b.ref.project_id !== c.graph.project_id) ||
        (row.stale ? c.draft || c.beads.length : !selected(view))) invalid()
  }
  if (change && (view.revision === change.revision || spaceKey(change.space) !== spaceKey(view.space) ||
      (change.op === 'select' && (!selected(view) || refKey(view.current!.graph) !== refKey(change.graph) ||
        (change.bead && refKey(view.current!.bead) !== refKey(change.bead)))))) invalid()
  return data
}
