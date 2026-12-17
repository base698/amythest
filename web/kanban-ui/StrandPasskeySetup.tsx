import { useEffect, useId, useRef, useState, type FormEvent } from 'react'
import { privateRead, strandMount } from './strandArtifactSources.ts'

// Registers the owner's first review passkey. The administrator hands over a
// one-time code separately, because being signed in doesn't prove that a
// person is here. The code goes in one request body and is never kept.

const object = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const only = (v: Record<string, unknown>, ...keys: string[]) => Object.keys(v).every(k => keys.includes(k))
const named = (v: unknown): v is string => typeof v === 'string' && v !== ''

function decode(value: unknown) {
  if (typeof value !== 'string' || !/^[\w-]+$/.test(value) || value.length % 4 === 1) return undefined
  return Uint8Array.from(atob(value.replaceAll('-', '+').replaceAll('_', '/')), c => c.charCodeAt(0))
}

function encode(value: ArrayBuffer) {
  let text = ''
  for (const byte of new Uint8Array(value)) text += String.fromCharCode(byte)
  return btoa(text).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')
}

// Recognize the server's whole prompt or stop, as for a decision. Dropping a
// part that this page doesn't know could weaken what the server asked for.
export function setupOptions(prompt: unknown): PublicKeyCredentialCreationOptions | undefined {
  let data: unknown
  try { data = JSON.parse(String(prompt)) } catch { return undefined }
  if (!object(data) || !only(data, 'publicKey') || !object(data.publicKey)) return undefined
  const key = data.publicKey
  const { rp, user, pubKeyCredParams, timeout, authenticatorSelection: pick } = key
  const challenge = decode(key.challenge)
  if (!only(key, 'rp', 'user', 'challenge', 'pubKeyCredParams', 'timeout', 'authenticatorSelection', 'attestation') ||
      !challenge || challenge.length < 16 || key.attestation !== 'none' || !(typeof timeout === 'number' && timeout > 0) ||
      !object(rp) || !only(rp, 'id', 'name') || !named(rp.id) || !named(rp.name) ||
      !object(user) || !only(user, 'id', 'name', 'displayName') || !named(user.name) || !named(user.displayName) ||
      !object(pick) || !only(pick, 'residentKey', 'userVerification') || pick.residentKey !== 'preferred' || pick.userVerification !== 'required' ||
      !Array.isArray(pubKeyCredParams) || !pubKeyCredParams.length) return undefined
  const id = decode(user.id)
  if (!id || !pubKeyCredParams.every(p => object(p) && only(p, 'type', 'alg') && p.type === 'public-key' && Number.isInteger(p.alg))) return undefined
  return {
    challenge, timeout, attestation: 'none', rp: { id: rp.id, name: rp.name },
    user: { id, name: user.name, displayName: user.displayName },
    pubKeyCredParams: pubKeyCredParams.map(p => ({ type: 'public-key', alg: p.alg as number })),
    authenticatorSelection: { residentKey: 'preferred', userVerification: 'required' },
  }
}

export async function createPasskey(publicKey: PublicKeyCredentialCreationOptions, signal: AbortSignal,
  credentials: Pick<CredentialsContainer, 'create'> | undefined = globalThis.navigator?.credentials) {
  if (!credentials?.create) throw new Error('This browser can’t create a passkey here.')
  let made: Credential | null
  try {
    made = await credentials.create({ publicKey, signal })
  } catch (error) {
    const name = error instanceof Error ? error.name : ''
    throw new Error(name === 'NotAllowedError' ? 'The passkey request was cancelled or timed out.'
      : name === 'SecurityError' ? 'This server’s passkey settings don’t match this address.' : 'The passkey couldn’t be created.')
  }
  const { rawId, type, response } = (made || {}) as PublicKeyCredential
  const { attestationObject, clientDataJSON } = (response || {}) as AuthenticatorAttestationResponse
  if (type !== 'public-key' || !rawId || !attestationObject || !clientDataJSON) throw new Error('The passkey couldn’t be created.')
  return JSON.stringify({
    id: encode(rawId), rawId: encode(rawId), type, clientExtensionResults: {},
    response: { attestationObject: encode(attestationObject), clientDataJSON: encode(clientDataJSON) },
  })
}

