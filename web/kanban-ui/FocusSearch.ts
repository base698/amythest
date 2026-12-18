import { createElement, useEffect, useRef, useState } from 'react'
import { searchCards } from './cardSearch.ts'
import { boardLabel } from './boardOrganization.ts'
import { FocusTasksSection, type FocusBoard, type VaultTask } from './focusExperience.ts'
import type { Card } from './BoardView.tsx'

export function searchFocusCards(boards: FocusBoard[], query: string) {
  return boards.flatMap(board => board.cards
    .filter(card => searchCards([{ ...card, labels: [...(card.labels ?? []), board.name, boardLabel(board)] }], query).length > 0)
    .map(card => ({ board, card })))
}

export function searchFocusTasks(tasks: VaultTask[], query: string): VaultTask[] {
  return tasks.filter(task => searchCards([{
    id: task.slug, title: task.text, description: task.path, labels: task.tags,
    milestone: task.due,
  }], query).length > 0)
}

export interface NoteSearchResult {
  slug: string
  title: string
  url?: string
  project?: string
  kind?: string
  archived?: boolean
}

export function noteSearchPath(base: string, note: NoteSearchResult): string {
  // Only relative links under the notes mount may come from search results.
  const target = note.url && !/^(?:[a-z]+:|\/|\\)/i.test(note.url) && !note.url.split(/[/?#]/).includes('..')
    ? note.url : note.slug.split('/').map(encodeURIComponent).join('/')
  return `${base.endsWith('/') ? base : base + '/'}${target}`
}

export async function searchNotes(base: string, query: string, signal: AbortSignal, request: typeof fetch = fetch, includeArchived = false, kind: 'note' | 'work' | 'bead' = 'note'): Promise<NoteSearchResult[]> {
  const response = await request(`${base.endsWith('/') ? base : base + '/'}api/search?kind=${kind}&q=${encodeURIComponent(query)}${includeArchived ? '&include_archived=1' : ''}`, {
    credentials: 'same-origin', signal,
  })
  if (!response.ok) throw new Error(response.status === 401 ? 'Sign in again to search notes.' : 'Could not search Amythest. Try again.')
  return (await response.json()) ?? []
}

export function FocusSearchField({ query, onChange }: { query: string; onChange: (value: string) => void }) {
  const inputRef = useRef<HTMLInputElement>(null)
  useEffect(() => {
    function shortcut(event: KeyboardEvent) {
      if (document.querySelector('[role="dialog"]')) return
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        inputRef.current?.focus()
        inputRef.current?.select()
        inputRef.current?.scrollIntoView({ block: 'center' })
      }
    }
    document.addEventListener('keydown', shortcut)
    return () => document.removeEventListener('keydown', shortcut)
  }, [])

  return createElement('div', { className: 'home-search focus-field', role: 'search', 'aria-label': 'Search Focus' },
    createElement('input', {
      ref: inputRef, type: 'search', value: query, maxLength: 200,
      placeholder: 'Search Focus', 'aria-label': 'Search cards, tasks and notes',
      title: 'Search cards, tasks and notes (⌘K or Ctrl+K)',
      onChange: (event: { target: HTMLInputElement }) => onChange(event.target.value),
      onKeyDown: (event: { key: string; preventDefault: () => void }) => {
        if (event.key === 'Escape') { event.preventDefault(); onChange('') }
      },
    }),
    query ? createElement('button', { type: 'button', 'aria-label': 'Clear search',
      onClick: () => { onChange(''); inputRef.current?.focus() } }, '×') : createElement('kbd', null, '⌘K'),
  )
}

export function FocusSearch({ query, notesBase, boards, tasks, busy, taskError, onOpen, onOpenTask, onCompleteTask }: {
  query: string; notesBase: string; boards: FocusBoard[]; tasks: VaultTask[];
  busy: boolean; taskError: string; onOpen: (board: string, card: Card) => void;
  onOpenTask: (task: VaultTask) => void; onCompleteTask: (task: VaultTask) => void;
}) {
  const [notes, setNotes] = useState<NoteSearchResult[]>([])
  const references = notes.filter(n => n.kind === 'work' || n.kind === 'bead')
  const matches = notes.filter(n => !n.kind || n.kind === 'note')
  const [noteError, setNoteError] = useState('')
  const [loading, setLoading] = useState(false)
  const [includeArchived, setIncludeArchived] = useState(false)
  const term = query.trim()
  const cards = term ? searchFocusCards(boards, term) : []
  const matchingTasks = term ? searchFocusTasks(tasks, term) : []

  useEffect(() => {
    const controller = new AbortController()
    setNotes([])
    setNoteError('')
    setLoading(Boolean(term))
    if (!term) return () => controller.abort()
    const timer = setTimeout(() => {
      // Each source gets its own result limit so a busy repository can't
      // push all the notes (or a matching bead) out of Focus.
      const kinds = /(?:^|\s)type:\S/.test(term) ? ['note'] as const : ['note', 'work', 'bead'] as const
      void Promise.all(kinds.map(kind => searchNotes(notesBase, term, controller.signal, fetch, includeArchived, kind))).then(results => {
        if (!controller.signal.aborted) setNotes(results.flat())
      }).catch(error => {
        if (!controller.signal.aborted) setNoteError(error instanceof Error ? error.message : 'Could not search Amythest.')
      }).finally(() => {
        if (!controller.signal.aborted) setLoading(false)
      })
    }, 150)
    return () => { clearTimeout(timer); controller.abort() }
  }, [notesBase, term, includeArchived])

  return createElement('div', { className: 'focus-search' },
    term ? createElement('div', { className: 'focus-search-results' },
      createElement('p', { role: 'status', className: 'muted' }, `${cards.length} card${cards.length === 1 ? '' : 's'} · ${matchingTasks.length} task${matchingTasks.length === 1 ? '' : 's'}${loading ? ' · Searching…' : ` · ${references.length} in work and beads · ${matches.length} note${matches.length === 1 ? '' : 's'}`}`),
      createElement('section', { className: 'focus-section', 'aria-label': 'Matching cards' },
        createElement('h2', null, 'Cards'),
        cards.length ? createElement('div', { className: 'focus-review-list' }, cards.map(({ board, card }) =>
          createElement('button', { key: `${board.name}:${card.id}`, className: 'focus-review-card', type: 'button', disabled: busy, onClick: () => onOpen(board.name, card) },
            createElement('span', { className: 'focus-board-name' }, boardLabel(board)),
            createElement('strong', null, card.title),
            card.description ? createElement('span', { className: 'focus-review-description' }, card.description) : null,
          ),
        )) : createElement('p', { className: 'muted' }, busy ? 'Loading cards…' : 'No matching cards.'),
      ),
      createElement(FocusTasksSection, { notesBase, tasks: matchingTasks, busy, error: taskError, onOpen: onOpenTask, onComplete: onCompleteTask, emptyMessage: 'No matching open tasks.' }),
      references.length ? createElement('section', { className: 'focus-section', 'aria-label': 'Matching work and beads' },
        createElement('h2', null, 'Work and beads'),
        createElement('div', { className: 'focus-note-results' }, references.map(hit =>
          createElement('a', { key: hit.url, href: noteSearchPath(notesBase, hit), className: 'focus-review-card' },
            createElement('strong', null, hit.title || hit.slug),
            createElement('span', {className:'focus-review-description'}, [hit.project, hit.kind].filter(Boolean).join(' · ')),
          ))),
      ) : null,
      createElement('section', { className: 'focus-section', 'aria-label': 'Matching notes' },
        createElement('div', { className: 'focus-section-heading' },
          createElement('h2', null, 'Notes'),
          createElement('label', { className: 'focus-search-archived' },
            createElement('input', { type: 'checkbox', checked: includeArchived, onChange: (event: { target: HTMLInputElement }) => setIncludeArchived(event.target.checked) }),
            'Include archived notes',
          ),
        ),
        noteError ? createElement('p', { className: 'focus-inline-error', role: 'alert' }, noteError) : null,
        loading ? createElement('p', { className: 'muted' }, 'Searching…') : matches.length
          ? createElement('div', { className: 'focus-note-results' }, matches.map((note, index) => createElement('a', { key: `${note.slug}:${index}`, href: noteSearchPath(notesBase, note), className: 'focus-review-card' },
              createElement('strong', null, note.title, note.archived ? createElement('span', { className: 'archived-board-badge' }, 'Archived') : null), createElement('span', { className: 'focus-review-description' }, [note.kind, note.slug].filter(Boolean).join(' · ')),
            )))
          : !noteError ? createElement('p', { className: 'muted' }, 'No matching notes.') : null,
      ),
    ) : null,
  )
}
