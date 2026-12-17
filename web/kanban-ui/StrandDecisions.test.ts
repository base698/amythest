import assert from 'node:assert/strict'
import test from 'node:test'
import { ceremonyFor } from './StrandDecisionsCeremony.ts'
import {
  beginDecision, DecisionError, decisionRequest, MAX_NOTE, noteProblem, readReviews, recordDecision, type Review,
} from './StrandDecisionsData.ts'

const signal = new AbortController().signal
const review: Review = {
  review: 'r1', bead: 'wg-a', title: 'Assemble', status: 'blocked', request: 'start', version: 'sha256:' + 'ab'.repeat(32), state: 'needs_you',
  evidence: [{ bead: 'wg-a', title: 'Assemble', status: 'blocked', files: [{ path: 'report.html', size: 3 }] }],
  changes: { basis: 'first' }, impact: { releases: [], held: [] }, actions: ['approve'],
}
const queue = (over = {}) => ({ project: 'desk & lab', project_id: 'pid', revision: 'rev1', items: [review], history: [], ...over })
const answer = (body: unknown, status = 200): typeof fetch => async () =>
  typeof body === 'string' ? new Response(body, { status }) : Response.json(body, { status })
const read = (request: typeof fetch) => readReviews('desk & lab', 'pid', 'wg-a', signal, request)

