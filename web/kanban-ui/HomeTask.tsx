import { useEffect, useRef, useState } from 'react'
import type { FocusBoard } from './focusExperience.ts'
import type { HomeItem } from './homeModel.ts'
import type { Card } from './BoardView'
import { api, API_BASE, boardPath } from './kanbanApi.ts'
import { linkHomeTask } from './homeData.ts'

type Props = { item: HomeItem; board: FocusBoard; csrf: string; close: (refresh: boolean) => void }

export function HomeTask({ item, board, csrf, close }: Props) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [existing, setExisting] = useState(false)
  const [query, setQuery] = useState('')
  const [title, setTitle] = useState('')
  const [description, setDescription] = useState('')
  const [created, setCreated] = useState<Card>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])
  const matches = board.cards.filter(c => c.status !== 'done' && !item.links.some(l => l.card === c.id) &&
    (c.title + ' ' + c.id).toLowerCase().includes(query.trim().toLowerCase()))
  async function attach(card?: Card) {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      if (!card) {
        card = await api<Card>(API_BASE + '/boards/' + encodeURIComponent(board.name) + '/cards', {
          method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
          body: JSON.stringify({ title: title.trim(), description: description.trim(), status: 'ready' }),
        })
        setCreated(card)
      }
      await linkHomeTask(board.name, item.key, card.id, csrf)
      close(true)
    } catch {
      setError(card ? 'Could not confirm the link. Retry to check this same task.' : 'Could not confirm creation. Check the board before trying again.')
      setBusy(false)
    }
  }
  return <dialog className="home-add" ref={dialog} aria-labelledby="home-task-title"
    onCancel={e => { e.preventDefault(); if (!busy) close(!!created) }}>
    <form onSubmit={e => { e.preventDefault(); if (!existing && title.trim()) void attach(created) }}>
      <div className="home-line"><h2 id="home-task-title">Add task</h2>
        <button type="button" disabled={busy} onClick={() => close(!!created)}>Cancel</button></div>
      <small>{board.displayName || board.name} / {item.title}</small>
      {!created && <div className="home-options">
        <button type="button" disabled={busy} aria-pressed={!existing} onClick={() => setExisting(false)}>New task</button>
        <button type="button" disabled={busy} aria-pressed={existing} onClick={() => setExisting(true)}>Link existing</button>
      </div>}
      {existing ? <>
        <label>Search this board<input type="search" value={query} onChange={e => setQuery(e.target.value)} /></label>
        <div className="home-options-list">{matches.map(card => <button key={card.id} type="button"
          disabled={busy} onClick={() => void attach(card)}>{card.title}<small>Link · {card.status.replaceAll('_', ' ')}</small></button>)}
          {!matches.length && <small>No matching tasks available.</small>}</div>
      </> : created ? <a href={boardPath(board.name) + '#card-' + created.id}>{created.title} ↗</a> : <>
        <label>Task title<input required autoFocus disabled={busy} maxLength={200} value={title} onChange={e => setTitle(e.target.value)} /></label>
        <label>Details (optional)<textarea rows={3} disabled={busy} value={description} onChange={e => setDescription(e.target.value)} /></label>
        <small>Creates a Ready card on this board and links it here.</small>
      </>}
      {error && <div role="alert">{error}</div>}
      {!existing && <button className="home-save" disabled={busy || !title.trim()}>{busy ? 'Saving…' : created ? 'Retry link' : 'Create and link'}</button>}
    </form>
  </dialog>
}
