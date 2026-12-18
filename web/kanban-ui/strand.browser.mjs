// Offline browser smoke test for the built SPA. Pass a local playwright-core
// directory if it is not on Node's module path. No server or user profile.
import { createRequire } from 'node:module'
import { readFileSync } from 'node:fs'
import assert from 'node:assert/strict'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const asset = name => readFileSync(new URL('../dist/kanban-ui/' + name, import.meta.url), 'utf8')
const home = 'https://fixture.invalid/notes/kanban/'
const card = {
  id: 'k_fixture', title: 'Plan the launch', status: 'ready', priority: 'p1', labels: ['release'],
  description: '- [x] Test the package\n- [ ] Upload the build', childProgress: { completed: 1, total: 3 },
  comments: [], attachments: [], createdAt: '2026-01-01', updatedAt: '2026-01-02',
}
const board = { name: 'demo', displayName: 'Demo', counts: { ready: 1 }, cards: [card] }
const project = 'Work / wg'
const artifact = { path: 'Reports/Release & checks.md', size: 12288 }
const task = (id, title, fields) => ({ id, title, type: 'task', column: 'ready', status: 'open', priority: 2, ...fields })
const blocks = id => ({ type: 'blocks', depends_on_id: id })
const nodes = [
  task('wg-root', 'Release the desktop app', { type: 'epic', description: card.description, childProgress: card.childProgress }),
  task('wg-test', 'Prepare the package', { type: 'epic', parent: 'wg-root', childProgress: { completed: 1, total: 2 } }),
  task('wg-linux', 'Verify the Linux build', { parent: 'wg-test', status: 'closed', column: 'done' }),
  task('wg-mac', 'Test on macOS', { parent: 'wg-test', description: 'Check the signed archive.', dependencies: [blocks('wg-linux')], status: 'in_progress', column: 'in_progress' }),
  task('wg-stage', 'Publish release notes', { parent: 'wg-root', blocked: true, dependencies: [blocks('wg-mac'), blocks('wg-copy'), blocks('external:docs')] }),
  task('wg-site', 'Update the website', { type: 'epic' }),
  task('wg-copy', 'Write the installation guide', { parent: 'wg-site' }),
  ...Array.from({ length: 30 }, (_, i) => task('wg-' + i, 'Test configuration ' + i, { parent: 'wg-site' })),
]
const browser = await chromium.launch({ headless: true, args: ['--disable-background-networking'] })
try {
  const page = await browser.newPage({ viewport: { width: 1380, height: 900 }, colorScheme: 'dark', serviceWorkers: 'block' })
  const errors = []
  page.setDefaultTimeout(3500)
  page.on('pageerror', e => errors.push(e.message))
  page.on('dialog', d => d.accept())
  const cardWrites = []
  let preferences = { revision: 'first', areas: [], pins: [] }
  let enabled = true, expired = false, unified = false
  await page.route('**/*', route => {
    const request = route.request(), url = new URL(request.url())
    const endpoint = url.pathname.replace(/^\/notes\/kanban\//, '')
    if (url.origin === new URL(home).origin && endpoint === 'api/strand/home') {
      if (request.method() === 'PUT') {
        assert.equal(request.headers()['x-csrf-token'], 'fixture')
        assert.equal(request.postDataJSON().revision, preferences.revision)
        preferences = { ...request.postDataJSON(), revision: 'updated' }
      }
      return route.fulfill({ json: preferences })
    }
    if (unified && request.method() === 'PUT' && endpoint === 'api/boards/demo/cards/k_fixture' && url.origin === new URL(home).origin) {
      assert.equal(request.headers()['x-csrf-token'], 'fixture')
      cardWrites.push(request.postDataJSON())
      return route.fulfill({ json: { ...card, ...cardWrites.at(-1) } })
    }
    if (unified && request.method() === 'PATCH' && endpoint === 'api/boards/demo/settings' && url.origin === new URL(home).origin) {
      assert.equal(request.headers()['x-csrf-token'], 'fixture')
      board.pinned = request.postDataJSON().pinned
      return route.fulfill({ json: board })
    }
    if (request.method() !== 'GET' || url.origin !== new URL(home).origin) {
      errors.push(request.method() + ' ' + request.url())
      return route.abort()
    }
    if (endpoint === 'main.js') return route.fulfill({ contentType: 'application/javascript', body: asset(endpoint) })
    if (endpoint === 'main.css') return route.fulfill({ contentType: 'text/css', body: asset(endpoint) })
    if (endpoint === '/notes/gen/themes.css') return route.fulfill({ contentType: 'text/css', body: '' })
    if (endpoint === 'api/session') return route.fulfill({ json: { user: 'test', csrf: 'fixture', hasAccess:true } })
    if (endpoint === 'api/boards') return route.fulfill({ json: [board] })
    if (endpoint === 'api/boards/demo') return route.fulfill({ json: board })
    if (endpoint === '/notes/api/canvas') return route.fulfill({ json: [] })
    if (endpoint === 'api/strand/artifacts' && enabled) {
      const match = !expired && url.searchParams.get('project') === project && url.searchParams.get('bead') === 'wg-mac'
      return match ? route.fulfill({ json: [artifact] }) : route.fulfill({ status: 404 })
    }
    if (unified && endpoint === '/notes/api/notes') return route.fulfill({json:[{slug:'Daily-Notes/2026-04-14'}]})
    if (unified && endpoint === '/notes/api/note') {
      const slug = url.searchParams.get('slug')
      return route.fulfill({json:{slug, markdown:slug === 'Tasks/Open-Loops' ? '## Doing\n- Read draft\n## Closed recently\n- Past' : 'Today’s notes'}})
    }
    if (unified && endpoint === '/notes/api/tasks') return route.fulfill({json:[{tasks:[{status:'open',text:'Read the outline',slug:'Demo',line:4,tags:[]}]}]})
    if (endpoint === 'api/strand' && enabled) {
      if (unified && url.searchParams.has('bindings')) return route.fulfill({json:{[project]:'demo'}})
      const key = url.searchParams.get('project')
      if (expired && key) return route.fulfill({ status: 401 })
      if (url.searchParams.has('card')) return route.fulfill({ json: { project, bead: 'wg-root' } })
      return route.fulfill({ json: key ? { project: key, nodes: key === project ? nodes : [task('gt-one', 'Gas Town fixture')] } : [project, 'Gas Town'] })
    }
    if (request.resourceType() === 'document') return route.fulfill({ contentType: 'text/html', body: asset('index.html').replaceAll('"/kanban/', '"/notes/kanban/') })
    return route.fulfill({ status: 404 })
  })
  const button = name => page.getByRole('button', { name, exact: true })
  const field = name => page.getByLabel(name, { exact: true })
  const panel = page.locator('.strand-inspector')
  const checkArtifacts = async () => {
    const list = panel.getByRole('region', { name: 'Artifacts' })
    await list.getByText(artifact.path).waitFor()
    for (const label of ['Raw', 'Preview']) {
      const link = list.getByRole('link', { name: label + ' ' + artifact.path })
      const url = new URL(await link.getAttribute('href'), home)
      assert.equal(url.origin + url.pathname, home + 'api/strand/artifact')
      assert.deepEqual(Object.fromEntries(url.searchParams), { project, bead: 'wg-mac', path: artifact.path, view: label.toLowerCase() })
      assert.equal(await link.getAttribute('target'), '_blank')
    }
    assert.ok(await list.evaluate(el => el.scrollWidth <= el.clientWidth))
  }
  const pick = id => page.locator('.strand-viewport [data-card-id="' + id + '"]').click()
  const query = () => new URL(page.url()).searchParams
  const screenshot = async () => {
    if (process.argv.includes('--screenshots')) console.log((await page.screenshot({ type: 'jpeg', quality: 68 })).toString('base64'))
  }
  try {
    await page.goto(home + 'demo/release#card-k_fixture')
    await button('Edit card').click()
    await field('Description').fill('Keep this card draft')
    await button('Graph').click()
    await panel.waitFor()
    assert.equal(query().get('bead'), 'wg-root')
    assert.equal(await panel.locator('progress').count(), 2)
    await button('Board').click()
    await button('← Return to card').click()
    assert.equal(await field('Description').inputValue(), 'Keep this card draft')
    assert.equal(page.url(), home + 'demo/release#card-k_fixture')
    await button('Cancel').click()
    await page.getByRole('tab', { name: 'Canvas' }).click()
    await button('New canvas').click()
    await field('Canvas title').fill('Unfinished sketch')
    await button('Graph').click()
    await panel.waitFor()
    await page.goBack()
    assert.equal(await field('Canvas title').inputValue(), 'Unfinished sketch')
    await page.goForward()
    await panel.waitFor()
    await pick('wg-stage')
    await panel.getByText('external:docs').waitFor()
    await field('Graph zoom').selectOption('50')
    await button('Board').click()
    await button('Graph').click()
    assert.equal(await field('Graph zoom').inputValue(), '50')
    await field('Graph zoom').selectOption('75')
    await screenshot()
    await panel.getByText('Write the installation guide').click()
    assert.equal(query().get('bead'), 'wg-copy')
    await page.goBack()
    assert.equal(query().get('bead'), 'wg-stage')
    await pick('wg-test')
    await button('Open subgraph (2)').click()
    assert.equal(query().get('scope'), 'wg-test')
    await pick('wg-mac')
    await checkArtifacts()
    const deepLink = page.url()
    await field('Filter beads').fill('macOS')
    await button('Edit draft').click()
    await panel.getByLabel('Title').fill('Test on macOS again')
    await button('Board').click()
    assert.equal(await field('Filter beads').inputValue(), 'macOS')
    assert.equal(await panel.getByLabel('Title').inputValue(), 'Test on macOS again')
    assert.equal(await page.locator('.strand-viewport .card').count(), 1)
    await field('Filter beads').fill('')
    await button('Promote to Strand').click()
    await field('Parent').selectOption('wg-site')
    await field('Target').selectOption('wg-stage')
    await panel.getByText(/would make a cycle/).waitFor()
    await field('Target').selectOption('wg-copy')
    await button('Add link').click()
    await button('Graph').click()
    await button('Remove link to wg-copy').waitFor()
    await button('Remove link to wg-copy').click()
    assert.equal(query().get('bead'), 'wg-mac')
    nodes[2].title = 'A new external title'
    await button('Refresh').click()
    await page.locator('.strand-node').getByText('A new external title').waitFor()
    assert.equal(await panel.getByLabel('Title').inputValue(), 'Test on macOS again')
    await field('Strand project').selectOption('Gas Town')
    await page.getByText('Gas Town fixture').waitFor()
    assert.equal(await page.getByText(artifact.path).count(), 0)
    nodes[5].parent = 'wg-mac'
    await field('Strand project').selectOption(project)
    await page.getByText(/Snapshot changed/).waitFor()
    await pick('wg-mac')
    assert.equal(await panel.getByLabel('Title').inputValue(), 'Test on macOS again')
    await page.locator('.strand-notice button').click()
    delete nodes[5].parent
    await button('Refresh').click()
    await button('Preview').click()
    await button('Board').click()
    await screenshot()
    await field('Filter beads').fill('no matching name')
    await button('Graph').click()
    await button('Reveal selected bead').click()
    assert.equal(query().get('bead'), 'wg-mac')
    assert.equal(await field('Filter beads').inputValue(), '')
    await button('Board').click()
    const scroll = page.locator('.strand-viewport')
    const at = () => scroll.evaluate(el => [el.scrollLeft, el.scrollTop])
    await scroll.evaluate(el => el.scrollTo(140, 560))
    const saved = await at()
    assert.ok(saved[1] > 0)
    await button('Graph').click()
    // Fit can show the entire graph. Zoom in to exercise restoring a
    // nonzero scroll offset and locating a selection outside the viewport.
    await field('Graph zoom').selectOption('100')
    await scroll.evaluate(el => el.scrollTo(80, 720))
    const graphPlace = await at()
    assert.ok(graphPlace[1] > 0)
    await button('Board').click()
    assert.deepEqual(await at(), saved)
    await button('Graph').click()
    assert.deepEqual(await at(), graphPlace)
    nodes[3].title = 'One external change'
    await button('Refresh').click()
    await page.locator('.strand-node').getByText('One external change').waitFor()
    await button('Locate selected bead').click()
    assert.ok((await at())[1] < graphPlace[1])
    assert.equal(await page.locator('.strand-node[data-card-id="wg-mac"]').count(), 1)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.emulateMedia({ colorScheme: 'light' })
    await page.goto(deepLink)
    await panel.waitFor()
    assert.equal(query().get('bead'), 'wg-mac')
    assert.equal(query().get('scope'), 'wg-test')
    assert.equal(await page.locator('.strand-node').count(), 3)
    await checkArtifacts()
    await screenshot()
    await button('Board').click()
    await screenshot()
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 390)
    await scroll.evaluate(el => el.scrollTo(110, 0))
    const phonePosition = await at()
    assert.ok(phonePosition[0] > 0)
    await button('Graph').click()
    await button('Board').click()
    assert.deepEqual(await at(), phonePosition)
    await page.getByRole('link', { name: 'All roots' }).click()
    await button('← Boards').click()
    await button('Strand').waitFor()
    await button('Open Plan the launch').waitFor()
    await button('Strand').click()
    await panel.waitFor()
    assert.equal(query().get('bead'), 'wg-mac')
    await button('← Boards').click()
    await button('Open Plan the launch').click()
    await button('Graph').waitFor()
    await field('Add comment').fill('Private unsent comment')
    const reader = page.locator('.card-editor .card-scroll')
    await reader.evaluate(el => el.scrollTo(0, el.scrollHeight))
    const offset = await reader.evaluate(el => el.scrollTop)
    await button('Graph').click()
    await panel.waitFor()
    await button('← Return to card').click()
    assert.equal(await field('Add comment').inputValue(), 'Private unsent comment')
    assert.equal(await reader.evaluate(el => el.scrollTop), offset)
    await button('Graph').click()
    await panel.waitFor()
    expired = true
    await button('Refresh').click()
    await page.getByText('Sign in again to read this project.').waitFor()
    assert.equal(await page.locator('.strand-node').count(), 0)
    assert.equal(await panel.count(), 0)
    enabled = false
    await page.goto(home + 'demo#card-k_fixture')
    await button('Edit card').waitFor()
    assert.equal(await button('Graph').count(), 0)
    assert.equal(await button('Strand').count(), 0)
    unified = enabled = true
    expired = false
    await page.goto(home + 'demo')
    await button('Favorite Demo').click()
    await button('Unfavorite Demo').waitFor()
    assert.equal(board.pinned, true)
    await page.reload()
    await button('Unfavorite Demo').click()
    await button('Favorite Demo').waitFor()
    assert.equal(board.pinned, false)
    await button('Open Plan the launch').click()
    await field('Add comment').fill('Preserve unsent text')
    await page.locator('.card-editor').getByRole('button', {name:'Graph'}).click()
    await button('← Return to card').click()
    assert.equal(await field('Add comment').inputValue(),'Preserve unsent text')
    await page.goto(home + 'demo')
    await button('◎ Focus').click()
    await page.getByText('Read draft').waitFor()
    await page.getByText('Read the outline').waitFor()
    await page.locator('.focus-days a').click()
    await page.getByText('Today’s notes').waitFor()
    assert.equal(page.url(), home + 'focus')
    await button('Board').click()
    await button('Open Plan the launch').waitFor()
    assert.equal(await button('← Boards').count(),0)
    await button('Open Plan the launch').click()
    await button('Edit card').click()
    await field('Title').fill('Draft release')
    await field('Title').press('Enter')
    assert.ok(await field('Description').evaluate(el => document.activeElement === el))
    await field('Description').fill('Run checks')
    await field('Description').evaluate(el => el.setSelectionRange(4, 10))
    await button('Bold').click()
    await button('Preview').click()
    await page.locator('.description-preview strong').filter({hasText:'checks'}).waitFor()
    await field('Priority').selectOption('p2')
    await button('Save card').click()
    await button('Edit card').waitFor()
    assert.deepEqual(cardWrites, [{title:'Draft release', description:'Run **checks**', expectedDescription:card.description, priority:'p2'}])
    // Follow the same landing link as the shared header. All API requests
    // still have to hit the original signed-in endpoints in this fixture.
    await page.setViewportSize({width:1380,height:900})
    const strand = 'https://fixture.invalid/notes/strand/'
    await page.goto('https://fixture.invalid/notes/')
    await page.getByRole('heading', {name: 'Now'}).waitFor()
    const nav = page.getByRole('navigation', { name: 'Amythest' })
    assert.equal(await nav.getByText('Notes').getAttribute('href'), '/notes/notes')
    assert.equal(await nav.getByText('Canvas').getAttribute('href'), '/notes/canvas/')
    assert.equal(await nav.getByText('Focus').getAttribute('href'), '/notes/strand/focus')
    await button('Settings').click()
    assert.equal(await page.getByRole('link', {name:'Access'}).getAttribute('href'), '/notes/settings/access')
    await page.keyboard.press('Escape')
    await page.getByRole('link', {name:'Access'}).waitFor({state:'hidden'})
    await button('Pin in Now').click()
    await button('Unpin from Now').waitFor()
    await page.reload()
    await button('Unpin from Now').waitFor()
    await button('Browse').click()
    await button('Add to Demo').click()
    await button('Web link').click()
    await field('Web address').fill('javascript:alert(1)')
    assert.ok(await button('Add link').isDisabled())
    await field('Web address').fill('https://example.org/demo')
    await field('Display name').fill('Documentation')
    await button('Add link').click()
    await page.getByRole('heading', {name: 'Documentation'}).waitFor()
    assert.equal(await page.locator('.home-source').first().getAttribute('href'), 'https://example.org/demo')
    await page.setViewportSize({width:375,height:812})
    await button('‹ Back to Browse').click()
    await button('Add to Demo').click()
    await field('Find a note').fill('2026-04')
    await page.locator('.home-options-list button').first().click()
    await button('Add note').click()
    await page.locator('.home-source').first().waitFor()
    assert.equal(await page.locator('.home-source').first().getAttribute('href'), '/notes/Daily-Notes/2026-04-14')
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    await button('Remove link from area').click()
    await button('Add to Demo').waitFor()
    await page.setViewportSize({width:1380,height:900})
    await page.getByRole('link', { name: 'Board ↗', exact: true }).first().click()
    await button('Open Plan the launch').waitFor()
    assert.equal(await page.title(), 'Strand — Amythest')
    assert.equal(page.url(), strand + 'boards/demo')
    assert.equal(await field('Strand project').inputValue(), project)
    assert.equal(await page.getByRole('link', {name: '↑ Notes'}).getAttribute('href'), '/notes/notes')
    await button('Graph').click()
    await page.locator('.strand-node').first().waitFor()
    assert.equal(new URL(page.url()).pathname, '/notes/strand/')
    assert.equal(query().get('project'), project)
    assert.equal(query().get('view'), 'graph')
    await page.reload()
    await page.locator('.strand-node').first().waitFor()
    await button('◎ Focus').click()
    await page.getByText('Read draft').waitFor()
    assert.equal(page.url(), strand + 'focus')
    await page.goBack()
    await page.locator('.strand-node').first().waitFor()
    await page.goBack()
    await button('Open Plan the launch').waitFor()
    assert.equal(page.url(), strand + 'boards/demo')
    assert.doesNotMatch(await page.locator('body').innerText(), /Kanban/)
    await page.goto(home + '_strand')
    await button('Open Plan the launch').waitFor()
    assert.equal(await field('Strand project').inputValue(), project)
    unified = false
    await page.goto(strand)
    await button('Browse').click()
    await page.locator('.home-row').filter({hasText:'Release the desktop app'}).click()
    await page.locator('.home-source').first().click()
    await page.locator('.strand-workspace').waitFor()
    assert.equal(query().get('project'), project)
    assert.equal(await page.getByRole('alert').count(), 0)
    enabled = false
    await page.goto(strand)
    await button('Browse').click()
    await page.getByRole('link', { name: 'Board ↗', exact: true }).first().click()
    await button('Open Plan the launch').waitFor()
    assert.doesNotMatch(await page.locator('body').innerText(), /Kanban|project is unavailable/)
    assert.deepEqual(errors, [])
    console.log('Passed offline Strand browser checks')
  } catch (error) {
    console.error(errors, page.url(), (await page.locator('body').innerText()).slice(0, 900))
    throw error
  }
} finally {
  await browser.close()
}
