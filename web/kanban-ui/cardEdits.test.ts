import test from 'node:test'
import assert from 'node:assert/strict'
import { cardDraft, cardPatch, checklistPatch, replaceCard, saveCardPatch } from './cardEdits.ts'
import { cardSummary } from './cardSummary.ts'
import type { Card } from './BoardView.tsx'

const card: Card = {
  id: 'fixture', title: 'Draft', status: 'ready', priority: 'p2', blocked: true, labels: ['sample'],
  description: '- [ ] First\n- [ ] Second', comments: [], createdAt: '', updatedAt: '',
}
const today = '2026-09-10'
const conflict = Object.assign(new Error('Description changed'), { status: 409 })

test('metadata-only edits never resubmit a stale checklist or other unchanged fields', () => {
  const base = cardDraft(card)
  assert.deepEqual(cardPatch(base, { ...base }), {})
  assert.deepEqual(cardPatch(base, { ...base, title: 'New title' }), { title: 'New title' })
  assert.deepEqual(cardPatch(base, { ...base, blocked: false, labels: '' }), { blocked: false, labels: [] })
  assert.deepEqual(cardPatch(base, { ...base, labels: ' one, , two ' }), { labels: ['one', 'two'] })
})

test('empty descriptions are guarded in both directions, new cards have no baseline', () => {
  const base = cardDraft({ ...card, description: '' })
  const draft = { ...base, description: 'Now filled' }
  assert.deepEqual(cardPatch(base, draft), { description: draft.description, expectedDescription: '' })
  assert.deepEqual(cardPatch(draft, base), { description: '', expectedDescription: draft.description })
  assert.deepEqual(cardPatch(undefined, draft), { ...draft, labels: card.labels })
})

test('a concurrent insertion cannot redirect a pending toggle to a different task', async () => {
  const patch = checklistPatch(card.description, 1, true, today)!
  const latest = { ...card, description: '- [ ] Inserted\n' + card.description }
  const writes: unknown[] = []
  const result = await saveCardPatch(patch, async input => {
    writes.push(input)
    if (input.expectedDescription !== latest.description) throw conflict
    return { ...latest, ...input }
  }, async () => latest)
  assert.equal(result.conflict, true)
  assert.equal(result.card, latest)
  assert.deepEqual(writes, [{ description: '- [ ] First\n- [x] Second ✅ ' + today, expectedDescription: card.description }])
  assert.equal(cardSummary(result.card.description).completed, 0)
  const retry = checklistPatch(result.card.description, 2, true, today)!
  assert.equal(retry.expectedDescription, latest.description)
  assert.equal(retry.description, '- [ ] Inserted\n- [ ] First\n- [x] Second ✅ ' + today)
})

test('failed saves preserve the draft and its baseline until explicit reconciliation', async () => {
  const base = cardDraft(card)
  const draft = { ...base, title: 'Unsent', description: base.description + '\nNotes' }
  const patch = cardPatch(base, draft)
  const latest = { ...card, description: '- [x] First\n- [ ] Second', assignee: 'Elsewhere' }
  const result = await saveCardPatch(patch, async () => { throw conflict }, async () => latest)
  assert.equal(result.conflict, true)
  assert.equal(cardPatch(base, draft).expectedDescription, card.description)
  assert.equal(draft.description, card.description + '\nNotes')
  const reviewed = { ...base, description: result.card.description }
  assert.deepEqual(cardPatch(reviewed, { ...draft, description: reviewed.description }), { title: 'Unsent' })
  assert.deepEqual(cardPatch(reviewed, draft), { ...patch, expectedDescription: latest.description })
})

test('failed requests and missing cards never trigger unguarded retries', async () => {
  const patch = checklistPatch(card.description, 0, true, today)!
  const offline = new Error('Offline')
  await assert.rejects(saveCardPatch(patch, async () => { throw offline }, async () => assert.fail()), offline)
  await assert.rejects(saveCardPatch(patch, async () => { throw conflict }, async () => undefined), conflict)
  await assert.rejects(saveCardPatch({ title: 'Only' }, async () => { throw conflict }, async () => assert.fail()), conflict)
})

test('a fresh server response supplies the next baseline and updates only the matching compact card', async () => {
  const other = { ...card, id: 'other' }
  const board = { cards: [other, card] }
  const latest = { ...card, description: '- [x] First\n- [ ] Second', comments: [{ id: '1', body: 'Evidence', author: 'Reader', createdAt: '' }] }
  const result = await saveCardPatch(checklistPatch(card.description, 0, true, today)!, async () => latest, async () => assert.fail())
  assert.equal(result.conflict, false)
  const updated = replaceCard(board, result.card)
  assert.equal(updated.cards[0], other)
  assert.equal(updated.cards[1], latest)
  assert.equal(board.cards[1], card)
  assert.equal(checklistPatch(updated.cards[1].description, 1, true, today)?.expectedDescription, latest.description)
  const archived = replaceCard({ ...updated, focusCardId: latest.id }, { ...latest, status: 'done' })
  assert.deepEqual(archived.cards, [other])
  assert.equal(archived.focusCardId, '')
})

test('long Markdown preserves ordered and quoted task positions, line endings and code samples', () => {
  const prefix = ['# Trial', 'a'.repeat(4400), '~~~', '- [ ] Example', 'b'.repeat(4400), '~~~'].join('\r\n')
  const body = prefix + '\r\n> > 2) [ ] **Nested**\r\n3. [x] Done\r\n'
  assert.equal(cardSummary(body).total, 2)
  assert.equal(cardSummary(body).next, 'Nested')
  const patch = checklistPatch(body, 6, true, today)!
  assert.equal(patch.description, prefix + '\r\n> > 2) [x] **Nested** ✅ ' + today + '\r\n3. [x] Done\r\n')
  assert.equal(checklistPatch(patch.description, 6, false, today)?.description, body)
  assert.equal(checklistPatch(body, 1, true, today), null)
  assert.equal(checklistPatch('- [z] Unsupported', 0, true, today), null)
})
