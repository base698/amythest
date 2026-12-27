import type { Card } from './BoardView.tsx'
import { toggleTaskLine } from './markdown.ts'

type CardDraft = Required<Pick<Card, 'title' | 'description' | 'dueDate' | 'milestone' | 'priority' | 'status' | 'assignee' | 'agent' | 'blocked'>> & { labels: string }

export function cardDraft(card?: Card): CardDraft {
  return {
    title: card?.title ?? '',
    description: card?.description ?? '',
    dueDate: card?.dueDate ?? '',
    milestone: card?.milestone ?? '',
    priority: card?.priority || 'p2',
    status: card?.status || 'triage',
    assignee: card ? card.assignee ?? '' : 'Hermes',
    agent: card?.agent ?? '',
    blocked: Boolean(card?.blocked),
    labels: card?.labels?.join(', ') ?? '',
  }
}

export type CardPatch = Partial<Omit<CardDraft, 'labels'> & { labels: string[]; expectedDescription: string }>

function beadEdit(card: Card, patch: CardPatch) {
  const { title, description, dueDate, priority, expectedDescription, ...other } = patch
  if (Object.keys(other).length) throw new Error('Only title, description, due date and priority can be edited here.')
  if (expectedDescription !== undefined && expectedDescription !== card.description) throw new Error('The description changed. Refresh and review this bead.')
  if (title !== undefined && !title.trim()) throw new Error('Enter a title.')
  return { action: 'edit', title, description, dueDate, priority: priority === undefined ? undefined : Number(priority.slice(1)) }
}

// The boards endpoint only projects Strand data. Keep the exact version
// from the displayed card and send just the edited fields to its source.
export async function saveBeadCard(url: string, card: Card, input: { patch: CardPatch } | { comment: string }, csrf: string) {
  const source = card.bead
  const expected = 'comment' in input ? source?.discussion : source?.content
  if (!source?.id || !source.revision || !expected) throw new Error('Refresh Focus to load the latest bead version.')
  const target = { bead: source.id, revision: source.revision, expected }
  const change = 'comment' in input ? { action: 'comment', text: input.comment } : beadEdit(card, input.patch)
  const response = await fetch(url + '?response=card', {
    method: 'POST', credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
    body: JSON.stringify({ ...target, ...change }),
  })
  if (response.status === 409) throw new Error('This bead changed. Your draft is still here. Close the card and refresh Focus to review the latest version.')
  if (!response.ok) throw new Error((await response.text()).trim().replace(/^invalid area operation: /, '') || 'Could not save the bead.')
  const saved: Card = await response.json()
  if (saved.id !== card.id || saved.bead?.id !== source.id) throw new Error('Refresh Focus to check the saved bead.')
  return { card: saved, conflict: false }
}

// Compare to the snapshot taken on entering Edit. A later server response
// (e.g. a conflict) must never silently become the draft's write baseline.
export function cardPatch(base: CardDraft | undefined, draft: CardDraft): CardPatch {
  const patch: CardPatch = {}
  for (const key of Object.keys(draft) as (keyof CardDraft)[]) {
    if (base && draft[key] === base[key]) continue
    if (key === 'labels') patch.labels = draft.labels.split(',').map(value => value.trim()).filter(Boolean)
    else Object.assign(patch, { [key]: draft[key] })
  }
  if (base && patch.description !== undefined) patch.expectedDescription = base.description
  return patch
}

export function checklistPatch(description: string, line: number, checked: boolean, today: string) {
  const next = toggleTaskLine(description, line, checked, today)
  if (description === next) return null
  return { description: next, expectedDescription: description }
}

// Never replay a line number against a new description. Even the same line
// number could now identify a different task.
export async function saveCardPatch(
  patch: CardPatch,
  write: (patch: CardPatch) => Promise<Card>,
  readLatest: () => Promise<Card | undefined>,
) {
  try {
    return { card: await write(patch), conflict: false }
  } catch (error) {
    if (patch.expectedDescription === undefined || !(error instanceof Error && 'status' in error && error.status === 409)) throw error
    const card = await readLatest()
    if (!card) throw error
    return { card, conflict: true }
  }
}

export function replaceCard<T extends { cards: Card[]; focusCardId?: string }>(board: T, updated: Card): T {
  const cards = updated.status === 'done'
    ? board.cards.filter(card => card.id !== updated.id)
    : board.cards.map(card => card.id === updated.id ? updated : card)
  if (updated.status === 'done' && board.focusCardId === updated.id) return { ...board, cards, focusCardId: '' }
  return { ...board, cards }
}
