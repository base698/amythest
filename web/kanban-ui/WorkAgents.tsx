import { useContext, useEffect, useMemo, useRef, useState } from 'react'
import { CommandBar } from '../src/CommandBar'
import type { Session } from './kanbanApi'
import { NOTES_BASE } from './mount'
import { ArtifactView, read, WorkContext, type Machine, type Run, type Snapshot } from './Work'
import { inventory, type AgentSlot } from './work-agents'
import './WorkAgents.css'

type Selection = { session_id: string; title: string; agent: string; machine: string; project: string; run?: string }
const label = (value: string) => value === 'gone' ? 'Ended' : value.charAt(0).toUpperCase() + value.slice(1)
const dateFormat = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })

function Stamp({ value }: { value?: string }) {
  if (!value || isNaN(Date.parse(value))) return <>Unknown</>
  const date = new Date(value)
  return <time dateTime={value} title={date.toLocaleString()}>{dateFormat.format(date)}</time>
}

function CardLink({ id }: { id: string }) {
  return <a href={NOTES_BASE + '?tab=browse&bead=' + encodeURIComponent(id)}>{id}</a>
}

export function WorkAgents({ session, logout }: { session: Session; logout: () => void }) {
  const { data, error, refresh } = useContext(WorkContext)
  const [query, setQuery] = useState('')
  const [history, setHistory] = useState(false)
  const [kind, setKind] = useState('')
  const [limit, setLimit] = useState(25)
  const [selected, select] = useState<Selection>()
  const [busy, setBusy] = useState(false)
  const view = useMemo(() => data && inventory(data, query), [data, query])
  const rows = history ? view?.history : view?.slots
  const counts = new Map<string, number>()
  for (const row of rows || []) counts.set(row.agent, (counts.get(row.agent) || 0) + 1)
  const include = (s: { agent: string }) => !kind || s.agent === kind
  const sessions = view?.history.filter(include) || []
  const filters = JSON.stringify([query, kind])
  async function reload() {
    setBusy(true)
    try { await refresh() } catch { /* The provider keeps the last snapshot and reports the error. */ } finally { setBusy(false) }
  }
  return <div className="agents-page">
    <CommandBar active="Agents" base={NOTES_BASE} access={session.hasAccess} logout={logout}
      search={<div className="home-search" role="search">
        <input type="search" aria-label="Search agents" placeholder="Search agents…" value={query}
          onChange={e => { setQuery(e.target.value); setLimit(25) }}/>
      </div>}/>
    <main>
      <header className="agents-title">
        <h1>Work agents</h1>
        <button type="button" className="quiet" disabled={busy} onClick={reload}>{busy ? 'Refreshing…' : 'Refresh'}</button>
      </header>
      {error && <p role="alert">{error} {data && 'Showing the last available snapshot.'}</p>}
      {!data && !error && <p role="status">Loading agents…</p>}
      {data && view && <>
        <div className="agents-controls">
          <div role="group" aria-label="Agent view" className="agents-views">
            {['Live slots', 'Session history'].map((name, i) =>
              <button type="button" key={name} aria-pressed={history === !!i} onClick={() => { setHistory(!!i); setKind(''); setLimit(25) }}>
                {name} <span>{i ? view.history.length : view.slots.length}</span>
              </button>)}
          </div>
          <div role="group" aria-label="Agent kind" className="agents-kinds">
            {['', ...Array.from(new Set([...counts.keys(), ...(kind ? [kind] : [])])).sort()].map(agent =>
              <button type="button" key={agent} aria-pressed={agent === kind} onClick={() => { setKind(agent); setLimit(25) }}>
                {agent ? label(agent) : 'All agents'} {agent && <span>{counts.get(agent) || 0}</span>}
              </button>)}
          </div>
        </div>
        {history ? <section className="agents-list" aria-label="Session history">
          <div className="agents-row agents-guide" aria-hidden="true"><span>Agent</span><span>Session / Project</span><span>Machine</span><span>Status</span><span>Created</span></div>
          {sessions.slice(0, limit).map(s =>
            <button className="agents-row agents-session" key={s.session_id} type="button" onClick={() => select(s)}>
              <strong>{label(s.agent)}</strong>
              <span><b>{s.title || s.provider_ref || s.session_id}</b><small>{s.project || 'No project'}</small></span>
              <span>{s.machine}</span>
              <span data-state={s.status}>{label(s.status)}</span>
              <span><Stamp value={s.created_at}/></span>
            </button>)}
          {!sessions.length && <p>{query || kind ? 'No sessions match these filters.' : 'No sessions recorded yet.'}</p>}
          {sessions.length > limit && <button type="button" className="agents-more" onClick={() => setLimit(limit + 25)}>Show more sessions ({sessions.length - limit} left)</button>}
          {data.sessions.length >= 1000 && <p>Showing the most recent 1,000 sessions.</p>}
        </section> : <>
          {!view.machines.length && <p>No collectors have reported yet.</p>}
          {view.machines.map(machine => <MachineSlots key={machine.collector + filters} machine={machine}
            slots={view.slots.filter(s => s.collector === machine.collector && include(s))}
            filtered={!!(query || kind)} select={select} />)}
        </>}
      </>}
    </main>
    {selected && <SessionDialog selection={selected} dismiss={() => select(undefined)}/>}
  </div>
}

