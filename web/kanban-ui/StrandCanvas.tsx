import { useEffect, useLayoutEffect, useRef, useState, type FormEvent } from 'react'
import { Drawing } from './CardCanvas'
import { listCanvases, type CanvasMeta } from './CardCanvasData.ts'
import { NOTES_BASE } from './mount.ts'
import {
  CanvasDenied, canvasEvidence, canvasInput, canvasMentions, linkCandidate, readBoardDrawings, readStrandCanvas, saveStrandCanvas,
  type CanvasAction, type CanvasRef, type CanvasView,
} from './StrandCanvasData.ts'
import './StrandCanvas.css'

type Props = {
  library?: boolean
  card?: { board: string; id: string }
  source?: { project: string; projectId?: string; revision: number }
  bead: string; title: string; text: string; csrf?: string; dirty: boolean
}
type Form = { mode?: 'create' | 'link'; title?: string; link?: string }

// The inspector remounts on selection. Keep only unsaved form input in
// this tab, never results, permissions, revisions or a link confirmation.
const drafts = new Map<string, Form>()
let draftSession: string | undefined

function Copy({ value, label }: { value: string; label: string }) {
  const [state, setState] = useState<'copied' | 'manual'>()
  return <>
    <button className="quiet" type="button" title={value} onClick={async () => {
      try {
        await navigator.clipboard.writeText(value)
        setState('copied')
      } catch { setState('manual') }
    }}>{state === 'copied' ? 'Copied' : label}</button>
    {state === 'manual' && <input readOnly aria-label={label} value={value} onFocus={e => e.target.select()} />}
  </>
}

function Mentions({ ids }: { ids: string[] }) {
  if (!ids.length) return null
  return <div className="strand-canvas-mentions">
    <strong>Links in bead text</strong>
    {ids.map(id => <a key={id} href={NOTES_BASE + 'canvas/' + id} target="_blank" rel="noopener noreferrer">
      Open {id} ↗</a>)}
  </div>
}

export function StrandCanvas({ library, source, card, bead, title, text, csrf, dirty }: Props) {
  if (!source) return <p role="status">Refresh the project or resolve the draft conflict to check canvases.</p>
  const ids = canvasMentions(text, location.href)
  if (!source.projectId && card) return <BoardDrawings key={JSON.stringify([source.project, bead, card.board, card.id])}
    project={source.project} bead={bead} board={card.board} card={card.id} epoch={source.revision} ids={ids} />
  if (!source.projectId) return <>
    <p>This published snapshot has no live Canvas connection. {ids.length ? 'Drawing links from the bead are below.' : 'There are no drawing links in the bead text.'}</p>
    <a href={NOTES_BASE + 'canvas/'} target="_blank" rel="noopener noreferrer">Open Canvas library ↗</a>
    <Mentions ids={ids} />
  </>
  const ref = { project: source.project, project_id: source.projectId, bead }
  return <VerifiedCanvas library={library} key={JSON.stringify(ref)} subject={ref} epoch={source.revision}
    title={title} ids={ids} csrf={csrf} dirty={dirty} />
}

function BoardDrawings({ project, bead, board, card, epoch, ids }: {
  project: string; bead: string; board: string; card: string; epoch: number; ids: string[]
}) {
  const [items, setItems] = useState<CanvasMeta[]>()
  const [refresh, setRefresh] = useState(0)
  const [error, setError] = useState('')
  useLayoutEffect(() => {
    const controller = new AbortController()
    setItems(undefined)
    setError('')
    readBoardDrawings(project, bead, board, card, controller.signal).then(rows => {
      if (!controller.signal.aborted) setItems(rows)
    }, () => {
      if (!controller.signal.aborted) setError('Could not verify the card and its drawings. Refresh the board to check for moves.')
    })
    const reload = () => setRefresh(n => n + 1)
    window.addEventListener('focus', reload)
    return () => { controller.abort(); window.removeEventListener('focus', reload) }
  }, [project, bead, board, card, epoch, refresh])
  return <section className="card-canvas strand-canvas" aria-label="Canvases on this card">
    <div className="canvas-tools">
      <button className="quiet" type="button" onClick={() => setRefresh(n => n + 1)}>Refresh</button>
    </div>
    {error ? <p role="alert">{error}</p> : !items ? <p role="status">Loading canvases…</p> : <>
      {!items.length && <p>No drawings filed on this card. Open the card to create or link one.</p>}
      <div className="canvas-drawings">{items.map(item =>
        <article className="strand-canvas-item" key={item.id}>
          <Drawing item={item} key={item.rev + ':' + refresh} showRevision />
          <div className="strand-canvas-actions">
            <code>{item.id}</code>
            <Copy value={'amy canvas pane ' + item.id} label="Copy Herdr command" />
          </div>
        </article>)}</div>
      <Mentions ids={ids.filter(id => !items.some(item => item.id === id))} />
    </>}
  </section>
}

