import test from 'node:test'
import assert from 'node:assert/strict'
import { kanbanMountFromPathname, strandMounts } from './mount.ts'

test('detects the bare mount', () => {
  assert.equal(kanbanMountFromPathname('/kanban'), '/kanban')
  assert.equal(kanbanMountFromPathname('/kanban/'), '/kanban')
  assert.equal(kanbanMountFromPathname('/kanban/proof/1.0'), '/kanban')
})

test('detects a proxied mount under a prefix', () => {
  assert.equal(kanbanMountFromPathname('/notes/kanban'), '/notes/kanban')
  assert.equal(kanbanMountFromPathname('/notes/kanban/proof'), '/notes/kanban')
})

test('a board named kanban does not shift the mount', () => {
  assert.equal(kanbanMountFromPathname('/kanban/kanban'), '/kanban')
})

test('prefixes merely containing the word kanban do not match', () => {
  assert.equal(kanbanMountFromPathname('/kanban-notes/x'), '/kanban')
})

test('Notes opens Strand with clean history paths and the same prefixed API', () => {
  for (const prefix of ['/', '/notes/']) {
    for (const suffix of ['strand', 'strand/', 'strand/boards/demo', 'strand/focus']) {
      assert.deepEqual(strandMounts(prefix + suffix), {
        notes: prefix, api: prefix + 'kanban', app: prefix + 'strand',
        boards: prefix + 'strand/boards', project: prefix + 'strand/',
      })
    }
    assert.equal(strandMounts(prefix + 'kanban/strand').project, prefix + 'kanban/_strand')
  }
})

test('the app root keeps the API and graph routes under the same mount', () => {
  for (const prefix of ['/', '/amythest/', '/private/tools/']) {
    assert.deepEqual(strandMounts(prefix), strandMounts(prefix + 'strand/'))
  }
})
