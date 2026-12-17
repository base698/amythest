import { privateRead, strandMount } from './strandArtifactSources.ts'

// Field names follow the inbox package's JSON. See docs/strand-inbox.md.
export const actions = ['approve', 'reject', 'request_changes', 'take_over'] as const
export type Action = typeof actions[number]

export type Past = {
  review: string; bead: string; request: string; source?: string; version: string
  action: string; note?: string; by: string; at?: string; current: boolean
}
export type Wait = { kind: string; bead?: string }
export type Effect = { bead: string; title: string; ready: boolean; may_stay_blocked?: boolean; waiting?: Wait[] }
export type Evidence = { publication?: string; bead: string; title: string; status: string; files?: { path: string; size: number }[] }
export type Change = { bead: string; title: string; what: string[]; files?: { path: string; what: string }[] }
export type Review = {
  review: string; bead: string; title: string; status: string; request: string
  source?: string; required_by?: string; version: string; state: string; waiting_on?: string[]
  evidence: Evidence[]
  changes: { basis: string; since?: Past; beads?: Change[]; unexplained?: boolean }
  impact: {
    releases: Effect[]; held: Effect[]; starts?: string
    lapses_when_closed?: string[]; cannot_review_after_take_over?: string[]
  }
  actions: string[]; unavailable?: Record<string, string>; decision?: Past
}
export type BeadReviews = { revision: string; items: Review[]; history: Past[] }
export type DecisionRequest = { project_id: string; revision: string; review: string; action: Action; note?: string }
export type DecisionResult = {
  decision: Past; replayed: boolean; released: string[]; revision: string
  started?: { bead: string; state: string }
}

type Row = Record<string, unknown>
const row = (v: unknown): v is Row => typeof v === 'object' && v !== null && !Array.isArray(v)
const text = (v: unknown) => typeof v === 'string'
const named = (v: unknown) => typeof v === 'string' && v !== ''
const flag = (v: unknown) => typeof v === 'boolean'
const list = (is: (v: unknown) => boolean) => (v: unknown) => Array.isArray(v) && v.every(is)
const maybe = (is: (v: unknown) => boolean) => (v: unknown) => v === undefined || is(v)
const shape = (fields: Record<string, (v: unknown) => boolean>) => (v: unknown) =>
  row(v) && Object.entries(fields).every(([key, is]) => is(v[key]))

const past = shape({
  review: named, bead: named, request: named, source: maybe(text), version: named,
  action: named, note: maybe(text), by: text, at: maybe(text), current: flag,
})
const effects = list(shape({
  bead: named, title: text, ready: flag, may_stay_blocked: maybe(flag), waiting: maybe(list(shape({ kind: named, bead: maybe(text) }))),
}))
const review = shape({
  review: named, bead: named, title: text, status: text, request: named, source: maybe(text), required_by: maybe(text),
  version: named, state: named, waiting_on: maybe(list(named)),
  evidence: list(shape({
    publication: maybe(v => typeof v === 'string' && /^[0-9a-f]{64}$/.test(v)),
    bead: named, title: text, status: text,
    files: maybe(list(shape({ path: named, size: v => Number.isSafeInteger(v) && (v as number) >= 0 }))),
  })),
  changes: shape({
    basis: named, since: maybe(past), unexplained: maybe(flag),
    beads: maybe(list(shape({ bead: named, title: text, what: list(text), files: maybe(list(shape({ path: named, what: text }))) }))),
  }),
  impact: shape({
    releases: effects, held: effects, starts: maybe(text),
    lapses_when_closed: maybe(list(named)), cannot_review_after_take_over: maybe(list(named)),
  }),
  actions: list(text), unavailable: maybe(v => row(v) && Object.values(v).every(text)), decision: maybe(past),
})

const endpoint = (project: string, step = '') => strandMount + '/inbox' + step + '?' + new URLSearchParams({ project })

export type ReviewsRead = { reviews: BeadReviews } | { absent: true } | { problem: string; denied?: boolean; keep?: boolean }

// The queue covers a whole project. Keep only the selected bead's rows, and
// show nothing at all rather than part of a response that doesn't fit.
export async function readReviews(project: string, projectId: string, bead: string, signal: AbortSignal,
  request: typeof fetch = fetch): Promise<ReviewsRead> {
  if (!strandMount || !project || !projectId || !bead) return { absent: true }
  try {
    const res = await request(endpoint(project), privateRead(signal))
    if (res.status === 404) return { absent: true }
    if (res.status === 401) return { problem: 'Sign in again to see reviews.' }
    if (res.status === 403) return { problem: 'You don’t have review access to this project.', denied: true }
    if (res.status === 409) return { problem: 'The project changed while its reviews were loading.', keep: true }
    if (!res.ok) return { problem: 'Couldn’t load reviews.', keep: true }
    const data: unknown = await res.json().catch(() => undefined)
    if (!row(data) || data.project !== project || data.project_id !== projectId || !named(data.revision) ||
        !Array.isArray(data.items) || !Array.isArray(data.history)) return { problem: 'Couldn’t read this project’s reviews.' }
    const mine = (rows: unknown[]) => rows.filter(r => !row(r) || !named(r.bead) || r.bead === bead)
    const items = mine(data.items), history = mine(data.history)
    if (!items.every(review) || !history.every(past)) return { problem: 'Couldn’t read this project’s reviews.' }
    return { reviews: { revision: data.revision as string, items: items as Review[], history: history as Past[] } }
  } catch {
    return { problem: 'Couldn’t load reviews.', keep: true }
  }
}

