import { Fragment, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { NOTES_BASE } from './mount.ts'
import { BoardView } from './BoardView'
import { CardIcon } from './CardSignals'
import { levelOwner, workgraphScene } from './strandLayout.ts'
import { artifactHref, StrandArtifact } from './StrandArtifacts'
import { StrandGraph } from './StrandGraph'
import { StrandPairingCard, type PairingHost } from './StrandPairing.tsx'
import { cardRef } from './strandPairing.ts'
import { StrandPickerWorkspace } from './StrandPickerWorkspace'
import { StrandInspector } from './StrandInspector'
import { StrandRoutes } from './StrandRoutes'
import { fetchStrandProject, type StrandEditSnapshot, type StrandSaved } from './strandEdits.ts'
import { StrandEdits } from './StrandEdits.tsx'
import {
  ancestors, asCard, draftConflict, linkedBoard, linkedGraph, projectBeads, reaches, strandPath, strandRoute, visibleBeads, waitSummary,
  type Draft, type Drafts, type StrandRoute,
} from './strandViews.ts'
import './StrandWorkspace.css'

type Navigation = { route: StrandRoute; go: (route: StrandRoute) => void }
export type BoardSlot = (done: ReturnType<typeof asCard>[], selected: string, inspect: (id: string) => void) => ReactNode
type Shell = {
  actions: ReactNode; favorites: string[]; focus?: ReactNode; focusNav?: ReactNode; onFocus: () => void
  bindings: ReadonlyMap<string, string>
  board?: BoardSlot; boardData: unknown
}
type Props = Navigation & { shell?: Shell } & { projects?: string[]; csrf?: string; returnLabel: string; onReturn: () => void }
type Preview = { base: StrandEditSnapshot; edits: Drafts }
type Place = { x: number; y: number; bead: string }
const noop = () => {}
const noDrafts: Drafts = new Map()

// A link can name a handoff with ?routes=ID. It isn't part of the route, so
// the first navigation drops it and history restores it.
function linkedHandoff(project: string) {
  const { location } = window
  return strandRoute(location)?.project === project && new URLSearchParams(location.search).get('routes') || undefined
}

// Keep one immutable source per active project. Refresh replaces the complete
// read. A late response from a different project cannot populate this view.
function useSnapshot(project: string, boardData?: unknown) {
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
    async function load(forceHistory = false, showBusy = false) {
      if (active || document.hidden) return
      active = true
      const hadSnapshot = Boolean(current.current)
      if (showBusy || !hadSnapshot) setBusy(true)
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
        if (!controller.signal.aborted && (showBusy || !hadSnapshot)) setBusy(false)
      }
    }
    void load(true, true)
    const timer = window.setInterval(() => void load(false, false), 15000)
    const visible = () => { if (!document.hidden) void load(true, false) }
    document.addEventListener('visibilitychange', visible)
    return () => {
      controller.abort()
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', visible)
    }
  }, [project, revision, boardData])
  return { snapshot, historyRevision, busy, error, accept, refresh: () => setRevision(v => v + 1) }
}

export function StrandViews({ route, go, projects, csrf, returnLabel, onReturn, shell }: Props) {
  const [previews, setPreviews] = useState(new Map<string, Preview>())
  const [host, setHost] = useState<PairingHost>()
  const filters = useRef(new Map<string, string>())
  const positions = useRef(new Map<string, Place>())
  const dirty = previews.size > 0
  function update(project: string, preview?: Preview) {
    const next = new Map(previews)
    if (preview) next.set(project, preview)
    else next.delete(project)
    setPreviews(next)
  }
  useEffect(() => {
    if (!dirty) return
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = true }
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [dirty])
  const pinned = shell?.favorites.filter(p => projects?.includes(p)) || []
  function selectProject(project: string) {
    const view = !shell ? route.view : shell.bindings.has(project) ? 'board' : 'graph'
    go({ project, view, scope: '', bead: '' })
  }
  return <div className="strand-workspace">
    {shell?.focusNav}
    <header className="strand-header">
      {returnLabel && <button type="button" className="quiet" onClick={onReturn}>← {returnLabel}</button>}
      <h1><a href={NOTES_BASE} aria-label="Strand home">Strand</a></h1>
      {!!projects?.length && <select aria-label="Strand project" value={route.project}
        onChange={event => selectProject(event.target.value)}>
        {!projects.includes(route.project) && <option disabled value={route.project}>Select project</option>}
        {[...pinned, ...projects.filter(p => !pinned.includes(p))].map(p => <option value={p} key={p}>{pinned.includes(p) ? '★ ' : ''}{p}{previews.has(p) ? ' · Draft' : ''}</option>)}
      </select>}
      {shell?.actions}
      {shell?.focus && <div className="strand-toolbar focus-views">
        <ViewTabs active="focus" onView={view => go({ ...route, view })} />
      </div>}
      {csrf && !!projects?.length &&
        <StrandPickerWorkspace key={csrf} csrf={csrf} projects={projects} route={route} go={go} onPairing={setHost} />}
    </header>
    {shell?.focus ? <main className="strand-focus" data-dialog-restore tabIndex={-1}>{shell.focus}</main>
      : !projects ? <p role="status">Loading projects…</p> : !projects.includes(route.project)
      ? <p role="alert">This Strand project is unavailable.</p>
      : <ProjectSource shell={shell} key={route.project} route={route} go={go} csrf={csrf} host={host} previews={previews} updateProject={update}
          filters={filters.current} positions={positions.current} />}
  </div>
}

