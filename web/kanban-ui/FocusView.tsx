import { useContext, useEffect, useMemo, useState } from 'react'
import { CommandBar } from '../src/CommandBar'
import type { Home } from './homeModel.ts'
import { strandAPI } from './strandViews.ts'
import { WorkContext } from './Work'
import type { Card } from './BoardView'
import { FocusMatch } from './FocusWork'
import { FocusNotes } from './FocusNotes'
import { FocusSearch, FocusSearchField } from './FocusSearch.ts'
import { WorkProjects } from './WorkProject'
import { NOTES_BASE } from './mount.ts'
import { boardFocusCandidate, boardLabel } from './boardOrganization.ts'
import { focusDue, FocusReviewSection, FocusTasksSection, type ToggleFocusTask, type VaultTask } from './focusExperience.ts'
import { api, statusOptions, type BoardData } from './kanbanApi'

export function FocusView({ boards, access, logout, tasks, taskError, busy, noteRefresh, onOpen, onOpenTask, onCompleteTask, onRefresh }: {
  boards: BoardData[]
  access?: boolean
  logout: () => void
  tasks: VaultTask[]
  taskError: string
  busy: boolean
  onOpen: (board: string, card: Card) => void
  onOpenTask: (task: VaultTask) => void
  noteRefresh: Record<string, number>
  onCompleteTask: ToggleFocusTask
  onRefresh: () => void
}) {
  const [query, setQuery] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [areas, setAreas] = useState(new Map<string, string>())
  const [projectAreas, setProjectAreas] = useState(new Map<string, string>())
  const [workOpen, setWorkOpen] = useState(false)
  const { data: work } = useContext(WorkContext)
  useEffect(() => {
    const controller = new AbortController()
    api<Home>(strandAPI + '/home', { signal: controller.signal, cache: 'no-store' }).then(home => {
      if (controller.signal.aborted) return
      setProjectAreas(new Map(home.areas.flatMap(a => a.items.flatMap(item =>
        item.links.flatMap(link => link.project ? [[link.project, a.name] as const] : [])))))
      setAreas(new Map(home.areas.flatMap(a => a.board ? [[a.board, a.name] as const] : [])))
    }).catch(() => { /* Board labels still work without personal area preferences. */ })
    return () => controller.abort()
  }, [refresh])
  const labeled = useMemo(() => boards.map(board => areas.has(board.name)
    ? { ...board, displayName: areas.get(board.name) ?? board.displayName } : board), [boards, areas])
  const ranked = useMemo(() => labeled.flatMap(board => {
    const { card, explicit } = boardFocusCandidate(board.cards, board.focusCardId)
    return card ? [{ board, card, explicit }] : []
  }).sort(compareFocusCandidates), [labeled])
  const [overall, ...others] = ranked
  const suggestions = others.filter(item => item.card.status !== 'verify')
  const today = new Date().toLocaleDateString(undefined, { weekday: 'long', month: 'long', day: 'numeric' })
  return <div className="focus-shell">
    <CommandBar active="Focus" base={NOTES_BASE} access={access} logout={logout}
      search={<FocusSearchField query={query} onChange={setQuery} />} />
    <main className="focus-page" aria-labelledby="focus-page-title" data-dialog-restore tabIndex={-1}>
      <header className="focus-page-header">
        <h1 id="focus-page-title">Focus</h1><span>{today}</span>
        <button className="quiet" disabled={busy} onClick={() => { setRefresh(v => v + 1); onRefresh() }} type="button">
          {busy ? 'Refreshing…' : 'Refresh'}
        </button>
      </header>
      {query.trim() ? <FocusSearch query={query} notesBase={NOTES_BASE} boards={labeled} tasks={tasks} busy={busy}
        taskError={taskError} onOpen={onOpen} onOpenTask={onOpenTask} onCompleteTask={onCompleteTask} /> : <>
        <FocusMatch refresh={refresh} />
        {overall && <button type="button" className="focus-priority" disabled={busy}
          onClick={() => onOpen(overall.board.name, overall.card)}>
          <span className="priority-content">
            <span><b>Overall priority</b> · {boardLabel(overall.board)} · {overall.explicit ? 'Selected' : 'Suggested'}</span>
            <strong>{overall.card.title}</strong>
          </span>
          <FocusMeta card={overall.card} /><span className="focus-arrow" aria-hidden="true">›</span>
        </button>}
        <FocusNotes refresh={refresh} noteRefresh={noteRefresh} areas={projectAreas} busy={busy} onToggle={onCompleteTask}>
          <FocusTasksSection notesBase={NOTES_BASE} tasks={tasks} busy={busy} error={taskError} onOpen={onOpenTask} onComplete={onCompleteTask} />
        </FocusNotes>
        <div className="focus-queues">
          <FocusReviewSection boards={labeled} busy={busy} onOpen={onOpen} />
          {!!suggestions.length && <section className="focus-section">
            <div className="focus-section-heading"><h2>More by area</h2>
              <span className="focus-section-count">{suggestions.length}</span></div>
            {suggestions.map(({ board, card, explicit }) =>
              <button key={board.name} type="button" disabled={busy} className="focus-review-card"
                onClick={() => onOpen(board.name, card)}>
                <span className="focus-board-name">{boardLabel(board)} · {explicit ? 'Selected' : 'Suggested'}</span>
                <strong>{card.title}</strong>
                <FocusMeta card={card} />
              </button>)}
          </section>}
        </div>
        {!!work?.projects?.length && <details className="focus-work" onToggle={e => setWorkOpen(e.currentTarget.open)}>
          <summary>Workspace activity</summary>
          {workOpen && <WorkProjects boards={boards} onOpen={onOpen} />}
        </details>}
      </>}
    </main>
  </div>
}

function FocusMeta({ card }: { card: Card }) {
  return <span className="focus-card-meta">
    <span>{(card.priority || 'p2').toUpperCase()}</span>
    <span>{statusOptions.find(item => item.value === card.status)?.label}</span>
    {card.assignee && <span>{card.assignee}</span>}
    {card.blocked && <span>Blocked</span>}
    {card.dueDate && focusDue(card.dueDate)}
  </span>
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
