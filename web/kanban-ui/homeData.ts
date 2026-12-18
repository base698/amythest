import { api } from './kanbanApi.ts'
import { fetchFocusData } from './focusData.ts'
import { NOTES_BASE } from './mount.ts'
import { strandAPI, type Bead, type StrandSnapshot } from './strandViews.ts'
import { attachTask, type Home, type HomeData } from './homeModel.ts'

const endpoint = strandAPI + '/home'
export function saveHome(home: Home, csrf: string) {
  return api<Home>(endpoint, {
    method: 'PUT', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
    body: JSON.stringify(home),
  })
}

export async function loadHome(projects: string[], bindings: Map<string, string>, signal: AbortSignal) {
  const options: RequestInit = { signal, cache: 'no-store' }
  const standalone = projects.filter(name => !bindings.has(name))
  const [home, focus, notes, graphs] = await Promise.all([
    api<Home>(endpoint, options),
    fetchFocusData(undefined, signal),
    api<{ slug: string; title: string }[]>(NOTES_BASE + 'api/notes', options).catch(() => null),
    Promise.allSettled(standalone.map(project =>
      api<StrandSnapshot>(strandAPI + '?' + new URLSearchParams({ project }), options))),
  ])
  const { boards, tasks, boardError, taskError } = focus.result
  const data: HomeData = {
    boards, tasks, graphs: new Map(), notes: new Map((notes || []).map(n => [n.slug, n.title])),
    warnings: [boardError, taskError, notes ? '' : 'Could not load the note index.'].filter(Boolean),
  }
  graphs.forEach((r, i) => {
    const project = standalone[i]
    if (r.status === 'fulfilled' && r.value?.project === project && Array.isArray(r.value.nodes)) {
      data.graphs.set(project, r.value.nodes)
    } else data.warnings.push('Could not load ' + project + '.')
  })
  // A completed card leaves the board. Only fetch a bound snapshot if
  // that board has missing references. Never infer a bead ID from a card.
  const active = new Set(boards.flatMap(b => b.cards.map(c => c.id)))
  const done = new Map<string, { project: string; bead: Bead }>()
  await Promise.all([...bindings].map(async ([project, board]) => {
    const missing = new Set(home.areas.filter(a => a.board === board)
      .flatMap(a => a.items.flatMap(i => i.links.flatMap(l => l.card && !active.has(l.card) ? [l.card] : []))))
    if (!missing.size) return
    const snapshot = await api<StrandSnapshot>(strandAPI + '?' + new URLSearchParams({ project }), options).catch(() => null)
    if (snapshot?.project !== project || !Array.isArray(snapshot.nodes)) return
    for (const bead of snapshot.nodes) {
      if (bead.column === 'done' && bead.card?.board === board && missing.has(bead.card.id)) {
        done.set(bead.card.id, { project, bead })
      }
    }
  }))
  return { home, data, done }
}

export async function linkHomeTask(board: string, key: string, id: string, csrf: string) {
  // A card may have just been created in a separate request. Merge with
  // the latest home and keep the server's revision check on the final PUT.
  const latest = await api<Home>(endpoint, { cache: 'no-store' })
  const next = attachTask(latest, board, key, id)
  if (next !== latest) await saveHome(next, csrf)
}
