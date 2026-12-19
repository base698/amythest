import { useEffect, useMemo, useRef, useState } from 'react'
import { boardPath, statusOptions, type Session } from './kanbanApi.ts'
import { taskSourcePath } from './focusExperience.ts'
import { NOTES_BASE } from './mount.ts'
import { localDateStamp } from '../src/slashCommands.ts'
import { strandPath } from './strandViews.ts'
import { addLink, webLink, buildHome, togglePin, type Home, type HomeLink, type Row } from './homeModel.ts'
import { loadHome, saveHome } from './homeData.ts'
import { HomeTask } from './HomeTask'
import { HomeAdd, type Adding } from './HomeAdd'
import { CommandBar } from '../src/CommandBar'
import { HomeSearch } from './HomeSearch'
import './StrandHome.css'

const base = NOTES_BASE
const full = base + 'strand/focus'
function selection() {
  const params = new URLSearchParams(location.search)
  return { browse: params.get('tab') === 'browse', item: params.get('item') || '' }
}
function dateLabel(day: string) {
  return new Date(day + 'T12:00:00').toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
}
function status(value: string, blocked?: boolean) {
  return blocked ? 'Waiting' : (statusOptions.find(o => o.value === value)?.label || value).split(' —')[0]
}

type Loaded = Awaited<ReturnType<typeof loadHome>>
type Props = { session: Session; projects: string[]; bindings: Map<string, string>; logout: () => void }

