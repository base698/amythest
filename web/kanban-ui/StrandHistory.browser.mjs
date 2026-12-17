// Run with a local playwright-core and its existing headless Chromium.
// Bundle the actual workspace in memory and intercept all page requests.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { buildSync } from 'esbuild'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const project = 'desk & lab'
const data = JSON.parse(readFileSync(new URL('../../internal/strand/sessionview/testdata/history.json', import.meta.url)))
delete data.sessions[1].work[0].runs[1].evidence[0].media_hash
const files = buildSync({
  stdin: {
    resolveDir: import.meta.dirname, loader: 'tsx',
    contents: `
      import { useState } from 'react'
      import { createRoot } from 'react-dom/client'
      import './styles.css'
      import { StrandViews } from './StrandWorkspace'
      function Fixture() {
        const [route, go] = useState({ project: ${JSON.stringify(project)}, view: 'board', scope: '', bead: 'wg-7' })
        return <StrandViews projects={[route.project]} route={route} go={go} onReturn={() => {}} returnLabel="Kanban" />
      }
      createRoot(document.getElementById('root')).render(<Fixture />)
    `,
  },
  write: false, bundle: true, jsx: 'automatic', outdir: '.', minify: true,
}).outputFiles

const browser = await chromium.launch({ headless: true, args: ['--disable-background-networking'] })
try {
  const page = await browser.newPage({ viewport: { width: 1280, height: 820 }, serviceWorkers: 'block' })
  page.setDefaultTimeout(4000)
  const failures = [], reads = []
  page.on('pageerror', e => failures.push(e.message))
  const nodes = ['wg-7', 'other', 'absent'].map(id => ({
    id, title: id, type: 'task', priority: 2, status: 'open', column: 'ready',
    workgraph: { controller: { id: 'untrusted' } }, history: { sessions: [{ title: 'untrusted' }] },
    external_ref: 'https://example.invalid/untrusted',
  }))
  let mode = 'ok', release
  const delayed = new Promise(resolve => { release = resolve })
  const origin = 'https://fixture.invalid'
  await page.route('**/*', async route => {
    const request = route.request(), url = new URL(request.url())
    const q = url.searchParams
    if (url.origin === origin && request.method() === 'GET') {
      if (request.resourceType() === 'document') return route.fulfill({
        contentType: 'text/html',
        body: '<!doctype html><meta name="viewport" content="width=device-width"><link rel="stylesheet" href="panel.css"><div id="root"></div><script src="panel.js"></script>',
      })
      if (url.pathname.endsWith('/panel.js')) return route.fulfill({ contentType: 'application/javascript', body: files.find(f => f.path.endsWith('.js')).text })
      if (url.pathname.endsWith('/panel.css')) return route.fulfill({ contentType: 'text/css', body: files.find(f => f.path.endsWith('.css')).text })
      if (url.pathname === '/notes/kanban/api/strand/artifacts') return route.fulfill({ status: 404 })
      if (url.pathname === '/notes/kanban/api/strand/edits') return route.fulfill({ status: 404 })
      if (q.get('project') === project) {
        if (url.pathname === '/notes/kanban/api/strand') return route.fulfill({ json: { project, nodes } })
        if (url.pathname === '/notes/kanban/api/strand/notes' &&
            nodes.some(n => n.id === q.get('bead')) && /^[a-f0-9]{64}$/.test(q.get('view_hash'))) {
          return route.fulfill({ status: 404 })
        }
        if (url.pathname === '/notes/kanban/api/strand/history') {
          const bead = q.get('bead')
          reads.push(bead)
          if (bead === 'absent') return route.fulfill({ status: 404 })
          if (bead === 'other') {
            await delayed
            return route.fulfill({ json: {
              project, project_id: 'demo', history: { bead: { project_id: 'demo', bead }, sessions: [{ provider: 'Late result' }] },
            } }).catch(() => {})
          }
          if (mode === 'revoked') return route.fulfill({ status: 403, body: 'private error' })
          if (mode === 'unavailable') return route.fulfill({ status: 503, body: 'private error' })
          return route.fulfill({ json: {
            project, project_id: mode === 'mismatch' ? 'wrong' : 'demo', history: data, work_links: mode === 'links',
          } })
        }
      }
    }
    failures.push(request.method() + ' ' + request.url())
    return route.abort()
  })
  await page.goto(origin + '/notes/kanban/_strand')
  const inspector = page.locator('.strand-inspector')
  const summary = inspector.locator('.strand-history-disclosure > summary')
  const panel = inspector.getByRole('region', { name: 'Session history for demo/wg-7' })
  const select = id => page.locator('.strand-viewport [data-card-id="' + id + '"]').first().click()
  const refresh = () => page.getByRole('button', { name: 'Refresh', exact: true }).click()
  const retry = () => inspector.getByRole('button', { name: 'Retry history' }).click()
  await summary.press('Enter')
  await panel.getByText('Current controller', { exact: true }).waitFor()
  await panel.getByText('Former controller', { exact: true }).waitFor()
  assert.equal(await panel.locator('a').count(), 0)
  assert.equal(await panel.locator('button').count(), 0)
  assert.equal(await panel.locator('summary').count(), 3)
  const first = panel.locator('details.strand-run').filter({ has: page.locator('summary code', { hasText: /^run-1$/ }) })
  const paused = first.locator('summary')
  assert.match(await paused.innerText(), /abandoned/i)
  await paused.press('Space')
  const original = first.getByText(/Original Strand/)
  await original.waitFor()
  assert.equal(await original.locator('code').textContent(), 'wg-0')
  assert.doesNotMatch(await inspector.innerText(), /untrusted/)
  await page.getByRole('button', { name: 'Graph', exact: true }).click()
  await original.waitFor()
  await page.setViewportSize({ width: 390, height: 844 })
  assert.ok(await panel.evaluate(el => el.scrollWidth <= el.clientWidth))
  await page.setViewportSize({ width: 1280, height: 820 })
  mode = 'mismatch'
  await refresh()
  await inspector.getByText('Session history is unavailable.', { exact: true }).waitFor()
  assert.equal(await inspector.locator('.strand-history').count(), 0)
  mode = 'links'
  await retry()
  await summary.press('Enter')
  await paused.press('Enter')
  assert.equal(await panel.getByRole('link', { name: /Work snapshot.*run-1/ }).getAttribute('href'), '/notes/api/work/snapshot?run_id=run-1')
  mode = 'revoked'
  await refresh()
  await inspector.getByText(/Sign in again/).waitFor()
  mode = 'unavailable'
  await retry()
  await inspector.getByText(/Session history is unavailable/).waitFor()
  assert.doesNotMatch(await inspector.innerText(), /private error|codex:atlas/)
  mode = 'ok'
  const historyFor = id => request => {
    const url = new URL(request.url())
    return url.pathname === '/notes/kanban/api/strand/history' && url.searchParams.get('bead') === id
  }
  const otherRead = page.waitForRequest(historyFor('other'))
  await select('other')
  await otherRead
  await select('wg-7')
  await summary.press('Enter')
  release()
  await panel.getByText('Former controller', { exact: true }).waitFor()
  assert.doesNotMatch(await inspector.innerText(), /Late result/)
  const absentRead = page.waitForResponse(historyFor('absent'))
  await select('absent')
  assert.equal((await absentRead).status(), 404)
  await inspector.getByText('Loading session history…').waitFor({ state: 'hidden' })
  assert.equal(await inspector.locator('.strand-history-disclosure').count(), 0)
  assert.ok(reads.includes('absent') && reads.includes('other') && reads.includes('wg-7'))
  assert.deepEqual(failures, [])
  console.log('Strand history inspector passed on synthetic Board and Graph views.')
} finally {
  await browser.close()
}
