import { atLevel, childLevels } from '../../herdr/mods/strand/levels.js'
import { useEffect, useState, type FormEvent } from 'react'
import { CommandBar } from '../src/CommandBar'
import { api, API_BASE, boardNameFromPath, type Session } from './kanbanApi'
import { BOARD_MOUNT, cardIdFromHash, NOTES_BASE, KANBAN_MOUNT } from './mount'
import { Markdown } from './MarkdownView'
import { StrandGraph } from './StrandGraph'
import { ancestors, projectBeads, type Bead } from './strandViews'
import { workgraphScene } from './strandLayout'
import './AreaWorkspace.css'

type Level = 'area' | 'project' | 'strand' | 'task'
type RequestRecord = {
  id: string; session: string; question: string; options: string[]; report?: string
  state: 'pending'|'approved'|'changes'|'withdrawn'; choice?: number; note?: string
  seen_by?: string; seen_at?: string; by?: string; at?: string; received_at?: string
}
type Node = {
  requests?: RequestRecord[]
  id: string; title: string; level: Level; area: string; parent?: string; issue_type: string
  status: string; column: string; schedule?: string; active: number; blocked_count: number
  priority: number; description?: string; labels?: string[]; assignee?: string; claimable: boolean; waiting?: boolean
  session?: string; dependencies?: Bead['dependencies']; notes?: string[]; note_backlinks?: string[]; backlinks?: string[]
  repositories?: Record<string, string>; comments?: { author: string; at: string; text: string }[]
  board?: string; card?: { id: string; dueDate?: string; comments?: { author: string; body: string; createdAt: string }[]
    attachments?: { id: string; filename: string }[] }
}
type View = { sources?:Record<string,{items?:Record<string,{title:string;destination?:string}>}>; nodes: Node[]; revision: string; aliases: Record<string, string>; repositories: Record<string, string[]>; changed?: string }
type Change = { action: string; [key: string]: string | number | undefined }
const url = API_BASE + '/strand/areas'
const columns = ['open', 'working', 'blocked', 'review', 'done']

const title = (s: string) => s[0].toUpperCase() + s.slice(1)
const drafts = new Map()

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
    blocked: n.column === 'blocked', dependencies: n.dependencies?.filter(d => d.type !== 'parent-child'), provider: title(n.level), areaState: { column:n.column, active:n.active, blocked:n.blocked_count } }
}

