import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createRequire } from 'node:module'
import test from 'node:test'
import { buildSync } from 'esbuild'
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'

const require = createRequire(import.meta.url)
const ref = { project: 'lab', bead: 'wg-test' }
const pagePath = '/notes/kanban/_strand'
const build = { absWorkingDir: import.meta.dirname, outdir: '.', bundle: true, jsx: 'automatic' as const, write: false }
const files = buildSync({ ...build, entryPoints: ['StrandArtifacts.tsx'], platform: 'node', packages: 'external' }).outputFiles
function component(pathname: string, request: typeof fetch) {
  const mod = { exports: {} }
  const script = files.find(f => f.path.endsWith('.js'))!.text
  new Function('require', 'module', 'window', 'fetch', script)(require, mod, { location: { pathname } }, request)
  return mod.exports as typeof import('./StrandArtifacts.tsx')
}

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
