// Invoked by TestStrandPairWorkspaceUI. stdin/stdout carry only test messages.
import assert from 'node:assert/strict'
import { createInterface } from 'node:readline'
import { createRequire } from 'node:module'
import { buildSync } from 'esbuild'
import { act, createElement, useState } from 'react'

const input = createInterface({ input: process.stdin })[Symbol.asyncIterator]()
const receive = async () => JSON.parse((await input.next()).value)
const { csrf } = await receive()
const require = createRequire(import.meta.url)
const { window } = require(process.argv[2]).parseHTML('<html><body><div id="app"></div></body></html>')
const { document, Event } = window
window.location = { pathname: '/notes/kanban/_strand' }
document.oninput = null
// React sets defaultValue on first mount. linkedom supplies only value.
if (!('defaultValue' in window.HTMLTextAreaElement.prototype)) {
  Object.defineProperty(window.HTMLTextAreaElement.prototype, 'defaultValue', {
    get() { return this.textContent },
    set(value) { this.textContent = value },
  })
}
window.HTMLElement.prototype.scrollTo = window.HTMLElement.prototype.scrollIntoView = () => {}
Object.assign(globalThis, { window, document, IS_REACT_ACT_ENVIRONMENT: true })
const { createRoot } = require('react-dom/client')
const files = buildSync({
  absWorkingDir: import.meta.dirname, entryPoints: ['StrandWorkspace.tsx'], outdir: '.',
  bundle: true, platform: 'node', packages: 'external', jsx: 'automatic', write: false,
}).outputFiles
const mod = { exports: {} }
new Function('require', 'module', files.find(f => f.path.endsWith('.js')).text)(require, mod)
const { StrandViews } = mod.exports
const root = createRoot(document.querySelector('#app'))
const projects = ['view-alpha', 'view-beta']
const initial = { project: projects[1], scope: '', bead: '', view: 'board' }
let current, serial = Promise.resolve()
const paths = []
function send(msg) {
  serial = serial.then(() => {
    process.stdout.write(JSON.stringify(msg) + '\n')
    return receive()
  })
  return serial
}
globalThis.fetch = async (url, opts = {}) => {
  assert.ok(url.startsWith('/notes/kanban/api/strand'))
  const path = url.slice('/notes'.length)
  const method = opts.method || 'GET'
  if (path.includes('/picker')) {
    assert.equal(opts.headers['X-CSRF-Token'], csrf)
    assert.equal(opts.credentials, 'same-origin')
    assert.equal(opts.mode, 'same-origin')
    assert.equal(opts.redirect, 'error')
    assert.equal(opts.cache, 'no-store')
  }
  paths.push([method, path])
  const response = await send({ path, method, csrf: opts.headers?.['X-CSRF-Token'], body: opts.body })
  return new Response(response.body, { status: response.code })
}
function App() {
  const [route, go] = useState(initial)
  current = route
  return createElement(StrandViews, { projects, route, go, csrf, returnLabel: 'Board', onReturn() {} })
}
const query = selector => document.querySelector(selector)
const button = name => [...document.querySelectorAll('button')].find(b => b.textContent === name)
const graph = id => [...document.querySelectorAll('.sp-graph')].find(b => b.textContent.includes(id + ' / wg-1'))
async function settle(fn) {
  await act(async () => { fn() })
  for (;;) {
    const prior = serial
    await act(async () => { await prior })
    if (prior === serial) return
  }
}
const click = b => settle(() => { assert.ok(b && !b.disabled, 'button unavailable'); b.click() })
const choose = (selector, index) => settle(() => {
  const el = query(selector)
  el.options[index].selected = true
  el.dispatchEvent(new Event('change', { bubbles: true }))
})
const draft = text => settle(() => {
  const el = query('.sp-editor textarea')
  Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value').set.call(el, text)
  el.dispatchEvent(new Event('input', { bubbles: true }))
})
try {
  await settle(() => root.render(createElement(App)))
  await click(query('.sp-trigger'))
  assert.equal(query('.strand-picker'), null)
  assert.ok(paths.every(([method]) => method === 'GET'))
  await choose('.sp-dock > label select', 1)
  await click(graph('alpha'))
  await choose('.sp-editor select', 1)
  assert.deepEqual(current, { project: 'view-alpha', scope: 'wg-1', bead: 'wg-2', view: 'board' })
  assert.equal(query('.strand-inspector h2').textContent, 'Precedence')
  await draft('left unsent')
  // The card beside the picker reads a route only on request, for this exact
  // bead, and leaves the unsaved draft and saved preferences alone.
  const sent = method => paths.filter(([m]) => m === method).length
  const card = () => query('.sp-pairing')
  const before0 = [sent('POST'), sent('PATCH')]
  assert.match(card().textContent, /studio on desk.*alpha \/ wg-1.*alpha \/ wg-2.*current selection/)
  assert.ok(!card().textContent.includes('left unsent'))
  assert.equal(card().querySelector('.sp-route'), null)
  await click(button('Preview route'))
  assert.match(card().querySelector('.sp-route').textContent, /alpha \/ wg-2/)
  await choose('.sp-pairing .sp-route select', 2)
  assert.match(card().querySelector('.sp-route').textContent, /studio on lab · This launch only/)
  assert.deepEqual([sent('POST'), sent('PATCH')], [before0[0] + 2, before0[1]])
  await click(button('Close preview'))
  await click(button('Preview route'))
  assert.doesNotMatch(card().querySelector('.sp-route [role=status]').textContent, /This launch only/)
  await click(button('Close preview'))
  assert.equal(query('.sp-editor textarea').value, 'left unsent')
  await click(graph('beta'))
  assert.equal(current.project, 'view-beta')
  assert.equal(query('.sp-editor textarea').value, '')
  await click(graph('alpha'))
  assert.equal(current.bead, 'wg-2')
  assert.equal(query('.sp-editor textarea').value, 'left unsent')
  await choose('.sp-route select', 2)
  assert.match(query('.sp-route').textContent, /studio on lab · This launch only/)
  assert.equal(button('Review launch'), undefined)
  const changes = () => paths.filter(([method]) => method === 'PATCH').length
  const before = changes()
  await settle(() => root.render(createElement(App, { key: 'reloaded' })))
  assert.deepEqual(current, initial)
  assert.equal(changes(), before)
  await click(query('.sp-trigger'))
  assert.equal(query('.sp-editor textarea').value, 'left unsent')
  await click(button('Return to saved bead'))
  assert.equal(current.bead, 'wg-2')
  assert.equal(current.project, 'view-alpha')
  await click(query('[aria-label="Unpair alpha / wg-1"]'))
  await click(button('Confirm unpair'))
  assert.equal(query('.sp-editor textarea'), null)
  assert.equal(current.bead, 'wg-2')
  await click(graph('alpha'))
  assert.equal(query('.sp-editor textarea').value, 'left unsent')
  // A second tab wins a write between typing and saving. The first tab
  // must not replay its edit against the refreshed revision.
  await draft('stale tab')
  const endpoint = '/notes/kanban/api/strand/picker'
  const options = {
    credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error',
    headers: { 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
  }
  const { view } = await (await fetch(endpoint, options)).json()
  const { graph: target, bead } = view.current
  const winner = await fetch(endpoint, { ...options, method: 'PATCH', body: JSON.stringify({
    op: 'save', revision: view.revision, space: view.space, graph: target, save: { graph: target, bead, text: 'winning tab' },
  }) })
  assert.equal(winner.status, 200)
  await click(button('Save draft'))
  assert.equal(query('textarea[aria-label="Unsaved draft"]').value, 'stale tab')
  assert.equal(query('.sp-editor textarea').value, 'winning tab')
  await click(button('Discard local edit'))
  assert.equal((await (await fetch(endpoint, options)).json()).view.current.draft, 'winning tab')
  await send({ action: 'revoke' })
  await settle(() => window.dispatchEvent(new Event('focus')))
  assert.equal(query('.sp-workspace'), null)
  assert.equal(query('.sp-pairing'), null)
  assert.ok(!document.body.textContent.includes('winning tab'))
  process.stdout.write('{"action":"done"}\n')
} finally {
  await act(async () => root.unmount())
  process.stdin.destroy()
}
