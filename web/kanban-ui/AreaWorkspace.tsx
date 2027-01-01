import { atLevel, childLevels, restrictedParent, restrictionText } from '../../herdr/mods/strand/levels.js'
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { CommandBar } from '../src/CommandBar'
import { api, API_BASE, boardNameFromPath, type Session } from './kanbanApi'
import { BOARD_MOUNT, cardIdFromHash, NOTES_BASE, KANBAN_MOUNT } from './mount'
import { Markdown } from './MarkdownView'
import { StrandGraph } from './StrandGraph'
import { ancestors, projectBeads, type Bead } from './strandViews'
import { workgraphScene } from './strandLayout'
import { linkTargets, searchTargets, type LinkScope } from './areaLinkTargets'
import './AreaWorkspace.css'

type Level = 'area' | 'project' | 'strand' | 'task'
type RequestRecord = {
  id: string; session: string; author?: string; question: string; options: string[]; report?: string
  state: 'pending'|'approved'|'changes'|'withdrawn'; choice?: number; note?: string
  seen_by?: string; seen_at?: string; by?: string; at?: string; received_at?: string
}
type Node = {
  versions?: {content:string; discussion:string; relationships:string; workflow:string; tree:string}
  manual_reason?:string; review_only?:boolean; origin?:string; original_id?:string
  requests?: RequestRecord[]
  id: string; title: string; level: Level; area: string; parent?: string; issue_type: string
  status: string; column: string; schedule?: string; active: number; blocked_count: number; remaining_tasks: number
  priority: number; dueDate?: string; description?: string; labels?: string[]; assignee?: string; claimable: boolean; waiting?: boolean
  session?: string; dependencies?: Bead['dependencies']; notes?: string[]; note_backlinks?: string[]; backlinks?: string[]
  repositories?: Record<string, string>; comments?: { author: string; at: string; text: string }[]
  board?: string; card?: { id: string; dueDate?: string; comments?: { author: string; body: string; createdAt: string }[]
    attachments?: { id: string; filename: string }[] }
}
type Affected = { id:string; title:string }
type Deletion = {
  revision:string; cascade:boolean; items:Affected[]; moves?:Affected[]; destination?:Affected
  links?:string[]; reason?:string; confirm?:string
}
type View = {
  tree?:string; history_head?:string; delta_base?:string; order?:string[]
  column_order?:Record<string,string[]>
  column_moves?:boolean
  manual_actions?:boolean; deletion?:Deletion; repository_beads?:Record<string,string[]>
  sources?:Record<string,{mode:string;items?:Record<string,{title:string;destination?:string;deleted?:boolean}>}>
  nodes: Node[]; revision: string; aliases: Record<string, string>; repositories: Record<string, string[]>; changed?: string
}
type Change = { action: string; [key: string]: string | number | boolean | undefined }
const url = API_BASE + '/strand/areas'
const columns = ['open', 'working', 'blocked', 'review', 'done']
const donePageSize = 10
const archivedArea = (n: Node) => n.level === 'area' && n.status === 'deferred'
const awaitingReceipt = (q?:RequestRecord) => (q?.state === 'approved' || q?.state === 'changes') && !q.received_at
const holdMessage = (n: Node) => archivedArea(n)
  ? n.title + ' is archived. Choose Revive area in its details to resume work.'
  : restrictionText(n)

const title = (s: string) => s[0].toUpperCase() + s.slice(1)
const drafts = new Map()

// Replace only the slots of visible siblings. Expanded and filtered boards
// can interleave several parents, and the graph keeps its native traversal.
function boardOrder(list:Node[], order:View['column_order']) {
  if (!order) return list
  const result = list.slice()
  const index = new Map(list.map((n,i)=>[n.id,i]))
  for (const ids of Object.values(order)) {
    const visible = ids.filter(id=>index.has(id)).map(id=>index.get(id)!)
    const slots = visible.slice().sort((a,b)=>a-b)
    visible.forEach((at,i)=>{ result[slots[i]] = list[at] })
  }
  return result
}

