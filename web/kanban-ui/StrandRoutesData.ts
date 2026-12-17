import { privateRead, strandMount } from './strandArtifactSources.ts'

// A handoff lets one bead (the receiver) use another bead's result (the
// source). Its gate says what has to happen first.
export const gates = ['approval', 'complete', 'milestone'] as const
export type Gate = typeof gates[number]
export type RouteTask = { id: string; title: string; done: boolean }
export type Handoff = {
  id: string; scope: string; source: string; sourceTitle: string; receiver: string; receiverTitle: string
  gate: Gate; beads: string[]; tasks: RouteTask[]; editable: boolean
}
export type Handoffs = { project: string; revision: string; routes: Handoff[]; canConfirm: boolean; canConfigure: boolean }
export type Choice = { gate: Gate; beads: string[] }
export type RouteRequest = Choice & { revision: string; id: string }

type Row = Record<string, unknown>
const row = (v: unknown): v is Row => typeof v === 'object' && v !== null && !Array.isArray(v)
const text = (v: unknown) => typeof v === 'string'
const named = (v: unknown) => typeof v === 'string' && v !== ''
const flag = (v: unknown) => typeof v === 'boolean'
const list = (v: unknown, is: (v: unknown) => boolean) => Array.isArray(v) && v.every(is)
const unique = (v: unknown[]) => new Set(v).size === v.length

const task = (v: unknown) => row(v) && named(v.id) && text(v.title) && flag(v.done)
const handoff = (v: unknown) => row(v) && named(v.id) && text(v.scope) && named(v.source) && text(v.sourceTitle) &&
  named(v.receiver) && text(v.receiverTitle) && gates.includes(v.gate as Gate) && list(v.beads, named) &&
  list(v.tasks, task) && flag(v.editable)

// Show nothing rather than part of an answer that doesn't fit.
function handoffs(data: unknown, project: string): Handoffs | undefined {
  if (!row(data) || data.project !== project || !named(data.revision) || !flag(data.canConfirm) || !flag(data.canConfigure) ||
      !list(data.routes, handoff) || !unique((data.routes as Handoff[]).map(r => r.id))) return undefined
  return data as Handoffs
}

const endpoint = (project: string, step = '') => strandMount + '/routes' + step + '?' + new URLSearchParams({ project })

export type HandoffsRead = { view: Handoffs } | { absent: true } | { problem: string; keep?: boolean }

export async function readHandoffs(project: string, signal: AbortSignal, request: typeof fetch = fetch): Promise<HandoffsRead> {
  if (!strandMount || !project) return { absent: true }
  try {
    const res = await request(endpoint(project), privateRead(signal))
    if (res.status === 404) return { absent: true }
    if (res.status === 401) return { problem: 'Sign in again to see handoffs.' }
    if (res.status === 403) return { problem: 'You don’t have access to this project’s handoffs.' }
    if (!res.ok) return { problem: 'Couldn’t load handoffs.', keep: true }
    const view = handoffs(await res.json().catch(() => undefined), project)
    return view ? { view } : { problem: 'Couldn’t read this project’s handoffs.' }
  } catch {
    return { problem: 'Couldn’t load handoffs.', keep: true }
  }
}

// Only a milestone names tasks. Keep them in the order shown.
export function routeChoice(route: Handoff, gate: Gate, picked: string[]): Choice {
  if (gate !== 'milestone') return { gate, beads: [] }
  const order = [...route.tasks.map(t => t.id), ...route.beads]
  return { gate, beads: [...new Set(order)].filter(id => picked.includes(id)) }
}

export function sameChoice(a: Choice, b: Choice) {
  if (a.gate !== b.gate) return false
  if (a.gate !== 'milestone') return true
  return a.beads.length === b.beads.length && a.beads.every(id => b.beads.includes(id))
}

export function choiceProblem(route: Handoff, choice: Choice) {
  if (choice.gate !== 'milestone') return ''
  if (!choice.beads.length) return 'Choose at least one task.'
  if (choice.beads.some(id => !route.tasks.some(t => t.id === id))) return 'Remove the tasks that are no longer available.'
  return ''
}

// unsettled means that the change might have been saved. Only a fresh read
// can tell, so it is never sent again on its own.
export class RouteError extends Error {
  unsettled: boolean
  constructor(message: string, unsettled = false) {
    super(message)
    this.unsettled = unsettled
  }
}

function post(project: string, step: string, csrf: string, body: object, request: typeof fetch, signal?: AbortSignal) {
  return request(endpoint(project, step), {
    method: 'POST', credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error', signal,
    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify(body),
  })
}

// Never print what the server says. It can name beads the reader can't see.
function refusal(status: number) {
  switch (status) {
    case 400: case 415: case 422: return 'The server didn’t accept this choice.'
    case 401: return 'Sign in again to change handoffs.'
    case 403: return 'This change wasn’t allowed. Check your access and your passkey.'
    case 404: return 'This handoff is no longer available.'
    case 409: case 412: return 'The project changed. Check this handoff again before saving.'
    default: return ''
  }
}

// Ask what the person has to confirm. This step never changes anything.
export async function beginRoute(project: string, csrf: string, body: RouteRequest, signal: AbortSignal,
  request: typeof fetch = fetch): Promise<string> {
  let res: Response
  try {
    res = await post(project, '/confirm', csrf, body, request, signal)
  } catch {
    throw new RouteError('Couldn’t reach the server.')
  }
  if (!res.ok) throw new RouteError(refusal(res.status) || 'The server couldn’t check this change.')
  const data: unknown = await res.json().catch(() => undefined)
  if (!row(data) || !named(data.prompt)) throw new RouteError('The server didn’t say how to confirm this.')
  return data.prompt as string
}

// Send one confirmed change, and call it saved only if the answer shows it.
export async function saveRoute(project: string, csrf: string, body: RouteRequest, response: string,
  request: typeof fetch = fetch): Promise<Handoffs> {
  if (!response) throw new RouteError('This change wasn’t confirmed.')
  let res: Response
  try {
    res = await post(project, '', csrf, { ...body, response }, request)
  } catch {
    throw new RouteError('The connection dropped before the server answered.', true)
  }
  if (!res.ok) {
    const said = refusal(res.status)
    throw new RouteError(said || 'The server couldn’t verify the change.', !said)
  }
  const view = handoffs(await res.json().catch(() => undefined), project)
  const route = view?.routes.find(r => r.id === body.id)
  if (!view || !route || !sameChoice(route, body)) throw new RouteError('The server’s answer didn’t show this change.', true)
  return view
}
