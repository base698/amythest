// Invoked by TestStrandDecisionCard. The rendered card talks to the real private
// Go routes over loopback. stdin/stdout carry only test messages. The passkey
// is Chromium's virtual authenticator with a throwaway key from that test.
import assert from 'node:assert/strict'
import { createInterface } from 'node:readline'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { buildSync } from 'esbuild'

const input = createInterface({ input: process.stdin })[Symbol.asyncIterator]()
const receive = async () => JSON.parse((await input.next()).value)
const ask = message => { process.stdout.write(JSON.stringify(message) + '\n'); return receive() }
const { origin, projectId, cookie, sessions, passkey } = await receive()
const { chromium } = createRequire(import.meta.url)(process.argv[2])
const screenshots = process.argv[3]
const inbox = '/kanban/api/strand/inbox', confirmPath = inbox + '/confirm'
const files = buildSync({
  stdin: { resolveDir: import.meta.dirname, loader: 'tsx', contents: `
    import { useState } from 'react'
    import { createRoot } from 'react-dom/client'
    import './styles.css'
    import { StrandViews } from './StrandWorkspace'
    function Fixture() {
      const [route, go] = useState({ project: 'fixture', view: 'graph', scope: '', bead: 'wg-use' })
      return <StrandViews csrf={window.fixtureCSRF} projects={['fixture']} route={route} go={go} onReturn={() => {}} returnLabel="Kanban" />
    }
    createRoot(document.getElementById('root')).render(<Fixture />)
  ` },
  write: false, bundle: true, jsx: 'automatic', outdir: '.', minify: true,
}).outputFiles
const asset = ext => files.find(f => f.path.endsWith(ext)).text
const gates = { 'wg-use': 'blocked', 'wg-other': 'blocked' }
const pick = status => ({ 'wg-use': status['wg-use'], 'wg-other': status['wg-other'] })
const refusedOrUnknown = /outcome unknown|already has a decision|project changed/

