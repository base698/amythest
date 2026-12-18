import { api } from './kanbanApi.ts'
import { fetchFocusData } from './focusData.ts'
import { NOTES_BASE } from './mount.ts'
import { strandAPI, type StrandSnapshot } from './strandViews.ts'
import type { Home, HomeData } from './homeModel.ts'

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
  return { home, data }
}