test('one private read keeps only the selected bead and refuses another project', async () => {
  const other = { ...review, review: 'r2', bead: 'wg-b' }
  const result = await read(async (url, options) => {
    assert.equal(url, '/kanban/api/strand/inbox?project=desk+%26+lab')
    assert.deepEqual(options, { signal, credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error' })
    return Response.json(queue({ items: [review, other] }))
  })
  assert.deepEqual(result, { reviews: { revision: 'rev1', items: [review], history: [] } })
  for (const over of [{ project: 'other' }, { project_id: 'other' }, { revision: '' }, { items: null }, { history: undefined },
    { items: [{ ...review, actions: 'approve' }] }, { items: [{ ...review, impact: {} }] }, { items: [{ ...review, bead: undefined }] }]) {
    assert.ok('problem' in await read(answer(queue(over))), JSON.stringify(over))
  }
})

test('an unconfigured project is silent and other failures say what happened', async () => {
  assert.deepEqual(await read(answer('', 404)), { absent: true })
  assert.deepEqual(await readReviews('p', '', 'wg-a', signal, () => assert.fail('Unexpected request')), { absent: true })
  const problem = async (status: number) => {
    const result = await read(answer('private detail', status))
    assert.doesNotMatch(JSON.stringify(result), /private detail/)
    return result
  }
  assert.match(JSON.stringify(await problem(401)), /Sign in again/)
  assert.equal((await problem(403) as { denied?: boolean }).denied, true)
  for (const status of [409, 503]) assert.equal((await problem(status) as { keep?: boolean }).keep, true)
  assert.ok('problem' in await read(async () => { throw new TypeError('offline') }))
})

test('requests leave out a blank note and never carry an unfinished one', () => {
  assert.deepEqual(decisionRequest('pid', 'rev1', review, 'approve', ' \n'), { project_id: 'pid', revision: 'rev1', review: 'r1', action: 'approve' })
  assert.equal(decisionRequest('pid', 'rev1', review, 'reject', 'No').note, 'No')
  assert.ok(noteProblem('request_changes', ' '))
  assert.equal(noteProblem('approve', ''), '')
  assert.equal(noteProblem('reject', 'a\n\tb'), '')
  assert.ok(noteProblem('reject', 'a\u0000b'))
  assert.equal(noteProblem('reject', '🎨'.repeat(MAX_NOTE)), '')
  assert.ok(noteProblem('reject', '🎨'.repeat(MAX_NOTE + 1)))
})

const request = decisionRequest('pid', 'rev1', review, 'approve', '')
const past = { review: 'r1', bead: 'wg-a', request: 'start', version: review.version, action: 'approve', by: 'user:sam', current: true }
const done = { decision: past, replayed: false, released: ['wg-a'], revision: 'rev2' }
const failed = (over: RegExp, unsettled: boolean) => (error: unknown) => {
  assert.ok(error instanceof DecisionError)
  assert.match(error.message, over)
  assert.doesNotMatch(error.message, /private detail/)
  assert.equal(error.unsettled, unsettled)
  return true
}

test('a decision is only reported after a matching readback', async () => {
  const record = (respond: typeof fetch, confirmation = 'proof') => recordDecision('lab', 'token', request, confirmation, 'wg-a', respond)
  assert.deepEqual(await record(async (url, options) => {
    assert.equal(url, '/kanban/api/strand/inbox?project=lab')
    assert.deepEqual(options?.headers, { 'Content-Type': 'application/json', 'X-CSRF-Token': 'token' })
    assert.deepEqual(JSON.parse(String(options?.body)), { ...request, confirmation: 'proof' })
    return Response.json(done)
  }), done)
  await assert.rejects(record(() => assert.fail('Unexpected request'), ''), failed(/wasn’t confirmed/, false))
  for (const over of [{ review: 'r2' }, { action: 'reject' }, { bead: 'wg-b' }]) {
    await assert.rejects(record(answer({ ...done, decision: { ...past, ...over } })), failed(/different decision/, true))
  }
  // The server can fail to read back a decision that it did record.
  for (const status of [401, 409, 500, 503]) await assert.rejects(record(answer('private detail', status)), failed(/./, true))
  await assert.rejects(record(answer('{}')), failed(/couldn’t be read/, true))
  await assert.rejects(record(async () => { throw new TypeError('private detail') }), failed(/connection/, true))
  await assert.rejects(record(answer('This version already has a decision\n', 409)), failed(/already has a decision/, false))
  await assert.rejects(record(answer('Confirm this decision again\n', 403)), failed(/wasn’t accepted/, false))
})

test('asking how to confirm sends no confirmation and needs a prompt back', async () => {
  const begin = (respond: typeof fetch) => beginDecision('lab', 'token', request, signal, respond)
  assert.equal(await begin(async (url, options) => {
    assert.equal(url, '/kanban/api/strand/inbox/confirm?project=lab')
    assert.deepEqual(JSON.parse(String(options?.body)), request)
    return Response.json({ prompt: 'p' })
  }), 'p')
  for (const body of [{}, { prompt: '' }, { prompt: {} }, 'p']) await assert.rejects(begin(answer(body)), failed(/didn’t say how/, false))
  await assert.rejects(begin(answer('private detail', 409)), failed(/changed or this bead is held/, false))
})

const challenge = 'A'.repeat(43)
const prompt = (over = {}, outer = {}) => JSON.stringify({ publicKey: { challenge, userVerification: 'required', rpId: 'test.local', ...over }, ...outer })

test('only a complete passkey prompt that requires user verification is recognized', () => {
  const get = () => assert.fail('Nobody asked to confirm')
  assert.ok('ceremony' in ceremonyFor(prompt({ timeout: 60000, hints: ['client-device'], allowCredentials: [{ type: 'public-key', id: 'AAAA', transports: ['usb'] }] }), { get }))
  const bad = ['', 'sha256:' + 'ab'.repeat(32), '{', 'null', '[]', '"yes"', '{"approved":true}', '{"type":"password"}',
    prompt({}, { mediation: 'conditional' }), prompt({}, { type: 'other' }),
    ...[{ challenge: undefined }, { challenge: 'AAAA' }, { challenge: 'not base64!' + challenge }, { userVerification: undefined }, { userVerification: 'preferred' },
      { userVerification: 'discouraged' }, { extensions: {} }, { extra: 1 }, { timeout: '5' }, { rpId: '' }, { allowCredentials: {} },
      { allowCredentials: [{ type: 'password', id: 'AAAA' }] }, { allowCredentials: [{ type: 'public-key', id: '?' }] }].map(over => prompt(over))]
  for (const text of bad) {
    const choice = ceremonyFor(text, { get })
    assert.ok('problem' in choice, text)
    assert.match(choice.problem, /doesn’t support/)
  }
  assert.match((ceremonyFor(prompt(), undefined) as { problem: string }).problem, /can’t use a passkey/)
})

test('a passkey answer without a verified person is never sent', async () => {
  const bytes = (n: number, fill = 1) => new Uint8Array(n).fill(fill).buffer
  const credential = (flags: number) => {
    const data = new Uint8Array(37)
    data[32] = flags
    return { type: 'public-key', rawId: bytes(3), response: { authenticatorData: data.buffer, clientDataJSON: bytes(4), signature: bytes(5) } }
  }
  const confirm = (found: unknown) => {
    const choice = ceremonyFor(prompt(), { get: async options => {
      assert.equal(options?.mediation, 'required')
      assert.equal(options?.publicKey?.userVerification, 'required')
      if (found instanceof Error) throw found
      return found as Credential
    } })
    assert.ok('ceremony' in choice)
    return choice.ceremony.confirm(signal)
  }
  const sent = JSON.parse(await confirm(credential(0x05)))
  assert.equal(sent.id, 'AQEB')
  assert.deepEqual(Object.keys(sent.response), ['authenticatorData', 'clientDataJSON', 'signature'])
  for (const flags of [0x00, 0x01, 0x04]) await assert.rejects(confirm(credential(flags)), /didn’t verify/)
  for (const found of [null, {}, { type: 'password' }]) await assert.rejects(confirm(found), /didn’t confirm/)
  await assert.rejects(confirm(new DOMException('private detail', 'NotAllowedError')), /cancelled or timed out/)
})
