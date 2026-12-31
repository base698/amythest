import test from 'node:test'
import assert from 'node:assert/strict'
import { inventory } from './work-agents.ts'
import type { Snapshot } from './Work'

const slot = { collector: 'mac', session_id: 's1', pane: '1', tab: 'Build', project: 'Lab', status: 'idle', binding_version: 0 }
const session = { ...slot, agent: 'Codex', title: 'Build', provider_ref: '', source_project: 'Lab', assigned: false, project_version: 0 }
const data: Snapshot = {
  machines: [{ collector: 'mac', name: 'Studio', online: true, syncing: false }],
  sessions: [session, { ...session, session_id: 'past', status: 'gone' }],
  slots: [slot, { ...slot, collector: 'other', pane: '2', session_id: 's2', status: 'blocked' },
    { ...slot, pane: '3', session_id: 'past', status: 'gone' }],
  projects: [], documents: [], artifacts: [], runs: [],
}

test('inventory keeps ended sessions in history and slots awaiting a first heartbeat visible', () => {
  const { machines, slots, history } = inventory(data, '')
  assert.deepEqual(machines.map(m => m.collector), ['mac', 'other'])
  assert.deepEqual(slots.map(s => [s.session_id, s.agent]), [['s2', 'unknown'], ['s1', 'codex']])
  assert.deepEqual(history.map(s => s.session_id), ['s1', 'past'])
  assert.equal(inventory(data, 'STUDIO codeX lab').slots.length, 1)
  assert.equal(inventory(data, 'Studio blocked').slots.length, 0)
})

test('only a matching live run is active and the slot knows about runs outside the recent window', () => {
  const run = { id: 'active', collector: 'mac', session_id: 's1', project: 'Lab', card_id: '', started_at: '2026-12-30',
    finished_at: '', historical: false, outcome: '', reviewable: true, reviewed_through_version: 0, output_version: 0 }
  const runs = [{ ...run, historical: true }, { ...run, collector: 'other' }, { ...run, finished_at: '2026-12-31' }]
  assert.ok(inventory({ ...data, runs }, '').slots.every(s => !s.run))
  assert.equal(inventory({ ...data, runs: [run] }, '').slots[0].run, 'active')
  assert.equal(inventory({ ...data, slots: [{ ...slot, active_run_id: 'prior' }] }, '').slots[0].run, 'prior')
})
