// Offline browser test for the bead picker, with synthetic data only.
// node web/src/pickBead.browser.mjs <playwright-core dir> [browser executable] [screenshot dir]
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { buildSync } from 'esbuild'
import { compileString } from 'sass-embedded'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const [, , , executablePath, shots] = process.argv
const { outputFiles: [{ text: script }] } = buildSync({
  stdin: { resolveDir: import.meta.dirname, loader: 'ts', contents: `import { pickBead } from './pickBead.ts'
    import { linkNote } from './noteBeadDialog.ts'
    Object.assign(window, { pickBead, linkNote })` },
  bundle: true, format: 'iife', write: false,
})
// Compile the shared styles as they appear in the Notes site.
const main = new URL('../styles/main.scss', import.meta.url)
const { css } = compileString(readFileSync(main, 'utf8'), { url: main })

const origin = 'https://fixture.invalid', api = '/notes/kanban/api/strand'
const bead = (id, title, column = 'ready', fields = {}) => ({ id, title, column, priority: 2, ...fields })
const many = Array.from({ length: 3000 }, (_, i) => bead('big-' + i, 'Archive shelf ' + i))
const data = {
  'Studio & lab': [bead('st-1', 'Plan the launch'), bead('st-2', '<img src=x onerror="window.hacked=1"> launch'), bead('st-3', 'Old launch', 'done')],
  Tools: [bead('tl-1', 'Launch checklist', 'in_progress')],
}
const browser = await chromium.launch({ executablePath, headless: true, args: ['--disable-background-networking', '--host-resolver-rules=MAP * ~NOTFOUND'] })
try {
  const ctx = await browser.newContext({ offline: true, serviceWorkers: 'block', viewport: { width: 1000, height: 700 } })
  ctx.setDefaultTimeout(5000)
  await ctx.addCookies([{ url: origin, name: 'session', value: 'fixture', secure: true, httpOnly: true, sameSite: 'Lax' }])
  const gates = new Map(), codes = new Map(), requests = []
  function hold(name) {
    let release
    gates.set(name, new Promise(resolve => { release = () => { gates.delete(name); resolve() } }))
    return release
  }
  await ctx.route('**/*', async route => {
    const req = route.request(), url = new URL(req.url())
    assert.equal(url.origin, origin)
    if (url.pathname === '/notes/daily') return route.fulfill({ contentType: 'text/html', body:
      '<!doctype html><html data-theme="light"><meta name="viewport" content="width=device-width"><link rel="stylesheet" href="/app.css"><body data-base="/notes/"><button id="open">Link bead</button><script src="/app.js"></script>' })
    if (url.pathname === '/app.js') return route.fulfill({ contentType: 'text/javascript', body: script })
    if (url.pathname === '/app.css') return route.fulfill({ contentType: 'text/css', body: css })
    if (url.pathname === '/favicon.ico') return route.fulfill({ status: 404 })
    assert.equal(req.method(), 'GET')
    assert.equal(await req.headerValue('cookie'), 'session=fixture')
    if (url.pathname === '/notes/api/note') return route.fulfill({json:{slug:'daily',version:'a'.repeat(64),markdown:'',title:'Daily'}})
    if (url.pathname === '/notes/kanban/api/session') return route.fulfill({json:{areas:true,csrf:'fixture'}})
    if (url.pathname === api+'/areas') return route.fulfill({json:{revision:'demo',nodes:[
      {id:'a',title:'Proof',level:'area',status:'deferred'},
      {id:'p',title:'General',level:'project',parent:'a',status:'open'},
      {id:'t',title:'Existing',level:'task',parent:'p',status:'open'},
      {id:'r',title:'Robotics',level:'area',status:'open'},
      {id:'q',title:'Lab',level:'project',parent:'r',status:'open'},
    ]}})
    assert.equal(url.pathname, api)
    const name = url.searchParams.get('project')
    requests.push(name)
    await gates.get(name)
    const code = codes.get(name)
    await route.fulfill(code ? { status: code, body: 'private server detail' }
      : { json: name === null ? Object.keys(data) : { project: name, nodes: data[name] } }).catch(() => {}) // the page may have aborted it
  })
  const page = await ctx.newPage()
  const errors = []
  page.on('pageerror', e => errors.push(e.message))
  await page.goto(origin + '/notes/daily')
  await page.evaluate(() => {
    window.keys = 0
    document.addEventListener('keydown', () => window.keys++)
  })
  const dialog = page.getByRole('dialog'), input = page.getByRole('combobox', { name: 'Search beads' })
  const options = page.getByRole('listbox', { name: 'Beads' }).getByRole('option'), status = page.getByRole('status'), alert = page.getByRole('alert')
  async function open(opts = {}) {
    await page.locator('#open').focus()
    await page.evaluate(opts => { window.result = window.pickBead({ base: document.body.dataset.base, ...opts }) }, opts)
    await dialog.waitFor()
  }
  const result = () => page.evaluate(() => window.result)
  async function dismissed() {
    assert.equal(await result(), null)
    assert.equal(await dialog.count(), 0)
    assert.equal(await page.evaluate(() => document.activeElement.id), 'open')
  }
  const settled = () => page.waitForFunction(() => !/Loading/.test(document.querySelector('.pick-bead-status').textContent))
  const selected = () => page.locator('[aria-selected=true] strong').textContent()

  // Results appear as projects arrive, without moving the highlighted bead.
  const tools = hold('Tools')
  await open({ initial: 'launch', title: 'Link to today’s log' })
  await page.getByRole('dialog', { name: 'Link to today’s log' }).waitFor()
  assert.deepEqual(await input.evaluate(e => [document.activeElement === e, e.selectionStart, e.selectionEnd]), [true, 0, 6])
  await page.getByText('Plan the launch').waitFor()
  assert.match(await status.textContent(), /Loading projects \(1 of 2\)… 2 beads\. 1 done bead is hidden\./)
  const first = await selected()
  tools()
  await settled()
  assert.equal(await options.first().locator('strong').textContent(), 'Launch checklist')
  assert.equal(await selected(), first)
  assert.equal(await page.evaluate(() => window.hacked), undefined)
  if (shots) await page.screenshot({ path: join(shots, 'picker-light.png') })

  // The keyboard works from the search field. Page shortcuts stay quiet.
  await page.keyboard.press('ArrowUp')
  await page.keyboard.press('ArrowUp')
  assert.equal(await selected(), 'Launch checklist')
  assert.equal(await page.locator('#' + await input.getAttribute('aria-activedescendant')).getAttribute('aria-selected'), 'true')
  await page.getByLabel('Show done').check()
  assert.equal(await options.last().locator('span').textContent(), 'Studio & lab · st-3 · Done')
  await input.fill('ST-3')
  await page.keyboard.press('Enter')
  assert.deepEqual(await result(), { project: 'Studio & lab', bead: 'st-3', title: 'Old launch', href: '/notes/kanban/_strand?project=Studio+%26+lab&view=board&bead=st-3' })
  assert.equal(await page.evaluate(() => window.keys), 0)
  assert.equal(await page.evaluate(() => document.activeElement.id), 'open')

  // Choosing a project narrows the list. A click selects.
  await open()
  await settled()
  await page.getByLabel('Project').selectOption('Tools')
  assert.equal(await options.count(), 1)
  await options.first().click()
  assert.equal((await result()).bead, 'tl-1')

  // Every way out resolves to null and returns focus.
  await open(); await page.keyboard.press('Escape'); await dismissed()
  await open(); await page.getByRole('button', { name: 'Close' }).click(); await dismissed()
  await open()
  const box = await input.boundingBox()
  await page.mouse.move(box.x + 40, box.y + 10); await page.mouse.down(); await page.mouse.move(5, 5); await page.mouse.up()
  assert.equal(await dialog.count(), 1) // a text selection that ends outside
  await page.mouse.click(5, 5); await dismissed()
  await page.evaluate(() => history.pushState({}, '', '#next'))
  await open(); await page.goBack(); await dismissed()
  await page.locator('#open').focus()
  assert.deepEqual(await page.evaluate(async () => {
    const stop = new AbortController()
    const one = window.pickBead({ base: '/notes/' }), two = window.pickBead({ base: '/notes/', signal: stop.signal })
    const replaced = await one, left = document.querySelectorAll('dialog').length
    stop.abort()
    return [replaced, left, await two, document.querySelectorAll('dialog').length]
  }), [null, 1, null, 0])

  // One failed project leaves the rest usable and is retried alone.
  codes.set('Tools', 503)
  await open()
  await alert.getByText('Could not load Tools.').waitFor()
  await settled()
  assert.equal(await options.count(), 2)
  codes.clear()
  requests.length = 0
  await page.getByRole('button', { name: 'Try again' }).click()
  await page.getByText('Launch checklist').waitFor()
  assert.deepEqual(requests, ['Tools'])
  assert.equal(await alert.isVisible(), false)
  await page.keyboard.press('Escape')

  // An ended session clears what was loaded. Signing in again recovers.
  codes.set('Tools', 401)
  const late = hold('Tools')
  await open()
  await page.getByText('Plan the launch').waitFor()
  late()
  await alert.getByText('Sign in again to read Strand.').waitFor()
  assert.equal(await options.count(), 0)
  assert.equal(await page.locator('.pick-bead option').count(), 1)
  assert.doesNotMatch(await dialog.textContent(), /private|launch|Studio/)
  codes.clear()
  await page.getByRole('button', { name: 'Try again' }).click()
  await page.getByText('Launch checklist').waitFor()
  await page.keyboard.press('Escape')
  codes.set(null, 503)
  await open(); await alert.getByText('Could not load Strand projects.').waitFor(); await page.keyboard.press('Escape'); await dismissed()
  codes.clear()

  // A large project stays quick, capped and inside a small dark screen.
  data.Big = many
  await page.setViewportSize({ width: 360, height: 560 })
  await page.evaluate(() => { document.documentElement.dataset.theme = 'dark' })
  await open()
  await settled()
  assert.equal(await options.count(), 50)
  assert.match(await status.textContent(), /^Showing 50 of 3003 beads/)
  const ms = await input.evaluate(e => {
    const start = performance.now()
    e.value = 'shelf 2'
    e.dispatchEvent(new Event('input', { bubbles: true }))
    document.body.offsetHeight
    return performance.now() - start
  })
  assert.ok(await page.evaluate(() => {
    const d = document.querySelector('dialog'), r = d.getBoundingClientRect(), list = d.querySelector('ul')
    return r.left >= 0 && r.right <= innerWidth && r.top >= 0 && r.bottom <= innerHeight && d.scrollWidth <= d.clientWidth && list.scrollHeight > list.clientHeight
  }))
  for (let i = 0; i < 12; i++) await page.keyboard.press('ArrowDown')
  assert.ok(await page.evaluate(() => {
    const row = document.querySelector('[aria-selected=true]').getBoundingClientRect(), list = document.querySelector('dialog ul').getBoundingClientRect()
    return row.top >= list.top - 1 && row.bottom <= list.bottom + 1
  }))
  if (shots) await page.screenshot({ path: join(shots, 'picker-dark-small.png') })
  await input.fill('nothing like this')
  assert.equal(await status.textContent(), 'No open beads match.')
  assert.equal(await input.getAttribute('aria-expanded'), 'false')
  await page.keyboard.press('Enter')
  assert.equal(await dialog.count(), 1)
  await page.keyboard.press('Escape'); await dismissed()
  // A note can still link to archived work, but cannot create inside it.
  await page.evaluate(() => { window.result = window.linkNote('/notes/', 'daily') })
  await dialog.getByText('New bead', { exact:true }).click()
  await dialog.getByLabel('Parent').waitFor()
  assert.deepEqual(await dialog.locator('select[aria-label="Parent"] option').allTextContents(), ['New area','Robotics','Robotics / Lab'])
  await dialog.getByText('Choose existing bead', { exact:true }).click()
  await dialog.locator('select[aria-label="Bead"] option[value="t"]').waitFor({state:'attached'})
  await page.keyboard.press('Escape')
  assert.equal(await result(), false)
  assert.deepEqual(errors, [])
  console.log(`pickBead browser test passed (3,003 beads filtered in ${ms.toFixed(1)} ms)`)
} finally {
  await browser.close()
}
