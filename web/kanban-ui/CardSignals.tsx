import type { Card } from './BoardView'
import { WorkContext } from './Work'
import { attentionStatus, groupAttention } from './work-inbox'
import { formatCreatedDate, formatDueDate } from './dates'
import { useContext, useMemo } from 'react'
import { cardSummary } from './cardSummary'

const paths = {
  list: 'M9 6h12M9 12h12M9 18h12M3 6h1M3 12h1M3 18h1',
  check: 'M4 4h16v16H4zM8 12l3 3 6-7',
  link: 'M10 13a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-2 2M14 11a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l2-2',
  comment: 'M4 4h16v12H9l-5 4z',
  file: 'M8 12l6-6a3 3 0 0 1 4 4L9 19a5 5 0 0 1-7-7L13 1m-5 11-1 1a1.5 1.5 0 0 0 2 2l7-7',
  focus: 'M3 12a9 9 0 1 0 18 0 9 9 0 1 0-18 0M9 12a3 3 0 1 0 6 0 3 3 0 1 0-6 0',
  block: 'M3 12a9 9 0 1 0 18 0 9 9 0 1 0-18 0M6 6l12 12',
  edit: 'M4 16L16 4l4 4L8 20H4zm10-10 4 4',
  board: 'M3 4h18v16H3zM9 4v16M15 4v16',
  canvas: 'M4 4h16v16H4zM7 15l3-5 3 4 4-6',
  work: 'M2 12h5l3-8 4 16 3-8h5',
  details: 'M4 5h16M4 12h16M4 19h10',
  close: 'M5 5l14 14M5 19 19 5',
  time: 'M3 12a9 9 0 1 0 18 0 9 9 0 1 0-18 0M12 7v5l3 2',
}

export function CardIcon({ name, size = 16 }: { name: keyof typeof paths; size?: number }) {
  return <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
    <path d={paths[name]} />
  </svg>
}

export function CardProgress({ card, compact = false }: { card: Card; compact?: boolean }) {
  const { description, childProgress } = card
  const { next, total, completed, summary } = useMemo(() => cardSummary(description), [description])
  const beads = childProgress && childProgress.total > 0 ? childProgress : null
  const excerpt = compact && !total && summary ? <span className="card-description">{summary}</span> : null
  if (!total && !beads) return excerpt
  return <span className="checklist-summary">
    {excerpt}
    {next && <span className="card-description"><b>Next</b> {next}</span>}
    {beads && <span className="checklist-progress">
      <span>Child beads</span>
      <progress aria-label="Child beads" max={beads.total} value={beads.completed} />
      {beads.completed} of {beads.total}{!compact && ' complete'}
    </span>}
    {total > 0 && <span className="checklist-progress">
      {beads && <span>Checklist</span>}
      <progress aria-label="Checklist" max={total} value={completed} />
      {completed} of {total}{!compact && ' complete'}
    </span>}
  </span>
}

export function CardFacts({ card, fileCount, commentCount, onReview, onJump }: {
  card: Card
  fileCount: number
  commentCount: number
  onReview: () => void
  onJump: (section: 'comments' | 'attachments') => void
}) {
  const { data, inbox } = useContext(WorkContext)
  const group = groupAttention(inbox.filter(item => item.card_id === card.id))[0]
  const pending = data && group?.latest
  return (
    <aside className="card-facts">
      {pending && <button className="review-jump" type="button" onClick={onReview}>
        <strong>{attentionStatus(pending, group.items.length)}</strong>
        {pending.preview && <span>{pending.preview}</span>}
        <b>{pending.reason === 'needs-review' ? 'Review output' : 'Inspect work'} →</b>
      </button>}
      <dl>
        <div><dt>Assigned to</dt><dd>{card.assignee || 'Unassigned'}</dd></div>
        {card.agent && <div><dt>Agent</dt><dd>{card.agent}</dd></div>}
        <div><dt>Priority</dt><dd className={card.priority || 'p2'}>{({ p0: 'P0 · Critical', p1: 'P1 · High', p2: 'P2 · Normal', p3: 'P3 · Low' })[card.priority || 'p2']}</dd></div>
        {card.dueDate && <div><dt>Due</dt><dd>{formatDueDate(card.dueDate)}</dd></div>}
        {card.milestone && <div><dt>Milestone</dt><dd>{card.milestone}</dd></div>}
        <div><dt>Updated</dt><dd title={new Date(card.updatedAt).toLocaleString()}>{formatCreatedDate(card.updatedAt)}</dd></div>
        <div><dt>Created</dt><dd>{formatCreatedDate(card.createdAt)}</dd></div>
      </dl>
      {!!card.labels?.length && <div className="labels">{card.labels.map(label => <span key={label} className="label">{label}</span>)}</div>}
      <div className="card-jumps">
        <button type="button" onClick={() => onJump('attachments')}><CardIcon name="file" />{fileCount} {fileCount === 1 ? 'file' : 'files'}</button>
        <button type="button" onClick={() => onJump('comments')}><CardIcon name="comment" />{commentCount} {commentCount === 1 ? 'comment' : 'comments'}</button>
      </div>
    </aside>
  )
}
