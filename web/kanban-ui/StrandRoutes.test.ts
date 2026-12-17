import assert from 'node:assert/strict'
import test from 'node:test'
import {
  beginRoute, choiceProblem, readHandoffs, routeChoice, RouteError, sameChoice, saveRoute, type Handoff, type RouteRequest,
} from './StrandRoutesData.ts'

const signal = new AbortController().signal
const route: Handoff = {
  id: 'r1', scope: 'wg', source: 'wg-a', sourceTitle: 'Build', receiver: 'wg-b', receiverTitle: 'Publish',
  gate: 'approval', beads: [], tasks: [{ id: 't1', title: 'One', done: true }, { id: 't2', title: 'Two', done: false }], editable: true,
}
const view = (over = {}, fields = {}) => ({ project: 'desk & lab', revision: 'rev1', routes: [{ ...route, ...fields }], canConfirm: true, canConfigure: true, ...over })
const answer = (body: unknown, status = 200): typeof fetch => async () =>
  typeof body === 'string' ? new Response(body, { status }) : Response.json(body, { status })
const read = (request: typeof fetch) => readHandoffs('desk & lab', signal, request)
const request: RouteRequest = { revision: 'rev1', id: 'r1', gate: 'milestone', beads: ['t2'] }
const failure = async (work: Promise<unknown>) => {
  const error = await work.then(() => assert.fail('Expected a failure'), e => e)
  assert.ok(error instanceof RouteError, String(error))
  assert.doesNotMatch(error.message, /private detail/)
  return error
}

test('one private read, and nothing from an answer that does not fit', async () => {
  const good = await read(async (url, options) => {
    assert.equal(url, '/kanban/api/strand/routes?project=desk+%26+lab')
    assert.deepEqual(options, { signal, credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error' })
    return Response.json(view())
  })
  assert.deepEqual(good, { view: view() })
  for (const body of [view({ project: 'other' }), view({ revision: '' }), view({ canConfirm: 'yes' }), view({ canConfigure: undefined }), view({ routes: null }),
    view({ routes: [route, route] }), view({}, { gate: 'always' }), view({}, { beads: [1] }), view({}, { tasks: [{ id: 't1', title: 'One' }] }), view({}, { editable: 1 }), 'not json'])
    assert.deepEqual(await read(answer(body)), { problem: 'Couldn’t read this project’s handoffs.' }, JSON.stringify(body))
})

test('an unsupported project is not an error, and failures never echo the server', async () => {
  assert.deepEqual(await read(answer('private detail', 404)), { absent: true })
  for (const [status, text] of [[401, /Sign in/], [403, /access/], [500, /load/]] as const) {
    const result = await read(answer('private detail', status))
    assert.match(JSON.stringify(result), text)
    assert.doesNotMatch(JSON.stringify(result), /private detail/)
  }
  // A passing failure keeps the last read. Losing access does not.
  assert.equal((await read(answer('', 503)) as { keep?: boolean }).keep, true)
  assert.equal((await read(answer('', 403)) as { keep?: boolean }).keep, undefined)
  assert.equal((await read(async () => { throw new TypeError('offline') }) as { keep?: boolean }).keep, true)
})

test('only a milestone names tasks, once each and in the order shown', () => {
  assert.deepEqual(routeChoice(route, 'complete', ['t1']), { gate: 'complete', beads: [] })
  assert.deepEqual(routeChoice(route, 'milestone', ['t2', 't1', 't2', 'other']), { gate: 'milestone', beads: ['t1', 't2'] })
  assert.match(choiceProblem(route, { gate: 'milestone', beads: [] }), /at least one/)
  assert.match(choiceProblem({ ...route, beads: ['gone'] }, { gate: 'milestone', beads: ['gone'] }), /no longer available/)
  assert.equal(choiceProblem(route, { gate: 'approval', beads: [] }), '')
  assert.ok(sameChoice({ gate: 'milestone', beads: ['t1', 't2'] }, { gate: 'milestone', beads: ['t2', 't1'] }))
  assert.ok(!sameChoice({ gate: 'milestone', beads: ['t1'] }, { gate: 'milestone', beads: ['t2'] }))
})

test('both steps send the same fields with the session token', async () => {
  const sent: [string, unknown, unknown][] = []
  const record = (body: unknown): typeof fetch => async (url, options) => {
    assert.equal(options?.method, 'POST')
    assert.equal(options?.redirect, 'error')
    sent.push([String(url), new Headers(options?.headers).get('X-CSRF-Token'), JSON.parse(String(options?.body))])
    return Response.json(body)
  }
  assert.equal(await beginRoute('desk & lab', 'token', request, signal, record({ prompt: 'p' })), 'p')
  const saved = view({ revision: 'rev2' }, { gate: 'milestone', beads: ['t2'] })
  assert.deepEqual(await saveRoute('desk & lab', 'token', request, 'signed', record(saved)), saved)
  assert.deepEqual(sent, [
    ['/kanban/api/strand/routes/confirm?project=desk+%26+lab', 'token', request],
    ['/kanban/api/strand/routes?project=desk+%26+lab', 'token', { ...request, response: 'signed' }],
  ])
})

test('a change counts as saved only when the answer shows it', async () => {
  const save = (reply: typeof fetch) => failure(saveRoute('desk & lab', 'token', request, 'signed', reply))
  for (const status of [400, 401, 403, 404, 409, 422]) assert.equal((await save(answer('private detail', status))).unsettled, false, String(status))
  for (const reply of [answer('private detail', 500), answer('not json'), answer(view()), answer(view({ routes: [] })),
    answer(view({ project: 'other' }, { gate: 'milestone', beads: ['t2'] })), (async () => { throw new TypeError('offline') }) as typeof fetch])
    assert.equal((await save(reply)).unsettled, true)
  await failure(saveRoute('desk & lab', 'token', request, '', () => assert.fail('Sent without a confirmation')))
  for (const reply of [answer({}), answer({ prompt: '' }), answer('private detail', 409), answer('private detail', 500)])
    assert.equal((await failure(beginRoute('desk & lab', 'token', request, signal, reply))).unsettled, false)
})
