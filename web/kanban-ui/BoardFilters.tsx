import { useMemo, useState } from 'react'
import {
  allLabelOptions,
  buildLabelOptions,
  filterCardsByLabels,
  type FilterMode,
} from './labels'
import type { BoardData } from './kanbanApi'

export function CardSearch({ query, visible, total, onChange }: {
  query: string
  visible: number
  total: number
  onChange: (query: string) => void
}) {
  const searching = query.trim().length > 0
  return <div className="card-search">
    <label>
      <span className="eyebrow">Search cards</span>
      <input
        aria-label="Search cards"
        maxLength={200}
        onChange={(event) => onChange(event.target.value)}
        placeholder="Title, description, assignee, label, milestone…"
        type="search"
        value={query}
      />
    </label>
    {searching && <span className={`card-search-result${visible === 0 ? ' empty' : ''}`} role="status">
      {visible} of {total} card{total === 1 ? '' : 's'}
    </span>}
    {searching && <button className="quiet" onClick={() => onChange('')} type="button">Clear search</button>}
  </div>
}

export function LabelFilter({ board, active, excluded, mode, onToggleInclude, onToggleExclude, onModeChange, onClear }: {
  board: BoardData
  active: string[]
  excluded: string[]
  mode: FilterMode
  onToggleInclude: (label: string) => void
  onToggleExclude: (label: string) => void
  onModeChange: (mode: FilterMode) => void
  onClear: () => void
}) {
  const [expanded, setExpanded] = useState(false)
  const [query, setQuery] = useState('')
  const allOptions = useMemo(() => allLabelOptions(board.cards), [board.cards])
  const totalLabels = allOptions.length
  const showAll = expanded || query.length > 0
  const visible = useMemo(
    () => buildLabelOptions(board.cards, active, excluded, showAll ? Number.MAX_SAFE_INTEGER : 12),
    [board.cards, active, excluded, showAll],
  )
  const needle = query.trim().toLowerCase()
  const options = needle ? visible.filter((option) => option.label.includes(needle)) : visible
  const matches = useMemo(
    () => (active.length > 0 || excluded.length > 0 ? filterCardsByLabels(board.cards, active, mode, excluded).length : board.cards.length),
    [board.cards, active, mode, excluded],
  )
  if (totalLabels === 0 && active.length === 0 && excluded.length === 0) return null
  const filtering = active.length > 0 || excluded.length > 0
  return <section className="label-filter" aria-label="Card label filters">
    <div className="label-filter-heading">
      <div>
        <span className="eyebrow">Labels</span>
        <span className="muted label-summary">Useful labels first · {totalLabels} total</span>
      </div>
      <div className="label-filter-actions">
        {active.length > 1 && <div className="filter-mode" aria-label="Label match mode" role="group">
          <button aria-pressed={mode === 'or'} onClick={() => onModeChange('or')} type="button">Any</button>
          <button aria-pressed={mode === 'and'} onClick={() => onModeChange('and')} type="button">All</button>
        </div>}
        {totalLabels > 12 && <button className="quiet" onClick={() => { setExpanded((current) => !current); setQuery('') }} type="button">{expanded ? 'Show top labels' : `More labels (${totalLabels - 12})`}</button>}
        {filtering && <button className="quiet" onClick={onClear} type="button">Clear filter</button>}
      </div>
    </div>
    {(expanded || query) && <input aria-label="Search labels" className="label-search" maxLength={32} placeholder="Search labels…" type="search" value={query} onChange={(event) => setQuery(event.target.value)} />}
    <div className="label-options">
      {options.map(({ label, count }) => {
        const selected = active.includes(label)
        const omitted = excluded.includes(label)
        return <span className={`label-option${selected ? ' included' : ''}${omitted ? ' excluded' : ''}`} key={label}>
          <button
            aria-label={`Include ${label} (${count} ${count === 1 ? 'card' : 'cards'})`}
            aria-pressed={selected}
            className="label-main"
            onClick={() => onToggleInclude(label)}
            type="button"
          >{label} <strong>{count}</strong></button>
          <button aria-label={`Exclude ${label}`} aria-pressed={omitted} className="label-exclude" onClick={() => onToggleExclude(label)} title={`Exclude ${label}`} type="button">−</button>
        </span>
      })}
      {options.length === 0 && <span className="muted">No labels match “{query}”.</span>}
    </div>
    {filtering && <div className={`filter-result${matches === 0 ? ' empty' : ''}`} role="status">
      {matches === 0 ? 'No cards match this filter.' : `${matches} of ${board.cards.length} cards`}
      {active.length > 0 && <span> Included ({mode === 'or' ? 'any' : 'all'}): {active.join(', ')}</span>}
      {excluded.length > 0 && <span> Excluded: {excluded.join(', ')}</span>}
    </div>}
  </section>
}
