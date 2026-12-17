import { FormEvent, useContext, useEffect, useMemo, useState } from 'react'
import type { Card } from './BoardView'
import { MAX_FAVORITE_BOARDS } from './BoardSelector.ts'
import { WorkContext } from './Work'
import { boardLabel, organizeBoards } from './boardOrganization.ts'
import {
  API_BASE,
  api,
  displayName,
  message,
  type BoardData,
  type BoardSummary,
  type Session,
} from './kanbanApi'

export interface BoardFormInput {
  name: string
  displayName: string
  description: string
  workspace: string
  icon: string
  color: string
  sortOrder: number
  pinned: boolean
}

export type BoardSettingsInput = Omit<BoardFormInput, 'name'> & { archived: boolean }

function useEscapeClose(onClose: () => void, disabled = false) {
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || disabled) return
      event.preventDefault()
      onClose()
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [onClose, disabled])
}

export function NewBoardDialog({ canPin, onClose, onCreate }: { canPin: boolean; onClose: () => void; onCreate: (input: BoardFormInput) => Promise<void> }) {
  const [name, setName] = useState('')
  const [displayNameValue, setDisplayNameValue] = useState('')
  const [description, setDescription] = useState('')
  const [workspace, setWorkspace] = useState('')
  const [icon, setIcon] = useState('')
  const [color, setColor] = useState('')
  const [pinned, setPinned] = useState(canPin)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEscapeClose(onClose, busy)
  return <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget && !busy) onClose() }}>
    <section className="modal compact-modal board-form-modal" role="dialog" aria-modal="true" aria-labelledby="new-board-title">
      <header><div><p className="eyebrow">Strand</p><h2 id="new-board-title">Create new board</h2></div><button className="icon-button" onClick={onClose} aria-label="Close" type="button">×</button></header>
      <form onSubmit={async (event) => {
        event.preventDefault()
        if (name.trim() === 'focus') { setError('“focus” is reserved for the global Focus view.'); return }
        setBusy(true); setError('')
        try { await onCreate({ name, displayName: displayNameValue, description, workspace, icon, color, sortOrder: 0, pinned }) } catch (caught) { setError(message(caught)) } finally { setBusy(false) }
      }}>
        {error && <div className="form-error" role="alert">{error}</div>}
        <div className="form-grid board-identity-grid">
          <label>Board slug<input autoFocus maxLength={64} pattern="[a-z0-9][a-z0-9-]{0,63}" placeholder="new-project" required value={name} onChange={(event) => setName(event.target.value)} /></label>
          <label>Display name<input maxLength={80} placeholder="New project" value={displayNameValue} onChange={(event) => setDisplayNameValue(event.target.value)} /></label>
        </div>
        <p className="hint">The slug is permanent. The display name can change later.</p>
        <WorkspaceSetting value={workspace} onChange={setWorkspace} />
        <label>Description<textarea maxLength={500} placeholder="What belongs on this board?" rows={3} value={description} onChange={(event) => setDescription(event.target.value)} /></label>
        <div className="form-grid board-appearance-grid">
          <label>Icon<input maxLength={32} placeholder="🚀 or short text" value={icon} onChange={(event) => setIcon(event.target.value)} /></label>
          <label>Color<input maxLength={7} pattern="#[0-9A-Fa-f]{6}" placeholder="#8b5cf6" value={color} onChange={(event) => setColor(event.target.value)} /></label>
        </div>
        <label className="checkbox-row"><input checked={pinned} disabled={!canPin && !pinned} onChange={(event) => setPinned(event.target.checked)} type="checkbox" /> Favorite this board</label>
        {!canPin && <p className="hint">You can favorite up to {MAX_FAVORITE_BOARDS} boards. Unfavorite one to make room.</p>}
        <div className="modal-actions"><button className="quiet" onClick={onClose} type="button">Cancel</button><button className="primary" disabled={busy} type="submit">{busy ? 'Creating…' : 'Create board'}</button></div>
      </form>
    </section>
  </div>
}