export function StrandHome({ session, projects, bindings, logout }: Props) {
  const [refresh, setRefresh] = useState(0)
  const [loaded, setLoaded] = useState<Loaded>()
  const [error, setError] = useState('')
  const [taskItem, setTaskItem] = useState('')
  const [adding, setAdding] = useState<Adding>()
  const [saving, setSaving] = useState(false)
  const [place, setPlace] = useState(selection)
  const [expanded, setExpanded] = useState(new Set<string>())
  const list = useRef<HTMLElement>(null)
  const detail = useRef<HTMLElement>(null)

  useEffect(() => {
    const handle = () => setPlace(selection())
    window.addEventListener('popstate', handle)
    return () => window.removeEventListener('popstate', handle)
  }, [])
  useEffect(() => {
    const controller = new AbortController()
    setLoaded(undefined)
    setError('')
    loadHome(projects, bindings, controller.signal).then(value => {
      if (!controller.signal.aborted) setLoaded(value)
    }).catch(() => {
      if (!controller.signal.aborted) setError('Could not load Amythest. Refresh or open Focus.')
    })
    return () => controller.abort()
  }, [refresh, projects, bindings])

  const view = useMemo(() => {
    if (!loaded) return
    const today = new Date(), soon = new Date(today)
    soon.setDate(soon.getDate() + 7)
    return buildHome(loaded.home, loaded.data, localDateStamp(today), localDateStamp(soon))
  }, [loaded])
  const { browse, item } = place
  const groups = (browse ? view?.browse : view?.now) || []
  const rows = groups.flatMap(g => g.rows)
  const selected = rows.find(r => r.key === item)
  const current = selected || rows[0]
  const pinned = (key: string) => !!loaded?.home.pins.includes(key)
  const color = (name: string) => 'home-color-' + ((view?.browse.findIndex(g => g.title === name) ?? 0) % 7)

  function go(browse: boolean, item = '') {
    const q = new URLSearchParams()
    if (browse && !item && session.areas) { location.assign(base + '?tab=browse'); return }
    if (browse) q.set('tab', 'browse')
    if (item) q.set('item', item)
    const url = base + (q.size ? '?' + q : '')
    if (url !== location.pathname + location.search) history.pushState({}, '', url)
    setPlace({ browse, item })
    setError('')
    requestAnimationFrame(() => {
      if (matchMedia('(max-width: 735px)').matches) {
        window.scrollTo(0, 0)
        ;(item ? detail : list).current?.focus({ preventScroll: true })
      } else if (!item || (detail.current?.getBoundingClientRect().top || 0) < 0) window.scrollTo(0, 0)
    })
  }

  async function save(next: Home) {
    if (!loaded || saving) return false
    if (next === loaded.home) return true
    setSaving(true)
    setError('')
    try {
      const home = await saveHome(next, session.csrf)
      setLoaded({ ...loaded, home })
      return true
    } catch (e) {
      setError((e as { status?: number }).status === 409
        ? 'Home changed in another tab. Refresh before trying again.'
        : 'Could not confirm the save. Refresh to check your changes.')
      return false
    } finally { setSaving(false) }
  }

  function source(ref: HomeLink, index: number) {
    let href = '', name = ref.title, meta = '', shape = 'bead'
    if (ref.url) {
      const url = webLink(ref.url)
      href = url?.href || ''
      name ||= url?.hostname
      shape = 'note'
      meta = 'Web link'
    } else if (ref.note) {
      const title = loaded?.data.notes.get(ref.note)
      name ||= title || ref.note
      if (current?.task) href = taskSourcePath(NOTES_BASE, current.task.slug, current.task.line)
      else if (loaded?.data.notes.has(ref.note) || !loaded?.data.notes.size) href = NOTES_BASE + ref.note.split('/').map(encodeURIComponent).join('/')
      shape = 'note'
      meta = current?.task ? 'Task' : 'Note'
    } else if (ref.card) {
      const linked = view?.cards.get(ref.card)
      const completed = loaded?.done.get(ref.card)
      if (linked) {
        const { board, card } = linked
        href = boardPath(board.name) + '#card-' + encodeURIComponent(card.id)
        name = card.title
        meta = status(card.status, card.blocked)
      } else if (completed) {
        const { project, bead } = completed
        name = bead.title
        href = strandPath({ project, bead: bead.id, scope: '', view: 'board' })
        meta = 'Done'
      } else meta = 'Not active'
    } else if (ref.project) {
      const graph = loaded?.data.graphs.get(ref.project)
      const bead = ref.bead && graph ? graph.find(n => n.id === ref.bead) : undefined
      if (graph && (!ref.bead || bead)) {
        href = strandPath({ project: ref.project, bead: ref.bead || '', scope: '', view: 'graph' })
        name ||= bead?.title || ref.project
        if (!bead || bead.type === 'epic') {
          shape = 'epic'
          const progress = bead?.childProgress
          meta = progress ? progress.completed + ' / ' + progress.total + ' done' : 'Strand'
        } else meta = status(bead.column, bead.blocked)
      }
    }
    const content = <><i aria-hidden="true" className={'home-symbol ' + shape} /><span>{name || 'Source'}</span><small>{meta || 'Unavailable'}{href && ' ↗'}</small></>
    const className = 'home-source depth-' + Math.min(3, ref.depth || 0)
    return href ? <a key={index} className={className} href={href} rel="noreferrer" target={ref.url ? '_blank' : undefined}>{content}</a>
      : <div key={index} className={className}>{content}</div>
  }

  function row(r: Row) {
    return <button key={r.key} className={'home-row ' + color(r.area)} aria-pressed={r === current}
      onClick={() => go(browse, r.key)}>
      <i aria-hidden="true"/><span><span className="home-row-title">{r.title}</span><small>{browse ? r.inactive ? 'Not active' : r.kind : r.area}</small></span>
      {r.due && <time dateTime={r.due}>{dateLabel(r.due)}</time>}
      {browse && pinned(r.key) && <small>Pinned</small>}<b aria-hidden="true">›</b>
    </button>
  }

  const area = view?.browse.find(g => g.title === current?.area)
  const taskBoard = loaded?.data.boards.find(b => b.name === area?.board && !b.archived)
  const taskTarget = loaded?.home.areas.find(a => a.board === taskBoard?.name && a.name === current?.area)
    ?.items.find(i => i.key === current?.key)
  return <div className="strand-home">
    <CommandBar base={NOTES_BASE} active={browse ? 'Browse' : 'Now'} access={session.hasAccess}
      logout={logout} changeTab={go} search={<HomeSearch onAdd={note => setAdding({ note })} />} />
    {loaded && adding && <HomeAdd start={adding} areas={view?.browse.map(g => g.title) || []}
      notes={loaded.data.notes} busy={saving} error={error} close={() => setAdding(undefined)}
      onSave={async (name, link, title) => {
        const target = view?.browse.find(g => g.title.toLowerCase() === name.toLowerCase())
        const next = addLink(loaded.home, target?.title || name, target?.board, link, title)
        if (!await save(next.home)) return
        setAdding(undefined)
        go(true, next.key)
      }} />}
    {error && !adding && <div className="home-alert" role="alert">{error}</div>}
    {loaded?.data.warnings.map(w => <div className="home-alert" key={w} role="status">{w}</div>)}
    {!loaded && !error && <p className="home-loading" role="status">Loading Amythest…</p>}
    {loaded && <main className={selected ? 'inspecting' : ''}>
      <aside ref={list} tabIndex={-1}>
        <div className="home-intro"><h2>{browse ? 'Browse by area' : 'Now'}</h2>
          {browse ? <button onClick={() => setAdding({})}>+ Add</button> : <a href={full}>Full Focus ↗</a>}</div>
        {browse ? <p>Add a note or web link to any area.</p>
          : <p>Open Focus for daily notes, Open Loops, tasks and reviews across boards.</p>}
        {groups.map(g => {
          const more = g.rows.filter(r => r.extra)
          const show = expanded.has(g.title) || more.some(r => r.key === current?.key)
          return <section key={g.title}>
            <h3>{g.title}{browse && <button aria-label={'Add to ' + g.title} onClick={() => setAdding({ area: g.title })}>+ Add</button>}{g.board ? <a href={boardPath(g.board)}>Board ↗</a> : <span>{g.rows.length}</span>}</h3>
            {g.rows.filter(r => !r.extra).map(row)}
            {!!more.length && <>
              <button className="home-more" aria-expanded={show} onClick={() => {
                const next = new Set(expanded)
                if (show) { next.delete(g.title); if (more.some(r => r.key === current?.key)) go(true) }
                else next.add(g.title)
                setExpanded(next)
              }}>{show ? 'Hide' : 'Show'} {more.length} other {more.length === 1 ? 'card' : 'cards'}</button>
              {show && more.map(row)}
            </>}
          </section>
        })}
      </aside>
      {current ? <article ref={detail} tabIndex={-1} aria-live="polite" key={current.key}>
        <button className="home-back" onClick={() => go(browse)}>‹ Back to {browse ? 'Browse' : 'Now'}</button>
        <div className="home-line home-sub">
          <div>{area ? <button onClick={() => go(true, current.key)}>{current.area}</button> : current.area}
            <span> / </span>{current.kind || 'Project'}</div>
          {!current.task && !current.inactive && (!current.placement || current.placement === 'parked') &&
            <button className="home-pin" disabled={saving} onClick={async () => {
              const leaving = !browse && pinned(current.key)
              if (await save(togglePin(loaded.home, current.key)) && leaving) go(true, current.key)
            }}>{pinned(current.key) ? 'Unpin from Now' : 'Pin in Now'}</button>}
        </div>
        <h1>{current.title}</h1>
        {current.summary && <p className="home-lede">{current.summary}</p>}
        {session.areas && taskBoard && <a className="home-task-add" href={boardPath(taskBoard.name)}>Open tasks ↗</a>}
        {!session.areas && taskBoard && taskTarget && <>
          <button className="home-task-add" onClick={() => setTaskItem(current.key)}>+ Add task</button>
          {taskItem === current.key && <HomeTask board={taskBoard} item={taskTarget} csrf={session.csrf}
            close={reload => { setTaskItem(''); if (reload) setRefresh(n => n + 1) }} />}
        </>}
        <div className="home-sources">{current.links.map(source)}</div>
        {current.workspace && <section><h3>Workspace</h3><p>{current.workspace}</p></section>}
        <div className="home-actions">
          {area?.board && <a href={boardPath(area.board)}>{area.title} board ↗</a>}
          {current.task && <a href={full}>Open Focus ↗</a>}
          {current.key.startsWith('link:') &&
            <button disabled={saving} onClick={async () => {
              const next = { ...loaded.home, pins: loaded.home.pins.filter(p => p !== current.key),
                areas: loaded.home.areas.map(a => ({ ...a, items: a.items.filter(i => i.key !== current.key) })) }
              if (await save(next)) go(true)
            }}>Remove link from area</button>}
        </div>
      </article> : <article className="home-empty"><h1>{browse ? 'Start an area' : 'Nothing pinned or due'}</h1>
        <p>{browse ? 'Choose Add to link a note or page, or open Boards to start a project.' : 'Browse your areas to pin a project, card or note.'}</p>
        {browse ? <a href={NOTES_BASE + 'kanban/'}>Boards</a> : <button onClick={() => go(true)}>Browse</button>}
      </article>}
    </main>}
    <footer>
      <a href={NOTES_BASE + 'kanban/'}>Boards</a>
      <button disabled={saving} onClick={() => setRefresh(n => n + 1)}>Refresh</button>
    </footer>
  </div>
}
