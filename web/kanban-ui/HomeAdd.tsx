import { useEffect, useRef, useState } from 'react'
import { noteMatches, webLink } from './homeModel.ts'

export type Adding = { area?: string; note?: string }
type Props = {
  start: Adding; areas: string[]; notes: Map<string, string>; busy: boolean; error: string
  close: () => void
  onSave: (area: string, source: { note: string } | { url: string }, title: string) => void
}

export function HomeAdd({ start, areas, notes, busy, error, close, onSave }: Props) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [area, setArea] = useState(start.area || areas[0] || '')
  const [newName, setNewName] = useState('')
  const [kind, setKind] = useState<'note' | 'link'>('note')
  const [slug, setSlug] = useState(start.note || '')
  const [query, setQuery] = useState('')
  const [address, setAddress] = useState('')
  const [title, setTitle] = useState('')
  const link = webLink(address)
  const name = area || newName.trim()
  const valid = kind === 'note' ? !!slug : !!link
  const hits = noteMatches(notes, query)
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])
  return <dialog ref={dialog} className="home-add" aria-label="Add to area" onCancel={e => {
    e.preventDefault()
    if (!busy) close()
  }}>
    <form onSubmit={e => {
      e.preventDefault()
      if (!name || busy || !valid) return
      if (kind === 'note') onSave(name, { note: slug }, title.trim() || notes.get(slug) || slug)
      else if (link) onSave(name, { url: link.href }, title.trim() || link.hostname)
    }}>
      <div className="home-line"><h2>Add to area</h2><button type="button" disabled={busy} onClick={close}>Cancel</button></div>
      <label>Area<select value={area} onChange={e => setArea(e.target.value)}>
        {areas.map(a => <option key={a}>{a}</option>)}<option value="">New area…</option>
      </select></label>
      {!area && <label>New area name<input required maxLength={80} value={newName} onChange={e => setNewName(e.target.value)} /></label>}
      <div className="home-options">
        <button type="button" aria-pressed={kind === 'note'} onClick={() => { setKind('note'); setTitle('') }}>Note</button>
        <button type="button" aria-pressed={kind === 'link'} onClick={() => { setKind('link'); setTitle('') }}>Web link</button>
      </div>
      {kind === 'note' ? slug ?
        <div className="home-line"><span>{notes.get(slug) || slug}<small>{slug}</small></span>
          <button type="button" onClick={() => { setSlug(''); setTitle('') }}>Change</button></div> :
        <>
          <label>Find a note<input type="search" value={query} placeholder="Search titles and folders" onChange={e => setQuery(e.target.value)} /></label>
          <div className="home-options-list">{hits.map(({ path, label }) =>
            <button type="button" key={path} onClick={() => setSlug(path)}>{label || path}<small>{path}</small></button>)}
            {!hits.length && <p>No matching notes</p>}</div>
        </> :
        <label>Web address<input required aria-label="Web address" type="url" placeholder="https://" value={address} onChange={e => setAddress(e.target.value)} />
          {address && !link && <small>Use an HTTP or HTTPS address without credentials.</small>}</label>}
      {valid && <label>Display name<input maxLength={180} placeholder={kind === 'note' ? notes.get(slug) || slug : link?.hostname}
        value={title} onChange={e => setTitle(e.target.value)} /></label>}
      {error && <p role="alert">{error}</p>}
      <button className="home-save" type="submit" disabled={!valid || !name || busy}>{busy ? 'Saving…' : kind === 'note' ? 'Add note' : 'Add link'}</button>
    </form>
  </dialog>
}
