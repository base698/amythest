// Run the actual inspector from source, without writing dist, starting a
// server, contacting Herdr or using an existing browser profile.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { build } from 'esbuild'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const ui = new URL('./', import.meta.url)
const home = 'https://fixture.invalid/notes/kanban/'
const html = readFileSync(new URL('index.html', ui), 'utf8').replaceAll('"/kanban/', '"/notes/kanban/')
const assets = await build({ entryPoints: [new URL('main.tsx', ui).pathname], write: false, bundle: true,
  jsx: 'automatic', format: 'esm', outdir: 'memory', minify: true })
const asset = ext => assets.outputFiles.find(f => f.path.endsWith(ext)).text
const screenshots = process.env.STRAND_CANVAS_SCREENSHOTS
const browser = await chromium.launch({ headless: true, args: ['--disable-background-networking'] })
try {
  for (const width of [1380, 390]) {
    const mobile = width === 390
    const page = await browser.newPage({ viewport: { width, height: 844 }, offline: true, serviceWorkers: 'block',
      hasTouch: mobile, isMobile: mobile, colorScheme: mobile ? 'light' : 'dark' })
    const capture = async state => {
      if (screenshots) await page.screenshot({ path: join(screenshots, 'Strand-Canvas-' + width + '-' + state + '.png'), animations: 'disabled' })
    }
    // Exercise image loading and aspect ratio with a non-square drawing.
    const drawing = await page.evaluate(() => {
      const canvas = document.createElement('canvas')
      canvas.width = 640
      canvas.height = 320
      const ctx = canvas.getContext('2d')
      ctx.lineWidth = 4
      ctx.strokeStyle = '#536983'
      ctx.beginPath()
      ctx.moveTo(240, 160)
      ctx.lineTo(320, 160)
      ctx.lineTo(320, 82)
      ctx.lineTo(403, 82)
      ctx.moveTo(320, 160)
      ctx.lineTo(320, 238)
      ctx.lineTo(403, 238)
      ctx.stroke()
      ctx.textAlign = 'center'
      ctx.font = 'bold 26px sans-serif'
      for (const [x, y, label, fill] of [[40, 115, 'Controller', '#e1e7ff'], [403, 37, 'Design', '#d4f5ec'], [403, 193, 'Publishing', '#ffebd1']]) {
        ctx.fillStyle = fill
        ctx.beginPath()
        ctx.roundRect(x, y, 200, 90, 18)
        ctx.fill()
        ctx.stroke()
        ctx.fillStyle = '#293f60'
        ctx.fillText(label, x + 100, y + 54)
      }
      return canvas.toDataURL().split(',')[1]
    })
    const failures = [], writes = []
    page.on('pageerror', e => failures.push(e.message))
    page.setDefaultTimeout(4500)
    const project = 'demo', project_id = 'private-demo', bead = 'wg-a', id = 'abcdefghijkl'
    const nodes = [bead, 'wg-b'].map(id => ({ id, title: id === bead ? 'Pair a Strand with a workspace' : 'Verify the controller handoff',
      type: 'task', column: 'ready', status: 'open', priority: 2 }))
    const item = { id, title: 'Workspace routing', rev: 7, drawing: true, updated: '2026-01-01', applied: 0, inbox: 0, attached: true }
    const view = { project, project_id, bead, revision: 'p1', canEdit: true, items: [item], pins: [] }
    let deny = false, conflict = true, exported = false
    await page.route('**/*', route => {
      const r = route.request(), url = new URL(r.url())
      if (url.origin !== new URL(home).origin) { failures.push(r.url()); return route.abort() }
      const endpoint = url.pathname.replace(/^\/notes\/kanban\//, '')
      const json = body => route.fulfill({ json: body })
      const status = status => route.fulfill({ status })
      if (endpoint === 'api/strand/canvas') {
        const selected = url.searchParams.get('bead')
        if (exported || url.searchParams.get('project_id') !== project_id || url.searchParams.get('project') !== project) failures.push(r.url())
        if (deny) return status(403)
        if (r.method() === 'GET') return json(selected === bead ? view : { ...view, bead: selected, items: [], pins: [] })
        if (r.method() === 'POST') {
          writes.push([r.headers()['x-csrf-token'], r.postDataJSON()])
          if (conflict) return status(409)
          view.revision = 'p2'
          view.pins = [{ id, rev: 7, oid: 'sha256:' + '1'.repeat(64), selected: true, size: 42 }]
          return json({ project_id, bead, id, rev: 7 })
        }
      }
      if (r.method() !== 'GET' || endpoint === '/notes/api/canvas') {
        failures.push(r.url())
        return route.abort()
      }
      if (endpoint === '_strand') return route.fulfill({ contentType: 'text/html', body: html })
      if (endpoint === 'main.js') return route.fulfill({ contentType: 'application/javascript', body: asset('.js') })
      if (endpoint === 'main.css') return route.fulfill({ contentType: 'text/css', body: asset('.css') })
      if (endpoint === 'api/session') return json({ user: 'fixture', csrf: 'test' })
      if (endpoint === 'api/boards') return json([])
      if (endpoint === 'api/strand/edits') return exported ? status(404) : json({ project, project_id, nodes, revision: view.revision, canEdit: true })
      if (endpoint === 'api/strand' && url.searchParams.has('canvases')) {
        if (!exported || url.searchParams.get('canvases') !== bead || url.searchParams.get('project') !== project) failures.push(r.url())
        return deny ? status(403) : json({ project, bead, board: 'desk', card: 'k_demo', items: [{ ...item, attached: false }] })
      }
      if (endpoint === 'api/strand') return json(url.searchParams.has('project') ? { project, nodes } : [project])
      if (endpoint === '/notes/api/canvas/' + id + '/drawing.png') return route.fulfill({ contentType: 'image/png',
        body: Buffer.from(drawing, 'base64') })
      return status(404)
    })
    const panel = page.locator('.strand-inspector')
    const button = name => page.getByRole('button', { name, exact: true })
    const press = control => mobile ? control.tap() : control.click()
    const tab = name => press(panel.getByRole('tab', { name, exact: true }))
    const title = panel.getByLabel('Canvas title', { exact: true })
    const refresh = panel.getByRole('button', { name: 'Refresh', exact: true })
    const sheet = panel.locator('.canvas-sheet')
    const address = home + '_strand?project=demo&bead=wg-a'
    await page.goto(address)
    await tab('Canvas')
    await sheet.locator('img').evaluate(img => img.decode())
    assert.equal(await sheet.locator('img').evaluate(img => img.naturalWidth), 640)
    assert.ok(await sheet.evaluate(el => {
      const frame = el.closest('.strand-inspector').getBoundingClientRect(), rect = el.getBoundingClientRect()
      return rect.top >= frame.top && rect.bottom <= frame.bottom && rect.bottom <= innerHeight
    }), 'The drawing and Open link should be visible together')
    await capture('board')
    await press(button('New canvas'))
    await title.fill('Keep this draft')
    await button('Graph').click()
    await tab('Overview')
    await tab('Canvas')
    await title.waitFor()
    assert.equal(await title.inputValue(), 'Keep this draft')
    assert.equal(await sheet.getAttribute('href'), '/notes/canvas/' + id)
    assert.equal(await sheet.getAttribute('target'), '_blank')
    await capture('graph')
    await button('Board').click()
    for (const selected of ['wg-b', bead]) {
      await page.locator('.strand-viewport [data-card-id="' + selected + '"]').click()
      await tab('Canvas')
      if (selected !== bead) await panel.getByText('No canvases attached yet.').waitFor()
    }
    await title.waitFor()
    assert.equal(await title.inputValue(), 'Keep this draft')
    await press(button('Share r7 as evidence'))
    await panel.getByRole('alert').waitFor()
    await capture('conflict')
    assert.equal(writes.length, 1)
    await refresh.click()
    await title.waitFor()
    assert.equal(await title.inputValue(), 'Keep this draft')
    conflict = false
    await press(button('Share r7 as evidence'))
    const download = panel.getByRole('link', { name: 'Download r7' })
    await download.waitFor()
    assert.match(await download.getAttribute('href'), /r7\.excalidraw&oid=sha256%3A1{64}$/)
    assert.deepEqual(writes, Array(2).fill(['test', { action: 'share', id, rev: 7, revision: 'p1' }]))
    item.rev = 8
    await refresh.click()
    await panel.getByText(/Handoff r7 differs/).waitFor()
    await button('Share r8 as evidence').waitFor()
    await download.scrollIntoViewIfNeeded()
    await capture('evidence')
    assert.ok(await panel.evaluate(el => el.scrollWidth <= el.clientWidth))
    assert.ok(await panel.locator('.strand-canvas').evaluate(el => el.scrollWidth <= el.clientWidth))
    if (width === 390) assert.ok((await button('Share r8 as evidence').boundingBox()).height >= 44)
    deny = true
    await refresh.click()
    await panel.getByRole('alert').waitFor()
    assert.equal(await panel.locator('.canvas-sheet, .strand-canvas-pins').count(), 0)
    exported = true
    nodes[0].description = 'See /notes/canvas/' + id
    await page.goto(address)
    await tab('Canvas')
    await panel.getByText('Links in bead text').waitFor()
    assert.equal(await button('New canvas').count(), 0)
    assert.equal(await panel.locator('.canvas-sheet').count(), 0)
    nodes[0].card = { board: 'desk', id: 'k_demo' }
    deny = false
    await page.goto(address + '&view=graph')
    await tab('Canvas')
    await sheet.getByText(/Live r8/).waitFor()
    assert.equal(await sheet.getAttribute('href'), '/notes/canvas/' + id)
    assert.equal(await panel.getByText('Links in bead text').count(), 0)
    assert.equal(await button('Share r8 as evidence').count(), 0)
    deny = true
    await refresh.click()
    await panel.getByRole('alert').waitFor()
    assert.equal(await sheet.count(), 0)
    assert.deepEqual(failures, [])
    await page.close()
    console.log('Strand Canvas inspector passed at ' + width + 'px')
  }
} finally {
  await browser.close()
}
