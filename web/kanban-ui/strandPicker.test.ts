import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import test from 'node:test'
import { buildSync } from 'esbuild'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import {
  canJump, change, matchesPreview, refKey, rows, selected, spaceKey,
  type Jump, type PickerView, type Preview,
} from './strandPicker.ts'

const fixture = new URL('../../internal/strand/pairing/testdata/picker.json', import.meta.url)
const example = (): PickerView => JSON.parse(readFileSync(fixture, 'utf8'))
const { outputFiles } = buildSync({
  absWorkingDir: import.meta.dirname, entryPoints: ['StrandPicker.tsx'], outdir: '.',
  bundle: true, platform: 'node', packages: 'external', jsx: 'automatic', write: false,
})
const mod = { exports: {} }
new Function('require', 'module', outputFiles.find(f => f.path.endsWith('.js'))!.text)(createRequire(import.meta.url), mod)
const { StrandPicker } = mod.exports as typeof import('./StrandPicker.tsx')
function render(view: PickerView, jump?: Jump) {
  return renderToStaticMarkup(createElement(StrandPicker, {
    view, jump, allowOverride: true, onUseRoute: async () => assert.fail(),
    onChange: async () => assert.fail(), onPreview: async () => assert.fail(),
  }))
}

test('Go view has stable recent, pinned and all lists despite duplicate titles and bead IDs', () => {
  const v = example()
  const [a, b, nested] = v.graphs
  v.graphs.reverse()
  assert.deepEqual(rows(v, 'Recent', ''), [a, b])
  assert.deepEqual(rows(v, 'Pinned', ''), [a])
  assert.deepEqual(rows(v, 'All graphs', ''), [nested, b, a])
  assert.deepEqual(rows(v, 'All graphs', ' BETA '), [b])
  assert.deepEqual(rows(v, 'All graphs', 'WG-1'), [b, a])
  assert.notEqual(refKey({ project_id: 'a/b', bead: 'c' }), refKey({ project_id: 'a', bead: 'b/c' }))
  assert.notEqual(spaceKey({ machine: 'a:b', id: 'c' }), spaceKey({ machine: 'a', id: 'b:c' }))
})

test('outgoing draft, including clear, is attached to its own bead on switch and unpair', () => {
  const v = example(), from = selected(v)!
  const target = v.graphs[1].graph
  for (const op of ['select', 'unpair'] as const) {
    const next = change(v, { from, text: '' }, op, target)
    assert.deepEqual(next, { op, revision: v.revision, space: v.space, graph: target, save: { graph: from.graph, bead: from.bead, text: '' } })
  }
  assert.equal(change(v, undefined, 'select', target).save, undefined)
  v.revision = 'newer'
  assert.throws(() => change(v, { from, text: 'late draft' }, 'select', target))
  v.current!.bead = { ...from.bead, project_id: 'beta' }
  assert.equal(selected(v), undefined)
  assert.doesNotMatch(render(v), /test a nested expression/)
})

test('a preview must match graph, selected bead, workspace, revision and the exact one-off destination', () => {
  const v = example(), sel = selected(v)!, override = v.spaces[0].space
  const p: Preview = { ...sel, placement: 'paired', route: { rule: 'bead', strand: sel.graph, bead: sel.bead, space: v.space, session_id: '' } }
  const intent = { ...sel, override }
  const once: Preview = { ...intent, placement: 'once', route: { ...p.route, space: override } }
  assert.ok(matchesPreview(sel, p))
  assert.ok(matchesPreview(intent, once))
  assert.ok(!matchesPreview(intent, p))
  assert.ok(!matchesPreview(sel, once))
  for (const bad of [
    { ...p, revision: 'stale' }, { ...p, graph: v.graphs[1].graph }, { ...p, space: v.spaces[2].space },
    { ...p, route: { ...p.route, session_id: 'already open' } },
    { ...p, route: { ...p.route, bead: v.graphs[1].graph } },
    { ...p, route: { ...p.route, strand: v.graphs[1].graph } },
  ]) assert.equal(matchesPreview(sel, bad), false)
  assert.ok(!matchesPreview(intent, { ...once, route: p.route }))
})

test('render shows active identity and guarded jump, with no launch or resume fallback', () => {
  const v = example(), jump: Jump = { selection: selected(v)!, destination: v.spaces[0].space, focus: async () => assert.fail() }
  const html = render(v, jump)
  for (const label of ['Recent', 'Pinned', 'All graphs', 'Jump to build', 'alpha / wg-1', 'beta / wg-1',
    'test a nested expression', 'Override for this launch only', 'Unpin workspace default', 'Unpair alpha / wg-1']) assert.ok(html.includes(label), label)
  assert.match(html, /disabled="">Review launch/)
  assert.doesNotMatch(html, /Resume|Open session|href=|type="submit"/)
  assert.match(outputFiles.find(f => f.path.endsWith('.css'))!.text, /:focus-visible/)
  v.spaces[2].online = true
  assert.ok(!canJump(v, { ...jump, destination: v.spaces[2].space }))
  assert.ok(!canJump(v, { ...jump, selection: { ...jump.selection, graph: v.graphs[1].graph } }))
  v.spaces[0].online = false
  assert.match(render(v, jump), /Check session in Herdr/)
  assert.doesNotMatch(render(v, jump), /Jump to build/)
})
