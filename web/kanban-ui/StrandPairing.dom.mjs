// Optional offline check of the real Work panel with synthetic responses.
// Usage: node StrandPairing.dom.mjs /path/to/existing/linkedom
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { buildSync } from 'esbuild'
import { act, createElement } from 'react'

const require = createRequire(import.meta.url)
const { window } = require(process.argv[2] || 'linkedom').parseHTML('<html><body><div id="app"></div></body></html>')
const { document, Event } = window
window.location = { pathname: '/notes/kanban/' }
document.oninput = null
Object.assign(globalThis, { window, document, IS_REACT_ACT_ENVIRONMENT: true })
const { createRoot } = require('react-dom/client')
const files = buildSync({
  absWorkingDir: import.meta.dirname, stdin: { contents: "export { WorkContext, WorkPanel } from './Work.tsx'", resolveDir: import.meta.dirname },
  outdir: '.', bundle: true, platform: 'node', packages: 'external', jsx: 'automatic', write: false,
}).outputFiles
const mod = { exports: {} }
new Function('require', 'module', files.find(f => f.path.endsWith('.js')).text)(require, mod)
const { WorkContext, WorkPanel } = mod.exports

const view = JSON.parse(readFileSync(new URL('../../internal/strand/pairing/testdata/picker.json', import.meta.url)))
const empty = { projects: [], sessions: [], runs: [], slots: [], machines: [], artifacts: [], documents: [] }
let link = { project: 'a', bead: 'wg-2' }, pickerStatus = 200, previewStatus = 200
const calls = []
globalThis.fetch = async (url, { method = 'GET', headers = {}, body } = {}) => {
  calls.push({ method, url, body: body && JSON.parse(body) })
  const reply = (value, status = 200) => new Response(JSON.stringify(value), { status })
  if (url.startsWith('/notes/api/work/snapshot')) return reply(empty)
  if (url === '/notes/api/auth/session') return reply({ user: 'example', csrf: 'token' })
  if (url === '/notes/kanban/api/strand') return reply(['a', 'b'])
  if (url === '/notes/kanban/api/strand?card=card-1') return reply(link)
  assert.equal(headers['X-CSRF-Token'], 'token')
  if (url === '/notes/kanban/api/strand/picker') return reply({ spaces: view.spaces, view,
    projects: [{ alias: 'a', project_id: 'alpha' }, { alias: 'b', project_id: 'beta' }] }, pickerStatus)
  assert.equal(url, '/notes/kanban/api/strand/picker/preview')
  const intent = JSON.parse(body)
  return reply({ ...intent, placement: intent.override ? 'once' : 'paired', route: {
    bead: intent.bead, strand: intent.graph, rule: 'bead', session_id: '', space: intent.override || intent.space,
  } }, previewStatus)
}
const root = createRoot(document.querySelector('#app'))
const settle = fn => act(async () => { fn(); for (let i = 0; i < 20; i++) await new Promise(r => setImmediate(r)) })
const query = s => document.querySelector(s)
const button = name => [...document.querySelectorAll('button')].find(b => b.textContent === name)
const click = name => settle(() => { assert.ok(button(name), name); button(name).click() })
const focus = () => settle(() => window.dispatchEvent(new Event('focus')))
const previews = () => calls.filter(c => c.method === 'POST')
try {
  await settle(() => root.render(createElement(WorkContext.Provider, { value: { data: empty, inbox: [], refresh: async () => {} } },
    createElement(WorkPanel, { card: 'card-1', workspace: 'studio' }))))
  assert.match(query('.sp-pairing').textContent, /studio on desk.*alpha \/ wg-1.*alpha \/ wg-2.*current selection/)
  assert.ok(!document.body.textContent.includes(view.current.draft))
  assert.ok(calls.every(c => c.method === 'GET'), 'viewing only reads')
  assert.ok(query('.sp-pairing a').getAttribute('href').endsWith('bead=wg-2'))

  await click('Preview route')
  assert.match(query('.sp-route').textContent, /studio on desk · Only paired workspace/)
  await settle(() => {
    const select = query('.sp-route select')
    select.options[1].selected = true
    select.dispatchEvent(new Event('change', { bubbles: true }))
  })
  assert.match(query('.sp-route').textContent, /build on desk · This launch only/)
  assert.deepEqual(previews().map(c => c.body.override), [undefined, { machine: 'desk', id: 'build' }])
  assert.ok(previews().every(c => c.body.bead.project_id === 'alpha' && c.body.bead.bead === 'wg-2'))
  assert.equal(button('Review launch'), undefined)

  // Another tab changed the selection: the preview and its override close.
  view.revision = 'newer'
  await focus()
  assert.equal(query('.sp-route'), null)
  assert.equal(previews().length, 2)

  link = { project: 'b', bead: 'wg-2' }
  await focus()
  assert.match(query('.sp-pairing').textContent, /isn’t in the paired Strand/)
  assert.equal(button('Preview route'), undefined)
  link = null
  await focus()
  assert.match(query('.sp-pairing').textContent, /isn’t linked to a bead/)

  // Access ends during a preview: the pairing goes, Work stays.
  link = { project: 'a', bead: 'wg-2' }
  await focus()
  previewStatus = pickerStatus = 403
  await click('Preview route')
  assert.equal(query('.sp-pairing'), null)
  assert.match(query('.work-panel').textContent, /Assign a tab/)
  assert.ok(calls.every(c => c.method === 'GET' || c.url.endsWith('/picker/preview')))
  console.log('Work pairing interactions passed')
} finally { await act(async () => root.unmount()) }
