import assert from 'node:assert/strict'
import test from 'node:test'
import {
  canvasEvidence, canvasInput, canvasMentions, linkCandidate, readBoardDrawings, readStrandCanvas, saveStrandCanvas, type CanvasView,
} from './StrandCanvasData.ts'

const ref = { project: 'desk / α', project_id: 'verified', bead: 'wg-1' }
const id = 'abcdefghijkl'
const here = 'https://fixture.invalid/kanban/_strand'
const item = { id, rev: 3, title: 'Diagram', updated: '2026-01-01', drawing: true, inbox: 1, applied: 0, attached: true }
const pin = { id, rev: 2, size: 123, oid: 'sha256:' + 'a'.repeat(64), selected: true }
const view: CanvasView = { ...ref, revision: 'snapshot', canEdit: true, items: [item], pins: [pin] }
const path = '/kanban/api/strand/canvas?' + new URLSearchParams(ref)
const { signal } = new AbortController()

test('references stay on this mount and never become a placement', () => {
  assert.equal(canvasInput(' ' + id + ' ', here), id)
  assert.equal(canvasInput('/canvas/' + id + '/', here), id)
  for (const bad of ['last', 'abc', id + 'x', '../other/canvas/' + id, 'https://other.invalid/canvas/' + id,
    '//other.invalid/canvas/' + id, 'https://user@fixture.invalid/canvas/' + id]) assert.equal(canvasInput(bad, here), '')
  assert.deepEqual(canvasMentions(`[here](/canvas/${id}) https://other.invalid/canvas/bbbbbbbbbbbb /other/canvas/cccccccccccc`, here), [id])
})

test('scoped read, candidate and exact evidence use the verified project and full ID', async () => {
  const request: typeof fetch = async (url, options) => {
    assert.equal(options?.credentials, 'same-origin')
    assert.equal(options?.mode, 'same-origin')
    assert.equal(options?.redirect, 'error')
    assert.equal(options?.cache, 'no-store')
    assert.equal(options?.signal, signal)
    if (url === path + '&candidate=' + id) return Response.json({ ...item, attached: false })
    assert.equal(url, path)
    return Response.json(view)
  }
  assert.deepEqual(await readStrandCanvas(ref, signal, request), view)
  assert.equal((await linkCandidate(ref, id, signal, request)).rev, 3)
  const url = new URL(canvasEvidence(view, pin), here)
  assert.equal(url.pathname, '/kanban/api/strand/canvas')
  assert.deepEqual(Object.fromEntries(url.searchParams), { ...ref, path: 'strand-canvas/' + id + '/r2.excalidraw', oid: pin.oid })
  await assert.rejects(linkCandidate(ref, id, signal, async () => Response.json({ ...item, board: 'other' })))
  await assert.rejects(linkCandidate(ref, id, signal, async () => Response.json({ ...item, id: 'bbbbbbbbbbbb' })))
})

test('mismatched scope, unsafe revisions, revoked reads and bad evidence fail closed', async () => {
  for (const bad of [{ project: 'other' }, { project_id: 'other' }, { bead: 'wg-2' }, { revision: '' },
    { canEdit: 'true' }, { items: [item, item] }, { items: [{ ...item, rev: 1e20 }] },
    { items: [{ ...item, id: '../elsewhere' }] }, { pins: [{ ...pin, oid: 'sha256:a' }] }]) {
    await assert.rejects(readStrandCanvas(ref, signal, async () => Response.json({ ...view, ...bad })))
  }
  for (const status of [401, 403, 404, 409, 503]) {
    let calls = 0
    await assert.rejects(readStrandCanvas(ref, signal, async () => {
      calls++
      return new Response('private', { status })
    }), e => e instanceof Error && !e.message.includes('private'))
    assert.equal(calls, 1)
  }
})

test('send both revisions once and never advance after a conflict', async () => {
  const action = { action: 'share' as const, id, rev: 3 }
  let calls = 0
  const request: typeof fetch = async (url, options) => {
    calls++
    assert.equal(url, path)
    assert.equal(options?.method, 'POST')
    assert.equal(new Headers(options?.headers).get('X-CSRF-Token'), 'fixture')
    assert.deepEqual(JSON.parse(String(options?.body)), { ...action, revision: 'snapshot' })
    return new Response('', { status: 409 })
  }
  await assert.rejects(saveStrandCanvas(view, 'fixture', action, request), /changed/)
  await assert.rejects(saveStrandCanvas(view, 'fixture', { ...action, rev: 4 }, request))
  await assert.rejects(saveStrandCanvas(view, '', action, request))
  await assert.rejects(saveStrandCanvas({ ...view, canEdit: false }, 'fixture', action, request))
  assert.equal(calls, 1)
  const result = { ...ref, id, rev: 3 }
  for (const bad of [{ project_id: 'other' }, { bead: 'wg-2' }, { id: 'bbbbbbbbbbbb' }, { rev: 4 }]) {
    await assert.rejects(saveStrandCanvas(view, 'fixture', action, async () => Response.json({ ...result, ...bad })))
  }
  assert.equal(await saveStrandCanvas(view, 'fixture', action, async () => Response.json(result)), id)
})

test('board drawings require an exact placement and reject unrelated replies', async () => {
  const response = { project: ref.project, bead: ref.bead, board: 'studio', card: 'k_item', items: [{ ...item, attached: false }] }
  const load = (overrides: object) => readBoardDrawings(ref.project, ref.bead, 'studio', 'k_item', signal, async (path, init) => {
    assert.equal(path, '/kanban/api/strand?' + new URLSearchParams({ project: ref.project, canvases: ref.bead }))
    assert.equal(init?.mode, 'same-origin')
    return Response.json({ ...response, ...overrides })
  })
  assert.deepEqual(await load({}), response.items)
  for (const wrong of [{ board: 'elsewhere' }, { card: 'k_other' }, { bead: 'another' }, { items: [item, item] }]) {
    await assert.rejects(load(wrong))
  }
})