const endpoint = (project: string, step = '') => strandMount + '/inbox/enroll' + step + '?' + new URLSearchParams({ project })

// Setup is off, or meant for someone else, unless the server says otherwise.
export async function readSetup(project: string, signal: AbortSignal, request: typeof fetch = fetch): Promise<'off' | 'open' | 'registered' | 'failed'> {
  if (!strandMount || !project) return 'off'
  try {
    const res = await request(endpoint(project), privateRead(signal))
    if (res.status === 401 || res.status === 403 || res.status === 404) return 'off'
    const data: unknown = res.ok ? await res.json() : undefined
    if (!object(data) || typeof data.registered !== 'boolean') return 'failed'
    return data.registered ? 'registered' : 'open'
  } catch {
    return 'failed'
  }
}

// unsettled means that the key might have been saved. Ask the server again.
export class SetupError extends Error {
  unsettled: boolean
  constructor(message: string, unsettled = false) {
    super(message)
    this.unsettled = unsettled
  }
}

// Match the server's fixed texts and never print anything else it says.
const refusals: Record<string, string> = {
  'That setup code wasn\'t accepted': 'That setup code wasn’t accepted.',
  'The passkey wasn\'t accepted': 'The server didn’t accept the passkey.',
}

async function post(project: string, step: string, csrf: string, body: object, signal: AbortSignal, request: typeof fetch) {
  const saving = step !== ''
  let res: Response
  try {
    res = await request(endpoint(project, step), {
      method: 'POST', credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error', signal,
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify(body),
    })
  } catch {
    throw new SetupError('Couldn’t reach the server.', saving)
  }
  if (!res.ok) {
    if (res.status === 409) throw new SetupError('A passkey is already registered.', true)
    throw new SetupError(refusals[(await res.text().catch(() => '')).trim()] ||
      (res.status === 401 ? 'Sign in again to set up a passkey.' : 'The server couldn’t set up the passkey.'), saving && res.status >= 500)
  }
  const data: unknown = await res.json().catch(() => undefined)
  return object(data) ? data : {}
}

export async function beginSetup(project: string, csrf: string, code: string, signal: AbortSignal, request: typeof fetch = fetch) {
  const options = setupOptions((await post(project, '', csrf, { code: code.trim() }, signal, request)).prompt)
  if (!options) throw new SetupError('This server asks for a passkey in a way that this page doesn’t support.')
  return options
}

export async function finishSetup(project: string, csrf: string, response: string, signal: AbortSignal, request: typeof fetch = fetch) {
  if ((await post(project, '/finish', csrf, { response }, signal, request)).registered !== true) {
    throw new SetupError('The server’s answer couldn’t be read.', true)
  }
}

type Stage = 'loading' | 'off' | 'failed' | 'registered' | 'code' | 'checking' | 'ready' | 'creating' | 'saving' | 'done'
type Props = { project: string; csrf: string; onReady: () => void }

// Start over when the project or session changes. A code typed for one never
// reaches the other.
export function StrandPasskeySetup(props: Props) {
  return <Setup key={JSON.stringify([props.project, props.csrf])} {...props} />
}

