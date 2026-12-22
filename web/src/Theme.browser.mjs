// Run after npm run build. Use a fresh, offline origin for each screen size.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { readFileSync } from 'node:fs'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const asset = name => readFileSync(new URL('../dist/' + name, import.meta.url))
const base = 'https://fixture.invalid/amy/'
const shell = asset('kanban-ui/index.html').toString().replaceAll('"/kanban/', '"/amy/kanban/')
const canvas = `<!doctype html><meta name="viewport" content="width=device-width,initial-scale=1">
  <link rel="stylesheet" href="/amy/static/canvas-ui/main.css"><link rel="stylesheet" href="/amy/gen/themes.css">
  <div id="canvas-root" data-base="/amy/" data-strand="true"></div>
  <script type="module" src="/amy/static/canvas-ui/main.js"></script>`
const browser = await chromium.launch({ headless: true })
try {
  for (const mobile of [false, true]) {
    const page = await browser.newPage({ viewport:mobile ? {width:375,height:812} : {width:1440,height:890},
      colorScheme:'dark', isMobile:mobile, hasTouch:mobile, offline:true, serviceWorkers:'block' })
    page.setDefaultTimeout(5000)
    const errors = [], writes = []
    page.on('pageerror', e => errors.push(e.message))
    await page.route('**/*', async route => {
      const req = route.request(), path = new URL(req.url()).pathname.slice('/amy/'.length)
      if (req.method() !== 'GET') writes.push(path)
      if (req.resourceType() === 'document')
        return route.fulfill({contentType:'text/html',body:path==='canvas/' ? canvas : shell})
      if (path === 'gen/themes.css') return route.fulfill({contentType:'text/css',body:
        ':root {--amy-palettes:default omarchy moss} :root[data-palette=moss] {--bg:#edf7ea;--accent:#185022}'})
      if (path.startsWith('static/') || /\.(js|css)$/.test(path)) return route.fulfill({
        contentType:path.endsWith('.css') ? 'text/css' : 'application/javascript',
        body:asset(path.replace(/^static\//,'').replace(/^kanban\//,'kanban-ui/'))})
      if (path === 'kanban/api/session') return route.fulfill({json:{user:'test',areas:true,csrf:'test',hasAccess:true}})
      if (path === 'kanban/api/strand/areas') return route.fulfill({json:{revision:'a',nodes:[],aliases:{},repositories:{}}})
      if (path === 'kanban/api/strand/home') return route.fulfill({json:{areas:[],pins:[]}})
      return route.fulfill({json:[]})
    })
    const mode = page.getByRole('combobox',{name:'Mode',exact:true}), palette = page.getByRole('combobox',{name:'Theme',exact:true})
    async function settings(path) {
      await page.goto(base + path)
      const button = page.getByRole('button',{name:'Settings',exact:true})
      await button.click()
      const gear = await button.boundingBox()
      const brand = await page.locator('.amy-brand').boundingBox()
      assert.ok(gear.x > brand.x + brand.width && Math.abs(gear.y - brand.y) < 12, path + ' settings must stay on the first row')
      await mode.waitFor()
      const box = await page.locator('#amy-menu').boundingBox()
      assert.ok(box.x >= 0 && box.y >= 0 && box.x + box.width <= page.viewportSize().width)
    }
    const root = page.locator('html')
    await settings('?tab=browse')
    assert.equal(await mode.inputValue(),'system')
    assert.equal(await root.getAttribute('data-theme'),'dark')
    assert.equal(await page.getByRole('link',{name:'Access'}).getAttribute('href'),'/amy/settings/access')
    assert.ok(await page.getByRole('button',{name:'Sign out'}).isVisible())
    await mode.selectOption('light')
    await palette.selectOption('omarchy')
    assert.equal(await page.evaluate(()=>getComputedStyle(document.body).backgroundColor),'rgb(253, 243, 238)')
    await page.emulateMedia({colorScheme:'light'})
    await page.emulateMedia({colorScheme:'dark'})
    for (const path of ['', 'strand/focus', 'canvas/', '?tab=browse']) {
      await settings(path)
      assert.equal(await mode.inputValue(),'light')
      assert.equal(await palette.inputValue(),'omarchy')
      assert.equal(await root.getAttribute('data-theme'),'light')
      assert.equal(await root.getAttribute('data-palette'),'omarchy')
      await palette.selectOption('moss')
      assert.equal(await page.evaluate(()=>getComputedStyle(document.body).backgroundColor),'rgb(237, 247, 234)')
      await palette.selectOption('omarchy')
    }
    await mode.selectOption('dark')
    assert.equal(await page.evaluate(()=>getComputedStyle(document.body).backgroundColor),'rgb(26, 16, 38)')
    await palette.selectOption('default')
    await mode.selectOption('system')
    await page.emulateMedia({colorScheme:'light'})
    await page.waitForSelector('html[data-theme=light]:not([data-palette])')
    assert.equal(await page.evaluate(()=>localStorage.getItem('theme')),null)
    assert.deepEqual(errors,[])
    assert.deepEqual(writes,[])
    console.log(mobile ? 'phone' : 'desktop', 'theme changes, palettes, system mode and navigation passed')
    await page.close()
  }
} finally { await browser.close() }