function DoneHeader({count, open, toggle, page, pages, changePage}: {
  count:number; open:boolean; toggle:()=>void; page:number; pages:number; changePage:(page:number)=>void
}) {
  const label = open ? 'Collapse Done' : 'Expand Done'
  return <div className="column-header done-header" onKeyDown={e=>{
    if (!open || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return
    const step = e.key==='PageDown' ? 1 : e.key==='PageUp' ? -1 : 0
    if (!step || page+step < 0 || page+step >= pages) return
    e.preventDefault()
    changePage(page+step)
  }}>
    <h2><button type="button" className="done-toggle" aria-expanded={open} aria-controls="done-cards"
      title={label} aria-label={label+' ('+count+')'} onClick={toggle}>
      <span className="done-title">Done</span>
      <span className="count">{count}</span>
      <svg aria-hidden="true" width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.8">
        <path d="M10 3 5 8l5 5"/>
      </svg>
    </button></h2>
    {open && pages > 1 && <nav className="done-pages" aria-label="Done pages">
      <button type="button" className="quiet" disabled={page===0} onClick={()=>changePage(page-1)}>Previous</button>
      <span aria-live="polite">Page {page+1} of {pages}</span>
      <button type="button" className="quiet" disabled={page===pages-1} onClick={()=>changePage(page+1)}>Next</button>
    </nav>}
  </div>
}

export function areaRoute(location: Location) {
  const q = new URLSearchParams(location.search)
  const board = boardNameFromPath(location.pathname)
  const landing = !q.has('project') && (location.pathname === BOARD_MOUNT || location.pathname === BOARD_MOUNT+'/')
  return landing || q.has('area') || q.get('project')?.startsWith('Area · ') === true || (q.get('tab') === 'browse' && !q.has('item')) ||
    (!!board && board !== 'focus') || !!cardIdFromHash(location.hash) || !!q.get('bead')?.startsWith('am-k_')
}

function asGraph(n: Node): Bead {
  const column = n.column === 'done' ? 'done' : n.column === 'working' ? 'in_progress' : n.column === 'review' ? 'verify' :
    n.schedule === 'backlog' || n.schedule === 'triage' ? n.schedule : 'ready'
  return { id: n.id, title: n.title, type: n.issue_type, parent: n.parent, status: n.status, column, priority: n.priority,
    blocked: n.column === 'blocked', dependencies: n.dependencies?.filter(d => d.type !== 'parent-child'), provider: title(n.level),
    areaState: { column:n.column, active:n.active, blocked:n.blocked_count, remaining:n.level === 'task' ? undefined : n.remaining_tasks } }
}

export function AreaWorkspace({session, logout}: { session: Session; logout: () => void }) {
  const [data, setData] = useState<View>()
  const [saved, setSaved] = useState(0)
  const [posted, setPosted] = useState(0)
  const [busy, setBusy] = useState(false)
  const [dragged, setDragged] = useState('')
  const [dropTarget, setDropTarget] = useState('')
  const [saving, setSaving] = useState<Change>()
  const [error, setError] = useState('')
  const [expanded, setExpanded] = useState(false)
  const [showArchive, setShowArchive] = useState(false)
  const [direct, setDirect] = useState(false)
  const [query, setQuery] = useState('')
  const [schedule, setSchedule] = useState('')
  const [creating, setCreating] = useState(false)
  const [zoom, setZoom] = useState(100)
  const [fit, setFit] = useState(0)
  const [locationKey, navigate] = useState(location.href)
  const q = new URL(locationKey).searchParams
  const graph = q.get('view') === 'graph'
  useEffect(() => {
    const onPop = () => navigate(location.href)
    window.addEventListener('popstate', onPop)
    const controller = new AbortController()
    api<View>(url, { signal: controller.signal }).then(setData).catch(e => { if (!controller.signal.aborted) setError(e.message) })
    return () => { window.removeEventListener('popstate', onPop); controller.abort() }
  }, [])
  const nodes = data?.nodes || []
  const byID = new Map(nodes.map(n => [n.id, n]))
  const find = (id = '') => byID.get(data?.aliases[id] || id)
  const board = boardNameFromPath(location.pathname)
  const selected = find(q.get('bead')?.replace(/^am-k_/, 'k_') || cardIdFromHash(location.hash))
  const watch = selected?.id
  const request = selected?.requests?.slice().reverse().find(awaitingReceipt)?.id
  useEffect(() => {
    if (!watch || !request || busy) return
    const params = new URLSearchParams({watch,request,until:'receipt'})
    let timer:number | undefined
    let controller:AbortController | undefined
    async function listen(signal:AbortSignal) {
      try {
        const packet = await api<View>(url+'?'+params, {signal})
        const answer = packet.nodes.find(n=>n.id===watch)?.requests?.find(q=>q.id===request)
        if (answer?.received_at && !signal.aborted) {
          // A one-bead packet cannot advance the rest of the board's revision.
          const updated = await api<View>(url,{signal})
          setData(current=>current===data && !signal.aborted ? updated : current)
          return
        }
      } catch (e) {
        const status = (e as {status?:number}).status
        if (status && status < 500 && status !== 429 && status !== 408) return
      }
      if (!signal.aborted) timer = window.setTimeout(()=>listen(signal),1500)
    }
    function stop() {
      controller?.abort()
      window.clearTimeout(timer)
    }
    function onVisibility() {
      stop()
      if (document.hidden) return
      controller = new AbortController()
      void listen(controller.signal)
    }
    onVisibility()
    document.addEventListener('visibilitychange',onVisibility)
    return () => { stop(); document.removeEventListener('visibilitychange',onVisibility) }
  },[watch,request,busy,data])
  const legacy = board && nodes.find(n => n.board === board)
  const root = nodes.find(n => n.level==='area' && q.get('project') === 'Area · '+n.title)
  const requested = find(q.get('area') || '')
  const scope = selected && requested && selected.area !== requested.area ? find(selected.parent) : q.has('area') ? requested : selected ? find(selected.parent) : root || (legacy ? nodes.find(n => n.area === legacy.area && n.level === 'area') : undefined)
  const scopeID = scope?.id || ''
  function go(parent = '', bead = '', mode = graph) {
    const params = new URLSearchParams({ tab: 'browse', area: parent })
    if (bead) params.set('bead', bead)
    if (mode) params.set('view','graph')
    history.pushState({}, '', NOTES_BASE + '?' + params)
    navigate(location.href)
    if (parent !== scopeID) { setExpanded(false); setDirect(false); setQuery(''); setSchedule(''); setCreating(false) }
  }
  async function refresh() {
    if (busy) return
    setBusy(true)
    try { setData(await api<View>(url)); setError('') } catch (e) { setError(String(e)) } finally { setBusy(false) }
  }
  async function write(change: Change) {
    if (!data || busy) return
    setBusy(true); setSaving(change); setError('')
    try {
      const r = await fetch(url, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'X-Strand-Delta':'1', 'X-CSRF-Token': session.csrf },
        body: JSON.stringify({...change, revision: data.revision}) })
      if (r.status === 409 && change.action === 'edit') {
        const latest = await api<View>(url)
        const updated = latest.nodes.find(n=>n.id===change.bead)
        if (updated && updated.status!=='discarded' && updated.requests?.at(-1)?.state!=='pending' &&
            !restrictedParent(new Map(latest.nodes.map(n=>[n.id,n])),updated.parent)) {
          setData(latest)
          if (change.expected && updated.versions?.content!==change.expected) return
        }
        throw new Error('The workspace changed. Your draft is still here. Review the latest version before saving.')
      }
      if (!r.ok) throw new Error((await r.text()).trim().replace(/^invalid area operation: /,'') || 'Could not save the change.')
      const next = await r.json() as View
      if (change.action === 'preview-delete') return next.deletion
      if (next.delta_base) {
        if (!next.order || next.delta_base!==data.revision) throw new Error('Reload to see the saved version.')
        const merged = new Map(byID)
        for (const n of next.nodes) merged.set(n.id,n)
        next.nodes = next.order.map(id=>{
          const n=merged.get(id)
          if (!n) throw new Error('Reload to see the saved version.')
          return n
        })
      }
      setData(next)
      if (change.status === 'archive') { setShowArchive(true); go() }
      if (change.status === 'ready' && archived.some(n => n.id === change.bead)) setShowArchive(false)
      if (change.action === 'delete') go(next.changed || '')
      if (change.action === 'edit') setSaved(x=>x+1)
      if (change.action === 'comment') setPosted(x=>x+1)
      setCreating(false)
      if (change.action === 'new' || change.action === 'move') go(String(change.parent || ''), next.changed)
      if (change.status === 'discard' || change.status === 'restore') go(scopeID)
    } catch(e) { setError(e instanceof Error ? e.message : 'Refresh and check the change.') }
    finally { setBusy(false); setSaving(undefined) }
  }
  const tree = projectBeads(nodes.map(asGraph), drafts)
  const path = (id: string) => ancestors(tree.nodes, id)
  const restriction = (id?: string) => restrictedParent(byID, id)
  const held = restriction(scopeID)
  const crumb = path(scopeID)
  const discarded = schedule === 'discarded'
  // Keep the full tree for direct links and prerequisite lookups. At the
  // workspace root, remove the entire archived subtree before any filtering.
  const archived = nodes.filter(archivedArea)
  const hidden = new Set(archived.map(n => n.area))
  const browsing = scopeID ? nodes : nodes.filter(n => !hidden.has(n.area))
  const visible = (n: Node) => (n.status === 'discarded') === discarded && !path(n.id).slice(0,-1).some(p => p.status === 'discarded')
  const directCount = nodes.filter(n => n.parent === scopeID && n.level === 'task' && visible(n)).length
  const search = query.trim().toLowerCase()
  // Exact IDs and legacy aliases are addresses, even from another project.
  // Keep text filtering local and wait for an explicit jump before navigating.
  const exact = search ? find(search) : undefined
  function openExact() {
    if (!exact) return
    setQuery('')
    setDirect(false)
    setSchedule('')
    go(exact.parent, exact.id)
  }
  const deep = expanded || !!search || !!schedule
  const group = browsing.filter(n => visible(n) && n.id !== scopeID && (!scopeID || path(n.id).some(p => p.id === scopeID)))
  const shown = discarded ? group : atLevel(browsing,scopeID,deep,direct)
  const list = shown.filter(n => (!schedule || discarded || n.schedule === schedule)
    && (!search || [n.id, n.original_id, n.title, n.description, n.assignee, ...Object.keys(n.repositories || {}), ...n.labels || []].join(' ').toLowerCase().includes(search)))
  const level = childLevels(scope?.level || 'root')
  const scene = workgraphScene(tree, scopeID, '', (deep || direct ? list : group).map(n => tree.nodes.get(n.id)!), deep || direct)
  const sceneIDs = new Set(scene.beads.map(b => b.id))
  // Include outside prerequisites as navigable cards without changing containment.
  if (scope && graph) for (const n of group) for (const d of n.dependencies || []) {
    const other = find(d.depends_on_id)
    if (d.type !== 'blocks' || !other || other.area === n.area) continue
    const target = path(n.id).find(p => sceneIDs.has(p.id))
    const card = scene.beads.find(b => b.id === target?.id)
    if (!card) continue
    if (!sceneIDs.has(other.id)) {
      sceneIDs.add(other.id)
      scene.beads.push({...asGraph(other), provider: 'External input'})
    }
    if (!card.dependencies?.some(x => x.depends_on_id === other.id)) card.dependencies = [...card.dependencies || [],d]
  }
  function inspect(id: string) {
    const n = find(id)
    go(n && scope && n.area !== scope.area ? n.parent : scopeID, id)
  }
  const moving = saving?.action === 'column' ? saving : undefined
  const cards = boardOrder(list, data?.column_order)
  const columnOf = (n:Node) => moving?.bead===n.id ? moving.status : n.column
  const done = cards.filter(n => columnOf(n)==='done')
  const [doneOpen, setDoneOpen] = useState(false)
  const [donePage, setDonePage] = useState(0)
  const viewport = useRef<HTMLDivElement>(null)
  const pages = Math.ceil(done.length / donePageSize)
  const page = Math.min(donePage, Math.max(0, pages-1))
  const selectedPage = Math.floor(done.findIndex(n=>n.id===selected?.id) / donePageSize)
  const searchDone = !!search && done.length > 0
  const onlyDoneMatches = searchDone && cards.length===done.length
  useLayoutEffect(() => { setDoneOpen(searchDone) }, [scopeID, search, searchDone])
  useLayoutEffect(() => { setDonePage(0) }, [scopeID, search, schedule, expanded, direct])
  useLayoutEffect(() => {
    if (selectedPage >= 0) {
      setDoneOpen(true)
      setDonePage(selectedPage)
    }
  }, [scopeID, selected?.id, selectedPage])
  useLayoutEffect(() => {
    const board = viewport.current
    if (!board || graph) return
    // Done is the last column. Reveal it on narrow boards without panning
    // away from active search results, then return to Open on collapse.
    if (doneOpen) board.scrollTop = 0
    if (!doneOpen) board.scrollLeft = 0
    else if (!search || onlyDoneMatches || page > 0) board.scrollLeft = board.scrollWidth
  }, [doneOpen, page, onlyDoneMatches, graph])
  const visibleDone = doneOpen ? done.slice(page*donePageSize, (page+1)*donePageSize) : []
  const shownCount = graph || discarded ? list.length : cards.length - done.length + visibleDone.length
  const peers = (n:Node, source=cards) => source.filter(other=>other.column===n.column && other.parent===n.parent)
  const child = find(dragged)
  const finishDrag = () => { setDragged(''); setDropTarget('') }
  // A drop in the header or a gap is relative to this page. The inspector
  // still offers every position in the full filtered sibling order.
  const siblings = child && data?.column_order ? peers(child, child.column==='done' ? visibleDone : cards) : []
  // The middle of a valid container still means "move into". Let its
  // edges bubble to the column for insertion alongside it.
  function dropProps(parent?:Node, column?:string) {
    if (!child || busy || restriction(child.parent)) return {}
    if (parent) {
      if (restriction(parent.id) || !childLevels(parent.level).includes(child.level) || child.parent === parent.id) return {}
    } else if (!column || column === 'discarded') return {}
    else if (column === child.column) return siblings.length > 1 ? reorderProps(child) : {}
    else if (!data?.column_moves) return {}
    const edge = (event:React.DragEvent) => {
      if (!parent || !siblings.includes(parent)) return false
      const box = event.currentTarget.getBoundingClientRect()
      return Math.abs((event.clientY-box.top)/box.height - .5) > .22
    }
    const target = parent?.id || column!
    return {
      'data-drop':dropTarget===target,
      onDragOver:(event:React.DragEvent) => {
        if (edge(event)) return
        event.preventDefault(); event.stopPropagation()
        event.dataTransfer.dropEffect='move'
        setDropTarget(target)
      },
      onDragLeave:(event:React.DragEvent) => {
        if (!(event.relatedTarget instanceof Element && event.currentTarget.contains(event.relatedTarget))) {
          setDropTarget(current=>current===target?'':current)
        }
      },
      onDrop:(event:React.DragEvent) => {
        if (edge(event)) return
        event.preventDefault(); event.stopPropagation()
        finishDrag()
        if (event.dataTransfer.getData('application/x-amythest') !== child.id) return
        void write(parent ? {action:'move',bead:child.id,parent:parent.id} : {action:'column',bead:child.id,status:column})
      }
    }
  }
  function reorderProps(source:Node) {
    const from = siblings.indexOf(source)
    function insertion(event:React.DragEvent) {
      const hovered = (event.target as Element).closest<HTMLElement>('.card')
      let index = 0
      if (hovered) {
        const at = siblings.findIndex(n=>n.id===hovered.dataset.bead)
        if (at<0 || at===from) return
        const box = hovered.getBoundingClientRect()
        const offset = event.clientY - box.top - box.height/2
        // At the midpoint, move in the direction of the drag.
        index = at + Number(Math.abs(offset)<3 ? at>from : offset>0)
      } else {
        // Include the gaps, column header and empty space at the bottom.
        const ids = new Set(siblings.map(n=>n.id))
        for (const el of event.currentTarget.querySelectorAll<HTMLElement>('.card')) {
          if (el.getBoundingClientRect().top > event.clientY) break
          if (ids.has(el.dataset.bead!)) index++
        }
      }
      if (index===from || index===from+1) return
      return index<from ? {kind:'before',target:siblings[index].id} : {kind:'after',target:siblings[index-1].id}
    }
    return {
      onDragOver:(event:React.DragEvent) => {
        const at = insertion(event)
        if (!at) { setDropTarget(''); return }
        event.preventDefault()
        event.dataTransfer.dropEffect='move'
        setDropTarget(at.kind+':'+at.target)
      },
      onDragLeave:(event:React.DragEvent) => {
        if (!(event.relatedTarget instanceof Element && event.currentTarget.contains(event.relatedTarget))) setDropTarget('')
      },
      onDrop:(event:React.DragEvent) => {
        event.preventDefault()
        const at = insertion(event)
        finishDrag()
        if (at && event.dataTransfer.getData('application/x-amythest') === source.id) {
          void write({action:'reorder',bead:source.id,...at})
        }
      }
    }
  }
  return <div className="strand-workspace area-workspace">
    <CommandBar active="Strand" base={NOTES_BASE} access={session.hasAccess} logout={logout}
      search={<div className="home-search" role="search">
        <input type="search" aria-label="Search this hierarchy" placeholder="Search here or paste a bead ID" value={query}
          onChange={e => setQuery(e.target.value)}
          onKeyDown={e => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) openExact() }}/>
      </div>}/>
    <header className="strand-header">
      <button className="area-link" onClick={() => go()}>Areas</button>
      {crumb.map(n => <span key={n.id} className="area-crumb">/ <button className="area-link" onClick={() => go(n.id)}
        {...dropProps(find(n.id))}>{n.title}</button></span>)}
      {scope && <button className="quiet" onClick={() => inspect(scope.id)}>Details</button>}
      <div className="area-create">
        <button disabled={busy || !data || !!held || !level.length} aria-describedby={held ? 'area-restriction' : undefined}
          className="primary" onClick={() => setCreating(!creating)}>{creating && !held ? 'Cancel' : scope ? '+ New' : '+ New area'}</button>
      </div>
    </header>
    {exact && <div className="strand-notice">
      <button className="area-link" onClick={openExact}>Open {exact.title} ↵</button>
      <span>{path(exact.parent || '').map(n => n.title).join(' / ')}</span>
    </div>}
    {held && <div className="strand-notice area-restriction">
      <span id="area-restriction">{holdMessage(held)}</span>
      {selected?.id !== held.id && <button className="quiet" onClick={() => inspect(held.id)}>View {held.level}</button>}
    </div>}
    {creating && !held && level.length > 0 && <form className="strand-trail" onSubmit={e => {
      e.preventDefault(); const values = new FormData(e.currentTarget)
      void write({action:'new', title:String(values.get('title')),level:String(values.get('level')),parent:scopeID,expected:scope?.versions?.relationships,status:String(values.get('status'))})
    }}>
      <select aria-label="Level" name="level">{level.map(l => <option key={l} value={l}>{title(l)}</option>)}</select>
      <input name="title" placeholder="Title" aria-label="Title" autoFocus required maxLength={500}/>
      <select name="status" aria-label="Scheduling state"><option value="ready">Ready</option><option value="triage">Triage</option><option value="backlog">Backlog</option></select>
      <button className="primary" disabled={busy}>{saving?.action === 'new' ? 'Creating…' : 'Create'}</button>
    </form>}
    <div className="strand-toolbar">
      <nav><button aria-pressed={!graph} onClick={() => go(scopeID,selected?.id,false)}>Board</button>
        <button aria-pressed={graph} onClick={() => go(scopeID,selected?.id,true)}>Graph</button></nav>
      <button className="quiet" aria-pressed={expanded} onClick={() => { setDirect(false); setExpanded(!expanded) }}>{expanded ? 'One level' : 'Expand all'}</button>
      {!scopeID && archived.length > 0 && <button className="quiet" aria-expanded={showArchive}
        aria-controls="archived-areas" onClick={() => setShowArchive(!showArchive)}>Archived areas · {archived.length}</button>}
      {scope?.level === 'project' && <button className="quiet" aria-pressed={direct} onClick={() => {setExpanded(false); setDirect(!direct)}}>No strand · {directCount}</button>}
      <select aria-label="Filter work" value={schedule} onChange={e => setSchedule(e.target.value)}>
        <option value="">All work</option>{['triage','backlog','ready','discarded'].map(k => <option key={k} value={k}>{title(k)}</option>)}
      </select>
      {graph && <button className="quiet" onClick={() => {setZoom(0);setFit(fit+1)}}>Fit</button>}
      {!selected && <button className="quiet" onClick={refresh} disabled={busy}>Reload</button>}
      <span role="status">{moving ? 'Moving to '+title(String(moving.status))+'…' : saving?.action === 'new' ?
        'Creating '+String(saving.level)+'…' : busy ? 'Saving…' : !data ? 'Loading…' : shownCount + (shownCount < list.length ? ' of '+list.length : '') + ' shown'}</span>
    </div>
    {!scopeID && archived.length > 0 && <section id="archived-areas" aria-label="Archived areas" hidden={!showArchive}>
      {archived.map(n => <div key={n.id}>
        <button className="area-link" onClick={() => go(n.id)}>{n.title}</button>
        <button className="quiet" aria-label={'Inspect ' + n.title} onClick={() => inspect(n.id)}>Inspect</button>
      </div>)}
    </section>}
    {error && !selected && <div role="alert" className="error-banner">{error}<button onClick={refresh}>Refresh</button></div>}
    <div className="strand-content">
      <div className="strand-viewport" key={scopeID} ref={viewport}>
        {graph ? <StrandGraph project={scopeID} zoom={zoom} onZoomChange={setZoom} fitRequest={fit} beads={scene.beads} scope={scopeID}
          drafts={drafts} tree={tree} selection={selected?.id || ''} onSelect={inspect} onDrill={id => go(id)}/> :
          <div className="board area-columns" data-done-collapsed={!discarded && !doneOpen}>{(discarded ? ['discarded'] : columns).map(col => {
            const isDone = col==='done'
            const items = isDone ? visibleDone : cards.filter(n => columnOf(n) === col)
            return <section className="column" key={col} data-column={col} {...dropProps(undefined,col)}>
              {isDone ? <DoneHeader count={done.length} open={doneOpen} toggle={()=>setDoneOpen(!doneOpen)}
                page={page} pages={pages} changePage={setDonePage}/> :
                <div className="column-header"><h2>{title(col)}</h2><span className="count">{items.length}</span></div>}
              <div className="card-list" id={isDone ? 'done-cards' : undefined}>{items.map(n => <article className="card" key={n.id} data-selected={n.id===selected?.id}
                data-bead={n.id} data-insert={dropTarget==='before:'+n.id ? 'before' : dropTarget==='after:'+n.id ? 'after' : undefined}
                aria-busy={moving?.bead===n.id} data-dragging={dragged===n.id}
                draggable={!busy && !discarded && !restriction(n.parent) && (n.level!=='area' || !!data?.column_moves)}
                onDragStart={e => { e.dataTransfer.effectAllowed='move'; e.dataTransfer.setData('application/x-amythest',n.id); setDragged(n.id) }}
                onDragEnd={finishDrag} {...dropProps(n)}>
                <button className="card-open" onClick={() => n.level === 'task' ? inspect(n.id) : go(n.id)}>
                  <span className="area-kind">{moving?.bead===n.id ? 'Saving…' : dropTarget === n.id ? 'Move into '+n.level : <>
                    {n.level}{n.level === 'area' && n.status === 'deferred' && ' · Archived'}{n.level === 'task' && n.schedule && ' · ' + n.schedule}{n.waiting && ' · Waiting for restart'}</>}</span>
                  <strong className="card-title">{n.title}</strong>
                  {n.level !== 'task' && n.remaining_tasks != null && <small className="area-remaining">{n.remaining_tasks} {n.remaining_tasks === 1 ? 'task' : 'tasks'} remaining</small>}
                  {n.review_only && <small>{n.column === 'review' ? 'Waiting for prerequisites to close' : 'Can submit for review'}</small>}
                  {n.requests?.at(-1)?.state === 'pending' && <span className="decision-tag">Needs a decision</span>}
                  {awaitingReceipt(n.requests?.at(-1)) && <span className="decision-tag">Awaiting delivery</span>}
                  {(deep || n.assignee) && <small>{[deep && find(n.parent)?.title,n.assignee].filter(Boolean).join(' · ')}</small>}
                  {!!n.labels?.length && <span className="labels">{n.labels.map(l => <span key={l} className="label">{l}</span>)}</span>}
                  {taskDue(n) && <time dateTime={taskDue(n)}>{taskDue(n)}</time>}
                </button>
                {n.level !== 'task' && <div className="area-counts"><span>{n.active} working</span>
                  <span data-held={n.blocked_count>0}>{n.blocked_count} blocked</span><button className="area-link" onClick={() => inspect(n.id)}>Inspect</button></div>}
              </article>)}</div>
            </section>
          })}</div>}
      </div>
      {selected && data && <AreaInspector key={selected.id+":"+saved} posted={posted} saving={saving?.action} error={error} n={selected} data={data} path={id => path(id).map(n => n.title).join(' / ')}
        peers={!graph && !discarded && data.column_order && cards.includes(selected) ? peers(selected) : []}
        restriction={restriction} inspect={inspect} movingTo={moving?.bead===selected.id ? String(moving.status) : undefined}
        close={() => go(scopeID)} open={id => go(find(id)?.parent,id)} busy={busy} refresh={refresh} write={write} user={session.user}/>}
    </div>
  </div>
}

