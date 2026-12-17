import { useMemo, useState, type CSSProperties } from 'react'
import type { Card } from './BoardView'
import { FocusNotes } from './FocusNotes'
import { FocusSearch } from './FocusSearch.ts'
import { WorkProjects } from './WorkProject'
import { NOTES_BASE } from './mount.ts'
import { boardFocusCandidate, boardLabel } from './boardOrganization.ts'
import { FocusReviewSection, FocusTasksSection, type VaultTask } from './focusExperience.ts'
import { statusOptions, type BoardData } from './kanbanApi'

export function FocusView({ boards, tasks, taskError, busy, onOpen, onOpenTask, onCompleteTask, onRefresh }: {
  boards: BoardData[]
  tasks: VaultTask[]
  taskError: string
  busy: boolean
  onOpen: (board: string, card: Card) => void
  onOpenTask: (task: VaultTask) => void
  onCompleteTask: (task: VaultTask) => void
  onRefresh: () => void
}) {
  const [query, setQuery] = useState('')
  const [refresh, setRefresh] = useState(0)
  const candidates = useMemo(() => boards.map((board) => ({
    board,
    staleFocus: Boolean(board.focusCardId && !board.cards.some((card) => card.id === board.focusCardId)),
    ...boardFocusCandidate(board.cards, board.focusCardId),
  })), [boards])
  const ranked = useMemo(
    () => candidates.filter((item): item is typeof item & { card: Card } => Boolean(item.card)).slice().sort(compareFocusCandidates),
    [candidates],
  )
  const overall = ranked[0]
  return <section className="focus-page" aria-labelledby="focus-page-title">
    <header className="focus-page-header">
      <div><p className="eyebrow">Across active boards</p><h1 id="focus-page-title">Focus</h1><p>Selected focus cards come first. Suggestions leave your priorities unchanged.</p></div>
      <button className="quiet" disabled={busy} onClick={() => { setRefresh(v => v + 1); onRefresh() }} type="button">{busy ? 'Refreshing…' : 'Refresh'}</button>
    </header>
    <FocusSearch query={query} onChange={setQuery} notesBase={NOTES_BASE} boards={boards} tasks={tasks} busy={busy} taskError={taskError} onOpen={onOpen} onOpenTask={onOpenTask} onCompleteTask={onCompleteTask} />
    {!query.trim() && <>
    <FocusNotes refresh={refresh}>
      <FocusTasksSection tasks={tasks} busy={busy} error={taskError} onOpen={onOpenTask} onComplete={onCompleteTask} />
    </FocusNotes>
    {busy && boards.length === 0 ? <div className="center-screen"><div className="spinner" aria-label="Loading focus" /></div> : <>
      {overall ? <article className="overall-focus" style={overall.board.color ? { '--board-color': overall.board.color } as CSSProperties : undefined}>
        <div className="focus-card-kicker"><span aria-hidden="true">◎</span> Overall priority · {overall.explicit ? 'Selected focus' : 'Suggested next'}</div>
        <div className="focus-card-content"><div><p className="focus-board-name">{overall.board.icon} {boardLabel(overall.board)}</p><h2>{overall.card.title}</h2><FocusMeta card={overall.card} /></div><button className="primary" disabled={busy} onClick={() => void onOpen(overall.board.name, overall.card)} type="button">Open card</button></div>
      </article> : <div className="focus-empty"><h2>No executable focus candidates</h2><p>Select a focus card on a board, or add unblocked active work.</p></div>}
      <div className="focus-board-grid">
        {candidates.map((item) => <article className="board-focus-tile" key={item.board.name} style={item.board.color ? { '--board-color': item.board.color } as CSSProperties : undefined}>
          <header><span className="board-directory-icon">{item.board.icon || '▦'}</span><div><h2>{boardLabel(item.board)}</h2><span>{item.explicit ? 'Selected focus' : item.staleFocus ? 'Selected focus missing · Suggested next' : item.card ? 'Suggested next' : 'No candidate'}</span></div></header>
          {item.card ? <><h3>{item.card.title}</h3>{item.card.description && <p>{item.card.description}</p>}<FocusMeta card={item.card} /><button className="quiet" disabled={busy} onClick={() => void onOpen(item.board.name, item.card as Card)} type="button">Open on {boardLabel(item.board)}</button></> : <p className="muted">No explicit focus and no unblocked active card to suggest.</p>}
        </article>)}
      </div>
    </>}
    <FocusReviewSection boards={boards} busy={busy} onOpen={onOpen} />
    <WorkProjects boards={boards} onOpen={onOpen} />
    </>}
  </section>
}

function FocusMeta({ card }: { card: Card }) {
  return <div className="focus-card-meta"><span className={`priority-badge ${card.priority || 'p2'}`}>{(card.priority || 'p2').toUpperCase()}</span><span>{statusOptions.find((item) => item.value === card.status)?.label}</span><span>{card.assignee || 'Unassigned'}</span>{card.blocked && <span>Blocked</span>}{card.dueDate && <span>Due {card.dueDate}</span>}</div>
}

function compareFocusCandidates(left: { board: BoardData; card: Card; explicit: boolean }, right: { board: BoardData; card: Card; explicit: boolean }): number {
  if (left.explicit !== right.explicit) return left.explicit ? -1 : 1
  const priority = { p0: 0, p1: 1, p2: 2, p3: 3 }
  const priorityDifference = priority[left.card.priority || 'p2'] - priority[right.card.priority || 'p2']
  if (priorityDifference !== 0) return priorityDifference
  const leftDue = left.card.dueDate || '9999-12-31'
  const rightDue = right.card.dueDate || '9999-12-31'
  if (leftDue !== rightDue) return leftDue.localeCompare(rightDue)
  return left.board.sortOrder - right.board.sortOrder || boardLabel(left.board).localeCompare(boardLabel(right.board))
}
