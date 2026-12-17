import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import test from 'node:test'
import { buildSync } from 'esbuild'

// Compile TSX in memory. Give mount.ts a synthetic page location.
const { outputFiles } = buildSync({
  absWorkingDir: import.meta.dirname, entryPoints: ['StrandPasskeySetup.tsx'], outdir: '.',
  bundle: true, platform: 'node', packages: 'external', jsx: 'automatic', write: false,
})
const mod = { exports: {} }
new Function('require', 'module', 'window', outputFiles[0].text)(createRequire(import.meta.url), mod, { location: { pathname: '/notes/kanban/_strand' } })
const { beginSetup, createPasskey, finishSetup, readSetup, setupOptions, SetupError } = mod.exports as typeof import('./StrandPasskeySetup.tsx')

const signal = new AbortController().signal
const project = 'desk & lab', path = '/notes/kanban/api/strand/inbox/enroll'
const code = 'synthetic-setup-code-0001'
const publicKey = {
  rp: { id: 'review.example.invalid', name: 'Amythest' }, user: { id: 'AQID', name: 'writer', displayName: 'writer' },
  challenge: 'AAECAwQFBgcICQoLDA0ODw', pubKeyCredParams: [{ type: 'public-key', alg: -7 }], timeout: 300000,
  authenticatorSelection: { residentKey: 'preferred', userVerification: 'required' }, attestation: 'none',
}
const prompt = (over = {}) => JSON.stringify({ publicKey: { ...publicKey, ...over } })
const answer = (body: unknown, status = 200): typeof fetch => async () =>
  typeof body === 'string' ? new Response(body, { status }) : Response.json(body, { status })
const bytes = (...values: number[]) => new Uint8Array(values).buffer

test('only a complete prompt that requires user verification is recognized', () => {
  const options = setupOptions(prompt())!
  assert.deepEqual([...options.challenge as Uint8Array], [...Array(16).keys()])
  assert.deepEqual([...options.user.id as Uint8Array], [1, 2, 3])
  assert.equal(options.authenticatorSelection?.userVerification, 'required')
  for (const bad of ['', 'null', '[]', '{}', JSON.stringify({ publicKey, mediation: 'conditional' }), undefined]) assert.equal(setupOptions(bad), undefined)
  for (const over of [{ challenge: 'AAEC' }, { challenge: 'not base64!' }, { challenge: undefined }, { rp: { name: 'x' } }, { user: { ...publicKey.user, id: '' } },
    { authenticatorSelection: undefined }, { authenticatorSelection: { residentKey: 'preferred', userVerification: 'preferred' } },
    { pubKeyCredParams: [] }, { pubKeyCredParams: [{ type: 'other', alg: -7 }] }, { attestation: 'direct' }, { timeout: 0 }, { extensions: {} }]) {
    assert.equal(setupOptions(prompt(over)), undefined, JSON.stringify(over))
  }
})

test('the code goes only in a guarded request body, never in the address', async () => {
  const calls: string[] = []
  const request = (body: unknown): typeof fetch => async (url, options) => {
    calls.push(String(url))
    assert.doesNotMatch(String(url), /synthetic/)
    const { headers, body: sent, ...rest } = options!
    assert.deepEqual(headers, { 'Content-Type': 'application/json', 'X-CSRF-Token': 'csrf' })
    assert.deepEqual(rest, { method: 'POST', credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error', signal })
    assert.equal(sent, JSON.stringify(calls.length === 1 ? { code } : { response: 'made' }))
    return Response.json(body)
  }
  assert.ok(await beginSetup(project, 'csrf', ' ' + code + '\n', signal, request({ prompt: prompt() })))
  await finishSetup(project, 'csrf', 'made', signal, request({ registered: true }))
  assert.deepEqual(calls, [path + '?project=desk+%26+lab', path + '/finish?project=desk+%26+lab'])
})

test('setup shows only when the server offers it to this person', async () => {
  for (const [body, status, want] of [[{ registered: false }, 200, 'open'], [{ registered: true }, 200, 'registered'], ['', 404, 'off'], ['', 403, 'off'],
    ['', 401, 'off'], ['', 503, 'failed'], [{}, 200, 'failed'], ['<html>', 200, 'failed']] as const) {
    assert.equal(await readSetup(project, signal, answer(body, status)), want)
  }
  assert.equal(await readSetup('', signal, () => assert.fail('Unexpected request')), 'off')
})

test('failures show fixed texts and ask again only if the key might be saved', async () => {
  const offline: typeof fetch = async () => { throw new TypeError('private detail') }
  const problem = async (run: Promise<unknown>) => {
    const error = await run.then(() => assert.fail('Expected a failure'), e => e)
    assert.ok(error instanceof SetupError)
    assert.doesNotMatch(error.message, /private detail/)
    return [error.message, error.unsettled]
  }
  const begin = (request: typeof fetch) => problem(beginSetup(project, 'csrf', code, signal, request))
  const finish = (request: typeof fetch) => problem(finishSetup(project, 'csrf', 'made', signal, request))
  assert.deepEqual(await begin(answer('That setup code wasn\'t accepted\n', 403)), ['That setup code wasn’t accepted.', false])
  assert.deepEqual(await begin(answer('private detail', 503)), ['The server couldn’t set up the passkey.', false])
  assert.deepEqual(await begin(offline), ['Couldn’t reach the server.', false])
  assert.match((await begin(answer({ prompt: '{"private detail":1}' })))[0] as string, /doesn’t support/)
  assert.deepEqual(await finish(answer('The passkey wasn\'t accepted\n', 403)), ['The server didn’t accept the passkey.', false])
  for (const request of [offline, answer('private detail', 503), answer('', 409), answer({}), answer('<html>')]) assert.equal((await finish(request))[1], true)
})

test('only a complete new passkey is sent, without extra device details', async () => {
  const made = { type: 'public-key', rawId: bytes(255, 254), authenticatorAttachment: 'platform', response: { attestationObject: bytes(1), clientDataJSON: bytes(2) } }
  const credentials = (value: unknown) => ({ create: async () => { if (value instanceof Error) throw value; return value as Credential } })
  const options = setupOptions(prompt())!
  assert.deepEqual(JSON.parse(await createPasskey(options, signal, credentials(made))), {
    id: '__4', rawId: '__4', type: 'public-key', clientExtensionResults: {}, response: { attestationObject: 'AQ', clientDataJSON: 'Ag' },
  })
  for (const bad of [null, { ...made, type: 'password' }, { ...made, response: {} }]) await assert.rejects(createPasskey(options, signal, credentials(bad)), /couldn’t be created/)
  await assert.rejects(createPasskey(options, signal, credentials(new DOMException('', 'NotAllowedError'))), /cancelled or timed out/)
  await assert.rejects(createPasskey(options, signal, {} as CredentialsContainer), /can’t create/)
})