export function AreaWorkspace({session, logout}: { session: Session; logout: () => void }) {
  const [data, setData] = useState<View>()
  const [saved, setSaved] = useState(0)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [expanded, setExpanded] = useState(false)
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
    setBusy(true); setError('')
    try {
      const r = await fetch(url, { method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': session.csrf },
        body: JSON.stringify({...change, revision: data.revision}) })
      if (!r.ok) throw new Error(await r.text() || 'Could not save the change.')
      const next = await r.json() as View
      setData(next)
      if (change.action === 'edit' || change.action === 'comment') setSaved(x=>x+1)
      setCreating(false)
      if (change.action === 'new' || change.action === 'move') go(String(change.parent || ''), next.changed)
      if (change.status === 'discard' || change.status === 'restore') go(scopeID)
    } catch(e) { setError(e instanceof Error ? e.message : 'Refresh and check the change.') }
    finally { setBusy(false) }
  }
  const tree = projectBeads(nodes.map(asGraph), drafts)
  const path = (id: string) => ancestors(tree.nodes, id)
  const crumb = path(scopeID)
  const discarded = schedule === 'discarded'
  const visible = (n: Node) => (n.status === 'discarded') === discarded && !path(n.id).slice(0,-1).some(p => p.status === 'discarded')
  const directCount = nodes.filter(n => n.parent === scopeID && n.level === 'task' && visible(n)).length
  const search = query.trim().toLowerCase()
  const deep = expanded || !!search || !!schedule
  const group = nodes.filter(n => visible(n) && n.id !== scopeID && (!scopeID || path(n.id).some(p => p.id === scopeID)))
  const shown = discarded ? group : atLevel(nodes,scopeID,deep,direct)
  const list = shown.filter(n => (!schedule || discarded || n.schedule === schedule)
    && (!search || [n.id, n.title, n.description, n.assignee, ...n.labels || []].join(' ').toLowerCase().includes(search)))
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
  function drop(event: React.DragEvent, parent: Node) {
    event.preventDefault()
    const bead = event.dataTransfer.getData('application/x-amythest')
    const child = find(bead)
    if (child && childLevels(parent.level).includes(child.level) && child.parent !== parent.id) void write({action:'move', bead, parent:parent.id})
  }
  return <div className="strand-workspace area-workspace">
    <CommandBar active="Strand" base={NOTES_BASE} access={session.hasAccess} logout={logout}
      search={<input type="search" aria-label="Search this hierarchy" placeholder="Search this hierarchy" value={query} onChange={e => setQuery(e.target.value)}/>}/>
    <header className="strand-header">
      <button className="area-link" onClick={() => go()}>Areas</button>
      {crumb.map(n => <span key={n.id} className="area-crumb">/ <button className="area-link" onClick={() => go(n.id)}
        onDragOver={e => e.preventDefault()} onDrop={e => drop(e,find(n.id)!)}>{n.title}</button></span>)}
      {scope && <button className="quiet" onClick={() => inspect(scope.id)}>Details</button>}
      <div className="area-create">
        <button disabled={busy || !data} className="primary" onClick={() => setCreating(!creating)}>{creating ? 'Cancel' : scope ? '+ New' : '+ New area'}</button>
      </div>
    </header>
    {creating && <form className="strand-trail" onSubmit={e => {
      e.preventDefault(); const values = new FormData(e.currentTarget)
      void write({action:'new', title:String(values.get('title')),level:String(values.get('level')),parent:scopeID,status:String(values.get('status'))})
    }}>
      <select aria-label="Level" name="level">{level.map(l => <option key={l} value={l}>{title(l)}</option>)}</select>
      <input name="title" placeholder="Title" aria-label="Title" autoFocus required maxLength={500}/>
      <select name="status" aria-label="Scheduling state"><option value="ready">Ready</option><option value="triage">Triage</option><option value="backlog">Backlog</option></select>
      <button className="primary" disabled={busy}>Create</button>
    </form>}
    <div className="strand-toolbar">
      <nav><button aria-pressed={!graph} onClick={() => go(scopeID,selected?.id,false)}>Board</button>
        <button aria-pressed={graph} onClick={() => go(scopeID,selected?.id,true)}>Graph</button></nav>
      <button className="quiet" aria-pressed={expanded} onClick={() => { setDirect(false); setExpanded(!expanded) }}>{expanded ? 'One level' : 'Expand all'}</button>
      {scope?.level === 'project' && <button className="quiet" aria-pressed={direct} onClick={() => {setExpanded(false); setDirect(!direct)}}>No strand · {directCount}</button>}
      <select aria-label="Filter work" value={schedule} onChange={e => setSchedule(e.target.value)}>
        <option value="">All work</option>{['triage','backlog','ready','discarded'].map(k => <option key={k} value={k}>{title(k)}</option>)}
      </select>
      {graph && <button className="quiet" onClick={() => {setZoom(0);setFit(fit+1)}}>Fit</button>}
      {!selected && <button className="quiet" onClick={refresh} disabled={busy}>Reload</button>}
      <span role="status">{busy ? 'Saving…' : !data ? 'Loading…' : list.length + ' shown'}</span>
    </div>
    {error && <div role="alert" className="error-banner">{error}<button onClick={refresh}>Refresh</button></div>}
    <div className="strand-content">
      <div className="strand-viewport" key={scopeID}>
        {graph ? <StrandGraph project={scopeID} zoom={zoom} onZoomChange={setZoom} fitRequest={fit} beads={scene.beads} scope={scopeID}
          drafts={drafts} tree={tree} selection={selected?.id || ''} onSelect={inspect} onDrill={id => go(id)}/> :
          <div className="board area-columns">{(discarded ? ['discarded'] : columns).map(col => {
            const items = list.filter(n => n.column === col)
            return <section className="column" key={col} data-column={col}>
              <div className="column-header"><h2>{title(col)}</h2><span className="count">{items.length}</span></div>
              <div className="card-list">{items.map(n => <article className="card" key={n.id} data-selected={n.id===selected?.id}
                draggable={!busy && n.level !== 'area'} onDragStart={e => e.dataTransfer.setData('application/x-amythest',n.id)}
                onDragOver={e => e.preventDefault()} onDrop={e => drop(e,n)}>
                <button className="card-open" onClick={() => n.level === 'task' ? inspect(n.id) : go(n.id)}>
                  <span className="area-kind">{n.level} {n.level === 'task' && n.schedule && ' · ' + n.schedule}{n.waiting && ' · Waiting for restart'}</span>
                  <strong className="card-title">{n.title}</strong>
                  {n.requests?.at(-1)?.state === 'pending' && <span className="decision-tag">Needs a decision</span>}
                  {(deep || n.assignee) && <small>{[deep && find(n.parent)?.title,n.assignee].filter(Boolean).join(' · ')}</small>}
                  {!!n.labels?.length && <span className="labels">{n.labels.map(l => <span key={l} className="label">{l}</span>)}</span>}
                  {n.card?.dueDate && <time>{n.card.dueDate}</time>}
                </button>
                {n.level !== 'task' && <div className="area-counts"><span>{n.active} working</span>
                  <span data-held={n.blocked_count>0}>{n.blocked_count} blocked</span><button className="area-link" onClick={() => inspect(n.id)}>Inspect</button></div>}
              </article>)}</div>
            </section>
          })}</div>}
      </div>
      {selected && data && <AreaInspector key={selected.id+saved} n={selected} data={data} path={id => path(id).map(n => n.title).join(' / ')}
        close={() => go(scopeID)} open={id => go(find(id)?.parent,id)} busy={busy} refresh={refresh} write={write} user={session.user}/>}
    </div>
  </div>
}