function MachineSlots({ machine, slots, filtered, select }: {
  machine: Machine; slots: AgentSlot[]; filtered: boolean; select: (selection: Selection) => void
}) {
  const [expanded, setExpanded] = useState(false)
  const state = !machine.online ? 'Asleep' : machine.syncing ? 'Syncing' : 'Online'
  const name = machine.name || machine.collector
  const limit = 6
  return <section className="agents-machine" aria-label={name}>
    <header>
      <h2 title={machine.collector}>{name}</h2>
      <span data-state={state}>{state}</span>
      <span>{slots.length} {machine.online ? '' : 'last known '}{slots.length === 1 ? 'slot' : 'slots'}</span>
      <span>Last contact <Stamp value={machine.last_contact}/></span>
    </header>
    <div className="agents-list">
      {!slots.length ? <p>{filtered ? 'No matching slots on this machine.' : 'No live slots.'}</p> : <>
        <div className="agents-row agents-guide" aria-hidden="true"><span>Agent</span><span>Tab / Project</span><span>Status</span><span>Binding</span><span>Last output</span></div>
        {slots.slice(0, expanded ? slots.length : limit).map(s => {
          const title = s.tab || s.pane
          const open = (run?: string) => select({ session_id: s.session_id, title, machine: name, agent: s.agent, project: s.project, run })
          return <div className="agents-row agents-slot" key={s.pane}>
            <strong>{label(s.agent)}</strong>
            <span><button type="button" title={s.pane} onClick={() => open()}>{title}</button><small>{s.project || 'No project'}</small></span>
            <span><span data-state={s.status}>{label(s.status)}</span>
              {s.run && <button type="button" className="agents-run-link" title={s.run} onClick={() => open(s.run)}>Active run</button>}</span>
            <span>{s.binding ? <><CardLink id={s.binding.card_id}/><small>{s.binding.acknowledged ? 'Acknowledged' : 'Pending'}</small></>
              : s.bead ? <><CardLink id={s.bead}/><small>Unbound</small></> : 'Unbound'}</span>
            <span><Stamp value={s.last_output_at}/></span>
          </div>
        })}
        {slots.length > limit && <button type="button" className="agents-more" onClick={() => setExpanded(!expanded)}>
          {expanded ? 'Show fewer slots' : 'Show ' + (slots.length - limit) + ' more on this machine'}
        </button>}
      </>}
    </div>
  </section>
}

