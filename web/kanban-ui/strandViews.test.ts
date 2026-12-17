import assert from 'node:assert/strict'
import test from 'node:test'
import { cardCanvases } from './CardCanvasData.ts'
import { layoutGraph } from './strandLayout.ts'
import {
  ancestors, asCard, draftConflict, linkError, projectBeads, reaches, strandPath, strandRoute, visibleBeads,
  type Bead, type Drafts, type StrandRoute,
} from './strandViews.ts'

const task = (id: string, fields: Partial<Bead> = {}): Bead => ({
  id, title: id, type: 'task', status: 'open', column: 'ready', priority: 2, ...fields,
})
const blocks = (depends_on_id: string) => ({ type: 'blocks', depends_on_id })
test('board comments stay attached to the same card in Strand', () => {
  const comments = [{ id: 'm1', author: 'Alex', createdAt: '2026-10-12T12:00:00Z', body: 'First' }]
  const row = task('am-k_first', { card: { board: 'studio', id: 'k_first', comments } })
  const { nodes } = projectBeads([row], new Map([[row.id, { title: 'Draft title' }]]))
  assert.deepEqual(asCard(nodes.get(row.id)!).comments, comments)
  assert.deepEqual(asCard(task('plain')).comments, [])
})
const fixture = [
  task('root', { type: 'epic', childProgress: { completed: 1, total: 2 } }),
  task('inner', { type: 'epic', parent: 'root' }),
  task('one', { parent: 'inner', labels: ['Launch'], dependencies: [blocks('two'), blocks('remote')] }),
  task('child', { parent: 'one', column: 'done', status: 'closed' }),
  task('other', { type: 'epic' }),
  task('two', { parent: 'other', dependencies: [{ type: 'discovered-from', depends_on_id: 'one' }] }),
  task('archived', { parent: 'other', type: 'epic', archived: true }),
  task('old', { parent: 'archived', status: 'closed' }),
  task('orphan', { parent: 'missing' }),
]

test('deep links round-trip project and exact IDs independent of names, prefixes and nesting', () => {
  for (const view of ['graph', 'board'] as const) {
    const route: StrandRoute = { project: 'New project / 🎨', scope: 'a/% b?', bead: 'gt.1+&#2', view }
    const url = new URL(strandPath(route), 'https://example.test')
    assert.equal(url.pathname, '/kanban/_strand')
    assert.deepEqual(strandRoute(url), route)
    assert.equal(strandRoute(new URL('/kanban/strand?project=wg', url)), null)
  }
})

test('containment, filtering and dependency direction stay distinct across multiple roots', () => {
  const tree = projectBeads(fixture, new Map())
  assert.deepEqual(tree.children.get('')?.map(n => n.id), ['root', 'other', 'orphan'])
  assert.deepEqual(ancestors(tree.nodes, 'child').map(n => n.id), ['root', 'inner', 'one', 'child'])
  assert.deepEqual(visibleBeads(tree, 'inner', '').map(n => n.id), ['inner', 'one', 'child'])
  assert.deepEqual(visibleBeads(tree, 'inner', 'laUnCh').map(n => n.id), ['one'])
  assert.deepEqual(visibleBeads(tree, 'unavailable', ''), [])
  assert.ok(reaches(tree.nodes, 'one', 'two', 'blocks'))
  assert.ok(!reaches(tree.nodes, 'two', 'one', 'blocks'))
  assert.ok(reaches(tree.nodes, 'child', 'root', 'parent'))
  assert.match(linkError(tree.nodes, fixture[2], 'inner', 'blocks'), /Already/)
  assert.match(linkError(tree.nodes, fixture[2], 'remote', 'blocks'), /Choose/)
  assert.match(linkError(tree.nodes, fixture[2], 'one', 'blocks'), /itself/)
  const more = projectBeads([...fixture, task('three', { dependencies: [blocks('one')] })], new Map())
  assert.match(linkError(more.nodes, fixture[5], 'three', 'blocks'), /cycle/)
  assert.equal(linkError(more.nodes, fixture[5], 'three', 'discovered-from'), '')
})

test('moving a subtree and promoting it in a draft retain identity and recalculate only unarchived work', () => {
  const original = structuredClone(fixture)
  const drafts: Drafts = new Map([['one', { parent: 'other', type: 'epic', description: '- [ ] Draft' }]])
  const { nodes } = projectBeads(fixture, drafts)
  assert.deepEqual(fixture, original)
  assert.equal(nodes.get('root')?.childProgress, undefined)
  assert.deepEqual(nodes.get('other')?.childProgress, { completed: 1, total: 2 })
  assert.equal(nodes.get('child')?.parent, 'one')
  assert.deepEqual(nodes.get('one')?.dependencies, fixture[2].dependencies)
  const card = asCard(nodes.get('one')!)
  assert.equal(card.id, 'one')
  assert.equal(card.description, '- [ ] Draft')
  assert.deepEqual(card.childProgress, { completed: 1, total: 1 })
  assert.equal(projectBeads(fixture, new Map([['one', { parent: '' }]])).nodes.get('one')?.parent, '')
  assert.throws(() => projectBeads(fixture, new Map([['root', { parent: 'inner' }]])), /cycle/)
})

test('a new export can update a different field without silently replacing an edited field or parent', () => {
  const base = { project: 'project', nodes: fixture }, next = structuredClone(base)
  const drafts: Drafts = new Map([['one', { title: 'Preview' }]])
  next.nodes[2].description = 'Updated elsewhere'
  assert.ok(!draftConflict(base, next, drafts))
  next.nodes[2].title = 'New title'
  assert.ok(draftConflict(base, next, drafts))
  drafts.set('one', { parent: 'other' })
  assert.ok(!draftConflict(base, next, drafts))
  next.nodes[4].parent = 'one'
  assert.ok(draftConflict(base, next, drafts))
  next.nodes.splice(2, 1)
  assert.ok(draftConflict(base, next, drafts))
})

test('layout keeps a single node per bead, handles cycles and distinguishes cross-root links', () => {
  const graph = layoutGraph(fixture)
  const coords = [...graph.positions.values()].map(p => JSON.stringify(p))
  assert.equal(new Set(coords).size, fixture.length)
  assert.ok(graph.edges.some(e => e.from === 'two' && e.to === 'one' && e.kind === 'blocks'))
  assert.ok(graph.edges.some(e => e.from === 'one' && e.to === 'two' && e.kind === 'related'))
  assert.ok(!graph.edges.some(e => e.from === 'remote'))
  assert.ok(graph.positions.get('two')!.x < graph.positions.get('one')!.x)
  const cycle = layoutGraph([task('a', { dependencies: [blocks('b')] }), task('b', { dependencies: [blocks('a')] })])
  assert.equal(cycle.edges.length, 2)
  assert.ok(cycle.edges.every(e => !/NaN/.test(cycle.path(e))))
})

test('an issue ID matching a board card cannot inherit its Canvas placement', () => {
  const at = { board: '', card: 'wg-1' }
  const canvas = { ...at, id: 'abcdefghijkl', title: 'Sketch', rev: 1, updated: '', drawing: true, applied: 0, inbox: 0 }
  const read = (text: string) => cardCanvases([canvas], at, text, 'https://test.local/kanban/_strand', '/', [], true)
  assert.equal(read('').linked.length, 0)
  assert.equal(read('/canvas/abcdefghijkl').linked.length, 1)
})
