// Open nested Strands from a linked board with a mouse and with touch.
// Bundles the app from source in memory. No dist, server or user profile.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { build } from 'esbuild'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const ui = new URL('./', import.meta.url)
const home = 'https://fixture.invalid/notes/kanban/'
const html = readFileSync(new URL('index.html', ui), 'utf8').replaceAll('"/kanban/', '"/notes/kanban/')
const assets = await build({ entryPoints: [new URL('main.tsx', ui).pathname], write: false, bundle: true,
  jsx: 'automatic', format: 'esm', outdir: 'memory', minify: true })
const asset = ext => assets.outputFiles.find(f => f.path.endsWith(ext)).text
const screenshots = process.argv[3] // optional directory

const list = 'Launch / board', work = 'launch & work'
const board = { name: 'demo', displayName: 'Demo', counts: { ready: 1 }, cards: [{
  id: 'k_one', title: 'Ship the app', status: 'ready', priority: 'p1', labels: [], description: '',
  comments: [], attachments: [], createdAt: '2026-01-01', updatedAt: '2026-01-02',
}] }
const task = (id, title, parent, fields) => ({ id, title, parent, type: 'task', column: 'ready', status: 'open', priority: 2, ...fields })
const group = (id, title, parent, completed, total, fields) =>
  task(id, title, parent, { type: 'epic', workgraph: true, childProgress: { completed, total }, ...fields })
const blocks = id => ({ type: 'blocks', depends_on_id: id })
const cards = [task('am-k_one', 'Ship the app', undefined, {
  card: { board: 'demo', id: 'k_one' }, related: [{ project: work, bead: 'wg-pack', title: 'Package', state: 'open' }],
})]
const fixture = () => [
  group('wg-root', 'Release', undefined, 1, 6),
  task('wg-plan', 'Write the plan', 'wg-root', {
    related: [{ project: list, bead: 'am-k_one', title: 'Ship the app', state: 'open' }],
  }),
  group('wg-build', 'Build', 'wg-root', 1, 4),
  task('wg-compile', 'Compile', 'wg-build', { column: 'done', status: 'closed' }),
  group('wg-pack', 'Package', 'wg-build', 0, 2),
  task('wg-sign', 'Sign the archive', 'wg-pack', { column: 'in_progress', status: 'in_progress' }),
  task('wg-ship', 'Upload the archive', 'wg-pack', { dependencies: [blocks('wg-sign')] }),
  // An epic with no workgraph record still opens as its own level.
  group('wg-notes', 'Release notes', 'wg-build', 0, 1, { workgraph: undefined }),
  task('wg-draft', 'Draft the notes', 'wg-notes'),
  group('wg-check', 'Check', 'wg-root', 0, 1),
  task('wg-review', 'Review the build', 'wg-check', {
    blocked: true, waiting: [{ kind: 'approval', bead: 'wg-build' }], inputs: ['wg-build'], dependencies: [blocks('wg-sign')],
  }),
]

const browser = await chromium.launch({ headless: true, executablePath: process.env.CHROMIUM_PATH || undefined,
  args: ['--disable-background-networking', '--no-sandbox'] })
