import test from 'node:test'
import assert from 'node:assert/strict'
import {entries, attach, beadURL} from './noteBeads.ts'

const target = {project:'Code & docs',bead:'id/23?',title:'[Launch](next)\n<draft>'}
const sample = '## How it works\n- ignore\n## Doing\r\n- [ ] **Ship** tomorrow ^tag  \r\n- [x] past\n~~~\n- sample\n~~~\n## Closed recently\n- history'

test('Open Loops offers unfinished entries and keeps physical line numbers', () => {
  assert.deepEqual(entries(sample,true), [{line:3,title:'Ship',section:'Doing',linked:false}])
  assert.equal(entries(sample,false).length,3)
})
test('links preserve the exact line, metadata, markup and mount', () => {
  assert.equal(beadURL('/notes/',target),'/notes/kanban/_strand?project=Code+%26+docs&view=board&bead=id%2F23%3F')
  const changed = attach(sample,3,'/notes',target)
  assert.equal(changed,sample.replace('tomorrow','tomorrow · [Launch (next) draft](' + beadURL('/notes/',target) + ')'))
  assert.equal(attach(changed,3,'/notes',target),changed)
  assert.equal(entries(changed,true)[0].linked,true)
  assert.throws(()=>beadURL('//elsewhere',target))
})
test('a daily log can append once without rewriting the previous entries', () => {
  const updated=attach('Hello',-1,'/',target)
  assert.ok(updated.startsWith('Hello\n- ['))
  assert.equal(attach(updated,-1,'/',target),updated)
})