// One signed-in browser with its own cookie, CSRF token and authenticator. Only
// the page shell is a fixture. Every API call reaches the Go server.
async function open(browser, { token, csrf }) {
  const context = await browser.newContext({ viewport: { width: 1380, height: 1000 }, serviceWorkers: 'block', colorScheme: 'dark' })
  context.setDefaultTimeout(150000)
  await context.addCookies([{ name: cookie, value: token, url: origin, httpOnly: true, sameSite: 'Lax' }])
  const page = await context.newPage()
  const tab = { page, posts: [], failures: [], intercept: undefined }
  let gate
  // Polling every 15 seconds would update the page. Hold its reads to keep the
  // person looking at an old version, as a slow connection or sleeping tab does.
  tab.hold = () => { gate = Promise.withResolvers() }
  tab.resume = () => { gate?.resolve(); gate = undefined }
  page.on('pageerror', e => tab.failures.push(e.message))
  await page.route('**/*', async route => {
    const r = route.request(), url = new URL(r.url())
    if (url.origin !== origin) { tab.failures.push(r.url()); return route.abort() }
    if (url.pathname === '/kanban/_strand') return route.fulfill({ contentType: 'text/html',
      body: '<!doctype html><link rel="icon" href="data:,"><link rel="stylesheet" href="panel.css"><div id="root"></div><script>fixtureCSRF=' + JSON.stringify(csrf) + '</script><script src="panel.js"></script>' })
    if (url.pathname === '/kanban/panel.js') return route.fulfill({ contentType: 'application/javascript', body: asset('.js') })
    if (url.pathname === '/kanban/panel.css') return route.fulfill({ contentType: 'text/css', body: asset('.css') })
    if (!url.pathname.startsWith('/kanban/api/strand')) { tab.failures.push(r.url()); return route.abort() }
    if (r.method() !== 'POST') {
      if (gate) await gate.promise
      return route.continue().catch(() => {}) // the page may have cancelled it
    }
    tab.posts.push([url.pathname, r.postDataJSON()])
    const intercept = url.pathname === inbox && tab.intercept
    if (!intercept) return route.continue()
    tab.intercept = undefined
    try { await intercept(route, r.postDataJSON()) } catch (error) { tab.failures.push(error.message); await route.abort().catch(() => {}) }
  })
  const cdp = await context.newCDPSession(page)
  await cdp.send('WebAuthn.enable')
  const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal',
    hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } })
  await cdp.send('WebAuthn.addCredential', { authenticatorId, credential: { credentialId: passkey.id, isResidentCredential: true,
    rpId: 'localhost', privateKey: passkey.key, userHandle: Buffer.from('writer').toString('base64'), signCount: 0 } })

  const inspector = page.locator('.strand-inspector')
  tab.panel = inspector.locator('.strand-decisions')
  tab.card = tab.panel.locator('.strand-review')
  tab.button = name => tab.panel.getByRole('button', { name, exact: true })
  tab.says = text => tab.panel.getByText(text).first().waitFor()
  tab.refresh = () => page.getByRole('button', { name: 'Refresh', exact: true }).click()
  tab.decisions = () => tab.posts.filter(([path]) => path === inbox).length
  // The full version that the card shows for the gate under review.
  tab.version = () => tab.card.locator('h5 + p code').first().getAttribute('title')
  tab.newVersion = async old => {
    await tab.refresh()
    await page.waitForFunction(old => {
      const shown = document.querySelector('.strand-review h5 + p code')?.title
      return shown && shown !== old
    }, old)
    return tab.version()
  }
  tab.prepare = async (action, note) => {
    await tab.button(action).click()
    if (note) await tab.panel.locator('textarea').fill(note)
    await tab.button('Continue').click()
    await tab.button(action + ' with passkey').waitFor()
    // The form names exactly the version on the card.
    assert.ok((await tab.panel.locator('form').innerText()).includes(await tab.version()))
  }
  tab.capture = async name => {
    if (!screenshots) return
    await tab.panel.evaluate(el => el.scrollIntoView())
    await page.screenshot({ path: join(screenshots, 'Strand-Decision-Card-' + name + '.png') })
  }
  await page.goto(origin + '/kanban/_strand')
  return tab
}