type VerifiedProps = Pick<Props, 'library' | 'title' | 'csrf' | 'dirty'> & { subject: CanvasRef; epoch: number; ids: string[] }

// Fetch the private library only on an explicit user request. A selection
// still goes through the scoped candidate check and revision-checked link.
function FindDrawing({ items, choose, library }: { library?: boolean; items: CanvasMeta[]; choose: (id: string) => void }) {
  const [list, setList] = useState<CanvasMeta[]>()
  const [query, setQuery] = useState('')
  const [error, setError] = useState(false)
  useEffect(() => {
    const controller = new AbortController()
    listCanvases(NOTES_BASE, controller.signal).then(rows => {
      if (!controller.signal.aborted) setList(rows.filter(m => (!m.board || library) && !m.card))
    }, () => { if (!controller.signal.aborted) setError(true) })
    return () => controller.abort()
  }, [library])
  const matches = list?.filter(m => !items.some(i => i.id === m.id) &&
    (m.title + ' ' + m.id + ' ' + (m.board || '')).toLowerCase().includes(query.trim().toLowerCase()))
  return <div className="canvas-find">
    <input type="search" aria-label="Find a drawing" onKeyDown={e => { if (e.key === 'Enter') e.preventDefault() }} placeholder="Find a drawing…" value={query}
      onChange={e => setQuery(e.target.value)} />
    {!matches ? <small>{error ? 'Could not load drawings. Paste an editor link below.' : 'Loading drawings…'}</small>
      : !matches.length ? <small>No available drawings found.</small>
      : <div>{matches.map(m => <button type="button" key={m.id} className="quiet" onClick={() => choose(m.id)}>
          {m.drawing || m.stale
            ? <img alt="" loading="lazy" src={NOTES_BASE + 'api/canvas/' + m.id + '/drawing.png?rev=' + m.rev} />
            : <small className="canvas-find-blank">Blank</small>}
          <span>{m.title}</span>
          <small>{m.board && m.board + ' · '}{new Date(m.updated).toLocaleDateString()} · r{m.rev}</small>
        </button>)}</div>}
  </div>
}