export const MAX_NOTE = 4000

export function noteProblem(action: Action, note: string) {
  if (action === 'request_changes' && !note.trim()) return 'Say what needs to change.'
  if ([...note].length > MAX_NOTE) return 'Shorten the note to ' + MAX_NOTE + ' characters.'
  if (/[^\P{Cc}\n\t]/u.test(note)) return 'Remove control characters from the note.'
  return ''
}

// The server refuses a blank note or confirmation, so leave those out.
export function decisionRequest(projectId: string, revision: string, item: Review, action: Action, note: string): DecisionRequest {
  return { project_id: projectId, revision, review: item.review, action, ...(note.trim() ? { note } : {}) }
}

// unsettled means that the decision might have been recorded. Only sending the
// same request again, or a fresh read, can tell.
export class DecisionError extends Error {
  unsettled: boolean
  constructor(message: string, unsettled = false) {
    super(message)
    this.unsettled = unsettled
  }
}

// Match the server's fixed texts and never print anything else it says.
const refusals: Record<string, string> = {
  'This server can\'t confirm that a person is deciding': 'This server can’t confirm that a person is deciding.',
  'You can\'t do this to work you contributed to or have no grant for': 'You worked on this, or you don’t have the access this needs.',
  'Nobody else could review this after you took it over': 'Nobody else could review this after you took it over.',
  'This version already has a decision': 'This version already has a decision.',
  'Confirm this decision again': 'Your confirmation wasn’t accepted. Start again to confirm.',
  'Invalid decision': 'The server didn’t accept this request.',
}

async function refusal(res: Response) {
  const said = refusals[(await res.text().catch(() => '')).trim()]
  if (said) return said
  if (res.status === 400 || res.status === 415) return 'The server didn’t accept this request.'
  return res.status === 403 ? 'You don’t have access to decide this.' : ''
}

function post(project: string, step: string, csrf: string, body: object, request: typeof fetch, signal?: AbortSignal) {
  return request(endpoint(project, step), {
    method: 'POST', credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error', signal,
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify(body),
  })
}

// Ask what the person has to confirm. This step never records anything.
export async function beginDecision(project: string, csrf: string, body: DecisionRequest, signal: AbortSignal,
  request: typeof fetch = fetch): Promise<string> {
  let res: Response
  try {
    res = await post(project, '/confirm', csrf, body, request, signal)
  } catch {
    throw new DecisionError('Couldn’t reach the server.')
  }
  if (res.status === 401) throw new DecisionError('Sign in again to decide.')
  if (!res.ok) {
    throw new DecisionError(await refusal(res) || (res.status === 409
      ? 'The project changed or this bead is held. Look at the review again.' : 'The server couldn’t check this decision.'))
  }
  const data: unknown = await res.json().catch(() => undefined)
  if (!row(data) || !named(data.prompt)) throw new DecisionError('The server didn’t say how to confirm this.')
  return data.prompt as string
}

const result = shape({
  decision: past, replayed: flag, released: list(named), revision: named, started: maybe(shape({ bead: named, state: named })),
})

// Send one confirmed request. The server reads the outcome back after writing,
// so even a 401 or 409 can follow a decision that was recorded.
export async function recordDecision(project: string, csrf: string, body: DecisionRequest, confirmation: string, bead: string,
  request: typeof fetch = fetch): Promise<DecisionResult> {
  if (!confirmation) throw new DecisionError('This decision wasn’t confirmed.')
  let res: Response
  try {
    res = await post(project, '', csrf, { ...body, confirmation }, request)
  } catch {
    throw new DecisionError('The connection dropped before the server answered.', true)
  }
  if (!res.ok) {
    const said = await refusal(res)
    if (said) throw new DecisionError(said)
    throw new DecisionError(res.status === 401 ? 'You were signed out before the outcome could be read back.'
      : res.status === 409 ? 'The project changed before the outcome could be read back.'
      : 'The server couldn’t verify the outcome.', true)
  }
  const data: unknown = await res.json().catch(() => undefined)
  if (!result(data)) throw new DecisionError('The server’s answer couldn’t be read.', true)
  const out = data as DecisionResult
  if (out.decision.review !== body.review || out.decision.action !== body.action || out.decision.bead !== bead) {
    throw new DecisionError('The server’s answer was about a different decision.', true)
  }
  return out
}