type InspectorProps = {
  peers:Node[]
  posted:number; saving?:string
  error:string; refresh:()=>void; n: Node; data: View; busy: boolean; user: string; movingTo?:string
  write: (change: Change) => Promise<Deletion|undefined>; open: (id:string)=>void; close: ()=>void; path:(id:string)=>string
  restriction:(id?:string)=>Node|undefined; inspect:(id:string)=>void
}
function taskDue(n: Node) {
  return n.dueDate ?? n.card?.dueDate ?? ''
}

function BeadEditor({n,write,saving}:Pick<InspectorProps,'n'|'write'|'saving'>) {
  const [base,setBase] = useState(n)
  const [draft,setDraft] = useState({title:n.title, description:n.description || '', priority:n.priority, dueDate:taskDue(n)})
  const renamed = draft.title !== base.title
  const described = draft.description !== (base.description || '')
  const reprioritized = draft.priority !== base.priority
  const rescheduled = draft.dueDate !== taskDue(base)
  const modified = renamed || described || reprioritized || rescheduled
  const conflict = base.versions?.content !== n.versions?.content ||
    base.title !== n.title || base.description !== n.description || base.priority !== n.priority || taskDue(base) !== taskDue(n)
  function reconcile(keep:boolean) {
    setDraft({
      title:keep && renamed ? draft.title : n.title,
      description:keep && described ? draft.description : n.description || '',
      dueDate:keep && rescheduled ? draft.dueDate : taskDue(n),
      priority:keep && reprioritized ? draft.priority : n.priority,
    })
    setBase(n)
  }
  return <form onSubmit={e=>{
    e.preventDefault()
    if (!modified || conflict || !draft.title.trim()) return
    void write({action:'edit',bead:n.id,expected:base.versions?.content,
      title:renamed ? draft.title : undefined,
      description:described ? draft.description : undefined,
      dueDate:rescheduled ? draft.dueDate : undefined,
      priority:reprioritized ? draft.priority : undefined})
  }}>
    {conflict && <div className="area-restriction" role="alert">
      <strong>Another edit was saved. Your draft is below.</strong>
      <p>Latest title · {n.title} · P{n.priority}{n.level === 'task' && (taskDue(n) ? ' · Due ' + taskDue(n) : ' · No due date')}</p>
      <p className="area-latest">{n.description || 'No description'}</p>
      <button type="button" className="quiet" onClick={()=>reconcile(true)}>Keep my edits</button>
      <button type="button" className="quiet" onClick={()=>reconcile(false)}>Use latest</button>
    </div>}
    <input aria-label="Title" name="title" required value={draft.title} maxLength={500}
      onChange={e=>setDraft({...draft,title:e.target.value})}/>
    <textarea aria-label="Description" name="description" rows={7} value={draft.description}
      onChange={e=>setDraft({...draft,description:e.target.value})}/>
    {n.level === 'task' && <div className="area-due">
      <label htmlFor="bead-due">Due date</label>
      <input id="bead-due" name="dueDate" type="date" max="9999-12-31" value={draft.dueDate}
        onChange={e=>setDraft({...draft,dueDate:e.target.value})}/>
      {draft.dueDate && <button type="button" className="area-link" aria-label="Clear due date"
        onClick={()=>setDraft({...draft,dueDate:''})}>Clear</button>}
    </div>}
    <select aria-label="Priority" name="priority" value={draft.priority}
      onChange={e=>setDraft({...draft,priority:Number(e.target.value)})}>
      {[0,1,2,3].map(p=><option value={p} key={p}>P{p}</option>)}
    </select>
    <button className="primary" disabled={!modified || !draft.title.trim() || conflict}>
      {saving === 'edit' ? 'Saving…' : 'Save'}
    </button>
  </form>
}

