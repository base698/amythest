import { canvasImagesIn } from './markdown.ts'

export type Placement = { board: string; card: string; workspace?: string }
export type CanvasMeta = Partial<Placement> & {
  id: string
  title: string
  updated: string
  rev: number
  drawing: boolean
  stale?: boolean
  inbox: number
  applied: number
}

const validID = /^[a-z2-7]{12}$/
const same = (a = '', b = '') => a.trim().toLowerCase() === b.trim().toLowerCase()

// A canvas has a single placement. Only offer unclaimed drawings that will
// stay in their current board/workspace, or drawings without a placement.
function canLink(m: CanvasMeta, at: Placement) {
  return !m.card && (!m.board || same(m.board, at.board)) &&
    (!m.workspace || same(m.workspace, at.workspace) || (!at.workspace && same(m.board, at.board)))
}

export function cardCanvases(items: CanvasMeta[], at: Placement, text: string, here: string, base: string,
  audit: { action: string; fromBoard?: string; toBoard?: string }[] = [], mentionsOnly = false) {
  // Moves preserve the card ID but drawings can still name the previous board.
  // Follow only this card's recorded chain, without changing canvas ownership.
  const boards = new Set([at.board])
  let board = at.board
  for (const entry of [...audit].reverse()) {
    if (!['moved_board', 'moved_archived_board'].includes(entry.action) || !entry.fromBoard || entry.toBoard !== board) continue
    board = entry.fromBoard
    boards.add(board)
  }
  // Keep explicit mentions in the description and comments, including the
  // links written by amy canvas link. Never follow another site's URLs.
  const mentions = new Set(canvasImagesIn(text, here).map(({ href }) => new URL(href).pathname.replace(/\/$/, '')))
  const linked: CanvasMeta[] = []
  const available: CanvasMeta[] = []
  for (const m of items) {
    if (!validID.test(m.id)) continue
    if ((!mentionsOnly && m.card === at.card && boards.has(m.board?.trim().toLowerCase() || '')) || mentions.has(`${base}canvas/${m.id}`)) linked.push(m)
    else if (canLink(m, at)) available.push(m)
  }
  return { linked, available }
}

async function json<T>(request: typeof fetch, url: string, init: RequestInit = {}): Promise<T> {
  const res = await request(url, { credentials: 'same-origin', cache: 'no-store', ...init })
  if (res.status === 401 || res.status === 403 || res.redirected) {
    throw new Error('Sign in again to use canvases.')
  }
  if (res.status === 409) throw new Error('This canvas has moved. Refresh to see available drawings.')
  if (!res.ok) throw new Error(`Canvas request failed (${res.status}). Refresh and try again.`)
  return res.json()
}

export function listCanvases(base: string, signal: AbortSignal, request = fetch) {
  return json<CanvasMeta[]>(request, base + 'api/canvas', { signal })
}

export async function saveCardCanvas(base: string, at: Placement, action: { link: CanvasMeta } | { title: string }, request = fetch) {
  if (!at.board || !at.card) throw new Error('Save the card first.')
  const { csrf } = await json<{ csrf?: string }>(request, base + 'kanban/api/session')
  if (!csrf) throw new Error('Sign in again to use canvases.')
  let path = base + 'api/canvas'
  let body: string
  if ('link' in action) {
    const { id, workspace, board, card } = action.link
    if (!validID.test(id) || !canLink(action.link, at)) throw new Error('Choose an available canvas.')
    path += '/' + id + '/link'
    body = JSON.stringify({ ...at, expected: { workspace, board, card } })
  } else body = JSON.stringify({ ...at, title: action.title.trim() })
  return json<CanvasMeta>(request, path, {
    method: 'POST',
    headers: { 'X-CSRF-Token': csrf, 'Content-Type': 'application/json' },
    body,
  })
}
