// Optional offline interaction check. Provide an existing linkedom installation.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { buildSync } from 'esbuild'
import { act, createElement } from 'react'

const require = createRequire(import.meta.url)
const { parseHTML } = require(process.argv[2] || 'linkedom')
const { window } = parseHTML('<html><body><div id="picker"></div></body></html>')
const { document, Event } = window
document.oninput = null
Object.assign(globalThis, { window, document, IS_REACT_ACT_ENVIRONMENT: true })
const { createRoot } = require('react-dom/client')
const files = buildSync({
  absWorkingDir: import.meta.dirname, entryPoints: ['StrandPicker.tsx'], outdir: '.',
  bundle: true, platform: 'node', packages: 'external', jsx: 'automatic', write: false,
}).outputFiles
const mod = { exports: {} }
new Function('require', 'module', files.find(f => f.path.endsWith('.js')).text)(require, mod)
const { StrandPicker } = mod.exports
const view = JSON.parse(readFileSync(new URL('../../internal/strand/pairing/testdata/picker.json', import.meta.url)))
const root = createRoot(document.querySelector('#picker'))
const selection = { space: view.space, revision: view.revision, graph: view.current.graph, bead: view.current.bead }
const dest = view.spaces[0].space
const changes = [], used = [], focused = [], reads = []
const delayed = Promise.withResolvers()
const props = {
  view, allowOverride: true,
  jump: { selection, destination: dest, focus: async s => focused.push(s) },
  onChange: async c => changes.push(c),
  onUseRoute: async (intent, route) => used.push({ intent, route }),
  onPreview: async (intent, signal) => {
    reads.push({ intent, signal })
    if (reads.length === 1) await delayed.promise
    return { ...intent, placement: intent.override ? 'once' : 'paired', route: {
      bead: intent.bead, strand: intent.graph, rule: 'bead', session_id: '', space: intent.override || intent.space,
    } }
  },
}
const draw = async p => act(async () => { root.render(createElement(StrandPicker, p)) })
const query = selector => document.querySelector(selector)
const button = name => [...document.querySelectorAll('button')].find(b => b.textContent === name)
const click = async b => act(async () => { assert.ok(b && !b.disabled, 'expected enabled button'); b.click() })
await draw(props)
await click(button('Jump to build'))
assert.deepEqual(focused, [selection])
assert.equal(button('Review launch').disabled, true)
const select = query('.sp-route select')
await act(async () => {
  select.options[1].selected = true
  select.dispatchEvent(new Event('change', { bubbles: true }))
})
assert.ok(reads[0].signal.aborted)
await act(async () => { delayed.resolve(); await delayed.promise })
assert.match(query('.sp-route').textContent, /build on desk · This launch only/)
await click(button('Review launch'))
assert.deepEqual(used.map(u => u.intent), [{ ...selection, override: dest }])
assert.match(query('.sp-route').textContent, /studio on desk · Only paired workspace/)
assert.equal(changes.length, 0)

await click(button('Pinned'))
assert.equal(document.querySelectorAll('.sp-graph').length, 1)
await click(button('All graphs'))
assert.equal(document.querySelectorAll('.sp-graph').length, 3)
const draft = query('textarea')
await act(async () => {
  Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value').set.call(draft, 'new notes')
  draft.dispatchEvent(new Event('input', { bubbles: true }))
})
await click(document.querySelectorAll('.sp-graph')[1])
assert.deepEqual(changes, [{
  op: 'select', space: view.space, revision: view.revision, graph: view.graphs[1].graph,
  save: { graph: selection.graph, bead: selection.bead, text: 'new notes' },
}])
const betaBead = { project_id: 'beta', bead: 'wg-2' }
const beta = {
  ...view, revision: 'beta', current: {
    graph: view.graphs[1].graph, bead: betaBead, draft: 'beta notes',
    beads: [{ ref: betaBead, title: 'Precedence' }],
  },
}
await draw({ ...props, view: beta })
assert.equal(query('textarea').value, 'beta notes')
assert.equal(button('Jump to build'), undefined)
assert.match(query('.sp-route').textContent, /beta \/ wg-2/)
await click(document.querySelectorAll('.sp-graph')[0])
assert.deepEqual(changes[1], { op: 'select', space: view.space, revision: 'beta', graph: selection.graph })
await draw({ ...props, view: { ...view, revision: 'back', current: { ...view.current, draft: changes[0].save.text } } })
assert.equal(query('textarea').value, 'new notes')
assert.match(query('.sp-route').textContent, /alpha \/ wg-2/)
await click(query('[aria-label="Unpair alpha / wg-1"]'))
assert.equal(changes.length, 2)
await click(button('Cancel'))
assert.equal(changes.length, 2)
await click(query('[aria-label="Unpair alpha / wg-1"]'))
await click(button('Confirm unpair'))
assert.deepEqual(changes[2], { op: 'unpair', space: view.space, revision: 'back', graph: selection.graph })
await draw({ ...props, view: { ...view, revision: 'offline' }, onPreview: async (intent, signal) => {
  const result = await props.onPreview(intent, signal)
  return { ...result, placement: 'preferred', problem: 'offline', route: { ...result.route, space: view.spaces[2].space } }
} })
assert.match(query('.sp-route').textContent, /studio on lab · Launch preference · Offline/)
assert.equal(button('Review launch').disabled, true)
await draw({ ...props, view: { ...view, revision: 'new' }, onPreview: async () => { throw new Error('private') } })
assert.equal(button('Review launch').disabled, true)
assert.match(query('.sp-route').textContent, /Could not verify routing/)
assert.doesNotMatch(query('.sp-route').textContent, /private/)
assert.equal(button('Jump to build'), undefined)
await act(async () => root.unmount())
console.log('Picker interactions passed')