try {
  for (const touch of [false, true]) {
    const page = await browser.newPage({ viewport: touch ? { width: 390, height: 844 } : { width: 1380, height: 900 },
      hasTouch: touch, isMobile: touch, offline: true, serviceWorkers: 'block', colorScheme: 'dark' })
    page.setDefaultTimeout(4000)
    const errors = []
    let nodes = fixture()
    page.on('pageerror', e => errors.push(e.message))
    await page.route('**/*', route => {
      const request = route.request(), url = new URL(request.url())
      if (request.method() !== 'GET' || url.origin !== new URL(home).origin) {
        errors.push(request.method() + ' ' + request.url())
        return route.abort()
      }
      const endpoint = url.pathname.replace(/^\/notes\/kanban\//, '')
      if (endpoint === 'main.js') return route.fulfill({ contentType: 'application/javascript', body: asset('.js') })
      if (endpoint === 'main.css') return route.fulfill({ contentType: 'text/css', body: asset('.css') })
      if (endpoint === '/notes/gen/themes.css') return route.fulfill({ contentType: 'text/css', body: '' })
      if (endpoint === 'api/session') return route.fulfill({ json: { user: 'test', csrf: 'fixture' } })
      if (endpoint === 'api/boards') return route.fulfill({ json: [board] })
      if (endpoint === 'api/boards/demo') return route.fulfill({ json: board })
      if (endpoint === 'api/strand' && !url.searchParams.has('card')) {
        if (url.searchParams.has('bindings')) return route.fulfill({ json: { [list]: 'demo' } })
        const project = url.searchParams.get('project')
        return route.fulfill({ json: project ? { project, nodes: project === work ? nodes : cards } : [list, work] })
      }
      if (request.resourceType() === 'document') return route.fulfill({ contentType: 'text/html', body: html })
      return route.fulfill({ status: 404 })
    })

    const act = target => touch ? target.tap() : target.click()
    const button = name => page.getByRole('button', { name, exact: true })
    const node = id => page.locator('.strand-node[data-card-id="' + id + '"]')
    const panel = page.getByLabel('Selected bead')
    const zoom = page.getByLabel('Graph zoom')
    const trail = page.locator('.strand-trail')
    const crumb = name => trail.getByRole('link', { name, exact: true })
    // Check the address, the drawn beads, the breadcrumbs, the count and the
    // inspector together, so no part can lag behind the level on screen.
    async function expect({ scope = '', bead = '', ids, crumbs, count, zoom: level = '75' }) {
      await page.waitForFunction(want => [...document.querySelectorAll('.strand-node')]
        .map(n => n.dataset.cardId).sort().join() === want, [...ids].sort().join())
      const query = Object.fromEntries(new URL(page.url()).searchParams)
      assert.deepEqual(query, { project: list, view: 'graph', source: work, ...(scope && { scope }), ...(bead && { bead }) })
      assert.deepEqual(await trail.getByRole('link').allInnerTexts(), crumbs)
      assert.equal(await trail.locator('[aria-current]').innerText(), crumbs.at(-1))
      assert.ok((await trail.innerText()).includes(count + ' done'), await trail.innerText())
      assert.equal(await page.getByLabel('Graph source').inputValue(), work)
      assert.equal(await zoom.inputValue(), level)
      assert.deepEqual(await page.locator('.strand-inspector code').first().allInnerTexts(), bead ? [bead] : [])
      const marked = await page.locator('.strand-node[data-selected=true]').evaluateAll(all => all.map(n => n.dataset.cardId))
      assert.deepEqual(marked, bead ? [bead] : [])
    }
    const root = { ids: ['wg-plan', 'wg-build', 'wg-check'], crumbs: ['Release'], count: '1/6' }
    const inBuild = { scope: 'wg-build', ids: ['wg-compile', 'wg-pack', 'wg-notes'], crumbs: ['Release', 'Build'], count: '1/4' }
    const inPack = { scope: 'wg-pack', ids: ['wg-sign', 'wg-ship'], crumbs: ['Release', 'Build', 'Package'], count: '0/2' }
    const inCheck = { scope: 'wg-check', ids: ['wg-review'], crumbs: ['Release', 'Check'], count: '0/1' }
    const capture = async name => {
      if (screenshots) await page.screenshot({ path: join(screenshots, 'Strand-Drill-' + (touch ? 'touch-' : 'mouse-') + name + '.png') })
    }

    try {
      // The picker opens each project's own view, regardless of the last view.
      await page.goto(home + 'demo')
      await button('Open Ship the app').waitFor()
      const picker = page.getByLabel('Strand project', { exact: true })
      const source = page.getByLabel('Graph source', { exact: true })
      await picker.selectOption(work)
      await node('wg-plan').waitFor()
      assert.deepEqual(Object.fromEntries(new URL(page.url()).searchParams), { project: work, view: 'graph' })
      await picker.selectOption(list)
      await button('Open Ship the app').waitFor()
      assert.equal(page.url(), home + 'demo')

      // Graph stays on the board's cards unless the user chooses the linked Strand.
      await act(button('Graph'))
      await node('am-k_one').waitFor()
      assert.equal(await source.inputValue(), list)
      assert.equal(await node('wg-plan').count(), 0)
      await source.selectOption(work)
      await expect({ ...root, zoom: '0' })
      await source.selectOption(list)
      await node('am-k_one').waitFor()
      await act(button('Board'))
      await picker.selectOption(work)
      await act(button(list + ' cards'))
      await button('Open Ship the app').waitFor()
      await act(button('Open ' + work + ' Strand ›'))
      await expect({ ...root, zoom: '0' })
      await capture('root')
      // Drag both empty space and a clickable group. At Fit the graph has
      // no natural overflow, and releasing over a card must not open it.
      const plot = page.locator('.strand-plot')
      const origin = await plot.boundingBox()
      const drag = async (x, y, dx, dy) => {
        const before = await plot.boundingBox()
        if (touch) {
          const session = await page.context().newCDPSession(page)
          const send = (type, touchPoints) => session.send('Input.dispatchTouchEvent', { type, touchPoints })
          await send('touchStart', [{ x, y }])
          await send('touchMove', [{ x: x + dx, y: y + dy }])
          await send('touchEnd', [])
          await session.detach()
        } else {
          await page.mouse.move(x, y)
          await page.mouse.down()
          await page.mouse.move(x + dx, y + dy, { steps: 4 })
          await page.mouse.up()
        }
        const after = await plot.boundingBox()
        assert.ok(Math.abs(after.x - before.x - dx) < 2 && Math.abs(after.y - before.y - dy) < 2,
          `pan drifted: ${JSON.stringify({ before, after, dx, dy })}`)
        assert.equal(await page.locator('.strand-stage[data-panning]').count(), 0)
      }
      const area = await page.locator('.graph-viewport').boundingBox()
      await drag(area.x + 8, area.y + 8, 54, 35)
      await act(button('Fit graph'))
      assert.deepEqual(await plot.boundingBox(), origin)
      const groupBox = await node('wg-build').boundingBox()
      await drag(groupBox.x + groupBox.width / 2, groupBox.y + groupBox.height / 2, -45, -30)
      await expect({ ...root, zoom: '0' })
      if (!touch) {
        // An unmodified two-axis scroll should use the same viewport.
        const before = await plot.boundingBox()
        await page.mouse.wheel(32, 24)
        await page.waitForFunction(({ x, y }) => {
          const r = document.querySelector('.strand-plot').getBoundingClientRect()
          return Math.abs(r.x - x + 32) < 2 && Math.abs(r.y - y + 24) < 2
        }, before)
      }
      await act(button('Fit graph'))
      assert.deepEqual(await plot.boundingBox(), origin)
      // Zooming a small, centered plot at an off-center card should keep the
      // same card point under the gesture, even with no scrollable overflow.
      await zoom.selectOption('50')
      await drag(area.x + 8, area.y + 8, 64, 30)
      const centerBefore = await node('wg-plan').evaluate(el => {
        const r = el.getBoundingClientRect()
        return { x: r.x + r.width / 2, y: r.y + r.height / 2 }
      })
      await node('wg-plan').evaluate((el, point) => {
        el.dispatchEvent(new WheelEvent('wheel', { bubbles: true, cancelable: true, ctrlKey: true,
          deltaY: -18, clientX: point.x, clientY: point.y }))
      }, centerBefore)
      await page.waitForFunction(() => document.querySelector('[aria-label="Graph zoom"]').value !== '50')
      await page.waitForTimeout(40)
      const centerAfter = await node('wg-plan').evaluate(el => {
        const r = el.getBoundingClientRect()
        return { x: r.x + r.width / 2, y: r.y + r.height / 2 }
      })
      assert.ok(Math.abs(centerAfter.x - centerBefore.x) < 2 && Math.abs(centerAfter.y - centerBefore.y) < 2,
        `centered gesture drifted: ${JSON.stringify({ centerBefore, centerAfter })}`)
      // Follow-up steps must use the already-panned position, not re-center it.
      for (let i = 0; i < 4; i++) {
        await node('wg-plan').evaluate((el, point) => el.dispatchEvent(new WheelEvent('wheel', {
          bubbles: true, cancelable: true, ctrlKey: true, deltaY: -1, clientX: point.x, clientY: point.y,
        })), centerBefore)
        await page.waitForTimeout(25)
      }
      const repeated = await node('wg-plan').evaluate(el => {
        const r = el.getBoundingClientRect()
        return { x: r.x + r.width / 2, y: r.y + r.height / 2 }
      })
      assert.ok(Math.abs(repeated.x - centerBefore.x) < 2 && Math.abs(repeated.y - centerBefore.y) < 2,
        `repeated gesture drifted: ${JSON.stringify({ centerBefore, repeated })}`)
      if (touch) {
        const pinch = await page.locator('.strand-stage').evaluate((el, point) => {
          const pair = (half) => [new Touch({ identifier: 1, target: el, clientX: point.x - half, clientY: point.y }),
            new Touch({ identifier: 2, target: el, clientX: point.x + half, clientY: point.y })]
          el.dispatchEvent(new TouchEvent('touchstart', { bubbles: true, touches: pair(25) }))
          const move = new TouchEvent('touchmove', { bubbles: true, cancelable: true, touches: pair(30) })
          el.dispatchEvent(move)
          el.dispatchEvent(new TouchEvent('touchend', { bubbles: true, touches: [] }))
          return move.defaultPrevented
        }, centerBefore)
        assert.equal(pinch, true)
        await page.waitForTimeout(40)
        const afterPinch = await node('wg-plan').evaluate(el => {
          const r = el.getBoundingClientRect()
          return { x: r.x + r.width / 2, y: r.y + r.height / 2 }
        })
        assert.ok(Math.abs(afterPinch.x - centerBefore.x) < 2 && Math.abs(afterPinch.y - centerBefore.y) < 2,
          `centered pinch drifted: ${JSON.stringify({ centerBefore, afterPinch })}`)
      }
      await zoom.selectOption('0')
      assert.equal(await page.locator('.strand-plot').evaluate(el => el.style.translate), '', 'Fit retained gesture pan')
      // A large project must truly fit, and scale changes must not reflow it.
      const large = fixture().concat(Array.from({ length: 90 }, (_, i) => task('extra-' + i, 'Extra ' + i, 'wg-root',
        i === 1 ? { dependencies: [blocks('extra-0')] } : {})))
      nodes = large
      await act(button('Refresh'))
      await node('extra-89').waitFor()
      const state = () => page.evaluate(() => {
        const plot = document.querySelector('.strand-plot'), point = document.querySelector('[data-card-id="extra-89"]').parentElement
        return { scale: Number(plot.style.zoom), x: point.style.left, y: point.style.top }
      })
      const viewport = page.locator('.graph-viewport')
      const initialViewport = await viewport.elementHandle()
      const fit = await state()
      assert.ok(fit.scale < .55, `Fit remained clamped at ${fit.scale}`)
      await zoom.selectOption('50')
      const half = await state()
      await zoom.selectOption('75')
      const threeQuarters = await state()
      assert.deepEqual([half.x, half.y], [threeQuarters.x, threeQuarters.y], 'zoom reflowed graph nodes')
      assert.equal(half.scale, .5)
      assert.equal(threeQuarters.scale, .75)
      assert.equal(await viewport.evaluate((el, old) => el === old, initialViewport), true, 'zoom remounted viewport')
      await drag(area.x + 170, area.y + 140, -86, -105)
      const wheel = await page.locator('.strand-stage').evaluate(el => {
        const event = new WheelEvent('wheel', { bubbles: true, cancelable: true, ctrlKey: true, deltaY: -35 })
        el.dispatchEvent(event)
        return event.defaultPrevented
      })
      assert.equal(wheel, true, 'modified wheel zoomed the browser rather than the graph')
      await page.waitForFunction(() => document.querySelector('[aria-label="Graph zoom"]').value !== '75')
      if (touch) {
        const gesture = await page.locator('.strand-stage').evaluate(el => {
          const point = (x, y) => new Touch({ identifier: x, target: el, clientX: x, clientY: y })
          el.dispatchEvent(new TouchEvent('touchstart', { bubbles: true, cancelable: true, touches: [point(100, 100), point(150, 100)] }))
          const event = new TouchEvent('touchmove', { bubbles: true, cancelable: true, touches: [point(100, 100), point(175, 100)] })
          el.dispatchEvent(event)
          return event.defaultPrevented
        })
        assert.equal(gesture, true, 'pinch zoomed the browser rather than the graph')
      }
      if (process.env.ZOOM_ONLY) {
        assert.deepEqual(errors, [])
        console.log('Strand graph zoom passed with ' + (touch ? 'touch' : 'mouse'))
        await page.close()
        continue
      }
      nodes = fixture()
      await act(button('Refresh'))
      await zoom.selectOption('75')
      await act(node('wg-build'))
      await expect(inBuild)
      await capture('child')
      await act(node('wg-pack'))
      await expect(inPack)
      await act(node('wg-sign'))
      await expect({ ...inPack, bead: 'wg-sign' })
      await capture('leaf')

      // A changed read keeps the level, the zoom and the selection.
      nodes.find(n => n.id === 'wg-sign').title = 'Sign both archives'
      nodes.push(task('wg-verify', 'Verify the signature', 'wg-pack'))
      await act(button('Refresh'))
      const grown = { ...inPack, ids: [...inPack.ids, 'wg-verify'], count: '0/3' }
      await expect({ ...grown, bead: 'wg-sign' })
      await panel.getByRole('heading', { name: 'Sign both archives' }).waitFor()
      nodes = fixture()
      await act(button('Refresh'))
      await expect({ ...inPack, bead: 'wg-sign' })
      await act(button('Clear selection'))
      await expect(inPack)

      // Back and forward walk the same levels.
      await page.goBack()
      await expect({ ...inPack, bead: 'wg-sign' })
      await page.goBack()
      await expect(inPack)
      await page.goBack()
      await expect(inBuild)
      await page.goBack()
      await expect(root)
      await page.goForward()
      await expect(inBuild)

      // Inspecting a group stays on this level. Opening it drops that selection.
      await act(button('Inspect Package'))
      await expect({ ...inBuild, bead: 'wg-pack' })
      await capture('inspect')
      await act(node('wg-pack'))
      await expect(inPack)
      await page.goBack()
      await expect({ ...inBuild, bead: 'wg-pack' })
      await act(panel.getByRole('button', { name: 'Open subgraph (2)' }))
      await expect(inPack)
      await act(crumb('Build'))
      await expect(inBuild)
      await act(node('wg-notes'))
      await expect({ scope: 'wg-notes', ids: ['wg-draft'], crumbs: ['Release', 'Build', 'Release notes'], count: '0/1' })
      await act(node('wg-draft'))
      await expect({ scope: 'wg-notes', bead: 'wg-draft', ids: ['wg-draft'], crumbs: ['Release', 'Build', 'Release notes'], count: '0/1' })
      await act(crumb('Release'))
      await expect(root)

      // A link into another branch shows that level. Closing the inspector
      // stays there instead of returning to the project root.
      await act(node('wg-check'))
      await expect(inCheck)
      await act(node('wg-review'))
      await expect({ ...inCheck, bead: 'wg-review' })
      await act(panel.getByRole('button', { name: /Depends on.*Sign the archive/ }))
      await expect({ ...inPack, scope: '', bead: 'wg-sign' })
      await act(button('Clear selection'))
      await expect(inPack)
      await page.goBack()
      await page.goBack()
      await expect({ ...inCheck, bead: 'wg-review' })
      await act(crumb('Release'))
      await expect(root)

      // Opening a search result clears the search with it.
      await page.getByLabel('Filter beads').fill('package')
      await node('wg-sign').waitFor()
      await act(node('wg-pack'))
      await expect(inPack)
      assert.equal(await page.getByLabel('Filter beads').inputValue(), '')
      await act(crumb('Release'))
      await expect(root)

      // The second half of a double-click or double-tap falls on a task in the
      // level that just opened. It must not act on that task.
      await act(node('wg-build'))
      await expect(inBuild)
      const box = await node('wg-pack').boundingBox()
      const at = [box.x + 12, box.y + box.height / 2]
      if (touch) {
        await page.touchscreen.tap(...at)
        await page.touchscreen.tap(...at)
      } else await page.mouse.dblclick(...at)
      await expect(inPack)
      assert.equal(await page.evaluate(([x, y]) => document.elementFromPoint(x, y).closest('button')?.dataset.cardId, at), 'wg-sign')
      await act(crumb('Release'))
      await expect(root)
      await node('wg-build').focus()
      await page.keyboard.press('Enter')
      await expect(inBuild)

      // Both targets stay reachable without covering each other.
      const hits = await page.locator('.strand-point').evaluateAll(points => points.map(point => {
        const main = point.querySelector('.strand-node'), inspect = point.querySelector('.strand-inspect')
        const hit = el => {
          const r = el.getBoundingClientRect()
          return document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2)?.closest('button') === el
        }
        main.scrollIntoView({ block: 'center', inline: 'center' })
        const r = inspect?.getBoundingClientRect()
        return hit(main) && (!inspect || hit(inspect) && r.width >= 24 && r.height >= 24)
      }))
      assert.deepEqual(hits, [true, true, true])
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))

      // A reload restores the level. A group that is gone never shows stale beads.
      await page.reload()
      await expect({ ...inBuild, zoom: '0' })
      nodes = nodes.filter(n => !['wg-build', 'wg-compile', 'wg-pack', 'wg-sign', 'wg-ship', 'wg-notes', 'wg-draft'].includes(n.id))
      await act(button('Refresh'))
      await page.getByText('This subgraph is unavailable.').waitFor()
      assert.equal(await page.locator('.strand-node').count(), 0)
      await act(page.getByRole('link', { name: 'Show all roots' }))
      await expect({ ids: ['wg-plan', 'wg-check'], crumbs: ['Release'], count: '0/2', zoom: '0' })

      // A direct link must not pan to the last bead before Fit has measured it.
      nodes = large
      const deep = new URL(page.url())
      deep.searchParams.set('source', work)
      deep.searchParams.set('bead', 'extra-89')
      await page.goto(deep.toString())
      await node('extra-89').waitFor()
      const initial = await plot.boundingBox()
      await act(button('Fit graph'))
      assert.deepEqual(await plot.boundingBox(), initial)
      assert.deepEqual(errors, [])
      console.log('Strand nested navigation passed with ' + (touch ? 'touch' : 'mouse'))
    } catch (error) {
      console.error(errors, page.url(), (await page.locator('body').innerText()).slice(0, 900))
      throw error
    }
    await page.close()
  }
} finally {
  await browser.close()
}