type SharedProps = Navigation & {
  shell?: Shell
  csrf?: string
  host?: PairingHost
  previews: Map<string, Preview>; updateProject: (project: string, preview?: Preview) => void
  filters: Map<string, string>; positions: Map<string, Place>
}

function ProjectSource(props: SharedProps) {
  const { route } = props
  const board = useSnapshot(route.project, props.shell?.boardData)
  const linked = linkedGraph(board.snapshot)
  // Keep the board's own cards unless a link explicitly names its verified graph.
  if (linked && route.view === 'graph' && route.source === linked) {
    return <LinkedProject key={linked} {...props} linked={linked} />
  }
  return <Project {...props} state={board} linked={linked} />
}

function LinkedProject(props: SharedProps & { linked: string }) {
  const state = useSnapshot(props.linked)
  return <Project {...props} state={state} paired />
}

type ProjectProps = SharedProps & {
  state: ReturnType<typeof useSnapshot>; linked?: string; paired?: boolean
}

function Project({ shell, route: input, go, csrf, host, previews, updateProject, state, linked, paired, filters, positions }: ProjectProps) {
  const { view, bead } = input
  const project = paired ? linked! : input.project
  const route = { ...input, source: view === 'graph' && linked ? project : undefined }
  const preview = previews.get(project)
  const update = (value?: Preview) => updateProject(project, value)
  const { snapshot: incoming, historyRevision, busy, error, refresh, accept } = state
  const drafts = preview?.edits || noDrafts
  const pending = useMemo(() => preview && incoming && (preview.base.project_id !== incoming.project_id ||
    preview.base.revision !== incoming.revision || draftConflict(preview.base, incoming, drafts)), [preview, incoming, drafts])
  const latest = useRef<{ preview?: Preview; incoming?: StrandEditSnapshot; update: typeof update } | null>(null)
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
  const [zoom, setZoom] = useState(0)
  const [fitRequest, setFitRequest] = useState(0)
  const [outputsOpen, setOutputsOpen] = useState(false)
  // front puts the handoffs above a selected bead's details.
  const [handoffs, setHandoffs] = useState<{ id?: string; front: boolean } | undefined>(() => {
    const id = linkedHandoff(input.project)
    return id ? { id, front: true } : undefined
  })
  useEffect(() => {
    const pop = () => {
      const id = linkedHandoff(input.project)
      setHandoffs(now => id ? { id, front: true } : now && { ...now, front: false })
    }
    window.addEventListener('popstate', pop)
    return () => window.removeEventListener('popstate', pop)
  }, [input.project])
  const [showDone, setShowDone] = useState(false)
  const [waitingOnly, setWaitingOnly] = useState(false)
  const hierarchy = useMemo(() => projectBeads(snapshot?.nodes || [], drafts), [snapshot, drafts])
  const { nodes, children } = hierarchy
  const selected = nodes.get(bead)
  const { root } = hierarchy
  // Only a verified project ID that matches the picker's can name a bead.
  const pairedBead = host && selected && snapshot?.project_id
    ? cardRef(host.pairing, project, selected.id, snapshot.project_id) : undefined
  // Counts, breadcrumbs and closing the inspector follow the level on screen,
  // including when a link to a nested bead did not name its scope.
  const level = view === 'graph' ? levelOwner(hierarchy, input.scope, bead) : undefined
  const scope = !level || filter.trim() || waitingOnly ? input.scope : level === root ? '' : level.id
  const scoped = nodes.get(scope)
  const group = scoped || (!scope ? root : undefined)
  const controller = group?.controller_bead && nodes.get(group.controller_bead)
  const goal = group?.outputs?.find(file => file.goal === true)
  const goalURL = group && goal && artifactHref({ project, bead: group.id, ...goal }, 'preview')
  const all = visibleBeads(hierarchy, scope, filter)
  const native = view === 'board' && !scope && shell?.board
  const boardCards = all.length > 0 && all.every(n => n.card && !n.inputs?.length && !n.dependencies?.length)
  const flat = view === 'graph' && boardCards
  const done = all.filter(n => n.column === 'done').length
  const tasks = all.filter(n => n.type !== 'epic' && n.type !== 'gate' && n.id !== scope)
  const waiting = all.filter(n => n.blocked && n.column !== 'done').length
  const onlyWaiting = waitingOnly && waiting > 0
  const hideDone = flat && !showDone && !filter && selected?.column !== 'done'
  const board = (!paired && !!shell?.board) || !!snapshot?.nodes.some(n => n.card)
  const relatedBoard = !board && !paired && shell && snapshot && linkedBoard(snapshot, shell.bindings)
  const handoffsShown = !board && !!handoffs && (handoffs.front || !bead)
  const list = all.filter(n => (!hideDone || n.column !== 'done') && (!onlyWaiting || n.blocked && n.column !== 'done'))
  const scene = view === 'graph' ? workgraphScene(hierarchy, scope, bead, list, !!filter.trim() || onlyWaiting) : { beads: list, scope }
  const outputs = view === 'graph' ? scene.beads.flatMap(n => (n.outputs || []).map(file => ({ owner: n, file }))) : []
  const withinScope = !scope || reaches(nodes, bead, scope, 'parent')
  const crumbs = ancestors(nodes, selected && withinScope ? bead : scope)
  if (selected && withinScope && bead !== scope) crumbs.pop()
  // Direct and linked views have different toolbars and viewport sizes.
  const scrollKey = JSON.stringify([input.project, project, view, scene.scope, onlyWaiting])

  function query(value: string) {
    filters.set(project, value)
    setQuery(value)
  }
  function select(id: string) {
    setOutputsOpen(false)
    setHandoffs(now => now && { ...now, front: false })
    if (id && !nodes.get(id)?.blocked) setWaitingOnly(false)
    const outside = id && scope && !reaches(nodes, id, scope, 'parent')
    go({ ...route, bead: id, scope: outside ? '' : scope })
    if (id === bead) setReveal(v => v + 1)
  }
  function closeHandoffs() {
    setHandoffs(undefined)
    if (linkedHandoff(input.project)) window.history.replaceState(window.history.state, '', strandPath(input))
  }
  function drill(id: string) {
    setHandoffs(now => now && { ...now, front: false })
    setWaitingOnly(false)
    query('')
    go({ ...route, scope: id, bead: view === 'graph' && levelOwner(hierarchy, id, '') ? '' : id })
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
    const next = { ...route, scope: id, bead: view === 'graph' && levelOwner(hierarchy, id, '') ? '' : id || bead }
    return <a href={strandPath(next)} aria-current={scope === id ? 'location' : undefined}
      onClick={e => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
        e.preventDefault()
        setWaitingOnly(false)
        go(next)
      }}>{label}</a>
  }

  return <>
    <div className="strand-toolbar">
      <ViewTabs active={view} onFocus={shell?.onFocus} onView={mode => {
        if (view === mode) return
        go(paired ? { project: input.project, view: mode, scope: '', bead: '' } :
          { ...route, view: mode, source: undefined })
      }} />
      {linked && view === 'board' && <button type="button" className="strand-count"
        onClick={() => go({ project: input.project, view: 'graph', scope: '', bead: '', source: linked })}>
        Open {linked} Strand ›
      </button>}
      {relatedBoard && <button type="button" className="strand-count"
        onClick={() => go({ project: relatedBoard, view: 'board', scope: '', bead: '' })}>
        {relatedBoard} cards
      </button>}
      {linked && view === 'graph' && <select aria-label="Graph source" value={project}
        onChange={e => go({ project: input.project, view, scope: '', bead: '', source: e.target.value })}>
        <option value={input.project}>{input.project} · Board cards</option>
        <option value={linked}>{linked} · Strand</option>
      </select>}
      {snapshot && !board && <button type="button" className="quiet strand-handoffs" aria-expanded={handoffsShown}
        aria-controls={handoffsShown ? 'strand-handoffs' : undefined} onClick={() => {
          if (handoffsShown) return closeHandoffs()
          setOutputsOpen(false)
          setHandoffs(now => ({ ...now, front: true }))
        }}>Handoffs</button>}
      {!native && <><input type="search" placeholder="Filter beads…" aria-label="Filter beads" value={filter} onChange={e => query(e.target.value)} />
      <button type="button" className="quiet" disabled={busy} onClick={refresh}>Refresh</button></>}
    </div>
    {!native && <div className="strand-trail">
      <nav aria-label="Breadcrumbs">
        {crumb('', root?.title || 'All roots')}
        {crumbs.filter(n => n !== root).map(n => <Fragment key={n.id}><span> / </span>{crumb(n.id, n.title || n.id)}</Fragment>)}
      </nav>
      {view === 'graph' && controller && <button type="button" className="strand-count strand-controller"
        title={[controller.provider, controller.title].filter(Boolean).join(' · ')}
        onClick={() => select(controller.id)}>Controller · {controller.title}</button>}
      {goalURL && <a className="strand-goal" href={goalURL} target="_blank" rel="noopener noreferrer">
        <strong>Goal</strong> <bdi>{goal!.path.split('/').pop()?.replace(/\.html$/i, '').replace(/[-_]+/g, ' ')}</bdi> ↗
      </a>}
      <span>{flat ? 'Independent cards · No dependencies' :
        root?.workgraph || level ? tasks.filter(n => n.column === 'done').length + '/' + tasks.length + ' done' : list.length + (list.length === 1 ? ' bead' : ' beads')}
        {' · '}{snapshot?.review_project_id ? 'Live' : snapshot?.canEdit ? 'Editable' : paired || root?.workgraph ? 'Snapshot' : 'Read-only'}</span>
      {waiting > 0 && <button type="button" className="strand-count" aria-pressed={onlyWaiting}
        onClick={() => setWaitingOnly(!onlyWaiting)}>{waiting} waiting</button>}
      {flat && done > 0 && !filter && !onlyWaiting && <button type="button" className="strand-count" aria-pressed={!hideDone}
        onClick={() => { if (!hideDone && selected?.column === 'done') select(''); setShowDone(hideDone) }}>
        {hideDone ? 'Show' : 'Hide'} {done} done</button>}
      {view === 'graph' && <div className="strand-legend">
        {!flat && <><span>Prerequisite</span><span>Handoff</span><span>Other links</span></>}
        {!!outputs.length && <button type="button" className="strand-count" aria-pressed={outputsOpen}
          onClick={() => { if (bead) select(''); if (handoffs) closeHandoffs(); setOutputsOpen(!outputsOpen) }}>Outputs · {outputs.length}</button>}
        <select aria-label="Graph zoom" value={zoom} onChange={e => setZoom(Number(e.target.value))}>
          <option value={0}>Fit</option>
          {[25, 50, 75, 100, 125, 150, 200].map(value => <option key={value} value={value}>{value}%</option>)}
          {zoom !== 0 && ![25, 50, 75, 100, 125, 150, 200].includes(zoom) &&
            <option value={zoom}>{zoom < 1 ? '<1' : Math.round(zoom)}%</option>}
        </select>
        <button type="button" className="strand-count strand-fit" aria-label="Fit graph" title="Fit and center graph"
          onClick={() => { setZoom(0); setFitRequest(value => value + 1) }}>
          <svg width="16" height="16" viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" aria-hidden="true">
            <path d="M3 7V3h4m6 0h4v4m0 6v4h-4M7 17H3v-4" />
            <circle cx="10" cy="10" r="2.5" />
          </svg>
        </button>
      </div>}
    </div>}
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
        {native ? native(visibleBeads(hierarchy, '', '').filter(n => n.column === 'done').map(asCard),
          selected?.column === 'done' ? bead : selected?.card?.id || '', select)
          : scope && !scoped ? <p>This subgraph is unavailable. {crumb('', 'Show all roots')}</p>
          : !scene.beads.length ? <p>{hideDone && done ? 'All cards are done.' : filter ? <>No matching beads. <button className="quiet" type="button" onClick={() => query('')}>Clear filter</button></> : 'No beads in this project.'}</p>
          : view === 'graph' ? <StrandGraph project={project} zoom={zoom} fitRequest={fitRequest} onZoomChange={setZoom}
              scope={scope} beads={scene.beads} selection={bead} tree={hierarchy} onDrill={drill} onSelect={select} drafts={drafts} />
          : <BoardView cards={list.map(asCard)} readOnly onOpen={card => select(card.id)}
              onMove={noop} onFocus={noop} onBlockedChange={noop}
              strand={{
                selection: bead,
                parent: ({ id }) => {
                  const parent = nodes.get(id)?.parent
                  return parent && parent !== root?.id ? nodes.get(parent)?.title || parent : undefined
                },
                reason: ({ id }) => waitSummary(nodes.get(id)!, nodes),
                context: ({ id }) => drafts.has(id) ? <b>Draft</b> : nodes.get(id)?.workgraph ? 'Strand' : null,
                childrenLink: ({ id }) => children.has(id) && <button className="strand-drill" type="button"
                  onClick={() => drill(id)}>Open subgraph ({children.get(id)!.length}) <span>›</span></button>,
              }} />}
      </Viewport>
      {outputsOpen && outputs.length > 0 && !bead && <aside className="strand-inspector" aria-label="Graph outputs">
        <header><h2>Outputs</h2><button type="button" className="icon-button" aria-label="Close outputs" onClick={() => setOutputsOpen(false)}>×</button></header>
        {outputs.map(({owner, file}) => <div key={JSON.stringify([owner.id, file.path])}>
          <button className="strand-owner" type="button" onClick={() => select(owner.id)}>{owner.title} ›</button>
          <StrandArtifact project={project} bead={owner.id} {...file} />
        </div>)}
      </aside>}
      {handoffs && !board && <StrandRoutes key={project} project={project} csrf={csrf} refresh={historyRevision} initial={handoffs.id}
        hidden={!handoffsShown} nodes={nodes} onReview={select} onSaved={refresh} onClose={closeHandoffs} />}
      {handoffsShown ? null : selected ? <StrandInspector key={bead} node={selected} hierarchy={hierarchy} draft={drafts.get(bead)}
          source={pending || error ? undefined : { project, projectId: snapshot.project_id, revision: historyRevision }}
          pairing={!pending && !error && host && pairedBead && <StrandPairingCard key={pairedBead.bead}
            pairing={host.pairing} bead={pairedBead} preview={host.preview} openPicker={host.openPicker} />}
          editable={!!snapshot.canEdit}
          saveControl={<StrandEdits csrf={csrf} base={preview?.base} current={pending || error ? undefined : incoming}
            bead={bead} draft={drafts.get(bead)} onSaved={onSaved} />}
          hidden={selected !== root && !list.includes(selected)} onSelect={select} onScope={drill} onEdit={edit}
          onReveal={() => {
            if (!list.includes(selected)) { query(''); setWaitingOnly(false) }
            select(bead)
          }} />
        : bead && <p role="alert">This bead is unavailable. <button className="quiet" type="button" onClick={() => select('')}>Clear selection</button></p>}
    </div>}
  </>
}

