import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import test from 'node:test'
import { buildSync } from 'esbuild'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import type { PickerView, Ref } from './strandPicker.ts'
import { cardRef, pairing, relation, selectionKey } from './strandPairing.ts'

const fixture = new URL('../../internal/strand/pairing/testdata/picker.json', import.meta.url)
const example = () => {
  const view: PickerView = JSON.parse(readFileSync(fixture, 'utf8'))
  return { spaces: view.spaces, view, projects: [{ alias: 'a', project_id: 'alpha' }, { alias: 'b', project_id: 'beta' }] }
}
const { outputFiles } = buildSync({
  absWorkingDir: import.meta.dirname, entryPoints: ['StrandPairing.tsx'], outdir: '.',
  bundle: true, platform: 'node', packages: 'external', jsx: 'automatic', write: false,
})
const mod = { exports: {} }
Object.assign(globalThis, { window: { location: { pathname: '/notes/kanban/' } } })
new Function('require', 'module', outputFiles.find(f => f.path.endsWith('.js'))!.text)(createRequire(import.meta.url), mod)
const { StrandPairingCard } = mod.exports as typeof import('./StrandPairing.tsx')
const render = (data: ReturnType<typeof example> | Omit<ReturnType<typeof example>, 'view'>, bead?: Ref) =>
  renderToStaticMarkup(createElement(StrandPairingCard, { pairing: pairing(data), bead, preview: async () => assert.fail() }))

test('a card shares the exact pairing and never the private draft', () => {
  const data = example(), p = pairing(data)
  assert.deepEqual(p.current?.selection, { revision: 'sample', space: { machine: 'desk', id: 'studio' },
    graph: { project_id: 'alpha', bead: 'wg-1' }, bead: { project_id: 'alpha', bead: 'wg-2' } })
  assert.ok(!JSON.stringify(p).includes(data.view.current!.draft))
  const html = render(data, p.current!.selection.bead)
  for (const text of ['studio on desk', 'Compiler', 'alpha / wg-1', 'Precedence', 'alpha / wg-2', 'Preview route']) assert.ok(html.includes(text), text)
  assert.doesNotMatch(html, /nested expression|textarea|Launch preview|type="submit"/)
})

test('identity needs the project ID and bead, not a matching bead ID or title', () => {
  const p = pairing(example())
  assert.deepEqual(cardRef(p, 'a', 'wg-2', 'alpha'), { project_id: 'alpha', bead: 'wg-2' })
  assert.equal(cardRef(p, 'a', 'wg-2', 'beta'), undefined)
  assert.equal(cardRef(p, 'alpha', 'wg-2'), undefined)
  assert.equal(cardRef(p, 'a', ''), undefined)
  assert.equal(relation(p, { project_id: 'alpha', bead: 'wg-2' }), 'selected')
  assert.equal(relation(p, { project_id: 'alpha', bead: 'wg-3' }), 'inside')
  assert.equal(relation(p, { project_id: 'beta', bead: 'wg-2' }), 'outside')
})

test('only the selected bead offers a preview; every other state says why', () => {
  const data = example()
  const inside = render(data, { project_id: 'alpha', bead: 'wg-3' })
  assert.match(inside, /isn’t selected/)
  const outside = render(data, { project_id: 'beta', bead: 'wg-2' })
  assert.match(outside, /isn’t in the paired Strand/)
  const unlinked = render(data)
  assert.match(unlinked, /isn’t linked to a bead/)
  const { view, ...none } = data
  const unselected = render(none)
  assert.match(unselected, /None selected/)
  view.graphs[0].stale = true
  const stale = render(data, { project_id: 'alpha', bead: 'wg-2' })
  assert.match(stale, /saved bead is unavailable/)
  for (const html of [inside, outside, unlinked, unselected, stale]) assert.doesNotMatch(html, /Preview route/)
})

test('a new revision, workspace or bead is a different preview', () => {
  const s = pairing(example()).current!.selection
  const keys = [s, { ...s, revision: 'next' }, { ...s, space: { machine: 'lab', id: 'studio' } }, { ...s, bead: s.graph }].map(selectionKey)
  assert.equal(new Set(keys).size, 4)
})
