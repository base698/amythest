import { WorkPill } from './Work'
import { useState, type DragEvent, type ReactNode } from 'react'
import { formatCreatedDate, formatDueDate } from './dates'
import { CardIcon, CardProgress } from './CardSignals'

export type Status = 'triage' | 'backlog' | 'ready' | 'in_progress' | 'verify' | 'done'
export type Priority = 'p0' | 'p1' | 'p2' | 'p3'

export interface Comment {
  id: string
  author: string
  body: string
  createdAt: string
}

export interface Attachment {
  id: string
  filename: string
  size: number
  contentType: string
  createdAt: string
}

export interface Card {
  bead?: { id: string; revision: string; content: string; discussion: string }
	id: string
	title: string
	description: string
	dueDate?: string
	milestone?: string
	priority: Priority
	status: Status
  // Omitted by the API when empty — always guard before calling string methods.
  assignee?: string
  agent?: string
  blocked?: boolean
  childProgress?: { completed: number; total: number }
  labels: string[]
  comments: Comment[]
  attachments?: Attachment[] | null
  audit?: { action: string; fromBoard?: string; toBoard?: string }[]
  createdAt: string
  updatedAt: string
  doneAt?: string
}

interface BoardViewProps {
  cards: Card[]
  onMove: (card: Card, status: Status, beforeId?: string) => void
  onOpen: (card: Card) => void
  onBlockedChange: (card: Card, blocked: boolean) => void
  focusCardId?: string
  onFocus: (card: Card) => void
  readOnly?: boolean
  includeDone?: boolean
  selectedCard?: string
  strand?: {
    selection: string
    context: (card: Card) => ReactNode
    reason?: (card: Card) => string
    parent: (card: Card) => string | undefined
    childrenLink: (card: Card) => ReactNode
  }
}

const columns: Array<{ status: Exclude<Status, 'done'>; label: string }> = [
  { status: 'triage', label: 'Triage' },
  { status: 'backlog', label: 'Backlog' },
  { status: 'ready', label: 'Ready' },
  { status: 'in_progress', label: 'In progress' },
  { status: 'verify', label: 'Verify' },
]

const moveOptions: Array<{ status: Status; label: string }> = [
  ...columns,
  { status: 'done', label: 'Done — archive' },
]

