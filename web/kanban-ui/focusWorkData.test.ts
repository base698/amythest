import { test } from 'node:test'
import assert from 'node:assert/strict'
import { dailyWork, workDay } from './focusWorkData.ts'
import type { Artifact, Document } from './Work'

test('Focus uses the viewer’s calendar day across a clock change', () => {
  const previous = process.env.TZ
  try {
    process.env.TZ = 'America/New_York'
    assert.deepEqual(workDay('2026-03-08'), {after:'2026-03-08T05:00:00.000Z', before:'2026-03-09T04:00:00.000Z'})
    assert.equal(workDay('2026-02-29'), undefined)
  } finally {
    if (previous === undefined) delete process.env.TZ
    else process.env.TZ = previous
  }
})

test('Focus groups work by project, deduplicates commits and keeps inputs out of the review', () => {
  const commit: Artifact = {
    project:'Release', id:'1', ref:'a'.repeat(40), kind:'commit', identity_key:'commit:github.com/test/release:' + 'a'.repeat(40),
    title:'Unify navigation', created_at:'2026-12-17T21:00:00Z', run_id:'repo', attribution:'branch', media_hash:'',
    available:false, remote_path:'', link_id:'l1', card_id:'', featured:false,
  }
  const tab: Document = { project:'Release', key:'one', kind:'herdr', run_id:'r', title:'Navigation', body:'wg-1', created_at:'2026-12-17T19:00:00Z' }
  const groups = dailyWork({
    artifacts:[{...commit, run_id:'r', attribution:'suggested', project:'Work'}, commit, {...commit, id:'2', input:true}],
    documents:[tab, {...tab, key:'two'}, {...tab, key:'three', project:'Robot'}, {...tab, key:'four', kind:'chat'}],
  })
  assert.deepEqual([...groups.keys()], ['Release', 'Robot'])
  const rows = groups.get('Release')!
  assert.deepEqual(rows.map(row => row.title), ['Unify navigation', 'Navigation'])
  assert.equal(rows[0].url, 'https://github.com/test/release/commit/' + commit.ref)
  assert.equal(rows[1].bead, 'wg-1')
})
