import { organizeBoards } from './boardOrganization.ts'
import { API_BASE, api, type BoardData, type BoardSummary } from './kanbanApi.ts'
import { settleFocusData, type TaskGroup } from './focusExperience.ts'
import { NOTES_BASE } from './mount.ts'

export function fetchFocusTasks(signal?: AbortSignal) {
  return api<TaskGroup[]>(`${NOTES_BASE}api/tasks?query=${encodeURIComponent('not done\nsort by priority, due')}`, { signal, cache: 'no-store' })
}

export async function fetchFocusData(values?: BoardSummary[], signal?: AbortSignal) {
  const summaries = values ?? await api<BoardSummary[]>(`${API_BASE}/boards`, { signal })
  const active = organizeBoards(summaries).active
  const [boardResults, taskResult] = await Promise.all([
    Promise.allSettled(active.map((item) => api<BoardData>(`${API_BASE}/boards/${item.name}`, { signal }))),
    fetchFocusTasks(signal)
      .then((value): PromiseSettledResult<TaskGroup[]> => ({ status: 'fulfilled', value }))
      .catch((reason): PromiseSettledResult<TaskGroup[]> => ({ status: 'rejected', reason })),
  ])
  return { summaries, result: settleFocusData(active, boardResults, taskResult) }
}
