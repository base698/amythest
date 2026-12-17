import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createRequire } from 'node:module'
import test from 'node:test'
import { buildSync } from 'esbuild'
import { act, createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import type { ArtifactCatalog } from './StrandArtifacts.tsx'

const require = createRequire(import.meta.url)
const ref = { project: 'lab', bead: 'wg-test' }
const pagePath = '/notes/kanban/_strand'
const build = { absWorkingDir: import.meta.dirname, outdir: '.', bundle: true, jsx: 'automatic' as const, write: false }
const files = buildSync({ ...build, entryPoints: ['StrandArtifacts.tsx', 'strandArtifactSources.ts'], platform: 'node', packages: 'external' }).outputFiles
function load(name: string, pathname: string, request: typeof fetch) {
  const mod = { exports: {} }
  const script = files.find(f => f.path.endsWith(name + '.js'))!.text
  new Function('require', 'module', 'window', 'fetch', script)(require, mod, { location: { pathname } }, request)
  return mod.exports
}
const component = (pathname: string, request: typeof fetch) =>
  load('StrandArtifacts', pathname, request) as typeof import('./StrandArtifacts.tsx')
const sources = (request: typeof fetch, pathname = pagePath) =>
  load('strandArtifactSources', pathname, request) as typeof import('./strandArtifactSources.ts')

const signal = new AbortController().signal
const file = { path: 'review/a & b+é.md', size: 2048 }
const forbidden = async (): Promise<Response> => assert.fail('Unexpected request')
function hrefs(markup: string) {
  return [...markup.matchAll(/href="([^"]+)"/g)].map(m => m[1].replaceAll('&amp;', '&'))
}

test('links keep the mount, encode exactly once and expose no credentials or supplied URL', async () => {
  const { loadStrandArtifacts, StrandArtifact } = component(pagePath, async (target, opts) => {
    assert.equal(target, '/notes/kanban/api/strand/artifacts?project=lab&bead=wg-test')
    assert.deepEqual(opts, { signal, credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error' })
    return Response.json([{ ...file, token: 'secret', href: 'https://bad.invalid/' }])
  })
  const result = await loadStrandArtifacts(ref, signal)
  assert.deepEqual(result, [file])
  const html = renderToStaticMarkup(createElement(StrandArtifact, { ...ref, ...file }))
  assert.match(html, /a &amp; b\+é\.md/)
  assert.match(html, /2.0 KiB/)
  assert.equal(html.match(/rel="noopener noreferrer"/g)?.length, 2)
  assert.deepEqual(hrefs(html), ['raw', 'preview'].map(view =>
    '/notes/kanban/api/strand/artifact?project=lab&bead=wg-test&path=review%2Fa+%26+b%2B%C3%A9.md&view=' + view))
  assert.doesNotMatch(html, /<iframe|<script|secret|bad.invalid|token=/)
  assert.match(files.find(f => f.path.endsWith('.css'))!.text, /:focus-visible/)
})

test('no links from malformed mounts or paths and no request without a valid selection', async () => {
  for (const pathname of ['//bad.invalid/kanban/', '/%2fsite/kanban/', '/../kanban/']) {
    const { loadStrandArtifacts, StrandArtifact } = component(pathname, forbidden)
    assert.deepEqual(await loadStrandArtifacts(ref, signal), [])
    assert.equal(renderToStaticMarkup(createElement(StrandArtifact, { ...ref, ...file })), '')
  }
  const { loadStrandArtifacts, StrandArtifact } = component('/kanban/', forbidden)
  assert.deepEqual(await loadStrandArtifacts({ ...ref, project: '' }, signal), [])
  for (const path of ['../evil.md', 'a/../b', '/root', 'file:///private', '%252e', 'x?token=z', 'a\\b']) {
    assert.equal(renderToStaticMarkup(createElement(StrandArtifact, { ...ref, ...file, path })), '')
  }
  const html = renderToStaticMarkup(createElement(StrandArtifact, { ...ref, ...file, path: '"><img onerror=bad>.md' }))
  assert.match(html, /href="\/kanban\/api\//)
  assert.doesNotMatch(html, /<img/)
})

test('hidden when disabled, safe errors for missing access or malformed catalogs', async () => {
  const read = (status: number) => component(pagePath, async () => new Response('private detail', { status }))
    .loadStrandArtifacts(ref, signal)
  assert.deepEqual(await read(404), [])
  assert.match(String(await read(401)), /Sign in/)
  assert.match(String(await read(403)), /access/)
  await assert.rejects(read(503), /list unavailable/)
  for (const value of [[{ path: '../x', size: 0 }], [{ path: 'x', size: -1 }], { key: 'secret' }]) {
    const mod = component(pagePath, async () => Response.json(value))
    await assert.rejects(mod.loadStrandArtifacts(ref, signal), /Invalid artifact list/)
  }
})

const ui = component(pagePath, forbidden)
const catalog: ArtifactCatalog = { scope: 'one', files: [], failed: [], checked: 1, unchecked: 0, settled: true, retry() {}, more() {} }
const area = (props: Partial<ArtifactCatalog>) => renderToStaticMarkup(createElement(ui.ArtifactArea, { catalog: { ...catalog, ...props } }))
const item = (path: string, fields = {}) => ({ ...ref, path, size: 1, ...fields })
const names = (html: string) => [...html.matchAll(/aria-label="Raw ([^"]+)"/g)].map(m => m[1])

test('videos play inline from the private preview without autoplay or preloading', () => {
  const html = area({ files: [item('notes.md'), item('clips/Demo.MP4'), item('b.webm')] })
  const players = html.match(/<video[^>]*>/g)!
  assert.equal(players.length, 2)
  for (const player of players) {
    assert.match(player, /controls=""/)
    assert.match(player, /playsInline=""/i)
    assert.match(player, /preload="none"/)
    assert.doesNotMatch(player, /autoplay/i)
    assert.match(player, / src="\/notes\/kanban\/api\/strand\/artifact\?[^"]+view=preview"/)
  }
  assert.deepEqual(names(html), ['clips/Demo.MP4', 'b.webm', 'notes.md'])
  assert.match(html, /2 videos · 1 other file/)
  for (const path of ['mp4', 'clip.mp4.md', 'clip.mov', 'clip.webm.txt']) assert.notEqual(ui.artifactKind(path), 'video')
  const jump = renderToStaticMarkup(createElement(ui.ArtifactJump, { catalog: { ...catalog, files: [item('b.webm')] } }))
  assert.match(jump, /Go to 1 video/)
  assert.equal(renderToStaticMarkup(createElement(ui.ArtifactJump, { catalog: { ...catalog, files: [item('a.md')] } })), '')
})

test('small lists stay plain and 200 files open in a bounded, stable order', () => {
  const small = area({ files: Array.from({ length: 8 }, (_, i) => item(i + '.md')) })
  assert.doesNotMatch(small, /<input|<button|<video/)
  assert.deepEqual(names(small), Array.from({ length: 8 }, (_, i) => i + '.md'))

  const many = Array.from({ length: 200 }, (_, i) => item('run/' + (199 - i) + (i % 4 ? '.png' : '.mp4')))
  const html = area({ files: many })
  assert.equal(html.match(/<video/g)?.length, 3)
  assert.deepEqual(names(html), [
    ...many.filter(f => f.path.endsWith('mp4')).slice(0, 3), ...many.filter(f => f.path.endsWith('png')).slice(0, 8),
  ].map(f => f.path))
  assert.match(html, /aria-pressed="true">All 200</)
  assert.match(html, /aria-pressed="false">Videos 50</)
  assert.match(html, /Show 6 more videos <small>\(47 left\)/)
  assert.match(html, /Show 24 more files <small>\(142 left\)/)
  assert.match(html, /aria-label="Filter artifacts by name"/)
})

test('related files name their origin and errors keep the files that loaded', () => {
  assert.equal(area({}), '')
  assert.equal(area({ settled: false, unchecked: 2 }), '')
  const html = area({
    files: [item('demo.mp4'), item('demo.mp4', { bead: 'wg-2', origin: '<b>Render</b> · lab' })],
    failed: [{ error: 'Couldn’t load artifacts.', title: 'Docs' }], unchecked: 2,
  })
  assert.deepEqual(names(html), ['demo.mp4', 'demo.mp4 from &lt;b&gt;Render&lt;/b&gt; · lab'])
  assert.match(html, /From <bdi>&lt;b&gt;Render/)
  assert.match(html, /role="status">Couldn’t load artifacts\. \(Docs\) <button type="button">Retry/)
  assert.match(html, /Check 2 more linked items/)
  assert.match(area({ checked: 7, unchecked: 1 }), /No published files in the first 7 linked items/)
})

test('a regular card resolves by exact board and ID and follows only explicit links', async () => {
  const related = [{ project: 'lab', bead: 'wg-9', title: 'Render', state: 'open' }]
  const nodes = [
    { id: 'am-board-demo', title: 'k1', related },
    { id: 'am-k1', title: 'Same title', card: { board: 'demo', id: 'k1' }, related },
    { id: 'am-k2', title: 'Same title', card: { board: 'demo', id: 'k2' } },
    { id: 'am-x', title: 'Same title', card: { board: 'other', id: 'k1' } },
  ]
  const seen: string[] = []
  const reply = (body: unknown) => sources(async (target, opts) => {
    seen.push(String(target))
    assert.deepEqual(opts, { signal, credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error' })
    return Response.json(body)
  })
  const { readCardSources } = reply({ project: 'Studio & lab', nodes })
  assert.deepEqual(await readCardSources('Studio & lab', 'demo', 'k1', signal), [
    { project: 'Studio & lab', bead: 'am-k1' }, { project: 'lab', bead: 'wg-9', title: 'Render' },
  ])
  assert.deepEqual(await readCardSources('Studio & lab', 'demo', 'k2', signal), [{ project: 'Studio & lab', bead: 'am-k2' }])
  assert.deepEqual(await readCardSources('Studio & lab', 'demo', 'Same title', signal), [])
  assert.deepEqual([...new Set(seen)], ['/notes/kanban/api/strand?project=Studio+%26+lab'])
  assert.deepEqual(await reply({ project: 'p', nodes: [nodes[1], nodes[1]] }).readCardSources('p', 'demo', 'k1', signal), [])
  await assert.rejects(reply({ project: 'another', nodes }).readCardSources('p', 'demo', 'k1', signal), /Invalid/)
  const status = (code: number) => sources(async () => new Response('', { status: code })).readCardSources('p', 'demo', 'k1', signal)
  assert.deepEqual(await status(404), [])
  assert.match(String(await status(401)), /Sign in/)
  await assert.rejects(status(503), /unavailable/)
  assert.deepEqual(await sources(forbidden).readCardSources('', 'demo', 'k1', signal), [])
  assert.deepEqual(await sources(forbidden, '//bad.invalid/kanban/').readCardSources('p', 'demo', 'k1', signal), [])
})

test('only an enabled, unambiguous projection of the board is read and beads do not follow links', () => {
  const { beadSources, boardProject } = sources(forbidden)
  const bindings = new Map([['Studio', 'studio'], ['One', 'twice'], ['Two', 'twice']])
  assert.equal(boardProject(bindings, ['Studio', 'One', 'Two'], 'studio'), 'Studio')
  assert.equal(boardProject(bindings, ['One'], 'studio'), undefined)
  assert.equal(boardProject(bindings, undefined, 'studio'), undefined)
  assert.equal(boardProject(bindings, ['Studio', 'One', 'Two'], 'twice'), undefined)
  const related = [{ project: 'Studio', bead: 'am-k1', title: 'Card', state: 'ready' }]
  assert.deepEqual(beadSources('lab', { id: 'wg-9', related }), [{ project: 'lab', bead: 'wg-9' }])
})

// The hooks need React's client renderer but render nothing, so a stub root
// is enough to observe their requests and what each render exposes.
async function probe(use: (mod: ReturnType<typeof component>, props: any) => ArtifactCatalog, run: (t: {
  render: (props: object) => Promise<void>; view: () => ArtifactCatalog; open: () => string[]; all: string[]
  answer: (key: string, body: unknown, status?: number) => Promise<void>; act: (fn: () => void) => Promise<void>
}) => Promise<void>) {
  const scope = globalThis as any, before = scope.window
  scope.window = { event: undefined }
  scope.IS_REACT_ACT_ENVIRONMENT = true
  const { createRoot } = require('react-dom/client')
  const document = { nodeType: 9, activeElement: null, addEventListener() {}, defaultView: { HTMLIFrameElement: class {} } }
  const root = createRoot({ nodeType: 1, tagName: 'DIV', namespaceURI: 'http://www.w3.org/1999/xhtml', ownerDocument: document, addEventListener() {} })
  const waiting = new Map<string, (r: Response) => void>()
  const all: string[] = []
  const mod = component(pagePath, (target, opts) => new Promise((resolve, reject) => {
    const query = new URL(String(target), 'https://fixture.invalid').searchParams
    const key = [query.get('project'), query.get('bead')].filter(Boolean).join('/')
    all.push(key)
    waiting.set(key, resolve)
    opts!.signal!.addEventListener('abort', () => {
      if (waiting.get(key) === resolve) waiting.delete(key)
      reject(new DOMException('', 'AbortError'))
    })
  }))
  let latest = catalog
  const Probe = (props: object) => { latest = use(mod, props); return null }
  const settle = (fn: () => void) => act(async () => { fn(); await new Promise(r => setImmediate(r)) })
  try {
    await run({
      all, act: settle, view: () => latest, open: () => [...waiting.keys()],
      render: props => settle(() => root.render(createElement(Probe, props))),
      answer: (key, body, status = 200) => settle(() => {
        const resolve = waiting.get(key)
        assert.ok(resolve, 'no open request for ' + key)
        waiting.delete(key)
        resolve(status === 200 ? Response.json(body) : new Response('', { status }))
      }),
    })
  } finally {
    await act(async () => root.unmount())
    scope.window = before
  }
}
const list = (...paths: string[]) => paths.map(path => ({ path, size: 1 }))

test('linked catalogs load in bounded batches and stable order, and refresh without dropping files', () =>
  probe((mod, { sources, refresh }) => mod.useStrandArtifacts(sources, refresh), async ({ render, view, open, all, answer, act }) => {
    const own = { project: 'lab', bead: 'own' }
    const links = Array.from({ length: 9 }, (_, i) => ({ project: 'lab', bead: 'r' + i, title: 'Link ' + i }))
    const sources = [own, links[0], own, links[0], ...links]
    const paths = () => view().files.map(f => f.path)
    await render({ sources, refresh: 1 })
    assert.deepEqual(open(), ['lab/own', 'lab/r0', 'lab/r1'])
    await answer('lab/r1', list('c.mp4'))
    await answer('lab/own', list('a.mp4', 'b.md'))
    assert.deepEqual(paths(), ['a.mp4', 'b.md', 'c.mp4'])
    assert.deepEqual(view().files.map(f => f.origin), [undefined, undefined, 'Link 1 · lab'])
    assert.equal(view().settled, false)
    while (open().length) {
      assert.ok(open().length <= 3)
      await answer(open()[0], list())
    }
    assert.equal(all.length, 7)
    assert.equal(view().unchecked, 3)
    assert.equal(view().settled, true)

    await act(() => view().more())
    assert.deepEqual(open(), ['lab/r6', 'lab/r7', 'lab/r8'])
    await answer('lab/r6', '', 503)
    await answer('lab/r7', list('d.webm'))
    await answer('lab/r8', '', 404)
    assert.deepEqual(view().failed.map(f => f.title), ['Link 6'])
    await act(() => view().retry())
    assert.deepEqual(open(), ['lab/r6'])
    await answer('lab/r6', list())
    assert.deepEqual(view().failed, [])
    assert.equal(all.length, 11)

    // Parent renders alone send nothing. A new snapshot keeps the files shown.
    await render({ sources: [...sources], refresh: 1 })
    assert.equal(all.length, 11)
    await render({ sources, refresh: 2 })
    assert.deepEqual(open(), ['lab/own', 'lab/r0', 'lab/r1'])
    assert.deepEqual(paths(), ['a.mp4', 'b.md', 'c.mp4', 'd.webm'])
    await answer('lab/own', '', 503)
    assert.deepEqual(paths(), ['a.mp4', 'b.md', 'c.mp4', 'd.webm'])
    await answer('lab/r1', '', 403)
    assert.deepEqual(paths(), ['a.mp4', 'b.md', 'd.webm'])

    // Another selection never shows or waits for the previous bead's files.
    await render({ sources: [{ project: 'lab', bead: 'next' }], refresh: 2 })
    assert.deepEqual(paths(), [])
    assert.deepEqual(view().failed, [])
    assert.deepEqual(open(), ['lab/next'])
    await answer('lab/next', list('next.mp4'))
    assert.deepEqual(paths(), ['next.mp4'])
    await render({ sources: [], refresh: 2 })
    assert.deepEqual(paths(), [])
    assert.deepEqual(open(), [])
  }))

test('a regular card sends nothing without a projection and drops late answers after a switch', () =>
  probe((mod, { project, card }) => mod.useCardArtifacts(project, 'demo', card), async ({ render, view, open, all, answer, act }) => {
    await render({ card: 'k1' })
    await render({ project: 'Studio' })
    assert.deepEqual(all, [])
    const view1 = { project: 'Studio', nodes: ['k1', 'k2'].map(id => ({ id: 'am-' + id, card: { board: 'demo', id } })) }
    await render({ project: 'Studio', card: 'k1' })
    assert.deepEqual(open(), ['Studio'])
    await answer('Studio', '', 503)
    assert.match(view().failed[0].error, /Couldn’t check/)
    await act(() => view().retry())
    await answer('Studio', view1)
    await answer('Studio/am-k1', list('one.mp4'))
    assert.deepEqual(view().files.map(f => [f.bead, f.path]), [['am-k1', 'one.mp4']])
    await render({ project: 'Studio', card: 'k2' })
    assert.deepEqual(view().files, [])
    await answer('Studio', view1)
    assert.deepEqual(open(), ['Studio/am-k2'])
    await render({ project: 'Studio', card: 'k1' })
    assert.deepEqual(open(), ['Studio'])
    assert.deepEqual(view().files, [])
  }))

// Optional end-to-end fixture. Go uses Server.ServeHTTP in memory. Chromium
// uses intercepted responses only, with an ephemeral profile and Lax cookie.
const browserModule = process.env.STRAND_ARTIFACT_BROWSER
if (process.env.STRAND_ARTIFACT_REPLAY === '1' || browserModule) {
  const log = execFileSync('go', ['test', '-mod=readonly', '-buildvcs=false', '-count=1', '-v', '-run', '^TestStrandArtifactRoutes$', './internal/server'], {
    cwd: new URL('../../', import.meta.url), encoding: 'utf8',
    env: { ...process.env, GOPROXY: 'off', GOSUMDB: 'off', GOTOOLCHAIN: 'local', STRAND_ARTIFACT_REPLAY: '1' },
  })
  const routes: Record<string, { Body: string; Type: string; CSP: string; Frame: string }> =
    JSON.parse(log.match(/ARTIFACT_FIXTURE (.+)/)![1])
  const lookup = (path: string) => routes[path.replace(/^\/notes\//, '/')]
  const bundle = buildSync({ ...build, stdin: { resolveDir: import.meta.dirname, loader: 'tsx', contents: `
    import { createRoot } from 'react-dom/client'
    import './styles.css'
    import './StrandWorkspace.css'
    import { StrandArtifacts } from './StrandArtifacts'
    createRoot(document.getElementById('app')).render(<StrandArtifacts project="lab" bead="wg-test" />)
  ` } }).outputFiles

  test('web entries round-trip against the real private route fixture', async () => {
    const mod = component(pagePath, async input => new Response(Buffer.from(lookup(String(input)).Body, 'base64')))
    const list = await mod.loadStrandArtifacts(ref, signal)
    assert.ok(Array.isArray(list))
    assert.equal(list.length, 2)
    for (const row of list) {
      const [raw, preview] = hrefs(renderToStaticMarkup(createElement(mod.StrandArtifact, { ...ref, ...row })))
      assert.match(lookup(raw).Type, /^text\/plain/)
      assert.match(lookup(raw).CSP, /^sandbox;/)
      assert.match(lookup(preview).CSP, /^sandbox allow-same-origin;/)
      const source = Buffer.from(lookup(preview).Body, 'base64').toString()
      assert.doesNotMatch(source, /<script|onclick=/)
      const query = source.match(/<img src="([^"]+)"/)![1].replaceAll('&amp;', '&')
      const img = lookup(preview.split('?')[0] + query)
      assert.equal(img.Type, 'image/gif')
      assert.match(img.CSP, /^sandbox;/)
    }
  })

  if (browserModule) test('offline Chromium follows protected links and loads SameSite media', async () => {
    const { chromium } = require(browserModule)
    const browser = await chromium.launch({ headless: true, args: ['--disable-background-networking', '--host-resolver-rules=MAP * ~NOTFOUND'] })
    try {
      const origin = 'https://fixture.invalid'
      const ctx = await browser.newContext({ offline: true, serviceWorkers: 'block', viewport: { width: 360, height: 680 } })
      ctx.setDefaultTimeout(5000)
      await ctx.addCookies([{ url: origin, name: 'session', value: 'fixture', secure: true, httpOnly: true, sameSite: 'Lax' }])
      const missing: string[] = []
      await ctx.route('**/*', async (route: any) => {
        const req = route.request()
        const url = new URL(req.url())
        if (url.origin !== origin || req.method() !== 'GET') return route.abort()
        if (url.pathname === pagePath) return route.fulfill({ contentType: 'text/html', body:
          '<!doctype html><div class="strand-inspector" id="app"></div><script src="/app.js"></script><link rel="stylesheet" href="/app.css">' })
        for (const ext of ['js', 'css']) if (url.pathname === '/app.' + ext) {
          return route.fulfill({ contentType: ext === 'js' ? 'application/javascript' : 'text/css', body: bundle.find(f => f.path.endsWith('.' + ext))!.text })
        }
        const response = lookup(url.pathname + url.search)
        if (!response) return route.fulfill({ status: 404 })
        if (await req.headerValue('cookie') !== 'session=fixture') {
          missing.push(url.pathname + url.search)
          return route.fulfill({ status: 401 })
        }
        const headers: Record<string, string> = { 'X-Frame-Options': response.Frame, 'X-Content-Type-Options': 'nosniff' }
        if (response.CSP) headers['Content-Security-Policy'] = response.CSP
        return route.fulfill({ headers, contentType: response.Type, body: Buffer.from(response.Body, 'base64') })
      })
      const page = await ctx.newPage()
      await page.goto(origin + pagePath)
      await page.getByRole('heading', { name: 'Artifacts' }).waitFor()
      assert.equal(await page.getByRole('link').count(), 4)
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      for (const action of ['Raw', 'Preview']) for (const path of ['review/Results & notes.md', 'review/report.html']) {
        const next = ctx.waitForEvent('page')
        await page.getByRole('link', { name: action + ' ' + path, exact: true }).click()
        const tab = await next
        await tab.waitForLoadState('load')
        assert.equal(await tab.locator('script').count(), 0)
        if (action === 'Preview') {
          assert.deepEqual(missing, [])
          assert.equal(await tab.locator('img').evaluate((img: HTMLImageElement) => img.naturalWidth), 1)
        } else assert.match(await tab.locator('body').innerText(), /<script>/)
        await tab.close()
      }
    } finally { await browser.close() }
  })
}

test('only a marked goal links to the isolated report and Raw stays plain', () => {
  const { artifactHref } = component(pagePath, forbidden)
  const report = { ...ref, path: 'summary.html', size: 200 }
  assert.match(artifactHref(report, 'preview')!, /view=preview$/)
  assert.match(artifactHref({ ...report, goal: true }, 'preview')!, /view=goal$/)
  assert.match(artifactHref({ ...report, goal: true }, 'raw')!, /view=raw$/)
})