export function BoardView({ cards, focusCardId, onMove, onOpen, onBlockedChange, onFocus, readOnly = false, strand, includeDone, selectedCard }: BoardViewProps) {
  const lanes = strand || includeDone
    ? [...columns, { status: 'done' as const, label: 'Done' }].filter(lane => includeDone || cards.some(c => c.status === lane.status))
    : columns
  const [actions, setActions] = useState('')

  function startDrag(event: DragEvent, card: Card) {
    event.dataTransfer.setData('text/card-id', card.id)
    event.dataTransfer.effectAllowed = 'move'
  }

  function draggedCard(event: DragEvent) {
    return cards.find((candidate) => candidate.status !== 'done' && candidate.id === event.dataTransfer.getData('text/card-id'))
  }

  return (
    <div className="board" aria-label="Strand board">
      {lanes.map(({ status, label }) => {
        const locked = readOnly || status === 'done'
        const matching = cards.filter((card) => card.status === status)
        return (
          <section
            className="column"
            key={status}
            data-status={status}
            onDragOver={(event) => { if (!locked) event.preventDefault() }}
            onDrop={(event) => {
              if (locked) return
              event.preventDefault()
              const card = draggedCard(event)
              if (card) onMove(card, status, undefined)
            }}
          >
            <header className="column-header">
              <h2>{label}</h2>
              <span className="count" aria-label={`${matching.length} cards`}>{matching.length}</span>
            </header>
            <div className="card-list">
              {matching.map((card) => (
                <article
                  className={`card${card.blocked ? ' blocked' : ''}${focusCardId === card.id ? ' focused' : ''}`}
                  data-selected={strand ? strand.selection === card.id : selectedCard ? selectedCard === card.id : undefined}
                  draggable={!locked}
                  key={card.id}
                  onKeyDown={event => {
                    if (actions !== card.id || event.key !== 'Escape') return
                    event.preventDefault()
                    setActions('')
                    event.currentTarget.querySelector<HTMLButtonElement>('.card-actions-toggle')?.focus()
                  }}
                  onDragStart={(event) => startDrag(event, card)}
                  onDragOver={(event) => {
                    if (locked) return
                    event.preventDefault()
                    event.stopPropagation()
                  }}
                  onDrop={(event) => {
                    if (locked) return
                    event.preventDefault()
                    event.stopPropagation()
                    const dragged = draggedCard(event)
                    if (dragged && dragged.id !== card.id) onMove(dragged, status, card.id)
                  }}
                >
                  <button className="card-open" data-card-id={card.id} aria-pressed={strand && strand.selection === card.id} aria-label={`Open ${card.title}`} onClick={() => { setActions(''); onOpen(card) }} type="button">
                    <span className="card-signals">
                      <span className={`priority-badge ${card.priority || 'p2'}`}>{(card.priority || 'p2').toUpperCase()}</span>
                      {card.blocked && <span className="blocked-flag">{strand?.reason?.(card) ? 'Waiting' : 'Blocked'}</span>}
                      {strand ? strand.context(card) : <WorkPill card={card.id} />}
                      {card.dueDate && <span className="card-deadline"><CardIcon name="time" size={13} />{formatDueDate(card.dueDate)}</span>}
                    </span>
                    <span className="card-title">{card.title}</span>
                    {card.blocked && strand?.reason?.(card) && <span className="strand-wait">{strand.reason(card)}</span>}
                    <CardProgress card={card} compact />
                    {(card.milestone || card.labels?.length > 0) && (
                      <span className="labels">
                        {card.milestone && <span className="card-milestone">{card.milestone}</span>}
                        {card.labels?.slice(0, 2).map((label) => <span className="label" key={label}>{label}</span>)}
                        {card.labels?.length > 2 && <span title={card.labels.slice(2).join(', ')}>+{card.labels.length - 2}</span>}
                      </span>
                    )}
                    <span className="card-footer">
                      <span className="card-owner" title={card.assignee || 'Unassigned'}>{card.assignee || 'Unassigned'}</span>
                      {strand && <span className="strand-parent">{strand.parent(card)}</span>}
                      {!!card.attachments?.length && <span title="Attachments"><CardIcon name="file" size={14} />{card.attachments.length}</span>}
                      {!!card.comments?.length && <span title="Comments"><CardIcon name="comment" size={14} />{card.comments.length}</span>}
                      {card.createdAt && !card.attachments?.length && !card.comments?.length && <time dateTime={card.createdAt} title="Created">{formatCreatedDate(card.createdAt)}</time>}
                    </span>
                  </button>
                  {strand?.childrenLink(card)}
                  {!locked && <button className="card-actions-toggle" type="button" aria-label={`Actions for ${card.title}`}
                    aria-expanded={actions === card.id} onClick={() => setActions(actions === card.id ? '' : card.id)}>
                    {focusCardId === card.id ? <CardIcon name="focus" size={17} /> : <span aria-hidden="true">•••</span>}
                  </button>}
                  {!locked && actions === card.id && <div className="card-move">
                    <button aria-label={`${focusCardId === card.id ? 'Clear focus from' : 'Focus'} ${card.title}`}
                      aria-pressed={focusCardId === card.id} className="card-focus-button" onClick={() => onFocus(card)}
                      title={focusCardId === card.id ? 'Clear current focus' : 'Make this the current focus'} type="button">
                      <CardIcon name="focus" size={17} />
                    </button>
                    <button className="card-block-toggle" type="button" aria-label={`Blocked: ${card.title}`} aria-pressed={Boolean(card.blocked)} onClick={() => onBlockedChange(card, !card.blocked)}>
                      <CardIcon name="block" size={14} />{card.blocked ? 'Unblock' : 'Block'}
                    </button>
                    <select
                      aria-label={`Move ${card.title}`}
                      value={card.status}
                      onChange={(event) => {
                        const next = event.target.value as Status
                        if (next !== card.status) onMove(card, next)
                      }}
                    >
                      {moveOptions.map((option) => <option key={option.status} value={option.status}>{option.label}</option>)}
                    </select>
                  </div>}
                </article>
              ))}
              {matching.length === 0 && <p className="empty-column">No cards</p>}
            </div>
          </section>
        )
      })}
    </div>
  )
}
