import assert from 'node:assert/strict'
import test from 'node:test'
import { cardCanvases, saveCardCanvas, listCanvases, type CanvasMeta } from './CardCanvasData.ts'

const at = { workspace: 'Publishing', board: 'catalog', card: 'k_123' }
const base = '/notes/'
const here = 'https://test.local/notes/kanban/focus'
function meta(id: string, attrs: Partial<CanvasMeta> = {}): CanvasMeta {
  return { id: id.repeat(12), title: 'Drawing', updated: '', rev: 3, drawing: true, inbox: 0, applied: 0, ...attrs }
}

test('show placed canvases plus explicit mentions only within this installation', () => {
  const placed = meta('a', at)
  const mentioned = meta('b', { board: 'others', card: 'c' })
  const text = `[placed](/notes/canvas/${placed.id}) https://test.local/notes/canvas/${mentioned.id}/
    https://wrong.local/notes/canvas/cccccccccccc /other/canvas/dddddddddddd`
  const rows = [placed, mentioned, meta('c', { card: at.card, board: 'drafts' }), meta('d'), meta('e', { ...at, card: 'other' })]
  assert.deepEqual(cardCanvases(rows, at, text, here, base).linked, [placed, mentioned])
})

test('only follow this card’s own transfers back through its past boards', () => {
  const earlier = meta('a', { board: 'drafts', card: at.card })
  const unrelated = meta('b', { board: 'other', card: at.card })
  const otherCard = meta('c', { board: 'drafts', card: 'k_456' })
  const audit = [
    { action: 'moved_board', fromBoard: 'drafts', toBoard: 'library' },
    { action: 'moved_archived_board', fromBoard: 'library', toBoard: at.board },
  ]
  assert.deepEqual(cardCanvases([earlier, unrelated, otherCard], at, '', here, base, audit).linked, [earlier])
})

test('link options retain placement and exclude other cards and workspaces', () => {
  const items = [meta('a'), meta('b', { workspace: 'publishing' }), meta('c', { board: 'catalog' }),
    meta('d', { workspace: 'design', board: 'catalog' }), meta('e', { board: 'other' }),
    meta('f', { card: 'k_2' }), meta('g', { workspace: 'design' }), meta('/')]
  assert.deepEqual(cardCanvases(items, at, '', here, base).available, items.slice(0, 3))
  assert.deepEqual(cardCanvases(items, { ...at, workspace: undefined }, '', here, base).available, [items[0], items[2], items[3]])
})

test('create and link use the mounted API, CSRF and prior placement', async () => {
  const item = meta('a', { workspace: 'publishing' })
  const posted: [string, unknown][] = []
  const request: typeof fetch = async (url, init) => {
    assert.equal(init?.credentials, 'same-origin')
    assert.equal(init?.cache, 'no-store')
    if (url === '/notes/kanban/api/session') return Response.json({ csrf: 'abc' })
    if (init?.method === 'POST') {
      assert.equal(new Headers(init.headers).get('X-CSRF-Token'), 'abc')
      posted.push([String(url), JSON.parse(String(init.body))])
      return Response.json({ ...item, ...at })
    }
    assert.equal(url, '/notes/api/canvas')
    return Response.json([item])
  }
  const items = await listCanvases(base, new AbortController().signal, request)
  await saveCardCanvas(base, at, { title: ' Review ' }, request)
  await saveCardCanvas(base, at, { link: items[0] }, request)
  assert.deepEqual(posted, [
    ['/notes/api/canvas', { ...at, title: 'Review' }],
    ['/notes/api/canvas/aaaaaaaaaaaa/link', { ...at, expected: { workspace: 'publishing' } }],
  ])
})

test('refuse invalid choices, stale placement and expired sessions', async () => {
  const request: typeof fetch = async (_url, init) => init?.method === 'POST'
    ? new Response('', { status: 409 }) : Response.json({ csrf: 'abc' })
  await assert.rejects(saveCardCanvas(base, at, { link: meta('a', { card: 'other' }) }, request), /available/)
  await assert.rejects(saveCardCanvas(base, at, { link: meta('a') }, request), /moved/)
  await assert.rejects(saveCardCanvas(base, at, { title: 'New' }, async () => Response.json({})), /Sign in/)
  await assert.rejects(listCanvases(base, new AbortController().signal, async () => new Response('', { status: 401 })), /Sign in/)
})
