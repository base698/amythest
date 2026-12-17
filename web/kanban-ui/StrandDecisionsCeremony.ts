// How a person confirms one decision in this browser. The server's prompt is an
// opaque string, so each supported format has to be recognized completely.
// Anything else stops here: never echo a prompt back or answer it by guessing.
export type Ceremony = { label: string; confirm: (signal: AbortSignal) => Promise<string> }
export type CeremonyChoice = { ceremony: Ceremony } | { problem: string }

type Credentials = Pick<CredentialsContainer, 'get'>
const unknown = 'This server asks for confirmation in a way that this page doesn’t support.'

function decode(value: unknown) {
  if (typeof value !== 'string' || !/^[\w-]+$/.test(value) || value.length % 4 === 1) return undefined
  return Uint8Array.from(atob(value.replaceAll('-', '+').replaceAll('_', '/')), c => c.charCodeAt(0))
}

function encode(value: ArrayBuffer) {
  let text = ''
  for (const byte of new Uint8Array(value)) text += String.fromCharCode(byte)
  return btoa(text).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')
}

const object = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v)
const only = (v: Record<string, unknown>, ...keys: string[]) => Object.keys(v).every(k => keys.includes(k))
const strings = (v: unknown): v is string[] => Array.isArray(v) && v.every(s => typeof s === 'string')

// WebAuthn's own JSON for an assertion: {"publicKey": {"challenge": …}}. User
// verification must be required, since a touch alone doesn't show who it was.
function passkeyOptions(prompt: string): PublicKeyCredentialRequestOptions | undefined {
  let data: unknown
  try { data = JSON.parse(prompt) } catch { return undefined }
  if (!object(data) || !only(data, 'publicKey') || !object(data.publicKey)) return undefined
  const key = data.publicKey
  const { timeout, rpId, allowCredentials = [], hints } = key
  const challenge = decode(key.challenge)
  if (!only(key, 'challenge', 'timeout', 'rpId', 'allowCredentials', 'userVerification', 'hints') ||
      !challenge || challenge.length < 16 || key.userVerification !== 'required' ||
      timeout !== undefined && !(typeof timeout === 'number' && timeout > 0) ||
      rpId !== undefined && !(typeof rpId === 'string' && rpId) ||
      hints !== undefined && !strings(hints) || !Array.isArray(allowCredentials)) return undefined
  const allowed: PublicKeyCredentialDescriptor[] = []
  for (const entry of allowCredentials) {
    const id = object(entry) && only(entry, 'type', 'id', 'transports') && entry.type === 'public-key' ? decode(entry.id) : undefined
    if (!id || entry.transports !== undefined && !strings(entry.transports)) return undefined
    allowed.push({ type: 'public-key', id, ...(entry.transports ? { transports: entry.transports as AuthenticatorTransport[] } : {}) })
  }
  return {
    challenge, userVerification: 'required', allowCredentials: allowed,
    ...(timeout ? { timeout: timeout as number } : {}), ...(rpId ? { rpId: rpId as string } : {}), ...(hints ? { hints } : {}),
  }
}

function failure(error: unknown) {
  const name = error instanceof Error ? error.name : ''
  if (name === 'NotAllowedError') return 'The passkey request was cancelled or timed out.'
  if (name === 'SecurityError') return 'This server’s passkey settings don’t match this address.'
  return 'The passkey didn’t confirm this.'
}

export function ceremonyFor(prompt: string, credentials: Credentials | undefined = globalThis.navigator?.credentials): CeremonyChoice {
  const publicKey = passkeyOptions(prompt)
  if (!publicKey) return { problem: unknown }
  if (!credentials?.get) return { problem: 'This browser can’t use a passkey here.' }
  return { ceremony: { label: 'passkey', async confirm(signal) {
    let found: Credential | null
    try {
      found = await credentials.get({ publicKey, mediation: 'required', signal })
    } catch (error) {
      throw new Error(failure(error))
    }
    const { rawId, type, response, authenticatorAttachment } = (found || {}) as PublicKeyCredential
    const { authenticatorData, clientDataJSON, signature, userHandle } = (response || {}) as AuthenticatorAssertionResponse
    if (type !== 'public-key' || !rawId || !authenticatorData || !clientDataJSON || !signature) throw new Error(failure(undefined))
    // The server has to check this too. Here it only avoids a pointless request.
    const present = 0x01, verified = 0x04
    const flags = new Uint8Array(authenticatorData)[32]
    if (!(flags & present) || !(flags & verified)) throw new Error('The passkey didn’t verify who you are.')
    return JSON.stringify({
      id: encode(rawId), rawId: encode(rawId), type, clientExtensionResults: {},
      ...(authenticatorAttachment ? { authenticatorAttachment } : {}),
      response: {
        authenticatorData: encode(authenticatorData), clientDataJSON: encode(clientDataJSON), signature: encode(signature),
        ...(userHandle ? { userHandle: encode(userHandle) } : {}),
      },
    })
  } } }
}
