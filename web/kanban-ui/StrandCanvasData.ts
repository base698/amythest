import type { CanvasMeta } from './CardCanvasData.ts'
import { NOTES_BASE } from './mount.ts'
import { strandAPI } from './strandViews.ts'
import { canvasImagesIn } from './markdown.ts'

export type CanvasRef = { project: string; project_id: string; bead: string }
export type StrandDrawing = CanvasMeta & { attached: boolean }
export type CanvasPin = { id: string; rev: number; oid: string; size: number; selected: boolean }
export type CanvasView = CanvasRef & {
  revision: string; canEdit: boolean; items: StrandDrawing[]; pins: CanvasPin[]
}
export type CanvasAction = { action: 'create'; title: string } | { action: 'link' | 'share'; id: string; rev: number }

const local: RequestInit = { credentials: 'same-origin', mode: 'same-origin', redirect: 'error', cache: 'no-store' }
const idPattern = /^[a-z2-7]{12}$/
const count = (n: number) => Number.isSafeInteger(n) && n >= 0
const validID = (id: string) => typeof id === 'string' && idPattern.test(id)
const invalid = 'Could not verify this Canvas response. Refresh and check before retrying.'
const changed = 'The drawing or project changed. Refresh and check the revision before trying again.'

function endpoint({ project, project_id, bead }: CanvasRef, extra = {}) {
  if (!/^\/(?:[a-z0-9_~-][a-z0-9_.~-]*\/)*kanban\/api\/strand$/i.test(strandAPI) ||
    !project.trim() || !project_id.trim() || !bead.trim()) throw new Error(invalid)
  return strandAPI + '/canvas?' + new URLSearchParams({ project, project_id, bead, ...extra })
}

export function canvasEvidence(ref: CanvasRef, pin: CanvasPin) {
  return endpoint(ref, { path: `strand-canvas/${pin.id}/r${pin.rev}.excalidraw`, oid: pin.oid })
}

export function canvasInput(input: string, here: string) {
  const value = input.trim()
  if (validID(value)) return value
  try {
    const url = new URL(value, here)
    const prefix = NOTES_BASE + 'canvas/'
    const id = url.pathname.slice(prefix.length).replace(/\/$/, '')
    if (url.origin === new URL(here).origin && !url.username && !url.password &&
      url.pathname.startsWith(prefix) && validID(id)) return id
  } catch { /* show the form hint */ }
  return ''
}

// Mentions preserve editor access, even for exports. They are not memberships.
export function canvasMentions(text: string, here: string) {
  return [...new Set(canvasImagesIn(text, here).map(m => canvasInput(m.href, here)).filter(Boolean))]
}

export class CanvasDenied extends Error {}

async function json(request: typeof fetch, url: string, init: RequestInit, missing = invalid) {
  let response: Response
  try { response = await request(url, { ...local, ...init }) } catch { throw new Error(invalid) }
  if (response.redirected || response.status === 401 || response.status === 403) {
    throw new CanvasDenied('Canvas access denied. Check your sign-in and project access.')
  }
  if (response.status === 404) throw new Error(missing)
  if (response.status === 409) throw new Error(changed)
  if (!response.ok) throw new Error(invalid)
  try { return await response.json() } catch { throw new Error(invalid) }
}

export async function readStrandCanvas(ref: CanvasRef, signal: AbortSignal, request = fetch): Promise<CanvasView> {
  const data: CanvasView = await json(request, endpoint(ref), { signal })
  if (!data || data.project !== ref.project || data.project_id !== ref.project_id || data.bead !== ref.bead ||
      typeof data.revision !== 'string' || !data.revision.trim() || typeof data.canEdit !== 'boolean' ||
      !Array.isArray(data.items) || !Array.isArray(data.pins)) throw new Error(invalid)
  validateDrawings(data.items)
  for (const pin of data.pins) {
    if (!pin || !validID(pin.id) || !count(pin.rev) || !pin.rev || !count(pin.size) || !pin.size ||
      typeof pin.selected !== 'boolean' || typeof pin.oid !== 'string' || !/^sha256:[0-9a-f]{64}$/.test(pin.oid)) throw new Error(invalid)
  }
  return data
}

function validateDrawings(items: StrandDrawing[]) {
  const seen = new Set<string>()
  for (const row of items) {
    if (!row || !validID(row.id) || seen.has(row.id) || !count(row.rev) || !count(row.inbox) || !count(row.applied) ||
      typeof row.title !== 'string' || typeof row.updated !== 'string' || typeof row.drawing !== 'boolean' ||
      typeof row.attached !== 'boolean') throw new Error(invalid)
    seen.add(row.id)
  }
}

// Board projections have no enrollment ID. Only the live card's exact
// placement can return drawings. No catalog request or invented project.
export async function readBoardDrawings(project: string, bead: string, board: string, card: string,
  signal: AbortSignal, request = fetch): Promise<StrandDrawing[]> {
  if (!project || !bead || !board || !card) throw new Error(invalid)
  const data = await json(request, strandAPI + '?' + new URLSearchParams({ project, canvases: bead }), { signal })
  if (data?.project !== project || data.bead !== bead || data.board !== board || data.card !== card ||
    !Array.isArray(data.items)) throw new Error(invalid)
  validateDrawings(data.items)
  return data.items
}

// Only look up one explicitly entered ID. Never fetch the global catalog.
export async function linkCandidate(ref: CanvasRef, id: string, signal: AbortSignal, request = fetch): Promise<CanvasMeta> {
  if (!validID(id)) throw new Error('Enter a Canvas ID or local editor link.')
  const item = await json(request, endpoint(ref, { candidate: id }), { signal },
    'Drawing unavailable. Choose an unfiled drawing that is not already attached.')
  if (item?.id !== id || !count(item.rev) || typeof item.title !== 'string') throw new Error(invalid)
  if (item.card || item.board) throw new Error('Choose a drawing that is not filed on a board.')
  return item
}

export async function saveStrandCanvas(view: CanvasView, csrf: string, action: CanvasAction, request = fetch) {
  if (!view.canEdit || !csrf || !view.revision) throw new Error('Edit access required.')
  if (action.action !== 'create' && (!validID(action.id) || !count(action.rev))) throw new Error(invalid)
  if (action.action === 'share' && (!action.rev || !view.items.some(i => i.id === action.id && i.rev === action.rev))) {
    throw new Error(changed)
  }
  const saved = await json(request, endpoint(view), {
    method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
    body: JSON.stringify({ revision: view.revision, ...action }),
  })
  if (!saved || saved.project_id !== view.project_id || saved.bead !== view.bead || !validID(saved.id) ||
    (action.action === 'create' ? saved.rev !== 0 : saved.id !== action.id || saved.rev !== action.rev)) throw new Error(invalid)
  return saved.id as string
}