function VerifiedCanvas({ library, subject, epoch, title, ids, csrf, dirty }: VerifiedProps) {
  const { project, project_id, bead } = subject
  const key = JSON.stringify([project_id, bead])
  const [form, setForm] = useState<Form>(() => csrf && csrf === draftSession ? drafts.get(key) || {} : {})
  const [candidate, setCandidate] = useState<CanvasMeta>()
  const [view, setView] = useState<CanvasView>()
  const [refresh, setRefresh] = useState(0)
  const [error, setError] = useState('')
  const [failedWrite, setFailedWrite] = useState(false)
  const [busy, setBusy] = useState(false)
  const pending = useRef(false)
  const checking = useRef<AbortController | null>(null)
  const canEdit = !!(view?.canEdit && csrf)
  const disabled = busy || !view
  const name = form.title ?? title
  const input = canvasInput(form.link || '', location.href)
  const reload = () => { setFailedWrite(false); setError(''); setView(undefined); setCandidate(undefined); setRefresh(n => n + 1) }

  function update(next: Form) {
    checking.current?.abort()
    setCandidate(undefined)
    setForm(next)
    if (!csrf || draftSession !== csrf) return
    if (next.title !== undefined || next.link) drafts.set(key, next)
    else drafts.delete(key)
  }

  useEffect(() => {
    if (csrf && draftSession !== csrf) {
      drafts.clear()
      draftSession = csrf
    }
    return () => checking.current?.abort()
  }, [csrf])

  useLayoutEffect(() => {
    if (busy || failedWrite) return
    const controller = new AbortController()
    setView(undefined)
    setCandidate(undefined)
    setError('')
    readStrandCanvas({ project, project_id, bead }, controller.signal).then(next => {
      if (!controller.signal.aborted) setView(next)
    }, () => {
      if (!controller.signal.aborted) setError('Could not verify Canvas access or the current project. Refresh to try again.')
    })
    window.addEventListener('focus', reload)
    return () => {
      controller.abort()
      checking.current?.abort()
      window.removeEventListener('focus', reload)
    }
  }, [project, project_id, bead, epoch, refresh, busy, failedWrite])

  async function save(action: CanvasAction) {
    if (!view || !canEdit || !csrf || dirty || pending.current) return
    pending.current = true
    setBusy(true)
    setError('')
    try {
      await saveStrandCanvas(view, csrf, action)
      // A request can finish after switching away and opening a newer draft.
      if (!drafts.has(key) || drafts.get(key) === form) {
        if (action.action === 'create') update({ link: form.link })
        if (action.action === 'link' && candidate?.id === action.id) update({ title: form.title })
      }
    } catch (e) {
      setView(undefined)
      setFailedWrite(true)
      setError(e instanceof Error ? e.message : 'Could not verify the change. Refresh to check.')
    } finally {
      pending.current = false
      setBusy(false)
    }
  }

  async function submit(event: FormEvent) {
    event.preventDefault()
    if (!canEdit || disabled) return
    if (form.mode === 'create') return save({ action: 'create', title: name.trim() })
    if (!input) return
    if (candidate?.id === input) return save({ action: 'link', id: input, rev: candidate.rev })
    await check(input)
  }

  async function check(input: string) {
    checking.current?.abort()
    const controller = checking.current = new AbortController()
    setError('')
    try {
      const item = await linkCandidate(subject, input, controller.signal)
      if (!controller.signal.aborted) setCandidate(item)
    } catch (e) {
      if (controller.signal.aborted) return
      if (e instanceof CanvasDenied) setView(undefined)
      setError(e instanceof Error ? e.message : 'Could not check this drawing.')
    }
  }

  return <section className="card-canvas strand-canvas" aria-label="Canvases on this bead" aria-busy={busy}>
    <div className="canvas-tools">
      {canEdit && <>
        <button className="primary" type="button" disabled={disabled} aria-expanded={form.mode === 'create'}
          onClick={() => update({ ...form, mode: form.mode === 'create' ? undefined : 'create' })}>New canvas</button>
        <button className="quiet" type="button" disabled={disabled} aria-expanded={form.mode === 'link'}
          onClick={() => update({ ...form, mode: form.mode === 'link' ? undefined : 'link' })}>Link existing</button>
      </>}
      <button className="quiet" type="button" disabled={busy} onClick={reload}>Refresh</button>
    </div>
    {canEdit && dirty && <p role="status">Save or discard project drafts before changing attachments. You can still open a drawing.</p>}
    {canEdit && form.mode && <form className="canvas-form" onSubmit={submit}>
      {form.mode === 'create'
        ? <label>Canvas title<input type="text" required maxLength={200} disabled={disabled} value={name}
            onChange={e => update({ ...form, title: e.target.value })} /></label>
        : <>{view && !candidate && !disabled && <FindDrawing library={library} items={view.items} choose={id => {
            update({ ...form, link: id })
            void check(id)
          }} />}
          <label>Canvas ID or editor link<input type="text" required autoComplete="off" maxLength={512} disabled={disabled}
            value={form.link || ''} onChange={e => update({ ...form, link: e.target.value })} /></label></>}
      {candidate && <Drawing item={candidate} showRevision />}
      <button type="submit" className="primary" disabled={disabled || dirty || (form.mode === 'create' ? !name.trim() : !input)}>
        {form.mode === 'create' ? 'Create' : candidate ? 'Link canvas' : 'Check drawing'}
      </button>
    </form>}
    {error && <p className="form-error" role="alert">{error}</p>}
    {!view && !error && <p role="status">Loading canvases…</p>}
    {view && <>
      {!view.items.length && <p>{view.pins.length ? 'Live drawings unavailable. Saved evidence is below.' : 'No canvases attached yet.'}</p>}
      <div className="canvas-drawings">
        {view.items.map(item => {
          const pin = view.pins.find(p => p.id === item.id && p.selected)
          const current = pin?.rev === item.rev
          return <article className="strand-canvas-item" key={item.id}>
            <Drawing item={item} key={item.rev + ':' + refresh} showRevision />
            <div className="strand-canvas-actions">
              <code>{item.id}</code>
              <Copy value={'amy canvas pane ' + item.id} label="Copy Herdr command" />
            </div>
            {!item.attached && <div className="strand-canvas-actions">
              <small>From the linked card</small>
              {canEdit && <button className="quiet" type="button" disabled={disabled || dirty}
                onClick={() => save({ action: 'link', id: item.id, rev: item.rev })}>Attach to bead</button>}
            </div>}
            {pin && !current && <small>Handoff r{pin.rev} differs from the live revision.</small>}
            {canEdit && item.rev > 0 && !current && <button className="quiet" type="button" disabled={disabled || dirty}
              onClick={() => save({ action: 'share', id: item.id, rev: item.rev })}>Share r{item.rev} as evidence</button>}
          </article>
        })}
      </div>
      {view.pins.length > 0 && <section className="strand-canvas-pins" aria-label="Handoff evidence">
        <strong>Handoff evidence</strong>
        {view.pins.slice().reverse().map(pin => {
          const href = canvasEvidence(subject, pin)
          return <div key={href}>
            <small>{pin.id} · {pin.selected ? 'Selected' : 'Earlier revision'}</small>
            <div className="strand-canvas-actions">
              <a href={href} download>Download r{pin.rev}</a>
              <Copy value={new URL(href, location.href).href} label="Copy link" />
            </div>
            <code>{pin.oid}</code>
          </div>
        })}
      </section>}
      {canEdit && <p>Attaching or sharing updates the reviewed result. Sharing includes only the saved scene.</p>}
      <Mentions ids={ids.filter(id => !view.items.some(item => item.id === id))} />
    </>}
  </section>
}
