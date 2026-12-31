// Run after npm run build. All requests are handled offline.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { readFileSync } from 'node:fs'
const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const assets = file => readFileSync(new URL('../dist/kanban-ui/' + file, import.meta.url))
const base = 'https://fixture.invalid/amythest/'
const now = '2026-12-31T17:00:00Z'
const id = 'a7c1155e1ff-10a389019d543ce2'
const slots = Array.from({ length: 14 }, (_, i) => ({
  collector: i < 9 ? 'mac' : 'pi', pane: 'pane-' + i, session_id: 'slot-' + i,
  tab: ['Regression tests', 'Agent inventory', 'Review collector hooks', 'Update documentation', 'Run browser tests', 'Build ARM release'][i] || 'Terminal ' + i,
  project: ['Amythest', 'Strand', 'Work collector'][i % 3], last_output_at: now,
  status: i === 1 ? 'working' : i === 2 ? 'blocked' : i === 13 ? 'gone' : 'idle',
  binding: i === 1 || i === 2 ? { card_id: id, acknowledged: i === 1 } : undefined,
  active_run_id: i === 1 ? 'active' : undefined,
}))
const sessions = slots.map((s, i) => ({ ...s, title: s.tab, agent: ['hermes','codex','claude'][i % 3], created_at: now }))
sessions.push({ collector: 'mac', session_id: 'past/a+b', agent: 'git', project: 'Tools', title: 'Initial import', status: 'gone', created_at: now })
const overview = {
  machines: [
    { collector: 'mac', name: 'MacBook Pro lifecycle collector', online: true, last_contact: now },
    { collector: 'pi', name: 'Netexplore lifecycle collector', online: true, syncing: true, last_contact: now },
    { collector: 'other', name: 'Workshop', online: false, syncing: true, last_contact: now },
  ],
  slots, sessions, runs: [{ session_id: 'slot-0', collector: 'mac', id: 'import', historical: true }],
}
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined, headless: true })
try {
  for (const width of [1280, 390, 320]) {
    const mobile = width < 600
    const page = await browser.newPage({ viewport: { width, height: 900 }, isMobile: mobile, hasTouch: mobile,
      offline: true, serviceWorkers: 'block', colorScheme: mobile ? 'dark' : 'light' })
    const errors = [], unexpected = [], reads = []
    let unavailable = false
    page.setDefaultTimeout(5000)
    page.on('pageerror', e => errors.push(e.message))
    await page.route('**/*', route => {
      const req = route.request()
      const { pathname, searchParams: q } = new URL(req.url())
      if (req.method() !== 'GET') unexpected.push(req.method())
      if (pathname === '/amythest/kanban/api/session') return route.fulfill({json:{ user: 'test', areas: true }})
      if (pathname === '/amythest/api/work/snapshot') {
        if (unavailable) return route.fulfill({status: 503})
        if (q.has('summary')) return route.fulfill({json:overview})
        const run = q.get('run_id'), session = q.get('session_id')
        reads.push(Object.fromEntries(q))
        const row = { id:run || (q.has('before_run') ? 'oldest' : 'older'), session_id:session, project:'Tools',
          started_at:now, finished_at:now, outcome:'success', reviewable:true }
        if (session === 'past/a+b') return route.fulfill({json:{ runs:[row], before_run:q.has('before_run') ? undefined : row.id }})
        if (run) return route.fulfill({json:{runs:[row], artifacts:[{run_id:run, link_id:'out', kind:'file', title:'Release notes', ref:'https://fixture.invalid/report'}],
          documents:[{run_id:run, key:'chat', title:'Result', body:'All tests passed.'}]}})
        return route.fulfill({json:{runs:[]}})
      }
      if (req.resourceType() === 'document') return route.fulfill({body:assets('index.html'),contentType:'text/html'})
      if (pathname.endsWith('main.js')) return route.fulfill({body:assets('main.js'),contentType:'application/javascript'})
      if (pathname.endsWith('main.css')) return route.fulfill({body:assets('main.css'),contentType:'text/css'})
      if (!pathname.endsWith('themes.css') && !pathname.endsWith('favicon.ico')) unexpected.push(pathname)
      return route.fulfill({status:404})
    })
    const button = name => page.getByRole('button',{name})
    const dialog = page.getByRole('dialog')
    const fit = async () => assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
    await page.goto(base + '?tab=agents')
    await button('Agent inventory').waitFor()
    await fit()
    assert.equal(await page.locator('nav [aria-current=page]').textContent(), 'Agents')
    assert.equal(await page.locator('.agents-machine').count(),3)
    for (const text of ['Online','Syncing','Asleep','Acknowledged','Pending']) await page.getByText(text,{exact:true}).waitFor()
    assert.equal(await page.locator('.agents-slot').count(),10)
    assert.equal(await page.getByText('Terminal 13',{exact:true}).count(),0)
    assert.equal(await button('Active run').count(),1)
    assert.equal(await page.getByRole('link',{name:id}).first().getAttribute('href'),'/amythest/?tab=browse&bead='+id)
    assert.deepEqual(reads,[])
    if (process.env.AGENT_SHOTS) await page.screenshot({ path: process.env.AGENT_SHOTS + '/slots-' + width + '.png' })
    await button('Show 3 more').click()
    assert.equal(await page.locator('.agents-slot').count(),13)
    await button('Active run').click()
    await dialog.getByText('Release notes').waitFor()
    await page.keyboard.press('Escape')
    await dialog.waitFor({state:'hidden'})
    await button('Regression tests').click()
    await dialog.getByText('No runs recorded for this session.').waitFor()
    await button('Close').click()
    await button('Session history').click()
    await button('Git 1').click()
    assert.equal(await page.locator('.agents-session').count(),1)
    await button('Initial import').click()
    await button('Older runs').click()
    await button('Newer runs').waitFor()
    await dialog.getByText('Success',{exact:false}).first().click()
    await dialog.getByText('Release notes').waitFor()
    await dialog.getByText('Result').click()
    await dialog.getByText('All tests passed.').waitFor()
    assert.ok(reads.some(r => r.session_id === 'past/a+b' && r.before_run === 'older'))
    assert.ok(reads.some(r => r.run_id === 'oldest'))
    await fit()
    if (process.env.AGENT_SHOTS) await page.screenshot({ path: process.env.AGENT_SHOTS + '/session-' + width + '.png' })
    await button('Close').click()
    await button('All agents').click()
    await page.getByLabel('Search agents').fill('workshop unmatched')
    await page.getByText('No sessions match these filters.').waitFor()
    await page.getByLabel('Search agents').fill('tools git')
    assert.equal(await page.locator('.agents-session').count(),1)
    unavailable = true
    await button('Refresh').click()
    await page.getByRole('alert').waitFor()
    assert.equal(await page.locator('.agents-session').count(),1)
    unavailable = false
    await button('Refresh').click()
    await page.getByRole('alert').waitFor({state:'hidden'})
    assert.deepEqual(errors, [])
    assert.deepEqual(unexpected, [])
    console.log('Agents passed at width',width)
    await page.close()
  }
} finally { await browser.close() }