function AreaInspector({n,data,busy,posted,saving,user,write,close,open,path,refresh,error,restriction,inspect,movingTo,peers}:InspectorProps) {
  const requests = n.requests || []
  const pending = requests.at(-1)?.state === 'pending'
  const [editing,setEditing] = useState(false)
  const [kind,setKind] = useState('blocks')
  const send = (action: string, fields: Record<string, string> = {}) => void write({action,bead:n.id,...fields})
  const status = (status: string) => send('status',{status})
  const text = (e: FormEvent<HTMLFormElement>) => { e.preventDefault(); return Object.fromEntries(new FormData(e.currentTarget)) as Record<string,string> }
  const parent = data.nodes.find(p => p.id === n.parent)
  const links = n.dependencies?.filter(d => d.type !== 'parent-child')
  const held = restriction(n.parent)
  const position = peers.indexOf(n)
  const available = held ? [] : data.nodes.filter(p => childLevels(p.level).includes(n.level) && !restriction(p.id))
  return <aside className="area-inspector">
    <header><span className="area-kind">{n.level} · {archivedArea(n) ? 'Archived' : n.column}</span><button className="area-link" disabled={busy} onClick={refresh}>Reload</button><button className="icon-button" aria-label="Close details" onClick={close}>×</button></header>
    <h2>{n.title}</h2><code>{n.id}</code>
    {!editing && taskDue(n) && <div className="area-due">Due <time dateTime={taskDue(n)}>{taskDue(n)}</time></div>}
    {held && <div className="area-restriction"><strong>Read-only</strong> · {holdMessage(held)}
      <button className="area-link" onClick={() => inspect(held.id)}>View {held.level} details</button></div>}
    {archivedArea(n) && <p className="area-restriction">
      Revive this area to return it to Browse and resume work. Individually deferred tasks stay deferred.
    </p>}
    {error && <div role="alert" className="manual-error">{error}</div>}
    {!held && peers.length>1 && <label className="area-column-picker area-position">Position in {title(n.column)}
      <select disabled={busy} value={position} onChange={e=>{
        const index = Number(e.target.value)
        send('reorder',{kind:index<position?'before':'after',target:peers[index].id})
      }}>
        {peers.map((p,i)=><option key={p.id} value={i}>{i+1} of {peers.length}</option>)}
      </select>
    </label>}
    {n.session && <p>{n.level === 'task' ? 'Claimed by ' : 'Coordinator · '}{n.session}</p>}
    {requests.length > 0 && <fieldset disabled={busy || !!held}>
      <Decision key={requests.at(-1)!.id} request={requests.at(-1)!} bead={n.id} write={write} user={user}/>
      {requests.length > 1 && <details><summary>Previous decisions · {requests.length - 1}</summary>
        {requests.slice(0,-1).reverse().map(item => <Decision key={item.id} request={item} bead={n.id} write={write} user={user}/>)}</details>}
    </fieldset>}
    {data.manual_actions && !held && !pending && n.status!=='discarded' &&
      <ManualActions key={data.revision} n={n} data={data} write={write} busy={busy}/>}
    {pending && <small>Resolve or withdraw the request before closing or deleting this bead.</small>}
    {pending && n.description && <Markdown text={n.description}/>}
    <fieldset disabled={busy || pending} hidden={pending}>
      {n.status === 'discarded' ? !held && <button className="quiet" onClick={() => status('restore')}>Restore</button> : <>
        {!held && <div className="area-actions">
          {data.column_moves && n.status!=='deferred' && <label className="area-column-picker">Column
            <select aria-label="Board column" value={movingTo || n.column} onChange={e=>send('column',{status:e.target.value})}>
              {columns.map(col=><option key={col} value={col} disabled={n.review_only && (col==='working' || col==='done')}>{title(col)}</option>)}
            </select>
            {movingTo && <span role="status">Saving…</span>}
          </label>}
          {n.claimable && <button className="primary" onClick={() => send(n.waiting?'restart':'claim',{session:user})}>{n.waiting ? 'Restart' : n.level === 'task' ? 'Claim' : 'Coordinate'}</button>}
          {n.status === 'in_progress' && <button className="quiet" onClick={() => send('release')}>Release</button>}
          {n.status === 'review' && !data.manual_actions && <button className="primary" onClick={() => status('close')}>Close as Done</button>}
          {['open','in_progress'].includes(n.status) && (n.column !== 'blocked' || n.review_only) && <button className="quiet" onClick={() => status('done')}>Send to Review</button>}
          {archivedArea(n) ? <button className="primary" onClick={() => status('ready')}>Revive area</button> :
            n.status !== 'in_progress' && n.status !== 'closed' && <select aria-label="Set status" value="" onChange={e => status(e.target.value)}>
            <option value="" disabled>Set status</option>
            {['triage','backlog','ready','blocked','discard'].map(s => <option key={s} value={s}>{title(s)}</option>)}
            {n.level === 'area' && n.status === 'open' && <option value="archive">Archive area</option>}
          </select>}
          <button className="quiet" onClick={() => setEditing(!editing)}>{editing ? 'Cancel' : 'Edit'}</button>
        </div>}
        {editing && !held ? <BeadEditor n={n} write={write} saving={saving}/> : n.description && <Markdown text={n.description}/>}
        {!held && n.level !== 'area' && <><h3>Move</h3>
          {parent?.level === 'strand' && <button className="quiet" onClick={() => send('move',{parent:parent.parent!})}>Remove from strand</button>}
          <form onSubmit={e => send('move',text(e))}><select name="parent" aria-label="Move to" required defaultValue="">
            <option disabled value="">{n.level === 'task' ? 'Assign to strand or project' : 'Choose parent'}</option>
            {available.filter(p => p.id!==n.parent).map(p => <option key={p.id} value={p.id}>{path(p.id)}</option>)}</select>
            <button className="quiet">Move</button></form></>}
        <h3>Links</h3>
        {links?.map(d => <div key={d.depends_on_id}>{d.type==='blocks' ? 'Requires ' : 'Related '}
          <button className="area-link" onClick={() => open(d.depends_on_id)}>{path(d.depends_on_id) || d.depends_on_id}</button>{data.nodes.find(p => p.id===d.depends_on_id)?.status==='discarded' && ' · Discarded'}
          {!held && <button className="area-link" onClick={() => send('unlink',{target:d.depends_on_id,kind:d.type})}>Remove</button>}</div>)}
        {n.backlinks?.map(id => <div key={id}>Linked from <button className="area-link" onClick={() => open(id)}>{path(id)}</button></div>)}
        {n.note_backlinks?.map(note => <div key={note}>Linked from <a href={NOTES_BASE+note.split('/').map(encodeURIComponent).join('/')}>{note}</a></div>)}
        {n.notes?.map(note => <div key={note}><a href={NOTES_BASE+note.split('/').map(encodeURIComponent).join('/')}>{note}</a>
          {!held && <button className="area-link" onClick={() => send('unlink',{target:note,kind:'note'})}>Unlink</button>}</div>)}
        {Object.entries(n.repositories || {}).map(([repo,mode]) => {
          const items = Object.entries(data.sources?.[repo]?.items || {}).filter(([,item])=>!item.deleted)
          const others = new Set([...(data.repositories[repo]||[]), ...(data.repository_beads?.[repo]||[])])
          others.delete(n.id)
          for (const [id,item] of items) if (item.destination) others.delete(data.aliases[id]||item.destination)
          return <section className="area-repository" key={repo}>
            <strong>{repo}</strong> · {mode}
            {n.origin === repo ? <p>Imported from <code>{n.original_id}</code>. The source retains its history.</p> :
              !held && <button className="area-link" onClick={() => send('unlink',{target:repo,kind:'repository'})}>Unlink</button>}
            <details><summary>Linked projects and beads</summary>
              {items.map(([id,item]) => <div key={id}>{item.destination ?
                <button className="area-link" onClick={()=>open(data.aliases[id] || item.destination!)}>{id} · {path(data.aliases[id]||item.destination)}</button> :
                <span>{item.title} · <code>{id}</code> · Edit in repository</span>}</div>)}
              {[...others].map(id => <div key={id}><button className="area-link" onClick={() => open(id)}>{path(id)}</button></div>)}
              {!items.length && !others.size && <small>No other links yet.</small>}
            </details>
          </section>
        })}
        {!held && <form onSubmit={e => {const fields=text(e); if (fields.target) send('link',fields)}}>
          <select aria-label="Link type" name="kind" value={kind} onChange={e => setKind(e.target.value)}>
            <option value="blocks">Requires</option><option value="related">Related</option><option value="note">Note</option>
            {n.level!=='area' && <>
              {data.sources && <option value="repository">Linked repository</option>}
              <option value="reference">Reference repository</option><option value="import">Import mapping</option>
            </>}
          </select>
          {['blocks','related'].includes(kind) ? <AreaLinkPicker key={kind+data.revision} n={n} data={data} requires={kind==='blocks'}/> :
            kind==='repository' ? <select required name="target" aria-label="Repository" defaultValue="">
              <option disabled value="">Choose repository</option>
              {Object.entries(data.sources || {}).filter(([id])=>!n.repositories?.[id]).map(([id,repo])=>
                <option key={id} value={id}>{id} · {repo.mode}</option>)}
            </select> : <input name="target" placeholder={kind==='note'?'Note slug':'Repository ID'} required/>}
          {['repository','reference','import'].includes(kind) && <small>Linking keeps one bead. Use amy strand select to transfer selected tasks from a checkout.</small>}
          {!['blocks','related'].includes(kind) && <button className="quiet">Link</button>}
        </form>}
        {n.card?.attachments?.map(a => <p key={a.id}><a href={API_BASE+'/boards/'+n.board+'/cards/'+n.card!.id+'/attachments/'+a.id}>{a.filename}</a></p>)}
        <div className="comments"><h3>Comments</h3>
          {!held && <form key={posted} onSubmit={e => void write({action:'comment',bead:n.id,expected:n.versions?.discussion,...text(e)})}><textarea placeholder="Add a comment" name="text" required/><button className="quiet">Post</button></form>}
          {[...n.card?.comments || [],...n.comments?.map(c=>({author:c.author,createdAt:c.at,body:c.text})) || []].reverse().map((c,i) =>
            <article key={i}><strong>{c.author}</strong><time>{new Date(c.createdAt).toLocaleString()}</time><Markdown text={c.body}/></article>)}
        </div>
      </>}
    </fieldset>
    {data.history_head && <RecentChanges key={data.history_head} id={n.id}/>}
  </aside>
}