function ViewTabs({active, onFocus, onView}: {
  active: StrandRoute['view'] | 'focus'; onFocus?: () => void; onView: (view: StrandRoute['view']) => void
}) {
  return (
      <nav aria-label="Strand views">
        {(['board', 'graph'] as const).map(mode => <button type="button" key={mode} aria-pressed={mode === active}
          onClick={() => onView(mode)}>
          {mode === 'board' ? <><CardIcon name="board" /> Board</> : <><svg width="17" height="17" viewBox="0 0 20 20"
            stroke="currentColor" strokeWidth="1.6" fill="none" aria-hidden="true">
            <path d="M2 8h4v4H2zm12-6h4v4h-4zm0 12h4v4h-4zM6 10h4V4h4m-4 6v6h4" />
          </svg> Graph</>}
        </button>)}
        {onFocus && <button type="button" aria-pressed={active === 'focus'} onClick={onFocus}>◎ Focus</button>}
      </nav>
  )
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
      // A newly mounted graph measures its viewport in a layout effect.
      // Locate the bead after Fit has applied, before the first paint.
      queueMicrotask(() => {
        const selected = el.querySelector('[data-selected="true"]')
        if (!selected?.isConnected) return
        if (view === 'graph') {
          const card = selected.getBoundingClientRect(), area = el.getBoundingClientRect()
          if (card.left >= area.left && card.right <= area.right && card.top >= area.top && card.bottom <= area.bottom) return
        }
        selected.scrollIntoView({ block: 'nearest', inline: 'nearest' })
      })
    }
    previousReveal.current = reveal
    return () => { places.set(name, { x: el.scrollLeft, y: el.scrollTop, bead }) }
  }, [places, name, bead, reveal, view])
  return <div className={'strand-viewport ' + view + '-viewport'} ref={element} tabIndex={0}>{children}</div>
}
