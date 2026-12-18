import assert from 'node:assert/strict'
import test from 'node:test'
import { beadTargets, findTargets } from './beadPicker.ts'
import { strandMounts } from '../kanban-ui/mount.ts'

const sketch = { id: 'abcdefghijkl', rev: 1, title: 'Sketch', updated: '', drawing: true, inbox: 0, applied: 0 }
const row = { title: 'Check navigation', id: 'wg-check', status: 'open', column: 'ready' as const, priority: 2, type: 'task' }
const project = 'Lab'
const library = { project, canvas_project_id: 'private', revision: 'latest', nodes: [
  { ...row, updatedAt: '2026-01-03' }, { ...row, id: 'wg-old', updatedAt: '2026-01-02' },
  { ...row, id: 'wg-run', updatedAt: '2026-01-01' },
  { ...row, id: 'done', status: 'closed' }, { ...row, id: 'gone', archived: true },
] }

test('Canvas resolves the mounted API and ranks exact active beads before recent changes', () => {
  assert.equal(strandMounts('/amythest/canvas/abcdefghijkl').api, '/amythest/kanban')
  const targets = beadTargets(library, undefined, [
    { project: 'Another', bead: 'wg-old', status: 'working' },
    { project, bead: 'wg-run', status: 'working' },
  ], sketch)
  assert.deepEqual(findTargets(targets, '').map(t => t.bead), ['wg-run', 'wg-check', 'wg-old'])
  assert.deepEqual(findTargets(targets, 'LAB navigation wg-ch').map(t => t.bead), ['wg-check'])
  assert.deepEqual(beadTargets({ project, nodes: [row] }, undefined, [], sketch), [])
  assert.deepEqual(beadTargets(library, undefined, [], { ...sketch, card: 'used' }), [])
})

test('only offer cards on their own board and preserve placement', () => {
  const board = { project, nodes: [{ ...row, card: { board: 'lab', id: 'c' } }] }
  assert.equal(beadTargets(board, 'lab', [], sketch)[0].card, 'c')
  assert.deepEqual(beadTargets(board, 'wrong', [], sketch), [])
  assert.deepEqual(beadTargets(board, 'lab', [], { ...sketch, board: 'other' }), [])
})