type RecordedChange = {actor:string; action:string; at:string; fields:Record<string,string[]>}

function RecentChanges({id}:{id:string}) {
  const [open,setOpen]=useState(false)
  const [rows,setRows]=useState<RecordedChange[]>()
  const [error,setError]=useState(false)
  useEffect(()=>{
    if (!open || rows) return
    const controller=new AbortController()
    setError(false)
    api<RecordedChange[]>(url+'?history=1',{signal:controller.signal})
      .then(changes=>setRows(changes.filter(c=>Object.hasOwn(c.fields,id))))
      .catch(()=>{if (!controller.signal.aborted) setError(true)})
    return ()=>controller.abort()
  },[id,open,rows])
  return <details className="comments" onToggle={e=>setOpen(e.currentTarget.open)}>
    <summary>Recent changes</summary>
    {error ? <p role="alert">Could not load history. Close and reopen to retry.</p> :
      !rows ? <small>Loading…</small> : <>
        <small>Changes to this bead in the last 50 workspace updates</small>
        {!rows.length && <p>No recent changes to this bead.</p>}
        {rows.map(c=><article key={c.at}>
          <strong>{c.actor}</strong><time dateTime={c.at}>{new Date(c.at).toLocaleString()}</time>
          <p>{title(c.action)} · {c.fields[id].join(', ')}</p>
        </article>)}
      </>}
  </details>
}

