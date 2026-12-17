import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import test from 'node:test'
import { buildSync } from 'esbuild'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { projectBeads, type Bead } from './strandViews.ts'

// Compile TSX in memory. Give mount.ts a synthetic page location.
const { outputFiles } = buildSync({
  absWorkingDir: import.meta.dirname, entryPoints: ['StrandGraph.tsx'], outdir: '.',
  bundle: true, platform: 'node', packages: 'external', jsx: 'automatic', write: false,
})
const mod = { exports: {} }
new Function('require', 'module', 'window', outputFiles.find(file => file.path.endsWith('.js'))!.text)(
  createRequire(import.meta.url), mod, { location: { pathname: '/notes/kanban/_strand' } })
const { StrandGraph } = mod.exports as typeof import('./StrandGraph.tsx')

const task = (id: string, fields: Partial<Bead> = {}): Bead => ({
  id, title: 'Task ' + id, type: 'task', status: 'open', column: 'ready', priority: 2, ...fields,
})
const started = { status: 'in_progress', column: 'in_progress' } as const

function render(beads: Bead[]) {
  const tree = projectBeads(beads, new Map())
  return renderToStaticMarkup(createElement(StrandGraph, {
    project: 'demo', zoom: 100, scope: '', beads: tree.ordered, selection: '', drafts: new Map(), tree,
    onSelect: () => assert.fail(), onDrill: () => assert.fail(),
  }))
}
function node(html: string, id: string) {
  const [, button] = html.match(new RegExp(`(<button[^>]+data-card-id="${id}".*?</button>)`)) || assert.fail('No node ' + id)
  const [, state, label] = button.match(/class="strand-lamp" data-state="(\w+)">([^<]*)</) || assert.fail('No label on ' + id)
  return { state, label, name: button.match(/aria-label="([^"]*)"/)?.[1] }
}

// A snapshot records task status. It cannot tell whether an agent is running.
test('a started task shows its published status', () => {
  const html = render([task('leaf', started), task('next'), task('parent', started), task('child', { parent: 'parent' })])
  assert.deepEqual(node(html, 'leaf'), { state: 'in_progress', label: 'In progress', name: undefined })
  assert.deepEqual(node(html, 'parent'), { state: 'in_progress', label: 'In progress', name: 'Open Task parent, In progress' })
  assert.equal(node(html, 'next').label, 'Ready')
  assert.doesNotMatch(html, /working/i)
})

test('a parent counts started tasks at every depth as in progress', () => {
  const html = render([
    task('root', { type: 'epic' }), task('one', { parent: 'root', ...started }),
    task('inner', { parent: 'root' }), task('two', { parent: 'inner', ...started }), task('idle', { parent: 'inner' }),
    task('hold', { type: 'epic' }), task('three', { parent: 'hold', ...started }), task('stuck', { parent: 'hold', blocked: true }),
  ])
  const root = node(html, 'root')
  assert.deepEqual([root.state, root.label], ['in_progress', '2 in progress'])
  assert.match(root.name || '', /^Open Task root, 2 in progress(,|$)/)
  assert.equal(node(html, 'inner').label, '1 in progress')
  // Waiting still comes first.
  assert.deepEqual([node(html, 'hold').state, node(html, 'hold').label], ['waiting', '1 waiting'])
  assert.doesNotMatch(html, /working/i)
})
