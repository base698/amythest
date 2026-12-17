// Run by TestStrandEnrollInBrowser, which passes a throwaway session on stdin.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { buildSync } from 'esbuild'

const { chromium } = createRequire(import.meta.url)(process.argv[2])
const { origin, cookie, token, csrf, code, lost } = JSON.parse(readFileSync(0, 'utf8'))
const { BROWSER, SCREENSHOTS } = process.env
const files = buildSync({
  stdin: { resolveDir: import.meta.dirname, loader: 'tsx', contents: `
    import { createRoot } from 'react-dom/client'
    import { StrandPasskeySetup } from './StrandPasskeySetup'
    import { ceremonyFor } from './StrandDecisionsCeremony'
    import './styles.css'
    import './cards.css'
    import './CardEditor.css'
    import './StrandWorkspace.css'
    import './StrandDecisions.css'
    window.ready = 0
    const root = createRoot(document.getElementById('app'))
    window.show = project => root.render(project && <StrandPasskeySetup project={project} csrf={${JSON.stringify(csrf)}} onReady={() => window.ready++} />)
    window.ceremonyFor = ceremonyFor
    window.show('fixture')` },
  bundle: true, format: 'iife', jsx: 'automatic', write: false, outdir: '.', define: { 'process.env.NODE_ENV': '"production"' },
}).outputFiles
const asset = ext => files.find(f => f.path.endsWith(ext)).text

const browser = await chromium.launch({ headless: true, ...(BROWSER ? { executablePath: BROWSER } : {}),
  args: ['--disable-background-networking', '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE localhost'] })
try {
  const ctx = await browser.newContext({ serviceWorkers: 'block', viewport: { width: 420, height: 420 } })
  ctx.setDefaultTimeout(5000)
  await ctx.addCookies([{ url: origin, name: cookie, value: token, httpOnly: true, sameSite: 'Lax' }])
  const urls = []
  await ctx.route('**/*', async route => {
    const url = new URL(route.request().url())
    assert.equal(url.origin, origin)
    urls.push(url.href)
    if (url.pathname === '/kanban/_strand') return route.fulfill({ contentType: 'text/html', body:
      '<!doctype html><link rel="stylesheet" href="/app.css"><body class="strand-workspace"><div class="strand-inspector" style="width:auto"><section class="strand-decisions" id="app"></section></div><script src="/app.js"></script>' })
    if (url.pathname === '/app.js') return route.fulfill({ contentType: 'text/javascript', body: asset('.js') })
    if (url.pathname === '/app.css') return route.fulfill({ contentType: 'text/css', body: asset('.css') })
    if (url.pathname === '/favicon.ico') return route.fulfill({ status: 404 })
    if (lost && url.pathname.endsWith('/enroll/finish')) {
      await route.fetch() // the server saves the key, but its answer is lost
      return route.abort()
    }
    return route.continue()
  })
  const page = await ctx.newPage()
  const problems = []
  page.on('pageerror', e => problems.push(e.message))
  const cdp = await ctx.newCDPSession(page)
  await cdp.send('WebAuthn.enable')
  const device = async verified => (await cdp.send('WebAuthn.addVirtualAuthenticator', { options: {
    protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: verified, automaticPresenceSimulation: true,
  } })).authenticatorId
  const input = page.getByLabel('Setup code'), next = page.getByRole('button', { name: 'Continue' }), create = page.getByRole('button', { name: 'Create passkey' })
  const alert = page.getByRole('alert')
  const shot = name => SCREENSHOTS && page.screenshot({ path: join(SCREENSHOTS, name) })

  await page.goto(origin + '/kanban/_strand')
  await page.getByRole('heading', { name: 'Set up a review passkey' }).waitFor()
  assert.equal(await input.getAttribute('type'), 'password')
  assert.equal(await input.getAttribute('name'), null)
  await shot('setup-code.png')
  await input.fill('wrong-synthetic-code-00001')
  await next.click()
  await alert.getByText('That setup code wasn’t accepted.').waitFor()

  // A device that can't verify its user registers nothing.
  const weak = await device(false)
  await input.fill(code)
  await input.press('Enter')
  await create.waitFor()
  assert.ok(await create.evaluate(e => e === document.activeElement))
  await shot('setup-create.png')
  await create.click()
  await alert.getByText('cancelled or timed out').waitFor()
  assert.equal(await input.inputValue(), '') // the code isn't kept
  await cdp.send('WebAuthn.removeVirtualAuthenticator', { authenticatorId: weak })

  const good = await device(true)
  await input.fill(code)
  await next.click()
  await create.click()
  if (lost) {
    // The page has to ask whether the key was saved.
    await page.getByText('A review passkey is registered for this server.').waitFor()
    assert.equal(await page.evaluate(() => window.ready), 0)
    await page.getByRole('button', { name: 'Reload reviews' }).click()
  } else await page.getByText('You can now confirm decisions.').waitFor()
  await shot(lost ? 'setup-lost.png' : 'setup-done.png')
  assert.equal(await page.evaluate(() => window.ready), 1)
  const { credentials } = await cdp.send('WebAuthn.getCredentials', { authenticatorId: good })
  assert.deepEqual(credentials.map(c => c.rpId), ['localhost'])

  // The same key confirms a decision through the existing ceremony.
  assert.equal(await page.evaluate(async csrf => {
    const prompt = await (await fetch('/test/prompt')).text()
    const answer = await window.ceremonyFor(prompt).ceremony.confirm(new AbortController().signal)
    return (await fetch('/test/finish', { method: 'POST', body: answer, headers: { 'X-CSRF-Token': csrf } })).status
  }, csrf), 200)

  // Someone without access to the project sees nothing.
  await page.evaluate(() => window.show('unknown'))
  await page.waitForFunction(() => document.getElementById('app').childElementCount === 0)
  assert.ok(urls.every(url => !url.includes('synthetic')))
  assert.ok(!(await page.evaluate(() => JSON.stringify([location.href, localStorage, sessionStorage]))).includes('synthetic'))
  assert.deepEqual(problems, [])
} finally {
  await browser.close()
}