export function BoardSettingsDialog({ board, canPin, onClose, onSave, onDelete }: { board: BoardData; canPin: boolean; onClose: () => void; onSave: (input: BoardSettingsInput) => Promise<void>; onDelete: () => Promise<boolean> }) {
  const [displayNameValue, setDisplayNameValue] = useState(board.displayName)
  const [description, setDescription] = useState(board.description || '')
  const [workspace, setWorkspace] = useState(board.workspace || '')
  const [icon, setIcon] = useState(board.icon || '')
  const [color, setColor] = useState(board.color || '')
  const [sortOrder, setSortOrder] = useState(board.sortOrder)
  const [pinned, setPinned] = useState(board.pinned)
  const [archived, setArchived] = useState(board.archived)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  useEscapeClose(onClose, busy)
  return <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget && !busy) onClose() }}>
    <section className="modal compact-modal board-form-modal" role="dialog" aria-modal="true" aria-labelledby="board-settings-title">
      <header><div><p className="eyebrow">{board.name}</p><h2 id="board-settings-title">Board settings</h2></div><button className="icon-button" onClick={onClose} aria-label="Close" type="button">×</button></header>
      <form onSubmit={async (event) => {
        event.preventDefault()
        if (!board.archived && archived && !window.confirm(`Archive the “${boardLabel(board)}” board? Its cards remain intact and the board can be restored later.`)) return
        setBusy(true); setError('')
        try { await onSave({ displayName: displayNameValue, description, workspace, icon, color, sortOrder, pinned, archived }) } catch (caught) { setError(message(caught)); setBusy(false) }
      }}>
        {error && <div className="form-error" role="alert">{error}</div>}
        <label>Display name<input autoFocus maxLength={80} required value={displayNameValue} onChange={(event) => setDisplayNameValue(event.target.value)} /></label>
        <WorkspaceSetting value={workspace} onChange={setWorkspace} />
        <label>Description<textarea maxLength={500} rows={3} value={description} onChange={(event) => setDescription(event.target.value)} /></label>
        <div className="form-grid board-appearance-grid">
          <label>Icon<input maxLength={32} placeholder="🚀 or short text" value={icon} onChange={(event) => setIcon(event.target.value)} /></label>
          <label>Color<input maxLength={7} pattern="#[0-9A-Fa-f]{6}" placeholder="#8b5cf6" value={color} onChange={(event) => setColor(event.target.value)} /></label>
          <label>Sort order<input max={10000} min={-10000} type="number" value={sortOrder} onChange={(event) => setSortOrder(Number(event.target.value))} /></label>
        </div>
        <label className="checkbox-row"><input checked={pinned} disabled={!canPin && !pinned} onChange={(event) => setPinned(event.target.checked)} type="checkbox" /> Favorite this board</label>
        {!canPin && <p className="hint">You can favorite up to {MAX_FAVORITE_BOARDS} boards. Unfavorite one to make room.</p>}
        <label className={`checkbox-row archive-board-toggle${archived ? ' on' : ''}`}><input checked={archived} onChange={(event) => setArchived(event.target.checked)} type="checkbox" /> {archived ? 'Board is archived' : 'Archive this board'}</label>
        <p className="hint">Archiving is the normal lifecycle. Permanent deletion succeeds only when both the active board and its archive are empty.</p>
        <div className="modal-actions"><button className="danger-link" disabled={busy} onClick={async () => { setBusy(true); setError(''); try { if (!await onDelete()) setBusy(false) } catch (caught) { setError(message(caught)); setBusy(false) } }} type="button">Delete empty board…</button><span className="actions-spacer" /><button className="quiet" onClick={onClose} type="button">Cancel</button><button className="primary" disabled={busy} type="submit">{busy ? 'Saving…' : 'Save settings'}</button></div>
      </form>
    </section>
  </div>
}

function WorkspaceSetting({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  const { data } = useContext(WorkContext)
  const projects = [...new Set([...(data?.projects || []), ...(value ? [value] : [])])]
  return <><label>Herdr workspace<select value={value} onChange={e => onChange(e.target.value)}><option value="">No linked workspace</option>{projects.map(p => <option key={p} value={p}>{p}</option>)}</select></label>
    <p className="hint">Selecting this board also selects this workspace for Project and Unassigned output. This link is shared across browsers.</p></>
}

export function BoardDirectory({ boards, activeBoard, onClose, onCreate, onSelect }: { boards: BoardSummary[]; activeBoard: string; onClose: () => void; onCreate: () => void; onSelect: (name: string) => Promise<void> }) {
  const organized = useMemo(() => organizeBoards(boards), [boards])
  useEscapeClose(onClose)
  return <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose() }}>
    <section className="modal board-directory" role="dialog" aria-modal="true" aria-labelledby="board-directory-title">
      <header><div><p className="eyebrow">Workspace</p><h2 id="board-directory-title">Boards</h2></div><div className="header-actions"><button className="primary" onClick={onCreate} type="button">New board</button><button className="icon-button" onClick={onClose} aria-label="Close" type="button">×</button></div></header>
      <div className="board-directory-list">
        {organized.active.map((item) => <button className={`board-directory-item${item.name === activeBoard ? ' active' : ''}`} key={item.name} onClick={() => void onSelect(item.name)} type="button">
          <span className="board-directory-icon" style={item.color ? { borderColor: item.color, color: item.color } : undefined}>{item.icon || '▦'}</span>
          <span><strong>{boardLabel(item)}</strong>{item.description && <small>{item.description}</small>}<small>{Object.values(item.counts).reduce((sum, count) => sum + (count || 0), 0)} active cards · {item.pinned ? 'Pinned' : 'Not pinned'}</small></span>
        </button>)}
      </div>
      {organized.archived.length > 0 && <details className="archived-boards"><summary>Archived boards ({organized.archived.length})</summary><div className="board-directory-list">{organized.archived.map((item) => <button className="board-directory-item archived" key={item.name} onClick={() => void onSelect(item.name)} type="button"><span className="board-directory-icon">{item.icon || '▦'}</span><span><strong>{boardLabel(item)}</strong><small>{item.description || 'Archived board'}</small></span></button>)}</div></details>}
    </section>
  </div>
}

