import test from 'node:test'
import assert from 'node:assert/strict'
import { cardSummary } from './cardSummary.ts'

test('board and detail report the first open nested task and count actual checkboxes', () => {
  const body = [
    '### Scope',
    'Build **one** [prototype](https://example.org).',
    '- [x] Draft',
    '  - [ ] Compare *both* views',
    '- [ ] Publish',
    '~~~',
    '- [ ] An example only',
    '~~~',
  ].join('\n')
  assert.deepEqual(cardSummary(body), {
    completed: 1, total: 3, next: 'Compare both views', summary: 'Build one prototype.',
  })
})

test('a finished checklist has no pending step and sparse cards stay quiet', () => {
  assert.deepEqual(cardSummary('- [X] Tested'), { total: 1, completed: 1, next: '', summary: '' })
  assert.equal(cardSummary('').summary, '')
  assert.equal(cardSummary('- Read [evidence](https://example.org)').summary, 'Read evidence')
})

test('a deeply quoted paste cannot stop the board from showing subsequent tasks', () => {
  const summary = cardSummary('>'.repeat(9900) + ' End of quote\n\n- [ ] Next task')
  assert.ok(summary.summary.endsWith('End of quote'))
  assert.equal(summary.total, 1)
  assert.equal(summary.next, 'Next task')
})