function Setup({ project, csrf, onReady }: Props) {
  const [stage, setStage] = useState<Stage>('loading')
  const [problem, setProblem] = useState('')
  const [code, setCode] = useState('')
  const [options, setOptions] = useState<PublicKeyCredentialCreationOptions>()
  const [attempt, setAttempt] = useState(0)
  const run = useRef<AbortController>(undefined)
  const create = useRef<HTMLButtonElement>(null)
  const field = useRef<HTMLInputElement>(null)
  const heading = useId()
  const help = useId()

  useEffect(() => {
    const controller = run.current = new AbortController()
    setStage('loading')
    void readSetup(project, controller.signal).then(found => {
      if (!controller.signal.aborted) setStage(found === 'open' ? 'code' : found)
    })
    return () => run.current?.abort()
  }, [project, attempt])
  useEffect(() => { if (stage === 'ready') create.current?.focus() }, [stage])

  function failed(error: unknown) {
    setOptions(undefined)
    setProblem(error instanceof Error ? error.message : 'The passkey couldn’t be set up.')
    if (error instanceof SetupError && error.unsettled) setAttempt(n => n + 1)
    else {
      setStage('code')
      requestAnimationFrame(() => field.current?.focus())
    }
  }
  async function check(event: FormEvent) {
    event.preventDefault()
    if (stage !== 'code' || !csrf || !code.trim()) return
    const { signal } = run.current = new AbortController()
    setProblem('')
    setStage('checking')
    try {
      const next = await beginSetup(project, csrf, code, signal)
      if (signal.aborted) return
      setCode('')
      setOptions(next)
      setStage('ready')
    } catch (error) {
      if (!signal.aborted) failed(error)
    }
  }
  // A second press, since some browsers only open a passkey prompt right
  // after one.
  async function register() {
    if (stage !== 'ready' || !options) return
    const { signal } = run.current = new AbortController()
    setStage('creating')
    let made = false
    try {
      const response = await createPasskey(options, signal)
      if (signal.aborted) return
      made = true
      setStage('saving')
      await finishSetup(project, csrf, response, signal)
      if (signal.aborted) return
      setOptions(undefined)
      setStage('done')
      onReady()
    } catch (error) {
      if (signal.aborted) return
      const refused = made && !(error instanceof SetupError && error.unsettled)
      failed(refused ? new Error((error as Error).message + ' Delete the new passkey from this device, then start again.') : error)
    }
  }

  if (stage === 'off' || stage === 'loading' && !problem) return null
  const busy = stage === 'loading' || stage === 'checking' || stage === 'creating' || stage === 'saving'
  const status = { loading: 'Checking what was saved…', checking: 'Checking the code…', ready: 'Code accepted. Create the passkey within five minutes.',
    creating: 'Waiting for your passkey…', saving: 'Saving the passkey…', done: 'Passkey registered. You can now confirm decisions.' }[stage as string] || ''
  return <section className="strand-decisions-note" aria-labelledby={heading} aria-busy={busy}>
    <h4 id={heading}>Set up a review passkey</h4>
    {problem && <p role="alert">{problem}</p>}
    <p role="status">{status}</p>
    {stage === 'failed' && <p>Couldn’t check the passkey setup. <button type="button" className="quiet" onClick={() => { setProblem(''); setAttempt(n => n + 1) }}>Try again</button></p>}
    {stage === 'registered' && <p>A review passkey is registered for this server. <button type="button" className="quiet" onClick={onReady}>Reload reviews</button></p>}
    {(stage === 'code' || stage === 'checking') && <form className="strand-decisions-form" onSubmit={event => void check(event)}>
      <p id={help}>Enter the one-time setup code from your administrator. The passkey you create then confirms your decisions, and it can’t be replaced here.</p>
      {/* No name, so that the code can't end up in an address. */}
      <label>Setup code<input ref={field} type="password" autoComplete="one-time-code" autoCapitalize="none" spellCheck={false} required
        aria-describedby={help} readOnly={busy} value={code} onChange={event => setCode(event.target.value)} /></label>
      <p><button type="submit" className="primary" disabled={busy || !csrf || !code.trim()}>Continue</button></p>
    </form>}
    {(stage === 'ready' || stage === 'creating' || stage === 'saving') &&
      <p><button type="button" className="primary" ref={create} disabled={busy} onClick={() => void register()}>Create passkey</button></p>}
  </section>
}