export function ArchivePanel({ board, onClose, onRestore }: { board: string; onClose: () => void; onRestore: (card: Card) => Promise<void> }) {
  const [query, setQuery] = useState('')
  const [cards, setCards] = useState<Card[]>([])
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  useEscapeClose(onClose, Boolean(busy))
  useEffect(() => {
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      api<Card[]>(`${API_BASE}/boards/${board}/archive?q=${encodeURIComponent(query)}&limit=100`, { signal: controller.signal })
        .then((value) => { if (!controller.signal.aborted) { setCards(value); setError('') } })
        .catch((caught) => { if (!controller.signal.aborted) setError(message(caught)) })
    }, query ? 180 : 0)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [board, query])
  return <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget && !busy) onClose() }}>
    <section className="modal archive-panel" role="dialog" aria-modal="true" aria-labelledby="archive-title">
      <header><div><p className="eyebrow">{displayName(board)} board</p><h2 id="archive-title">Archive</h2></div><button className="icon-button" onClick={onClose} aria-label="Close" type="button">×</button></header>
      <label>Search archived cards<input aria-label="Search archived cards" maxLength={200} role="searchbox" value={query} onChange={(event) => setQuery(event.target.value)} /></label>
      {error && <div className="form-error" role="alert">{error}</div>}
      {cards.length === 0 ? <p className="muted">No archived cards match.</p> : cards.map((card) => <article className="job" key={card.id}>
        <div><strong>{card.title}</strong>{card.labels.map((label) => <span className="label" key={label}>{label}</span>)}</div>
        {card.description && <p>{card.description}</p>}
        <p>Created {new Date(card.createdAt).toLocaleDateString()} · Updated {new Date(card.updatedAt).toLocaleDateString()} · Archived {card.doneAt ? new Date(card.doneAt).toLocaleDateString() : 'unknown'}</p>
        <button aria-label={`Restore ${card.title}`} className="primary" disabled={busy === card.id} onClick={async () => { setBusy(card.id); setError(''); try { await onRestore(card); setCards((current) => current.filter((item) => item.id !== card.id)) } catch (caught) { setError(message(caught)) } finally { setBusy('') } }} type="button">{busy === card.id ? 'Restoring…' : 'Restore to Triage'}</button>
      </article>)}
    </section>
  </div>
}

export function Login({ onLogin }: { onLogin: (session: Session) => Promise<void> }) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function submit(event: FormEvent) {
    event.preventDefault(); setBusy(true); setError('')
    try { await onLogin(await api<Session>(`${API_BASE}/login`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ username, password }) })) }
    catch (caught) { setError(message(caught)) } finally { setBusy(false) }
  }
  return (
    <div className="login-page">
      <form className="login-card" onSubmit={submit}>
        <span className="brand-mark large">A</span>
        <p className="eyebrow">Private workspace</p>
        <h1>Strand</h1>
        <p className="muted">Sign in to manage the note-backed boards.</p>
        {error && <div className="form-error" role="alert">{error}</div>}
        <label>Username<input autoComplete="username" value={username} onChange={(event) => setUsername(event.target.value)} /></label>
        <label>Password<input autoComplete="current-password" type="password" value={password} onChange={(event) => setPassword(event.target.value)} /></label>
        <button className="primary full" disabled={busy} type="submit">{busy ? 'Signing in…' : 'Sign in'}</button>
      </form>
    </div>
  )
}
