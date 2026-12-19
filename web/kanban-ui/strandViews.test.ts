import assert from 'node:assert/strict'
import test from 'node:test'
import { cardCanvases } from './CardCanvasData.ts'
import { layoutGraph, levelOwner, workgraphScene } from './strandLayout.ts'
import {
  ancestors, asCard, draftConflict, linkedBoard, linkedGraph, linkError, projectBeads, reaches, strandPath, strandRoute, visibleBeads, waitSummary,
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

test('an enclosing epic stays addressable but never connects unrelated cards', () => {
  const root = task('board', { type: 'epic' })
  const a = task('first', { parent: root.id, card: { board: 'one', id: 'a' } })
  const b = task('second', { parent: root.id, card: { board: 'one', id: 'b' }, blocked: true })
  const tree = projectBeads([root, a, b], new Map())
  assert.equal(tree.root?.id, 'board')
  assert.deepEqual(visibleBeads(tree, '', '').map(n => n.id), ['first', 'second'])
  assert.deepEqual(layoutGraph(tree.ordered).edges, [])
  assert.equal(tree.activity.get(root.id)?.waiting, 1)
  assert.match(waitSummary(b, tree.nodes), /original card/)
  assert.equal(visibleBeads(projectBeads([root], new Map()), '', '').length, 1)
  const link = { project: 'Build', bead: 'step', title: 'Step', state: 'open' }
  a.related = [link]
  assert.equal(linkedGraph({ project: 'List', nodes: [a, b] }), 'Build')
  b.related = [{ ...link, project: 'Another' }]
  assert.equal(linkedGraph({ project: 'List', nodes: [a, b] }), undefined)
  const route: StrandRoute = { project: 'List', source: 'Build', scope: 'outline', bead: 'step', view: 'graph' }
  assert.deepEqual(strandRoute(new URL(strandPath(route), 'https://example.test')), route)
})

test('a graph offers a shortcut only to one distinct configured board', () => {
  const bindings = new Map([['List', 'demo'], ['Second', 'other']])
  const target = (project: string) => task(project, { related: [{ project, bead: 'card', title: 'Card', state: 'open' }] })
  const graph = { project: 'Build', nodes: [target('Unbound')] }
  assert.equal(linkedBoard(graph, bindings), undefined)
  graph.nodes.push(target('List'), { ...target('List'), id: 'another' })
  assert.equal(linkedBoard(graph, bindings), 'List')
  graph.nodes.push(target('Second'))
  assert.equal(linkedBoard(graph, bindings), undefined)
})

test('workgraph handoffs fold onto immediate branches and drill back to their tasks', () => {
  const group = (id: string, parent?: string) => task(id, { type: 'epic', workgraph: true, parent })
  const first = task('first', { parent: 'build', title: 'Assemble' })
  const last = task('last', { parent: 'check', blocked: true, inputs: ['build'], waiting: [{ kind: 'approval', bead: 'build' }] })
  const other = task('other', { parent: 'check', inputs: ['build'], dependencies: [blocks('last')] })
  const tree = projectBeads([group('root'), group('build', 'root'), first, group('check', 'root'), last, other], new Map())
  const list = visibleBeads(tree, '', '')
  const scene = workgraphScene(tree, '', '', list, false)
  assert.deepEqual(scene.beads.map(n => n.id), ['build', 'check'])
  assert.deepEqual(layoutGraph(scene.beads).edges, [{ from: 'build', to: 'check', type: 'handoff', kind: 'handoff' }])
  const deep = workgraphScene(tree, '', 'last', list, false)
  assert.equal(deep.scope, 'check')
  assert.deepEqual(deep.beads.map(n => n.id), ['last', 'other'])
  assert.equal(layoutGraph(deep.beads).edges[0].kind, 'blocks')
  assert.equal(waitSummary(last, tree.nodes), 'Approval unconfirmed build')
  assert.equal(tree.activity.get('check')?.waiting, 1)
  assert.equal(tree.activity.get('root')?.waiting, 1)
  assert.equal(workgraphScene(tree, '', '', [last], true).beads[0].id, 'last')
  assert.deepEqual(tree.nodes.get('last')!.inputs, ['build'])
})

test('a workgraph shows one level for any parent and follows a deeper selection', () => {
  const tree = projectBeads([
    task('root', { type: 'epic', workgraph: true }), task('epic', { type: 'epic', parent: 'root' }),
    task('step', { parent: 'epic' }), task('part', { parent: 'step' }), task('leaf', { parent: 'root' }),
  ], new Map())
  const owner = (scope: string, selected = '') => levelOwner(tree, scope, selected)?.id
  assert.equal(owner(''), 'root')
  assert.equal(owner('', 'epic'), 'root')
  assert.equal(owner('', 'part'), 'step')
  assert.equal(owner('epic'), 'epic')
  assert.equal(owner('epic', 'epic'), 'epic')
  assert.equal(owner('epic', 'leaf'), 'epic')
  assert.equal(owner('missing'), undefined)
  const list = visibleBeads(tree, 'epic', '')
  assert.deepEqual(workgraphScene(tree, 'epic', '', list, false).beads.map(n => n.id), ['step'])
  // The same projection works without Herdr metadata.
  const flat = projectBeads(fixture, new Map())
  assert.equal(levelOwner(flat, 'inner', 'child')?.id, 'one')
  assert.deepEqual(workgraphScene(flat, 'inner', '', visibleBeads(flat, 'inner', ''), false).beads.map(n => n.id), ['one'])
  const top = workgraphScene(flat, '', '', visibleBeads(flat, '', ''), false)
  assert.deepEqual(top.beads.map(n => n.id), ['root', 'other', 'orphan'])
  assert.equal(top.beads[0].dependencies?.[0].depends_on_id, 'other')
  assert.deepEqual(workgraphScene(flat, 'inner', '', visibleBeads(flat, 'inner', ''), true).beads.map(n => n.id), ['inner', 'one', 'child'])
})

test('session lineage fans out without blocking or counting documents as tasks', () => {
  const outputs = [{ path: 'demo.md', size: 23 }]
  const base = task('controller', { outputs })
  const helper = (id: string) => task(id, { dependencies: [{ type: 'discovered-from', depends_on_id: base.id }], outputs })
  const nodes = [base, task('independent', { outputs }), helper('a'), helper('b')]
  const graph = layoutGraph(nodes)
  assert.equal(graph.edges.length, 2)
  assert.ok(graph.edges.every(e => e.kind === 'related'))
  assert.ok(graph.positions.get('independent')!.y < graph.positions.get('a')!.y)
  assert.ok(graph.positions.get('controller')!.x < graph.positions.get('b')!.x)
  assert.equal(graph.positions.size, nodes.length)
  assert.equal(new Set([...graph.positions.values(), ...graph.outputs.values()].map(p => JSON.stringify(p))).size, 8)
  for (const [from, point] of graph.outputs) {
    assert.ok(point.x > graph.positions.get(from)!.x)
    assert.doesNotMatch(graph.path({ from, to: from }, true), /NaN/)
  }
})