function AreaLinkPicker({n,data,requires}: Pick<InspectorProps,'n'|'data'> & {requires:boolean}) {
  const index = useMemo(() => linkTargets(n,data.nodes,data.aliases,requires),[n,data,requires])
  const [scope,setScope] = useState<LinkScope>(index.initial)
  const [query,setQuery] = useState('')
  const [selected,setSelected] = useState<typeof index.rows[number]>()
  const [open,setOpen] = useState(false)
  const [active,setActive] = useState(0)
  const [limit,setLimit] = useState(20)
  const input = useRef<HTMLInputElement>(null)
  const results = useRef<HTMLDivElement>(null)
  const listID = useId()
  const matches = useMemo(() => searchTargets(index,scope,query),[index,scope,query])
  const visible = matches.slice(0,limit)
  const optionID = (i:number) => listID+'-'+i
  useEffect(() => {
    if (open) results.current?.scrollIntoView({block:'nearest'})
  },[open,scope])
  useEffect(() => {
    if (open) results.current?.querySelector('[aria-selected=true]')?.scrollIntoView({block:'nearest'})
  },[open,active,query])
  function search(text:string, nextScope=scope) {
    setSelected(undefined)
    setQuery(text)
    setScope(nextScope)
    setActive(0)
    setLimit(20)
    input.current?.focus()
    setOpen(true)
  }
  function choose(row:typeof index.rows[number]) {
    setSelected(row)
    setQuery(row.node.title)
    setActive(0)
    setOpen(false)
  }
  const detail = (row:typeof index.rows[number]) => [row.location, row.node.id].filter(Boolean).join(' · ')
  return <>
    <select aria-label="Search scope" value={scope} onChange={e => search(query,e.target.value as LinkScope)}>
      {index.initial==='project' && <option value="project">This project</option>}
      {index.initial!=='all' && <option value="area">This area</option>}
      <option value="all">All areas</option>
    </select>
    <div className="area-link-picker" onBlur={e => {if (!e.currentTarget.contains(e.relatedTarget)) setOpen(false)}}>
      <small id={listID+'-hint'}>{requires ? 'Choose the bead that must finish first.' : 'Related beads don’t block each other.'}</small>
      <div className="area-link-search">
        <input ref={input} type="search" role="combobox" aria-label="Search beads" placeholder="Search by title or ID"
          aria-expanded={open} aria-controls={open ? listID : undefined} aria-autocomplete="list" autoComplete="off"
          aria-describedby={listID+'-hint'} aria-activedescendant={open && visible[active] ? optionID(active) : undefined}
          value={query} onChange={e => search(e.target.value)} onFocus={() => {if (!selected) setOpen(true)}}
          onClick={() => setOpen(true)} onKeyDown={e => {
            if (e.nativeEvent.isComposing) return
            if (e.key==='Enter') {
              e.preventDefault()
              if (open && visible[active]) choose(visible[active])
            } else if (e.key==='Escape') {
              e.preventDefault()
              e.stopPropagation()
              setOpen(false)
            } else if (e.key==='ArrowDown' || e.key==='ArrowUp') {
              e.preventDefault()
              setOpen(true)
              const next = open ? active+(e.key==='ArrowDown' ? 1 : -1) : 0
              if (next>=0 && next<matches.length) {
                if (next>=limit) setLimit(limit+20)
                setActive(next)
              }
            }
          }}/>
        <input type="hidden" name="target" value={selected?.node.id || ''}/>
        <button type="submit" className="quiet" disabled={!selected}>Link</button>
      </div>
      {selected && !open && <small>{detail(selected)}</small>}
      {open && <div className="area-link-results" ref={results} onMouseDown={e => e.preventDefault()}>
        <div role="listbox" id={listID} aria-label="Matching beads">
          {visible.map((row,i) => <div key={row.node.id} id={optionID(i)} role="option" aria-selected={i===active}
            onClick={()=>choose(row)}>
            <span className="area-kind">{title(row.node.column)}</span>
            <strong>{row.node.title}</strong><small>{detail(row)}</small>
          </div>)}
        </div>
        {!matches.length && <div role="status">No matches {scope==='all' ? 'in any area' : 'in this '+scope}.
          {scope!=='all' && <button className="area-link" type="button" onClick={()=>search(query,'all')}>Search all areas</button>}
        </div>}
        {matches.length>limit && <button type="button" className="area-link" onClick={()=>setLimit(limit+20)}>
          Show more · {limit} of {matches.length}</button>}
      </div>}
    </div>
  </>
}

