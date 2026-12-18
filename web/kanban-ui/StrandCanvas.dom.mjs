// Optional offline DOM check. Supply an installed linkedom directory.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { act, createElement } from 'react'
import { buildSync } from 'esbuild'

const require = createRequire(import.meta.url)
const { parseHTML } = require(process.argv[2] || 'linkedom')
const { window } = parseHTML('<html><body><div id="root"></div></body></html>')
const { document, Event } = window
document.oninput = null
window.HTMLElement.prototype.scrollIntoView = () => {}
window.HTMLElement.prototype.scrollTo = () => {}
window.HTMLElement.prototype.scrollBy = () => {}
Object.defineProperties(window.HTMLElement.prototype, {
  clientWidth: { get: () => 900 }, clientHeight: { get: () => 650 },
})
window.HTMLInputElement.prototype.setCustomValidity = () => {}
globalThis.ResizeObserver = class { observe() {} disconnect() {} }
window.location = new URL('https://fixture.invalid/notes/kanban/_strand')
Object.assign(globalThis, { window, document, location: window.location, IS_REACT_ACT_ENVIRONMENT: true })
const { createRoot } = require('react-dom/client')
const files = buildSync({
  absWorkingDir: import.meta.dirname, entryPoints: ['StrandWorkspace.tsx'], outdir: '.',
  bundle: true, platform: 'node', packages: 'external', jsx: 'automatic', write: false,
}).outputFiles
const mod = { exports: {} }
new Function('require', 'module', files.find(f => f.path.endsWith('.js')).text)(require, mod)
const { StrandViews } = mod.exports
const root = createRoot(document.querySelector('#root'))
const project = 'demo', project_id = 'verified', bead = 'wg-a', id = 'abcdefghijkl'
const nodes = [bead, 'wg-b'].map(id => ({ id, title: 'Task ' + id, type: 'task', column: 'ready', status: 'open', priority: 2 }))
const item = { id, title: 'Workspace routing', rev: 7, drawing: true, updated: '2026-01-01', applied: 0, inbox: 0, attached: true }
const view = { project, project_id, bead, revision: 'p1', canEdit: true, items: [item], pins: [] }
let library = false, deny = false, conflict = true, exported = false, delayed
const calls = [], writes = []
globalThis.fetch = async (input, options) => {
  const url = new URL(input, location)
  calls.push(url.pathname)
  const selected = url.searchParams.get('bead')
  if (url.pathname === '/notes/kanban/api/strand/edits') {
    return exported ? new Response('', { status: 404 }) : Response.json({ project, project_id, revision: view.revision, canEdit: true, nodes })
  }
  if (url.pathname === '/notes/kanban/api/strand') return Response.json({ project, nodes, ...(library && { canvas_project_id: project_id, revision: "p2" }) })
  if (url.pathname === '/notes/kanban/api/strand/canvas') {
    if (deny) return new Response('', { status: 403 })
    if (options.method === 'POST') {
      writes.push([options.headers['X-CSRF-Token'], JSON.parse(options.body)])
      if (conflict) return new Response('', { status: 409 })
      view.revision = 'p2'
      view.pins = [{ id, rev: 7, oid: 'sha256:' + '1'.repeat(64), size: 42, selected: true }]
      return Response.json({ project_id, bead, id, rev: 7 })
    }
    if (delayed) await delayed.promise
    return Response.json(selected === bead ? view : { ...view, bead: selected, items: [], pins: [] })
  }
  return new Response('', { status: 404 })
}
const query = selector => document.querySelector(selector)
const panel = () => query('.strand-inspector')
const button = name => [...panel().querySelectorAll('button')].find(b => b.textContent === name)
const click = name => act(async () => {
  const b = button(name)
  assert.ok(b && !b.disabled, 'expected enabled ' + name + ' in ' + panel().textContent)
  b.click()
})
const render = (mode, selected = bead, key = 'a') => act(async () => {
  root.render(createElement(StrandViews, { key, projects: [project], csrf: 'session', route: {
    project, view: mode, bead: selected, scope: '',
  }, go() {}, onReturn() {}, returnLabel: 'Kanban' }))
})
const input = () => query('.strand-canvas input')
try {
  await render('board')
  assert.ok(calls.includes('/notes/kanban/api/strand/history'))
  assert.ok(calls.includes('/notes/kanban/api/strand/artifacts'))
  await click('Canvas')
  assert.equal(query('.canvas-sheet').getAttribute('href'), '/notes/canvas/' + id)
  await click('New canvas')
  await act(async () => {
    Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value').set.call(input(), 'Draft title')
    input().dispatchEvent(new Event('input', { bubbles: true }))
  })
  await render('graph')
  await click('Overview')
  await click('Canvas')
  assert.equal(input().value, 'Draft title')
  delayed = Promise.withResolvers()
  await click('Refresh')
  const prior = delayed
  delayed = undefined
  await render('board', 'wg-b')
  await click('Canvas')
  await act(async () => { prior.resolve(); await prior.promise })
  assert.equal(query('.canvas-sheet'), null)
  await render('board')
  await click('Canvas')
  assert.equal(input().value, 'Draft title')
  await click('Share r7 as evidence')
  assert.match(panel().textContent, /drawing or project changed/)
  assert.equal(writes.length, 1)
  await click('Refresh')
  assert.equal(input().value, 'Draft title')
  conflict = false
  await click('Share r7 as evidence')
  assert.deepEqual(writes, Array(2).fill(['session', { action: 'share', id, rev: 7, revision: 'p1' }]))
  assert.match(query('.strand-canvas-pins a').getAttribute('href'), /r7\.excalidraw&oid=sha256%3A1{64}$/)
  item.rev = 8
  await click('Refresh')
  assert.match(panel().textContent, /Handoff r7 differs/)
  await click('Overview')
  await click('Edit draft')
  await act(async () => {
    const field = query('.strand-edit textarea')
    Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value').set.call(field, 'New description')
    field.dispatchEvent(new Event('input', { bubbles: true }))
  })
  assert.ok(button('Save bead'))
  await click('Canvas')
  assert.equal(input().value, 'Draft title')
  assert.equal(button('Share r8 as evidence').disabled, true)
  await render('graph')
  await click('Overview')
  assert.equal(query('.strand-edit textarea').value, 'New description')
  await click('Canvas')
  assert.equal(input().value, 'Draft title')
  deny = true
  await click('Refresh')
  assert.equal(query('.canvas-sheet'), null)
  assert.equal(query('.strand-canvas-pins'), null)
  assert.ok(query('[role="alert"]'))
  exported = true
  nodes[0].description = 'See /notes/canvas/' + id
  calls.length = 0
  await render('graph', bead, 'export')
  await click('Canvas')
  assert.ok(query('.strand-canvas-mentions a'))
  assert.equal(query('.canvas-sheet'), null)
  assert.ok(!calls.some(path => path.includes('canvas')))
  library = true
  deny = false
  await render('graph', bead, 'library')
  await click('Canvas')
  assert.ok(button('New canvas'))
  assert.ok(button('Link existing'))
  assert.ok(!button('Save bead'))
  console.log('Strand Canvas DOM interactions passed')
} finally {
  await act(async () => root.unmount())
}
