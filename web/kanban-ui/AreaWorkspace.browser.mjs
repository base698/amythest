// Run after npm run build. Exercise the shipped assets with offline, synthetic data.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { readFileSync } from 'node:fs'
const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const assets = file => readFileSync(new URL('../dist/kanban-ui/' + file, import.meta.url))
const base = 'https://fixture.invalid/'
const node = (id, title, parent, level, more = {}) => ({
  area: 'db', id, title, parent, level, issue_type: level === 'task' ? 'task' : 'epic', column: 'open',
  schedule: 'ready', status: 'open', priority: 2, active: 0, blocked_count: 0, ...more,
})
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined, headless: true })
try {
  for (const mobile of [false,true]) {
    const page = await browser.newPage({viewport:mobile ? {width:390,height:844} : {width:1440,height:850}, isMobile:mobile,
      hasTouch:mobile, offline:true, serviceWorkers:'block', colorScheme:'dark'})
    const fixture = JSON.parse(readFileSync(new URL('../../internal/strand/area/testdata/robotics.json', import.meta.url)))
    const nodes = fixture.nodes.map(n => node(n.id,n.title,n.parent,n.level,n))
    const errors = [], writes = []
    page.setDefaultTimeout(4500)
    page.on('pageerror', e => errors.push(e.message))
    await page.route('**/*', route => {
      const r = route.request(), path = new URL(r.url()).pathname
      if (path === '/kanban/api/session') return route.fulfill({json:{user:'test',areas:true,csrf:'fixture'}})
      if (path === '/kanban/api/strand/areas') {
        if (r.method() === 'POST') {
          const change = r.postDataJSON()
          assert.equal(r.headers()['x-csrf-token'],'fixture')
          assert.equal(change.revision, 'r'+writes.length)
          writes.push(change)
          nodes.find(n => n.id===change.bead).parent = change.parent
        }
        return route.fulfill({json:{nodes,aliases:{k_test:'t'},repositories:{},revision:'r'+writes.length,changed:writes.at(-1)?.bead}})
      }
      if (r.resourceType()==='document') return route.fulfill({body:assets('index.html'),contentType:'text/html'})
      if (path.endsWith('main.js')) return route.fulfill({body:assets('main.js'),contentType:'application/javascript'})
      if (path.endsWith('main.css')) return route.fulfill({body:assets('main.css'),contentType:'text/css'})
      return route.fulfill({status:404})
    })
    const button = name => page.getByRole('button',{name,exact:true})
    await page.goto(base+'?tab=browse')
    await page.getByText('Robotics',{exact:true}).click()
    await page.getByText('TRAC-E',{exact:true}).click()
    await button('No strand · 2').click()
    assert.equal(await page.locator('.card-title').count(),2)
    await button('No strand · 2').click()
    await button('Graph').click()
    assert.equal(await page.locator('.strand-node').count(),3)
    await button('Expand all').click()
    assert.equal(await page.locator('.strand-node').count(),4)
    await button('Board').click()
    await page.getByText('Calibrate IMU',{exact:true}).click()
    await page.getByLabel('Move to',{exact:true}).selectOption('s')
    await button('Move').click()
    await button('Remove from strand').click()
    await button('Close details').click()
    assert.deepEqual(writes.map(w=>w.parent),['s','p'])
    await page.goto(base+'kanban/robotics#card-k_test')
    await page.locator('.area-inspector h2').getByText('Calibrate IMU').waitFor()
    assert.deepEqual(errors,[])
    await page.close()
  }
} finally { await browser.close() }
