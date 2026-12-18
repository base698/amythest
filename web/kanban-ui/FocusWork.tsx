import { useEffect, useState } from 'react'
import { ArtifactView, read, type Snapshot } from './Work'
import { dailyWork, workDay, type Activity } from './focusWorkData'
import { APP_MOUNT } from './mount'
import { strandPath } from './strandViews'

function useActivity(path: string, refresh: number, live = false) {
  const [state, setState] = useState<{path: string; data?: Snapshot | null; error?: boolean}>()
  useEffect(() => {
    if (!path) return
    const c = new AbortController()
    let busy = false
    async function load() {
      if (busy || c.signal.aborted) return
      busy = true
      try {
        const data = await read<Snapshot>(path, c.signal)
        if (!c.signal.aborted) setState({ path, data })
      } catch {
        if (!c.signal.aborted) setState(prev => ({ path, data: prev?.path === path ? prev.data : undefined, error: true }))
      } finally { busy = false }
    }
    void load()
    const tick = () => { if (!document.hidden) void load() }
    const timer = live ? setInterval(tick, 30000) : undefined
    if (live) document.addEventListener('visibilitychange', tick)
    return () => { c.abort(); clearInterval(timer); document.removeEventListener('visibilitychange', tick) }
  }, [path, refresh, live])
  return state?.path === path ? state : undefined
}

function beadURL(project: string, bead: string) {
  return strandPath({project, view: 'board', scope: '', bead})
}

function ActivityLine({ row }: { row: Activity }) {
  const direct = row.bead && row.project ? beadURL(row.project, row.bead) : row.url
  const href = direct || APP_MOUNT + '/focus?' + new URLSearchParams({run: row.run, key: row.key})
  return <li>
    <time dateTime={row.at}>{new Date(row.at).toLocaleTimeString([], {hour:'numeric',minute:'2-digit'})}</time>
    <a href={href} target={row.url ? '_blank' : undefined} rel="noreferrer">{row.title}{row.url && ' ↗'}</a>
    <small>{row.suggested && 'Suggested · '}{row.kind === 'herdr' ? 'Herdr' : row.kind}</small>
  </li>
}

export function DayActivity({ stamp, refresh, areas }: { stamp: string; refresh: number; areas: Map<string,string> }) {
  const range = workDay(stamp)
  const state = useActivity(range ? '/snapshot?' + new URLSearchParams(range) : '', refresh, true)
  const groups = state?.data && dailyWork(state.data)
  if (!groups?.size && !state?.error) return null
  return <section className="day-activity" aria-label="Collected work">
    <h3>Collected work</h3>
    {state?.error && <p role="status">Couldn’t refresh work for this day.</p>}
    {groups && [...groups].map(([project, rows]) => {
      const area = areas.get(project)
      const heading = project || 'Unassigned'
      return <section key={project}>
        <h4>{area && area !== heading && <span>{area} / </span>}{area
          ? <a href={beadURL(project, '')}>{heading}</a> : heading} <small>{rows.length}</small></h4>
        <ul>{rows.slice(0, 3).map(row => <ActivityLine key={row.key} row={row} />)}</ul>
        {rows.length > 3 && <details><summary>Show {rows.length - 3} more</summary>
          <ul>{rows.slice(3).map(row => <ActivityLine key={row.key} row={row} />)}</ul>
        </details>}
      </section>
    })}
  </section>
}

// A search hit names both the immutable run and the particular result.
// Never substitute an arbitrary recent run if a result has expired.
export function FocusMatch({ refresh }: { refresh: number }) {
  const params = new URLSearchParams(location.search)
  const run = params.get('run'), key = params.get('key')
  const state = useActivity(run && key ? '/snapshot?' + new URLSearchParams({run_id:run}) : '', refresh)
  if (!run || !key) return null
  const doc = state?.data?.documents.find(d => d.run_id === run && d.key === key)
  const artifact = state?.data?.artifacts.find(a => a.run_id === run && 'artifact:' + a.id === key)
  const project = artifact?.project || doc?.project
  return <section className="focus-day focus-match" aria-label="Work result">
    <header><h2>{project || 'Collected work'}</h2><a href={APP_MOUNT + '/focus'}>Close</a></header>
    {!state ? <p role="status">Loading work…</p> : artifact ?
      <ul className="work-artifacts"><ArtifactView artifact={artifact} /></ul> : doc ?
      doc.kind === 'herdr' ? <p>{project && doc.body ? <a href={beadURL(project, doc.body)}>{doc.title}</a> : doc.title}</p>
      : <><h3>{doc.title}</h3><p>{doc.body}</p></> : <p role="status">This work result is unavailable.</p>}
  </section>
}