function useSnapshot(params: URLSearchParams) {
  const path = '/snapshot?' + params
  const [result, setResult] = useState<{ path: string; data: Snapshot | null }>()
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    void read<Snapshot>(path, controller.signal).catch(() => null).then(data => {
      if (!controller.signal.aborted) setResult({ path, data })
    })
    return () => controller.abort()
  }, [path, retry])
  return { data: result?.path === path ? result.data : undefined, retry: () => { setResult(undefined); setRetry(retry + 1) } }
}

function SessionDialog({ selection: s, dismiss }: { selection: Selection; dismiss: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    return () => dialog.close()
  }, [])
  return <dialog className="agents-dialog" ref={ref} aria-labelledby="session-name" onCancel={dismiss}>
    <header>
      <h2 id="session-name">{s.title || s.session_id}</h2>
      <button type="button" className="quiet" onClick={dismiss}>Close</button>
    </header>
    <p>{[label(s.agent), s.project, s.machine].filter(Boolean).join(' · ')}</p>
    <small>Session {s.session_id}</small>
    {s.run ? <><h3>Active run</h3><RunOutput id={s.run}/></> : <SessionRuns session={s.session_id}/>}
  </dialog>
}

function SessionRuns({ session }: { session: string }) {
  const [pages, setPages] = useState<string[]>([])
  const [open, setOpen] = useState<string>()
  const params = new URLSearchParams({ session_id: session })
  if (pages.length) params.set('before_run', pages.at(-1)!)
  const { data, retry } = useSnapshot(params)
  const runs = data?.runs.filter(r => r.session_id === session)
  return <>
    <h3>Runs</h3>
    {data === undefined ? <p role="status">Loading runs…</p> : data === null ?
      <p role="alert">Could not load runs. <button className="quiet" onClick={retry}>Try again</button></p> :
      !runs?.length ? <p>No runs recorded for this session.</p> :
      runs.map(r => <details className="agents-run" key={r.id} open={open === r.id}
        onToggle={e => {
          const expanded = e.currentTarget.open
          setOpen(current => expanded ? r.id : current === r.id ? undefined : current)
        }}>
        <summary>{runStatus(r)} <Stamp value={r.started_at}/>{r.historical && ' · Imported'}</summary>
        {open === r.id && <RunOutput id={r.id}/>}
      </details>)}
    <div className="agents-paging">
      {pages.length > 0 && <button className="quiet" onClick={() => setPages(pages.slice(0,-1))}>Newer runs</button>}
      {data?.before_run && <button className="quiet" onClick={() => setPages([...pages, data.before_run!])}>Older runs</button>}
    </div>
  </>
}

function runStatus(r: Run) {
  return r.finished_at ? label(r.outcome || 'finished') : r.historical ? 'Historical run' : 'In progress'
}

function RunOutput({ id }: { id: string }) {
  const { data, retry } = useSnapshot(new URLSearchParams({ run_id: id }))
  if (data === undefined) return <p role="status">Loading output…</p>
  const run = data?.runs.find(r => r.id === id)
  if (!data || !run) return <p role="alert">Could not load run. <button className="quiet" onClick={retry}>Try again</button></p>
  return <div className="agents-output">
    <p>{runStatus(run)} · {run.project || 'No project'} {run.card_id && <CardLink id={run.card_id}/>}</p>
    <small>Started <Stamp value={run.started_at}/>{run.finished_at && <> · Finished <Stamp value={run.finished_at}/></>}<br/>Run {id}</small>
    {!run.reviewable && <p>Some output exceeds the snapshot limit.</p>}
    {!data.artifacts.length && !data.documents.length && <p>No output captured.</p>}
    <ul className="work-artifacts">{data.artifacts.map(a => <ArtifactView key={a.link_id} artifact={a}/>)}</ul>
    {data.documents.map(d => <details key={d.key}><summary>{d.title || label(d.kind)}</summary><pre>{d.body}</pre></details>)}
  </div>
}