type InspectorProps = {refresh:()=>void; n: Node; data: View; busy: boolean; user: string; write: (change: Change) => Promise<void>; open: (id:string)=>void; close: ()=>void; path:(id:string)=>string}
function AreaInspector({n,data,busy,user,write,close,open,path,refresh}:InspectorProps) {
  const requests = n.requests || []
  const pending = requests.at(-1)?.state === 'pending'
  const [editing,setEditing] = useState(false)
  const [kind,setKind] = useState('blocks')
  const send = (action: string, fields: Record<string, string> = {}) => void write({action,bead:n.id,...fields})
  const status = (status: string) => send('status',{status})
  const text = (e: FormEvent<HTMLFormElement>) => { e.preventDefault(); return Object.fromEntries(new FormData(e.currentTarget)) as Record<string,string> }
  const parent = data.nodes.find(p => p.id === n.parent)
  const links = n.dependencies?.filter(d => d.type !== 'parent-child')
  const available = data.nodes.filter(p => childLevels(p.level).includes(n.level) && p.status !== 'discarded' && p.status !== 'closed')
  return <aside className="area-inspector">
    <header><span className="area-kind">{n.level} · {n.column}</span><button className="area-link" disabled={busy} onClick={refresh}>Reload</button><button className="icon-button" aria-label="Close details" onClick={close}>×</button></header>
    <h2>{n.title}</h2><code>{n.id}</code>
    {n.session && <p>{n.level === 'task' ? 'Claimed by ' : 'Coordinator · '}{n.session}</p>}
    {requests.length > 0 && <fieldset disabled={busy}>
      <Decision key={requests.at(-1)!.id} request={requests.at(-1)!} bead={n.id} write={write}/>
      {requests.length > 1 && <details><summary>Previous decisions · {requests.length - 1}</summary>
        {requests.slice(0,-1).reverse().map(item => <Decision key={item.id} request={item} bead={n.id} write={write}/>)}</details>}
    </fieldset>}
    {pending && n.description && <Markdown text={n.description}/>}
    <fieldset disabled={busy || pending} hidden={pending}>
      {n.status === 'discarded' ? <button className="quiet" onClick={() => status('restore')}>Restore</button> : <>
        <div className="area-actions">
          {n.claimable && <button className="primary" onClick={() => send(n.waiting?'restart':'claim',{session:user})}>{n.waiting ? 'Restart' : n.level === 'task' ? 'Claim' : 'Coordinate'}</button>}
          {n.status === 'in_progress' && <button className="quiet" onClick={() => send('release')}>Release</button>}
          {n.status === 'review' ? <button className="primary" onClick={() => status('close')}>Close as Done</button> :
           ['open','in_progress'].includes(n.status) && n.column !== 'blocked' && <button className="quiet" onClick={() => status('done')}>Send to Review</button>}
          {n.status !== 'in_progress' && <select aria-label="Set status" value="" onChange={e => status(e.target.value)}>
            <option value="" disabled>Set status</option>
            {['triage','backlog','ready','blocked','discard'].map(s => <option key={s} value={s}>{title(s)}</option>)}
          </select>}
          <button className="quiet" onClick={() => setEditing(!editing)}>{editing ? 'Cancel' : 'Edit'}</button>
        </div>
        {editing ? <form onSubmit={e => {const values=text(e);void write({action:'edit',bead:n.id,...values,priority:Number(values.priority)})}}>
          <input aria-label="Title" name="title" required defaultValue={n.title}/>
          <textarea aria-label="Description" name="description" defaultValue={n.description} rows={7}/>
          <select aria-label="Priority" name="priority" defaultValue={n.priority}>{[0,1,2,3].map(p=><option value={p} key={p}>P{p}</option>)}</select>
          <button className="primary">Save</button></form> : n.description && <Markdown text={n.description}/>}
        {n.level !== 'area' && <><h3>Move</h3>
          {parent?.level === 'strand' && <button className="quiet" onClick={() => send('move',{parent:parent.parent!})}>Remove from strand</button>}
          <form onSubmit={e => send('move',text(e))}><select name="parent" aria-label="Move to" required defaultValue="">
            <option disabled value="">{n.level === 'task' ? 'Assign to strand or project' : 'Choose parent'}</option>
            {available.filter(p => p.id!==n.parent).map(p => <option key={p.id} value={p.id}>{path(p.id)}</option>)}</select>
            <button className="quiet">Move</button></form></>}
        <h3>Links</h3>
        {links?.map(d => <div key={d.depends_on_id}>{d.type==='blocks' ? 'Requires ' : 'Related '}
          <button className="area-link" onClick={() => open(d.depends_on_id)}>{path(d.depends_on_id) || d.depends_on_id}</button>{data.nodes.find(p => p.id===d.depends_on_id)?.status==='discarded' && ' · Discarded'}
          <button className="area-link" onClick={() => send('unlink',{target:d.depends_on_id,kind:d.type})}>Remove</button></div>)}
        {n.backlinks?.map(id => <div key={id}>Linked from <button className="area-link" onClick={() => open(id)}>{path(id)}</button></div>)}
        {n.note_backlinks?.map(note => <div key={note}>Linked from <a href={NOTES_BASE+note.split('/').map(encodeURIComponent).join('/')}>{note}</a></div>)}
        {n.notes?.map(note => <div key={note}><a href={NOTES_BASE+note.split('/').map(encodeURIComponent).join('/')}>{note}</a>
          <button className="area-link" onClick={() => send('unlink',{target:note,kind:'note'})}>Unlink</button></div>)}
        {Object.entries(n.repositories || {}).map(([repo,mode]) => <div key={repo}>{repo} · {mode}
          <button className="area-link" onClick={() => send('unlink',{target:repo,kind:'repository'})}>Unlink</button>
          {Object.entries(data.sources?.[repo]?.items || {}).map(([id,item]) => <div key={id}>{item.destination ?
           <button className="area-link" onClick={()=>open(data.aliases[id] || item.destination!)}>{id} · {path(data.aliases[id]||item.destination)}</button> :
           <span>{item.title} · <code>{id}</code> · Edit in repository</span>}</div>)}
          {data.repositories[repo]?.filter(id => id!==n.id).map(id => <button className="area-link" key={id} onClick={() => open(id)}>{path(id)}</button>)}</div>)}
        <form onSubmit={e => send('link',text(e))}>
          <select aria-label="Link type" name="kind" value={kind} onChange={e => setKind(e.target.value)}>
            <option value="blocks">Requires</option><option value="related">Related</option><option value="note">Note</option>
            {n.level==='project' && <><option value="reference">Reference repository</option><option value="import">Import mapping</option></>}
          </select>
          {['blocks','related'].includes(kind) ? <select name="target" aria-label="Target bead" defaultValue="" required>
            <option disabled value="">Choose bead</option>
            {data.nodes.filter(p => p.id!==n.id).map(p => <option key={p.id} value={p.id}>{path(p.id)}</option>)}</select> :
            <input name="target" placeholder={kind==='note'?'Note slug':'Repository ID'} required/>}
          <button className="quiet">Link</button>
        </form>
        {n.card?.attachments?.map(a => <p key={a.id}><a href={API_BASE+'/boards/'+n.board+'/cards/'+n.card!.id+'/attachments/'+a.id}>{a.filename}</a></p>)}
        <div className="comments"><h3>Comments</h3>
          <form onSubmit={e => send('comment',text(e))}><textarea placeholder="Add a comment" name="text" required/><button className="quiet">Post</button></form>
          {[...n.card?.comments || [],...n.comments?.map(c=>({author:c.author,createdAt:c.at,body:c.text})) || []].reverse().map((c,i) =>
            <article key={i}><strong>{c.author}</strong><time>{new Date(c.createdAt).toLocaleString()}</time><Markdown text={c.body}/></article>)}
        </div>
      </>}
    </fieldset>
  </aside>
}

function Decision({request:q,bead,write}: {request: RequestRecord; bead:string; write: InspectorProps['write']}) {
  const [choice, select] = useState(0)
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
        <button className="primary" disabled={!choice} onClick={()=>reply('approve')}>Approve choice</button>
        <button className="quiet" disabled={!note.trim()} onClick={()=>reply('changes')}>Request changes</button>
      </div>
      <small>Only your submitted response goes to this session. The task stays open.</small>
    </> : <div role="status">
      <strong>{q.state==='approved'?'Approved · '+q.options[q.choice!-1]:q.state==='changes'?'Changes requested':'Withdrawn'}</strong>
      {q.note && <p>{q.note}</p>}
      <p>{q.by} · {time(q.at)}</p>
      {q.state!=='withdrawn' && <p>{q.received_at?'Received · '+time(q.received_at):'Awaiting delivery'}</p>}
    </div>}
  </section>
}