const browser = await chromium.launch({ headless: true, args: ['--disable-background-networking'] })
let first, second
try {
  // 1. The default mount. The card says what it waits for and offers nothing.
  first = await open(browser, sessions[0])
  const { page, card, panel, says, button } = first
  await says('Nothing to review yet')
  await says('Read-only.')
  assert.equal(await card.count(), 1) // not the sibling's review
  assert.match(await card.innerText(), /Finish or publish first: Build the report\./)
  assert.equal(await panel.locator('[data-decide], form').count(), 0)
  await first.capture('waiting')

  await ask({ do: 'evidence', text: '<h1>Total 10</h1>', pin: true })
  const versionA = await first.newVersion(await first.version())
  await says('Ready for a decision')
  assert.equal(await panel.locator('h3').innerText(), 'Needs you 1')
  for (const text of [/can’t use the result until a person approves/, /Releases Publish the report/, /Tell the team stays held\. Waiting on Publish the report/,
    /never been decided/]) assert.match(await card.innerText(), text)
  assert.doesNotMatch(await card.innerText(), /Archive the report/)
  await says('Read-only.')
  assert.equal(await panel.locator('[data-decide]').count(), 0)
  let before = await ask({ do: 'state' })
  assert.deepEqual([pick(before.status), before.starts, before.history], [gates, [], []])

  // 2. The agent replaces the evidence after the person checked version A and
  // before they confirm it. A genuine passkey answer for A decides nothing.
  await ask({ do: 'ceremony' })
  await first.refresh()
  await first.prepare('Approve')
  first.hold()
  await ask({ do: 'evidence', text: '<h1>Total 25</h1>', pin: false })
  before = await ask({ do: 'state' })
  let answer = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === inbox)
  await button('Approve with passkey').click()
  assert.equal((await answer).status(), 409)
  const alert = panel.getByRole('alert')
  await alert.waitFor()
  await ask({ do: 'log', text: 'stale approval is shown as: ' + (await alert.innerText()).replaceAll('\n', ' ') })
  assert.doesNotMatch(await panel.innerText(), /Approved\./)
  // Sending the same signed request again can't move it to the new version.
  if (await button('Send it again').count()) {
    answer = page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === inbox)
    await button('Send it again').click()
    assert.equal((await answer).status(), 409)
    await button('Dismiss').click()
  }
  let after = await ask({ do: 'state' })
  assert.deepEqual(after, before)
  assert.deepEqual([pick(after.status), after.starts, after.history, after.accepted], [gates, [], [], []])
  first.resume()
  const versionB = await first.newVersion(versionA)
  // A same-length replacement must not open the previously pinned bytes.
  await card.getByText(/the published copy differs/).waitFor()
  assert.equal(await card.getByRole('link', { name: 'Preview report.html' }).count(), 0)
  assert.equal(await card.getByRole('link', { name: 'Raw report.html' }).count(), 0)

  // 3. A confirmation fits one decision. Reuse it for others before the real one.
  const queue = await (await page.context().request.get(origin + inbox + '?project=fixture')).json()
  const sibling = queue.items.find(i => i.bead === 'wg-other').review
  await first.prepare('Request changes', 'Show the totals')
  const refused = []
  first.intercept = async (route, body) => {
    const { confirmation, ...unconfirmed } = body
    const { note, ...bare } = body
    for (const [name, data, headers] of [
      ['approve instead', { ...bare, action: 'approve' }], ['another note', { ...body, note: 'Looks fine' }],
      ['another bead', { ...body, review: sibling }], ['no confirmation', unconfirmed], ['made up', { ...body, confirmation: '{"approved":true}' }],
      ['another session’s token', body, { 'x-csrf-token': sessions[1].csrf }],
    ]) {
      const res = await route.fetch({ postData: JSON.stringify(data), headers: { ...route.request().headers(), ...headers }, timeout: 150000 })
      refused.push([name, res.status()])
    }
    await route.continue()
  }
  await button('Request changes with passkey').click()
  await says('Changes requested.')
  assert.deepEqual(refused, ['approve instead', 'another note', 'another bead', 'no confirmation', 'made up', 'another session’s token'].map(n => [n, 403]))
  after = await ask({ do: 'state' })
  assert.deepEqual([pick(after.status), after.starts, after.accepted], [gates, [], [versionB]])
  assert.deepEqual(after.history.map(h => [h.bead, h.action, h.version, h.note]), [['wg-use', 'request_changes', versionB, 'Show the totals']])
  await says('needs a new version before it can be decided again')

  // 4. New evidence reopens the question, and the card shows what changed.
  const report = '<h1>Totals: 10 and 15</h1>'
  await ask({ do: 'evidence', text: report, pin: true })
  const versionC = await first.newVersion(versionB)
  await says('Ready for a decision')
  const text = await card.innerText()
  assert.ok(text.includes('last decided at ' + versionB.slice(7, 19) + ' (changes requested by writer)'))
  for (const want of [/Show the totals/, /Make the report: files/, /report\.html changed/]) assert.match(text, want)
  const href = await card.getByRole('link', { name: 'Preview report.html' }).getAttribute('href')
  assert.match(href, /publication=[0-9a-f]{64}/)
  const shown = await page.context().request.get(origin + href)
  assert.equal(shown.status(), 200)
  assert.match(await shown.text(), /Totals: 10 and 15/)
  await first.capture('changed')

  // 5. Another session prepares a rejection of the same version, then falls behind.
  second = await open(browser, sessions[1])
  assert.equal(await second.version(), versionC)
  await second.prepare('Reject')
  second.hold()

  // A double click sends once. The network then delivers that request twice at
  // the same time and loses both answers.
  // A poll during this simulated connection loss could read the committed
  // decision before the retry. Restore reads after verifying the receipt.
  first.hold()
  before = await ask({ do: 'state' })
  await first.prepare('Approve')
  const sent = first.decisions()
  let answers
  first.intercept = async route => {
    const both = await Promise.all([route.fetch({ timeout: 150000 }), route.fetch({ timeout: 150000 })])
    answers = await Promise.all(both.map(async r => [r.status(), await r.json()]))
    await route.abort('connectionreset')
  }
  await button('Approve with passkey').dblclick()
  await says('outcome unknown')
  assert.equal(first.decisions(), sent + 1)
  assert.deepEqual(answers.map(a => a[0]), [200, 200])
  assert.deepEqual(answers.map(a => a[1].replayed).sort(), [false, true])
  assert.doesNotMatch(await panel.getByRole('alert').innerText(), /Approved\./)
  await button('Send it again').click()
  await says('This was already recorded.')
  assert.match(await panel.locator('.strand-decisions-note').filter({hasText:'This was already recorded.'}).innerText(), /Approved\..*Released Publish the report\. An agent was started on Publish the report\./)
  assert.deepEqual(first.posts.at(-1), first.posts.at(-2))
  first.resume()
  await first.capture('approved')
  const released = await ask({ do: 'state' })
  assert.deepEqual(pick(released.status), { 'wg-use': 'open', 'wg-other': 'blocked' })
  assert.deepEqual([released.starts, released.writes - before.writes, released.accepted], [['wg-use'], 1, [versionB, versionC]])
  assert.deepEqual(released.history.map(h => [h.action, h.version, h.current]), [['request_changes', versionB, false], ['approve', versionC, true]])

  // The other session holds a valid passkey prompt for the opposite decision.
  answer = second.page.waitForResponse(r => r.request().method() === 'POST' && new URL(r.url()).pathname === inbox)
  await second.button('Reject with passkey').click()
  assert.equal((await answer).status(), 409)
  await second.panel.getByRole('alert').filter({ hasText: refusedOrUnknown }).waitFor()
  await ask({ do: 'log', text: 'late rejection is shown as: ' + (await second.panel.getByRole('alert').innerText()).replaceAll('\n', ' ') })
  assert.deepEqual(await ask({ do: 'state' }), released)
  second.resume()

  // 6. Evidence that changes after the approval takes it back. Nothing restarts.
  await ask({ do: 'evidence', text: '<h1>Totals: 10 and 16</h1>', pin: true })
  assert.equal((await page.context().request.get(origin + href)).status(), 409)
  const versionD = await first.newVersion(versionC)
  await says('Ready for a decision')
  assert.equal(new Set([versionA, versionB, versionC, versionD]).size, 4)
  assert.ok((await card.innerText()).includes('last decided at ' + versionC.slice(7, 19) + ' (approved by writer)'))
  await panel.getByText('Decision history').click()
  const past = await panel.locator('.strand-decisions-history li').allInnerTexts()
  assert.equal(past.length, 2)
  assert.match(past[0], /^Approved by writer[^]*No longer applies/)
  await first.capture('lapsed')
  after = await ask({ do: 'state' })
  assert.deepEqual([pick(after.status), after.starts, after.accepted.length], [gates, ['wg-use'], 2])
  assert.deepEqual(after.history.map(h => h.current), [false, false])
  assert.deepEqual([first.failures, second.failures], [[], []])
  await ask({ do: 'done' })
} catch (error) {
  for (const tab of [first, second]) {
    if (tab) console.error(tab.failures, tab.posts.length, (await tab.panel.innerText({ timeout: 1000 }).catch(() => 'no panel')).slice(0, 2500))
  }
  throw error
} finally {
  first?.resume()
  second?.resume()
  await browser.close()
  process.stdin.destroy()
}
