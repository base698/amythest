import { saveCardCanvas, type CanvasMeta } from '../kanban-ui/CardCanvasData.ts'
import { readStrandCanvas, saveStrandCanvas } from '../kanban-ui/StrandCanvasData.ts'
import { strandAPI, type Bead } from '../kanban-ui/strandViews.ts'
import type { StrandEditSnapshot } from '../kanban-ui/strandEdits.ts'

type Slot = { project?: string; bead?: string; binding?: { card_id?: string; board?: string }; status: string; last_output_at?: string }
export type Target = {
  project: string; projectId?: string; bead: string; title: string; board?: string; card?: string
  active: boolean; updated: number; state: string
}

export function beadTargets(view: StrandEditSnapshot, board: string | undefined, slots: Slot[], canvas: CanvasMeta): Target[] {
  const project = view.project
  const projectId = view.canvas_project_id || (view.canEdit ? view.project_id : undefined)
  if (!board && (!projectId || !view.revision || canvas.board && !view.canvas_project_id || canvas.card)) return []
  return view.nodes.flatMap((n: Bead & { updatedAt?: string }) => {
    if (n.archived || ['closed', 'archived'].includes(n.status) || n.column === 'done') return []
    if (board && (n.card?.board !== board || !n.card.id || canvas.card || canvas.board && canvas.board !== board)) return []
    const linked = slots.filter(s => s.status !== 'gone' && (board
      ? s.binding?.card_id === n.card?.id && (!s.binding?.board || s.binding.board === board)
      : s.project === project && s.bead === n.id))
    const active = n.column === 'in_progress' || linked.some(s => s.status === 'working' || s.status === 'blocked')
    const updated = Math.max(Date.parse(n.updatedAt || '') || 0, ...linked.map(s => Date.parse(s.last_output_at || '') || 0))
    return [{ project, projectId, bead: n.id, title: n.title || n.id, board, card: n.card?.id,
      active, updated, state: active ? 'Active' : n.column.replaceAll('_', ' ') }]
  })
}

export function findTargets(targets: Target[], search: string) {
  const terms = search.toLowerCase().trim().split(/\s+/)
  return targets.filter(t => {
    const text = [t.project, t.title, t.bead].join(' ').toLowerCase()
    return terms.every(term => text.includes(term))
  }).sort((a, b) => Number(b.active) - Number(a.active) || b.updated - a.updated || a.title.localeCompare(b.title))
}

export async function loadTargets(base: string, canvas: CanvasMeta, signal: AbortSignal) {
  async function read<T>(url: string): Promise<T> {
    const r = await fetch(url, { signal, cache: 'no-store', mode: 'same-origin', redirect: 'error' })
    if (!r.ok) throw new Error('Could not load Strand. Check your sign-in and try again.')
    return r.json()
  }
  const [projects, boards, work] = await Promise.all([
    read<string[]>(strandAPI), read<Record<string, string>>(strandAPI + '?bindings'),
    read<{ slots?: Slot[] }>(base + 'api/work/snapshot?summary=1').catch(() => ({ slots: [] })),
  ])
  const results = await Promise.allSettled(projects.map(async project => {
    const query = '?' + new URLSearchParams({ project })
    const board = boards[project]
    let view = await read<StrandEditSnapshot>(strandAPI + query)
    if (!board && !view.canvas_project_id) {
      // A published export alone is never a writable target.
      const res = await fetch(strandAPI + '/edits' + query, { signal, cache: 'no-store', redirect: 'error' })
      if (res.status === 404) return []
      if (!res.ok) throw new Error('Project unavailable')
      view = await res.json()
    }
    if (view.project !== project) throw new Error('Wrong project')
    if (!board && canvas.board && !Object.values(boards).includes(canvas.board)) return []
    return beadTargets(view, board, work.slots || [], canvas)
  }))
  return { targets: results.flatMap(r => r.status === 'fulfilled' ? r.value : []),
    missing: projects.filter((_, i) => results[i].status === 'rejected') }
}

export async function attachDrawing(base: string, target: Target, canvas: CanvasMeta, csrf: () => Promise<string>) {
  const { project, projectId, bead, board, card } = target
  if (board && card) {
    const saved = await saveCardCanvas(base, { board, card, workspace: canvas.workspace }, { link: canvas })
    if (saved.id !== canvas.id || saved.card !== card || saved.board !== board) throw new Error('Check the card to verify placement.')
    return saved
  }
  if (!projectId) throw new Error('Missing project identity.')
  const view = await readStrandCanvas({ project, project_id: projectId, bead }, new AbortController().signal)
  if (!view.items.some(m => m.id === canvas.id && m.attached)) {
    await saveStrandCanvas(view, await csrf(), { action: 'link', id: canvas.id, rev: canvas.rev })
  }
  return canvas
}
