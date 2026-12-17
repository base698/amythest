import { useEffect, useRef, useState, type FormEvent } from 'react'
import type { Card } from './BoardView'
import { NOTES_BASE } from './mount.ts'
import { cardCanvases, listCanvases, saveCardCanvas, type CanvasMeta } from './CardCanvasData.ts'
import './CardCanvas.css'

type Props = {
  board: string
  workspace?: string
  card: Card
  mentionsOnly?: boolean
  readOnly?: boolean
  busy?: boolean
  onDirtyChange: (dirty: boolean) => void
  onSaving: (saving: boolean) => void
}

export function Drawing({ item, showRevision }: { item: CanvasMeta; showRevision?: boolean }) {
  const [failed, setFailed] = useState(false)
  const pending = item.inbox > item.applied
  return (
    <a className="canvas-sheet" href={`${NOTES_BASE}canvas/${item.id}`} target="_blank" rel="noopener noreferrer">
      <span className="canvas-preview">
        {(item.drawing || item.stale) && !failed
          ? <img src={`${NOTES_BASE}api/canvas/${item.id}/drawing.png?rev=${item.rev}`} loading="lazy" onError={() => setFailed(true)} alt="" />
          : failed ? 'Preview unavailable' : pending ? 'Open to place incoming work' : 'Blank canvas'}
      </span>
      <span className="canvas-caption">
        <strong>{item.title}</strong>
        <small>{showRevision && `Live r${item.rev} · `}{pending ? 'New input from an agent' : new Date(item.updated).toLocaleString()}</small>
      </span>
      <span className="canvas-open">Open <span aria-hidden="true">↗</span></span>
    </a>
  )
}

export function CardCanvas({ board, workspace, card, readOnly, mentionsOnly, busy, onDirtyChange, onSaving }: Props) {
  const [items, setItems] = useState<CanvasMeta[] | null>(null)
  const [mode, setMode] = useState<'create' | 'link' | null>(null)
  const [selection, setSelection] = useState('')
  const [titleDraft, setTitle] = useState<string>()
  const title = titleDraft ?? card.title
  const [error, setError] = useState('')
  const [saving, setSaving] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const pending = useRef(false)
  const at = { board, card: card.id, workspace: workspace?.trim() || undefined }
  const { linked, available } = cardCanvases(items || [], at,
    [card.description, ...(card.comments || []).map(c => c.body)].join('\n'), location.href, NOTES_BASE, card.audit, mentionsOnly)
  const selected = available.find(m => m.id === selection)
  const disabled = busy || saving

  useEffect(() => {
    onDirtyChange(title !== card.title || !!selection)
  }, [title, card.title, selection, onDirtyChange])

  useEffect(() => {
    if (saving) return
    const controller = new AbortController()
    listCanvases(NOTES_BASE, controller.signal).then(
      rows => { if (!controller.signal.aborted) setItems(rows) },
      e => { if (!controller.signal.aborted) setError(e.message) },
    )
    // Returning from the full editor should show the newly saved drawing.
    const reload = () => { setError(''); setRefresh(n => n + 1) }
    window.addEventListener('focus', reload)
    return () => {
      controller.abort()
      window.removeEventListener('focus', reload)
    }
  }, [refresh, saving])

  async function submit(event: FormEvent) {
    event.preventDefault()
    if (readOnly || disabled || pending.current || !mode) return
    if (mode === 'link' ? !selected : !title.trim()) return
    pending.current = true
    setSaving(true)
    onSaving(true)
    setError('')
    try {
      const saved = await saveCardCanvas(NOTES_BASE, at, mode === 'link' && selected ? { link: selected } : { title })
      setItems(current => [saved, ...(current || []).filter(row => row.id !== saved.id)])
      setMode(null)
      if (mode === 'create') setTitle(undefined)
      else setSelection('')
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Could not save this canvas.')
    } finally {
      pending.current = false
      setSaving(false)
      onSaving(false)
    }
  }

  return (
    <section className="card-canvas" aria-label="Canvases on this card">
      <div className="canvas-tools">
        {!readOnly && <>
          <button type="button" className="primary" disabled={disabled} aria-expanded={mode === 'create'}
            onClick={() => setMode(mode === 'create' ? null : 'create')}>New canvas</button>
          <button type="button" className="quiet" disabled={disabled || !items} aria-expanded={mode === 'link'}
            onClick={() => setMode(mode === 'link' ? null : 'link')}>Link existing</button>
        </>}
        <button type="button" className="quiet" disabled={disabled} onClick={() => { setError(''); setRefresh(n => n + 1) }}>Refresh</button>
      </div>
      {mode && !readOnly && <form className="canvas-form" onSubmit={submit}>
        {mode === 'create'
          ? <label>Canvas title<input autoFocus maxLength={200} required disabled={disabled} value={title}
            onFocus={e => e.target.select()} onChange={e => setTitle(e.target.value)} /></label>
          : available.length > 0
            ? <label>Available drawings<select autoFocus disabled={disabled} value={selection} required onChange={e => setSelection(e.target.value)}>
              <option value="">Choose a canvas…</option>
              {available.map(m => <option key={m.id} value={m.id}>{m.title} · {new Date(m.updated).toLocaleDateString()}</option>)}
            </select></label>
            : <p className="muted">No unassigned drawings are available for this board. You can also paste a canvas link in a comment.</p>}
        {(mode === 'create' || available.length > 0) &&
          <button className="primary" type="submit" disabled={disabled || (mode === 'create' ? !title.trim() : !selected)}>
            {saving ? 'Saving…' : mode === 'create' ? 'Create' : 'Link canvas'}
          </button>}
      </form>}
      {error && <p className="form-error" role="alert">{error}</p>}
      {!items && !error && <p className="muted" role="status">Loading canvases…</p>}
      {items && !linked.length && !error && <div className="canvas-empty">
        <svg width="82" height="60" viewBox="0 0 82 60" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
          <rect x="4" y="7" width="22" height="17" rx="4" />
          <path d="M27 15h27q14 0 14 14v3m-5-5 5 5 5-5M12 39c9-16-5 17 7 7s1 11 14-5 2 6 12 2" />
          <circle cx="68" cy="46" r="10" />
        </svg>
        <strong>No canvases yet</strong>
        {!readOnly && <p>Sketch an idea here and share it with an agent from the editor.</p>}
      </div>}
      {linked.length > 0 && <div className="canvas-drawings">
        {linked.map(m => <Drawing key={m.id + ':' + m.rev + ':' + refresh} item={m} />)}
      </div>}
    </section>
  )
}
