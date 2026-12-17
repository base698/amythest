import { useEffect, useState } from 'react'
import { strandAPI } from './strandViews.ts'
import { StrandHistory, type StrandHistoryData } from './StrandHistory'

type Result = {
  project: string
  project_id: string
  history: StrandHistoryData
  work_links?: boolean
}

type State = { result: Result } | { error: string } | 'absent' | 'loading'

// The board only supplies a view key and issue ID. Never use a draft,
// external_ref or Work card bearing the same ID as a history source.
export async function readStrandHistory(project: string, bead: string, signal: AbortSignal,
  request: typeof fetch = fetch): Promise<State> {
  const unavailable = { error: 'Session history is unavailable.' }
  if (!/^\/(?:[a-z0-9_~-][a-z0-9_.~-]*\/)*kanban\/api\/strand$/i.test(strandAPI)) return unavailable
  const query = new URLSearchParams({ project, bead })
  try {
    const response = await request(strandAPI + '/history?' + query, {
      credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error', signal,
    })
    if (response.status === 404) return 'absent'
    if (response.status === 401 || response.status === 403) return { error: 'Sign in again to read session history.' }
    if (!response.ok) return unavailable
    const result: Result = await response.json()
    if (result.project !== project || !result.project_id?.trim() ||
      result.history?.bead?.project_id !== result.project_id || result.history.bead.bead !== bead ||
      !Array.isArray(result.history.sessions)) return unavailable
    return { result }
  } catch {
    return unavailable
  }
}

// Mounted with a fresh key on a new selection or snapshot. Cancellation also
// guards against reads completing after the inspector or tab has been hidden.
export function StrandHistoryInspector({ project, projectId, bead }: { project: string; projectId?: string; bead: string }) {
  const [attempt, setAttempt] = useState(0)
  const [state, setState] = useState<State>('loading')
  useEffect(() => {
    const controller = new AbortController()
    setState('loading')
    void readStrandHistory(project, bead, controller.signal).then(next => {
      if (!controller.signal.aborted) setState(next)
    })
    return () => controller.abort()
  }, [project, bead, attempt])

  if (state === 'absent') return null
  if (projectId && typeof state === 'object' && 'result' in state && state.result.project_id !== projectId) return null
  if (state === 'loading') return <p role="status">Loading session history…</p>
  if ('error' in state) return <div>
    <p role="alert">{state.error}</p>
    <button type="button" className="quiet" onClick={() => setAttempt(n => n + 1)}>Retry history</button>
  </div>
  const { history, work_links } = state.result
  const count = history.sessions.length
  return <details className="strand-history-disclosure">
    <summary>Session history <span>{count} {count === 1 ? 'session' : 'sessions'}</span></summary>
    <StrandHistory data={history} workLinks={work_links === true} />
  </details>
}
