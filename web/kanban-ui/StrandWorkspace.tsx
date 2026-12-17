import { Fragment, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { BoardView } from './BoardView'
import { CardIcon } from './CardSignals'
import { StrandGraph } from './StrandGraph'
import { StrandPickerWorkspace } from './StrandPickerWorkspace'
import { StrandInspector } from './StrandInspector'
import { fetchStrandProject, type StrandEditSnapshot, type StrandSaved } from './strandEdits.ts'
import { StrandEdits } from './StrandEdits.tsx'
import {
  ancestors, asCard, draftConflict, projectBeads, reaches, strandPath, visibleBeads,
  type Draft, type Drafts, type StrandRoute,
} from './strandViews.ts'
import './StrandWorkspace.css'

type Navigation = { route: StrandRoute; go: (route: StrandRoute) => void }
type Props = Navigation & { projects?: string[]; csrf?: string; returnLabel: string; onReturn: () => void }
type Preview = { base: StrandEditSnapshot; edits: Drafts }
type Place = { x: number; y: number; bead: string }
const noop = () => {}
const noDrafts: Drafts = new Map()

// Keep one immutable source per active project. Refresh replaces the complete
// read. A late response from a different project cannot populate this view.
function useSnapshot(project: string) {
  const [snapshot, setSnapshot] = useState<StrandEditSnapshot>()
  const [error, setError] = useState('')
  const [revision, setRevision] = useState(0)
  const [historyRevision, setHistoryRevision] = useState(0)
  const [busy, setBusy] = useState(false)
  const current = useRef('')
  const generation = useRef(0)
  function accept(next: StrandEditSnapshot) {
    // A poll started before this save must not replace the verified readback.
    generation.current++
    current.current = JSON.stringify(next)
    setSnapshot(next)
    setError('')
    setHistoryRevision(v => v + 1)
  }
  useEffect(() => {
    const controller = new AbortController()
    let active = false
    async function load(forceHistory = false) {
      if (active || document.hidden) return
      active = true
      setBusy(true)
      const started = generation.current
      try {
        const response = await fetchStrandProject(project, controller.signal)
        if (controller.signal.aborted || started !== generation.current) return
        if (response.status === 401 || response.status === 403 || response.status === 404) {
          current.current = ''
          setSnapshot(undefined)
          setError(response.status === 404 ? 'This project is unavailable.' : 'Sign in again to read this project.')
          return
        }
        if (!response.ok) throw new Error()
        const raw = await response.text()
        if (controller.signal.aborted || started !== generation.current) return
        const next: StrandEditSnapshot = JSON.parse(raw)
        if (next.project !== project || !Array.isArray(next.nodes)) throw new Error()
        setError('')
        if (forceHistory || raw !== current.current) setHistoryRevision(v => v + 1)
        if (raw !== current.current) {
          current.current = raw
          setSnapshot(next)
        }
      } catch {
        if (!controller.signal.aborted && started === generation.current) setError('Could not refresh this snapshot. Try again.')
      } finally {
        active = false
        if (!controller.signal.aborted) setBusy(false)
      }
    }
    void load(true)
    const timer = window.setInterval(load, 15000)
    const visible = () => void load(true)
    document.addEventListener('visibilitychange', visible)
    return () => {
      controller.abort()
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', visible)
    }
  }, [project, revision])
  return { snapshot, historyRevision, busy, error, accept, refresh: () => setRevision(v => v + 1) }
}

export function StrandViews({ route, go, projects, csrf, returnLabel, onReturn }: Props) {
  const [previews, setPreviews] = useState(new Map<string, Preview>())
  const filters = useRef(new Map<string, string>())
  const positions = useRef(new Map<string, Place>())
  const dirty = previews.size > 0
  function update(preview?: Preview) {
    const next = new Map(previews)
    if (preview) next.set(route.project, preview)
    else next.delete(route.project)
    setPreviews(next)
  }
  useEffect(() => {
    if (!dirty) return
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = true }
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [dirty])
  return <div className="strand-workspace">
    <header className="strand-header">
      <button type="button" className="quiet" onClick={onReturn}>← {returnLabel}</button>
      <h1>Strand</h1>
      {!!projects?.length && <select aria-label="Strand project" value={route.project}
        onChange={event => go({ ...route, project: event.target.value, scope: '', bead: '' })}>
        {!projects.includes(route.project) && <option disabled value={route.project}>Select project</option>}
        {projects.map(p => <option value={p} key={p}>{p}{previews.has(p) ? ' · Draft' : ''}</option>)}
      </select>}
      {csrf && !!projects?.length &&
        <StrandPickerWorkspace key={csrf} csrf={csrf} projects={projects} route={route} go={go} />}
    </header>
    {!projects ? <p role="status">Loading projects…</p> : !projects.includes(route.project)
      ? <p role="alert">This Strand project is unavailable.</p>
      : <Project key={route.project} route={route} go={go} csrf={csrf} preview={previews.get(route.project)} update={update}
          filters={filters.current} positions={positions.current} />}
  </div>
}

type ProjectProps = Navigation & {
  csrf?: string
  preview?: Preview; update: (preview?: Preview) => void
  filters: Map<string, string>; positions: Map<string, Place>
}

function Project({ route, go, csrf, preview, update, filters, positions }: ProjectProps) {
  const { project, view, scope, bead } = route
  const { snapshot: incoming, historyRevision, busy, error, refresh, accept } = useSnapshot(project)
  const drafts = preview?.edits || noDrafts
  const pending = useMemo(() => preview && incoming && (preview.base.project_id !== incoming.project_id ||
    preview.base.revision !== incoming.revision || draftConflict(preview.base, incoming, drafts)), [preview, incoming, drafts])
  const latest = useRef<{ preview?: Preview; incoming?: StrandEditSnapshot; update: ProjectProps['update'] } | null>(null)
  useLayoutEffect(() => {
    latest.current = { preview, incoming, update }
    return () => { latest.current = null }
  })
  function onSaved(next: StrandEditSnapshot, saved: StrandSaved) {
    const now = latest.current
    if (!now) return
    if (now.preview?.base !== saved.base || !now.incoming?.canEdit ||
        now.incoming.project_id !== saved.base.project_id || now.incoming.revision !== saved.base.revision) {
      refresh()
      return
    }
    const edits = new Map(now.preview.edits)
    // A later keystroke can arrive while the PATCH is in flight.
    if (edits.get(saved.bead) === saved.draft) edits.delete(saved.bead)
    accept(next)
    now.update(edits.size ? { base: next, edits } : undefined)
  }
  const snapshot = pending ? preview?.base : incoming
  const [filter, setQuery] = useState(filters.get(project) || '')
  const [reveal, setReveal] = useState(0)
  const [zoom, setZoom] = useState(100)
  const hierarchy = useMemo(() => projectBeads(snapshot?.nodes || [], drafts), [snapshot, drafts])
  const { nodes, children } = hierarchy
  const selected = nodes.get(bead)
  const scoped = nodes.get(scope)
  const list = visibleBeads(hierarchy, scope, filter)
  const withinScope = !scope || reaches(nodes, bead, scope, 'parent')
  const crumbs = ancestors(nodes, selected && withinScope ? bead : scope)
  if (selected && withinScope && bead !== scope) crumbs.pop()
  const scrollKey = JSON.stringify([project, view, scope, view === 'graph' ? zoom : 100])

  function query(value: string) {
    filters.set(project, value)
    setQuery(value)
  }
  function select(id: string) {
    const outside = id && scope && !reaches(nodes, id, scope, 'parent')
    go({ ...route, bead: id, scope: outside ? '' : scope })
    if (id === bead) setReveal(v => v + 1)
  }
  function drill(id: string) {
    go({ ...route, scope: id, bead: id })
  }
  function edit(patch?: Draft) {
    const next = new Map(drafts)
    if (patch) next.set(bead, { ...next.get(bead), ...patch })
    else next.delete(bead)
    // Reverting one move can reintroduce a cycle with another draft.
    try { projectBeads(snapshot!.nodes, next) } catch {
      window.alert('This would create a parent cycle. Move the other bead first or discard all drafts.')
      return
    }
    update(next.size ? { base: preview?.base || snapshot!, edits: next } : undefined)
    if (scope && patch?.parent !== undefined && scope !== bead && !reaches(nodes, patch.parent, scope, 'parent')) {
      go({ ...route, scope: '' })
    }
  }
  function crumb(id: string, label: string) {
    const next = { ...route, scope: id, bead: id || bead }
    return <a href={strandPath(next)} aria-current={scope === id ? 'location' : undefined}
      onClick={e => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
        e.preventDefault()
        go(next)
      }}>{label}</a>
  }

  return <>
    <div className="strand-toolbar">
      <nav aria-label="Strand views">
        {(['board', 'graph'] as const).map(mode => <button type="button" key={mode} aria-pressed={mode === view}
          onClick={() => go({ ...route, view: mode })}>
          {mode === 'board' ? <><CardIcon name="board" /> Board</> : <><svg width="17" height="17" viewBox="0 0 20 20"
            stroke="currentColor" strokeWidth="1.6" fill="none" aria-hidden="true">
            <path d="M2 8h4v4H2zm12-6h4v4h-4zm0 12h4v4h-4zM6 10h4V4h4m-4 6v6h4" />
          </svg> Graph</>}
        </button>)}
      </nav>
      <input type="search" placeholder="Filter beads…" aria-label="Filter beads" value={filter} onChange={e => query(e.target.value)} />
      <button type="button" className="quiet" disabled={busy} onClick={refresh}>Refresh</button>
    </div>
    <div className="strand-trail">
      <nav aria-label="Breadcrumbs">
        {crumb('', 'All roots')}
        {crumbs.map(n => <Fragment key={n.id}><span> / </span>{crumb(n.id, n.title || n.id)}</Fragment>)}
      </nav>
      <span>{list.length} {list.length === 1 ? 'bead' : 'beads'} · {snapshot?.canEdit ? 'Editable' : 'Read-only'}</span>
      {view === 'graph' && <div className="strand-legend"><span>Children</span><span>Prerequisite → task</span><span>Other links</span>
        <select aria-label="Graph zoom" value={zoom} onChange={e => setZoom(Number(e.target.value))}>
          {[50, 75, 100, 125, 150].map(value => <option key={value} value={value}>{value}%</option>)}
        </select>
      </div>}
    </div>
    {error && <p role="alert" className="form-error">{error}{snapshot && ' Showing the last read.'}</p>}
    {!!drafts.size && <div className="strand-notice" role="status">
      {pending ? 'Snapshot changed. Discard drafts to see the new version.' : 'Reloading clears unsaved drafts.'}
      <button type="button" className="quiet" onClick={() => {
        if (window.confirm('Discard all drafts in this project?')) update()
      }}>Discard all ({drafts.size})</button>
    </div>}
    {!snapshot && !error && <p role="status">Loading beads…</p>}
    {snapshot && <div className="strand-content">
      <Viewport key={scrollKey} places={positions} name={scrollKey} bead={bead} reveal={reveal} view={view}>
        {scope && !scoped ? <p>This subgraph is unavailable. {crumb('', 'Show all roots')}</p>
          : !list.length ? <p>{filter ? <>No matching beads. <button className="quiet" type="button" onClick={() => query('')}>Clear filter</button></> : 'No beads in this project.'}</p>
          : view === 'graph' ? <StrandGraph zoom={zoom} beads={list} selection={bead} onSelect={select} drafts={drafts} />
          : <BoardView cards={list.map(asCard)} readOnly onOpen={card => select(card.id)}
              onMove={noop} onFocus={noop} onBlockedChange={noop}
              strand={{
                selection: bead,
                parent: ({ id }) => nodes.get(id)?.parent,
                context: ({ id }) => <><code>{id}</code>{drafts.has(id) ? <b>Draft</b> : nodes.get(id)?.type}</>,
                childrenLink: ({ id }) => children.has(id) && <button className="strand-drill" type="button"
                  onClick={() => drill(id)}>Open subgraph ({children.get(id)!.length}) <span>›</span></button>,
              }} />}
      </Viewport>
      {selected ? <StrandInspector key={bead} node={selected} hierarchy={hierarchy} draft={drafts.get(bead)}
          source={pending || error ? undefined : { project, projectId: snapshot.project_id, revision: historyRevision }}
          editable={!!snapshot.canEdit}
          saveControl={<StrandEdits csrf={csrf} base={preview?.base} current={pending || error ? undefined : incoming}
            bead={bead} draft={drafts.get(bead)} onSaved={onSaved} />}
          hidden={!list.includes(selected)} onSelect={select} onScope={drill} onEdit={edit}
          onReveal={() => { if (!list.includes(selected)) query(''); select(bead) }} />
        : bead && <p role="alert">This bead is unavailable. <button className="quiet" type="button" onClick={() => select('')}>Clear selection</button></p>}
    </div>}
  </>
}

function Viewport({ places, name, bead, view, reveal, children }: {
  places: Map<string, Place>; name: string; bead: string; view: string; reveal: number; children: ReactNode
}) {
  const element = useRef<HTMLDivElement>(null)
  const previousReveal = useRef(reveal)
  useLayoutEffect(() => {
    const el = element.current!
    const saved = places.get(name)
    if (saved?.bead === bead && previousReveal.current === reveal) {
      el.scrollTo(saved.x, saved.y)
    } else if (bead) {
      el.querySelector('[data-selected="true"]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    }
    previousReveal.current = reveal
    return () => { places.set(name, { x: el.scrollLeft, y: el.scrollTop, bead }) }
  }, [places, name, bead, reveal])
  return <div className={'strand-viewport ' + view + '-viewport'} ref={element} tabIndex={0}>{children}</div>
}
