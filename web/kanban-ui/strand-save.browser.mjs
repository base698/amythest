// Isolated SPA check. All fixture requests, including PATCH, stay in Chromium.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const asset = name => readFileSync(new URL('../dist/kanban-ui/' + name, import.meta.url), 'utf8')
const home = 'https://fixture.invalid/notes/kanban/'
const project = 'demo'
const node = { id: 'wg-a', title: 'Before', type: 'task', column: 'ready', status: 'open', priority: 2 }
const snapshot = { project, project_id: 'verified', revision: 'rev1', canEdit: true, nodes: [node] }
const browser = await chromium.launch({ headless: true, args: ['--disable-background-networking'] })
try {
  const page = await browser.newPage({ serviceWorkers: 'block', offline: true })
  page.setDefaultTimeout(4500)
  const failures = [], writes = []
  let deferRead, deferWrite, conflict = false
  page.on('pageerror', e => failures.push(e.message))
  await page.route('**/*', async route => {
    const request = route.request(), url = new URL(request.url())
    const endpoint = url.pathname.replace(/^\/notes\/kanban\//, '')
    if (url.origin === new URL(home).origin && request.method() === 'GET') {
      if (endpoint === '_strand') return route.fulfill({
        contentType: 'text/html', body: asset('index.html').replaceAll('"/kanban/', '"/notes/kanban/'),
      })
      if (endpoint === 'main.js') return route.fulfill({ contentType: 'application/javascript', body: asset(endpoint) })
      if (endpoint === 'main.css') return route.fulfill({ contentType: 'text/css', body: asset(endpoint) })
      if (endpoint === 'api/session') return route.fulfill({ json: { user: 'fixture', csrf: 'fixture-csrf' } })
      if (endpoint === 'api/boards') return route.fulfill({ json: [] })
      if (endpoint === 'api/strand') return route.fulfill({ json: [project] })
      if (endpoint === 'api/strand/edits') {
        const body = JSON.stringify(snapshot)
        if (deferRead) await deferRead.promise
        return route.fulfill({ contentType: 'application/json', body })
      }
      return route.fulfill({ status: 404 })
    }
    if (url.href === home + 'api/strand/edits?project=demo' && request.method() === 'PATCH') {
      const patch = request.postDataJSON()
      writes.push({ patch, csrf: request.headers()['x-csrf-token'] })
      if (conflict) return route.fulfill({ status: 409 })
      if (deferWrite) await deferWrite.promise
      node.title = patch.title
      snapshot.revision = 'rev' + (writes.length + 1)
      return route.fulfill({ json: snapshot })
    }
    failures.push(request.method() + ' ' + request.url())
    return route.abort()
  })
  const button = name => page.getByRole('button', { name, exact: true })
  const panel = page.locator('.strand-inspector')
  const title = panel.getByLabel('Title', { exact: true })
  const save = button('Save bead')
  await page.goto(home + '_strand?project=demo&bead=wg-a')
  await button('Edit draft').click()
  await title.fill('Submitted')
  deferRead = Promise.withResolvers()
  const read = page.waitForRequest(r => r.method() === 'GET' && r.url().includes('/edits?'))
  await button('Refresh').click()
  await read
  deferWrite = Promise.withResolvers()
  await save.click()
  await button('Saving…').waitFor()
  await title.fill('Typed while saving')
  deferWrite.resolve()
  await save.waitFor()
  deferRead.resolve()
  await page.waitForFunction(() => [...document.querySelectorAll('button')].some(b => b.textContent === 'Refresh' && !b.disabled))
  assert.equal(await title.inputValue(), 'Typed while saving')
  assert.equal(await save.isEnabled(), true)
  assert.deepEqual(writes, [{ csrf: 'fixture-csrf', patch: {
    project_id: 'verified', bead: 'wg-a', revision: 'rev1', title: 'Submitted',
  } }])
  await button('Graph').click()
  await save.click()
  await save.waitFor({ state: 'detached' })
  assert.equal(writes[1].patch.revision, 'rev2')
  assert.equal(node.title, 'Typed while saving')
  conflict = true
  await title.fill('Keep on conflict')
  await save.click()
  await panel.getByRole('alert').waitFor()
  assert.equal(await title.inputValue(), 'Keep on conflict')
  assert.equal(writes.length, 3)
  assert.deepEqual(failures, [])
  console.log('Strand saves retained newer drafts and ignored stale reads.')
} finally {
  await browser.close()
}
