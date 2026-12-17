import { KANBAN_MOUNT } from './mount.ts'
import type { Bead } from './strandViews.ts'

// A title marks a related source and is only ever a label. Project and bead
// are exact IDs from the server's own projection and configured links.
export type ArtifactSource = { project: string; bead: string; title?: string }

// The origin and endpoint never come from a bead, filename or API response.
export const strandMount = /^\/(?:[a-z0-9_~-][a-z0-9_.~-]*\/)*kanban$/i.test(KANBAN_MOUNT)
  ? KANBAN_MOUNT + '/api/strand' : ''

export const privateRead = (signal: AbortSignal): RequestInit =>
  ({ signal, credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error' })

export function denied(status: number) {
  if (status === 401) return 'Sign in again to view artifacts.'
  if (status === 403) return 'You don’t have access to these artifacts.'
  return ''
}

export const sourceKey = ({ project, bead }: ArtifactSource) => JSON.stringify([project, bead])

// Only a board card's explicit links lead to another bead's files.
export function beadSources(project: string, node: Pick<Bead, 'id' | 'card' | 'related'>): ArtifactSource[] {
  const related = node.card && Array.isArray(node.related) ? node.related : []
  return [{ project, bead: node.id }, ...related.map(r => ({ project: r.project, bead: r.bead, title: r.title || r.bead || 'Linked item' }))]
}

// Two projections of one board are ambiguous, as in the server's card lookup.
export function boardProject(bindings: Map<string, string>, projects: string[] | undefined, board: string) {
  const found = [...bindings].filter(([project, id]) => id === board && projects?.includes(project))
  return found.length === 1 ? found[0][0] : undefined
}

// Find the card by its exact board and ID, never by title or a guessed bead.
export async function readCardSources(project: string, board: string, card: string, signal: AbortSignal): Promise<ArtifactSource[] | string> {
  if (!strandMount || !project || !board || !card) return []
  const res = await fetch(strandMount + '?' + new URLSearchParams({ project }), privateRead(signal))
  if (res.status === 404) return []
  if (denied(res.status)) return denied(res.status)
  if (!res.ok) throw new Error('Board projection unavailable')
  const view: { project?: unknown; nodes?: unknown } | null = await res.json()
  if (view?.project !== project || !Array.isArray(view.nodes)) throw new Error('Invalid board projection')
  const found = (view.nodes as Bead[]).filter(n => n?.card?.board === board && n.card.id === card)
  return found.length === 1 ? beadSources(project, found[0]) : []
}
