import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import test from 'node:test'
import { buildSync } from 'esbuild'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { fetchStrandProject, planStrandEdit, saveStrandEdit, type StrandEditSnapshot } from './strandEdits.ts'
import type { Bead, Draft } from './strandViews.ts'

const node = (id: string): Bead => ({ id, title: id, type: 'task', status: 'open', column: 'ready', priority: 2 })
const existing = { type: 'tracks', depends_on_id: 'external:unknown' }
const add = { type: 'blocks', depends_on_id: 'gt-b' }
const base: StrandEditSnapshot = {
  project: 'Example / gt', project_id: 'verified', revision: 'v1', canEdit: true,
  nodes: [{ ...node('gt-a'), description: 'before', dependencies: [existing] }, node('gt-b')],
}
const input = (draft: Draft) => ({ base, current: base, bead: 'gt-a', csrf: 'from-app', draft })
const signal = new AbortController().signal

test('only missing edit configuration falls back to an export', async () => {
  for (const code of [200, 401, 403, 404, 409, 500, 503]) {
    const calls: string[] = []
    const response = await fetchStrandProject(base.project, signal, async (url, init) => {
      assert.equal(init?.signal, signal)
      assert.equal(init?.redirect, 'error')
      assert.equal(init?.credentials, 'same-origin')
      calls.push(String(url))
      return new Response('', { status: calls.length === 1 ? code : 200 })
    })
    assert.equal(response.status, code === 404 ? 200 : code)
    assert.equal(calls[0], '/kanban/api/strand/edits?project=Example+%2F+gt')
    assert.deepEqual(calls.slice(1), code === 404 ? ['/kanban/api/strand?project=Example+%2F+gt'] : [])
  }
  await assert.rejects(fetchStrandProject(base.project, signal, async () => { throw new Error('offline') }), /offline/)
  const controller = new AbortController()
  let calls = 0
  await fetchStrandProject(base.project, controller.signal, async () => {
    calls++
    controller.abort()
    return new Response('', { status: 404 })
  })
  assert.equal(calls, 1)
})

test('one PATCH uses App CSRF and the preview revision, sending only edited fields and new links', async () => {
  const draft = { title: 'Revised', description: '', dependencies: [add, existing] }
  const props = input(draft)
  const next = { ...base, revision: 'v2', nodes: [{ ...base.nodes[0], ...draft }, base.nodes[1]] }
  let calls = 0
  const result = await saveStrandEdit(props, async (url, init) => {
    calls++
    assert.equal(url, '/kanban/api/strand/edits?project=Example+%2F+gt')
    assert.equal(init?.method, 'PATCH')
    assert.equal(init?.mode, 'same-origin')
    assert.equal(new Headers(init?.headers).get('X-CSRF-Token'), props.csrf)
    assert.deepEqual(JSON.parse(String(init?.body)), {
      project_id: 'verified', revision: 'v1', bead: 'gt-a', title: 'Revised', description: '', add: [add],
    })
    return Response.json(next)
  })
  assert.equal(calls, 1)
  assert.deepEqual(result.next, next)
  assert.equal(result.saved.base, base)
  assert.equal(result.saved.draft, draft)
  assert.equal(result.saved.bead, 'gt-a')
  assert.equal(base.nodes[0].title, 'gt-a')
})

test('never send partial drafts, stale writes, cross-project saves or simulated confirmations', async () => {
  const editing = input({ title: 'Draft' })
  const cycle = { ...base, nodes: [base.nodes[0], { ...node('gt-b'), dependencies: [{ type: 'blocks', depends_on_id: 'gt-a' }] }] }
  let calls = 0
  for (const props of [
    { ...editing, csrf: undefined },
    { ...editing, current: undefined },
    { ...editing, base: { project: base.project, nodes: base.nodes } },
    { ...editing, current: { ...base, canEdit: false } },
    { ...editing, current: { ...base, project_id: 'other' } },
    { ...editing, current: { ...base, project: 'other' } },
    { ...editing, current: { ...base, revision: 'new' } },
    { ...input({ dependencies: [existing, add] }), base: cycle, current: cycle },
    input({ title: 'Draft', parent: 'gt-b' }), input({ title: 'Draft', type: 'epic' }),
    input({ title: 'Draft', dependencies: [] }),
    input({ title: 'Draft', dependencies: [existing, add, add] }),
    input({ title: 'Draft', dependencies: [existing, { ...add, type: 'related' }] }),
    input({ title: 'Draft', dependencies: [existing, { ...add, depends_on_id: 'absent' }] }),
    input({ title: 'Draft', confirmed: true } as Draft), input({ title: ' ' }), input({ description: 'a\0b' }), input({}),
  ]) {
    assert.ok('problem' in planStrandEdit(props))
    await assert.rejects(saveStrandEdit(props, async () => { calls++; return Response.json(base) }))
  }
  assert.equal(calls, 0)
})

test('authorization errors, conflicts and uncertain readbacks never resolve as successful saves', async () => {
  const props = input({ title: 'Draft' })
  for (const status of [400, 401, 403, 404, 409, 422, 503]) {
    await assert.rejects(saveStrandEdit(props, async () => new Response('secret', { status })), e =>
      e instanceof Error && !e.message.includes('secret') && (status !== 409 || e.message.includes('draft is intact')))
  }
  const revised = { ...base, nodes: [{ ...base.nodes[0], title: 'Draft' }, base.nodes[1]], revision: 'v2' }
  for (const bad of [
    base, { ...base, revision: 'v2' }, { ...revised, project_id: 'wrong' }, { ...revised, canEdit: false },
    { ...revised, revision: 2 }, { ...revised, revision: base.revision }, { ...revised, nodes: [null] },
  ]) {
    await assert.rejects(saveStrandEdit(props, async () => Response.json(bad)), /verify/)
  }
  await assert.rejects(saveStrandEdit(input({ dependencies: [existing, add] }), async () => Response.json(revised)), /verify/)
  assert.deepEqual(props.draft, { title: 'Draft' })
})

test('Save appears only for editable drafts and explains unsupported operations', () => {
  const result = buildSync({
    entryPoints: [new URL('./StrandEdits.tsx', import.meta.url).pathname], write: false, bundle: true,
    platform: 'node', packages: 'external', jsx: 'automatic',
  })
  const mod = { exports: {} }
  new Function('require', 'module', result.outputFiles[0].text)(createRequire(import.meta.url), mod)
  const { StrandEdits } = mod.exports as typeof import('./StrandEdits.tsx')
  const render = (draft: Draft, props = {}) => renderToStaticMarkup(createElement(StrandEdits, {
    ...input(draft), onSaved: () => assert.fail(), ...props,
  }))
  assert.equal(render({ title: 'A' }, { base: undefined, current: undefined }), '')
  assert.match(render({ title: 'Draft' }), />Save bead</)
  assert.match(render({ parent: 'gt-b' }), /disabled=.*human confirmation/)
  assert.match(render({ dependencies: [] }), /disabled=.*Removing or replacing/)
  assert.match(render({ title: 'Draft' }, { current: { ...base, revision: 'v2' } }), /disabled=.*project changed/)
})