function ManualActions({n,data,busy,write}:Pick<InspectorProps,'n'|'data'|'busy'|'write'>) {
  const [plan,setPlan]=useState<Deletion>()
  const [includeChildren,setIncludeChildren]=useState(false)
  const closed=n.status==='closed'
  async function preview(cascade=false,parent?:string) {
    setIncludeChildren(cascade)
    const next=await write({action:'preview-delete',bead:n.id,cascade,parent})
    if (next?.revision===data.revision && next?.items[0]?.id===n.id) setPlan(next)
    else setPlan(undefined)
  }
  if (!plan) return <fieldset disabled={busy} className="area-actions">
    {n.manual_reason ? <small>{n.manual_reason}</small> :
      <button className="quiet" onClick={()=>void write({action:closed?'reopen':'close',bead:n.id})}>
        {closed?'Reopen bead':'Close bead'}</button>}
    {n.level!=='area' && <button className="area-link delete-link" onClick={()=>void preview()}>Delete bead…</button>}
  </fieldset>
  const count=plan.items.length+' bead'+(plan.items.length===1?'':'s')
  const rows=(items:Affected[])=><ul>{items.map(item=><li key={item.id}>{item.title}<code>{item.id}</code></li>)}</ul>
  return <fieldset disabled={busy} className="area-delete" aria-label="Deletion preview">
    <h3 aria-live="polite">{plan.reason ? 'Deletion blocked' : 'Delete '+count+'?'}</h3>
    {plan.reason && <div role="alert" className="delete-holds">
      {plan.reason.split('\n').map((reason,i)=><p key={i}>{reason}</p>)}
      <small>Nothing has been deleted. Reload after resolving these items and preview again.</small>
    </div>}
    {n.level!=='task' && <label><input type="checkbox" checked={includeChildren}
      onChange={e=>void preview(e.target.checked)}/>Cascade delete · include all descendants</label>}
    {rows(plan.items)}
    {!!plan.moves?.length && <>
      <strong>Keep {plan.moves.length} direct {plan.moves.length===1?'child':'children'}</strong>
      {n.level==='project' ? <select aria-label="Destination for children" value={plan.destination?.id || ''}
        onChange={e=>void preview(false,e.target.value)}>
        <option disabled value="">Move children to…</option>
        {data.nodes.filter(x=>x.parent===n.parent && x.id!==n.id && x.level==='project' && !['closed','discarded','deferred'].includes(x.status))
          .map(x=><option key={x.id} value={x.id}>{x.title} · {x.id}</option>)}
      </select> : <p>Move to {plan.destination?.title}</p>}
      {rows(plan.moves)}
    </>}
    {!!plan.links?.length && <><strong>Links that would be removed · {plan.links.length}</strong>
      <ul>{plan.links.map((link,i)=><li key={i}>{link}</li>)}</ul></>}
    {!plan.reason && <p>This cannot be undone. Outside beads and note text stay in place.</p>}
    <div className="area-actions">
      <button className="quiet" onClick={()=>setPlan(undefined)}>Cancel</button>
      <button className="primary" disabled={!!plan.reason || !plan.confirm || plan.cascade!==includeChildren} onClick={()=>void write({
        action:'delete',bead:n.id,cascade:plan.cascade,parent:plan.destination?.id,confirm:plan.confirm,
      })}>Delete {count}</button>
    </div>
  </fieldset>
}

function Decision({request:q,bead,write,user}: {request: RequestRecord; bead:string; write: InspectorProps['write']; user:string}) {
  const [choice, select] = useState(q.options.length===1 ? 1 : 0)
  const [note, setNote] = useState('')
  const pending = q.state === 'pending'
  const time = (value?:string) => value && new Date(value).toLocaleString()
  const reply = (kind:'approve'|'changes') => void write({action:'decide',request:q.id,bead,kind,
    choice:kind==='approve'?choice:0,text:note.trim()})
  return <section className="area-decision" aria-label="Decision">
    <small>{pending?'Waiting for you':'Requested by'} · {q.session}</small>
    <h3>{q.question}</h3>
    {q.report && /^[a-f0-9]{64}$/.test(q.report) && <a href={KANBAN_MOUNT+'/_report/'+q.report+'.html'}
      target="_blank" rel="noopener noreferrer">Open full report ↗</a>}
    {q.seen_by && <p>Acknowledged by {q.seen_by} · {time(q.seen_at)}</p>}
    {pending ? <>
      {!q.seen_by && <div className="area-actions">
        <button className="quiet" onClick={()=>void write({action:'ack',bead,request:q.id})}>Acknowledge</button>
        <small>Keeps the agent waiting</small></div>}
      {q.options.map((option,i)=><label key={i}>
        <input type="radio" name={'option-'+q.id} checked={choice===i+1} onChange={()=>select(i+1)}/>
        <span>{option}</span></label>)}
      <textarea value={note} maxLength={2000} rows={2} aria-label="Decision note"
        placeholder="Add a note or describe the changes needed" onChange={e=>setNote(e.target.value)}/>
      <div className="area-actions">
        <button className="primary" disabled={!choice} onClick={()=>reply('approve')}>{q.options.length===1?'Approve':'Approve choice'}</button>
        <button className="quiet" disabled={!note.trim()} onClick={()=>reply('changes')}>Request changes</button>
      </div>
      <small>Only your submitted response goes to this session. The task stays open.</small>
    </> : <div role="status">
      <strong>{q.state==='approved'?'Approved · '+q.options[q.choice!-1]:q.state==='changes'?'Changes requested':'Withdrawn'}</strong>
      {q.note && <p>{q.note}</p>}
      <p>{q.by} · {time(q.at)}</p>
      {q.state!=='withdrawn' && (q.received_at ? <p>Received · {time(q.received_at)}</p> : <>
        <p>Awaiting delivery</p>
        <small>The answer is saved. Moving to Done keeps it here. Deletion waits for {q.session} to collect it.</small>
        {q.author===user && [bead,q.id,q.session].every(s=>/^[a-zA-Z0-9_./:@-]+$/.test(s)) &&
          <details className="area-receipt">
            <summary>How to collect in Terminal</summary>
            <p>If you started this request yourself, run this once. If a program is waiting, let it collect the answer. This card updates automatically.</p>
            <code>amy strand wait -bead {bead} -session {q.session} -request {q.id}</code>
          </details>}
      </>)}
    </div>}
  </section>
}
