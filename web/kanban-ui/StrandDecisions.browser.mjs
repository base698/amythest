// Reviews in the real inspector, bundled in memory. The server is simulated
// and the passkey is Chromium's virtual authenticator with a throwaway key.
// Pass a local playwright-core directory, and optionally one for screenshots.
import assert from 'node:assert/strict'
import { createHash, generateKeyPairSync, randomBytes, verify } from 'node:crypto'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { buildSync } from 'esbuild'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const screenshots = process.argv[3]
const origin = 'https://fixture.invalid', base = '/notes/kanban/api/strand'
const project = 'desk & lab', projectId = 'desk-verified', exported = 'export only'
const files = buildSync({
  stdin: { resolveDir: import.meta.dirname, loader: 'tsx', contents: `
    import { useState } from 'react'
    import { createRoot } from 'react-dom/client'
    import './styles.css'
    import { StrandViews } from './StrandWorkspace'
    function Fixture() {
      const [route, go] = useState({ project: ${JSON.stringify(project)}, view: 'graph', scope: '', bead: 'wg-use' })
      return <StrandViews csrf="token" projects={${JSON.stringify([project, exported])}} route={route} go={go} onReturn={() => {}} returnLabel="Kanban" />
    }
    createRoot(document.getElementById('root')).render(<Fixture />)
  ` },
  write: false, bundle: true, jsx: 'automatic', outdir: '.', minify: true,
}).outputFiles
const asset = ext => files.find(f => f.path.endsWith(ext)).text

const version = n => 'sha256:' + String(n).repeat(64)
const task = (id, title, fields) => ({ id, title, type: 'task', status: 'open', column: 'ready', priority: 2, ...fields })
const nodes = [
  task('wg-build', 'Build the package', { status: 'closed', column: 'done' }),
  task('wg-use', 'Publish the package', { status: 'blocked', blocked: true, inputs: ['wg-build'], waiting: [{ kind: 'approval', bead: 'wg-build' }] }),
  task('wg-after', 'Tell the team', { dependencies: [{ type: 'blocks', depends_on_id: 'wg-use' }] }),
  task('wg-quiet', 'Nothing to review'),
]
const four = ['approve', 'reject', 'request_changes', 'take_over']
const closed = why => Object.fromEntries(four.map(a => [a, why]))
const earlier = { review: 'use-1', bead: 'wg-use', request: 'handoff', source: 'wg-build', version: version(1), action: 'request_changes',
  note: 'Show the totals', by: 'user:robin', at: '2026-03-02T10:00:00Z', current: false }
const item = fields => ({
  review: 'use-2', bead: 'wg-use', title: 'Publish the package', status: 'blocked', request: 'handoff', source: 'wg-build', version: version(2), state: 'needs_you',
  evidence: [
    { bead: 'wg-use', title: 'Publish the package', status: 'blocked' },
    { bead: 'wg-build', title: 'Build the package', status: 'closed', publication: 'a'.repeat(64), files: [
      { path: 'reports/totals.html', size: 2048 }, { path: 'reports/old-copy.md', size: 10 }, { path: 'reports/private.md', size: 5 }] },
  ],
  changes: { basis: 'last_review', since: earlier, beads: [{ bead: 'wg-build', title: 'Build the package', what: ['files'], files: [{ path: 'reports/totals.html', what: 'changed' }] }] },
  impact: {
    releases: [{ bead: 'wg-use', title: 'Publish the package', ready: true, may_stay_blocked: true }],
    held: [{ bead: 'wg-after', title: 'Tell the team', ready: false, waiting: [{ kind: 'prerequisite', bead: 'wg-use' }] }],
    starts: 'wg-use', lapses_when_closed: ['wg-after'], cannot_review_after_take_over: ['wg-use'],
  },
  actions: four, ...fields,
})
// Another bead's review must never show up on the selected one.
const foreign = item({ review: 'after-1', bead: 'wg-after', title: 'Someone else’s review', request: 'complete', changes: { basis: 'first' } })

const browser = await chromium.launch({ headless: true, args: ['--disable-background-networking'] })
try {
  for (const touch of [false, true]) {
    const page = await browser.newPage({ viewport: touch ? { width: 390, height: 844 } : { width: 1380, height: 900 },
      hasTouch: touch, isMobile: touch, offline: true, serviceWorkers: 'block', colorScheme: 'dark' })
    page.setDefaultTimeout(4000)
    const failures = [], reads = [], asked = [], posts = []
    page.on('pageerror', e => failures.push(e.message))

    const { publicKey, privateKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' })
    const credentialId = randomBytes(16)
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('WebAuthn.enable')
    const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal',
      hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } })
    await cdp.send('WebAuthn.addCredential', { authenticatorId, credential: { credentialId: credentialId.toString('base64'), isResidentCredential: true,
      rpId: 'fixture.invalid', privateKey: privateKey.export({ type: 'pkcs8', format: 'der' }).toString('base64'), userHandle: 'dXNlcg==', signCount: 0 } })

    // The simulated server keeps the documented rules: exact fields, the exact
    // revision, one verified and single-use answer, and replays afterwards.
    const server = {}
    function reset(fields = {}) {
      Object.assign(server, { status: 200, revision: 'rev1', shown: undefined, canEdit: true, items: [item(), foreign], history: [earlier], prompt: undefined,
        recorded: undefined, lose: false, refuse: undefined, hold: undefined, challenge: undefined }, fields)
      reads.length = asked.length = posts.length = 0
    }
    function passkeyPrompt() {
      server.challenge = randomBytes(32).toString('base64url')
      return JSON.stringify({ publicKey: { challenge: server.challenge, timeout: 60000, rpId: 'fixture.invalid', userVerification: 'required',
        allowCredentials: [{ type: 'public-key', id: credentialId.toString('base64url') }] } })
    }
    function proven(confirmation) {
      const { id, response } = JSON.parse(confirmation)
      const bytes = key => Buffer.from(response[key], 'base64url')
      const client = JSON.parse(bytes('clientDataJSON')), data = bytes('authenticatorData')
      const signed = Buffer.concat([data, createHash('sha256').update(bytes('clientDataJSON')).digest()])
      const fresh = server.challenge && client.challenge === server.challenge
      server.challenge = undefined
      return fresh && id === credentialId.toString('base64url') && client.type === 'webauthn.get' && client.origin === origin &&
        (data[32] & 5) === 5 && verify('sha256', signed, publicKey, bytes('signature'))
    }
    function decide(body) {
      const { confirmation, ...request } = body
      if (server.recorded) return server.recorded.key === JSON.stringify(request) ? { ...server.recorded.result, replayed: true } : 409
      if (server.refuse) return server.refuse
      if (request.revision !== server.revision) return 409
      if (!confirmation || !proven(confirmation)) return 403
      const row = server.items.find(i => i.review === request.review)
      const decision = { review: row.review, bead: row.bead, request: row.request, source: row.source, version: row.version, action: request.action,
        ...(request.note ? { note: request.note } : {}), by: 'user:sam', at: '2026-03-04T10:00:00Z', current: true }
      server.revision = 'rev2'
      if (request.action === 'approve') server.items = server.items.filter(i => i !== row)
      else if (request.action !== 'take_over') server.items = [{ ...row, state: request.action === 'reject' ? 'rejected' : 'changes_requested', decision, actions: [], unavailable: closed('decided') }, foreign]
      server.history = [...server.history, decision]
      const result = { decision, replayed: false, released: request.action === 'approve' ? ['wg-use'] : [], revision: server.revision,
        ...(request.action === 'approve' ? { started: { bead: 'wg-use', review: row.review, at: decision.at, state: 'started' } } : {}) }
      server.recorded = { key: JSON.stringify(request), result }
      return result
    }

    await page.route('**/*', async route => {
      const r = route.request(), url = new URL(r.url()), q = url.searchParams
      const status = (code, body = 'private detail') => route.fulfill({ status: code, body })
      if (url.origin !== origin) { failures.push(r.url()); return route.abort() }
      if (r.method() === 'POST') {
        const confirm = url.pathname === base + '/inbox/confirm', body = r.postDataJSON()
        if (!confirm && url.pathname !== base + '/inbox' || q.get('project') !== project || r.headers()['x-csrf-token'] !== 'token' ||
            body.project_id !== projectId || body.note === '' || confirm && 'confirmation' in body) { failures.push('POST ' + r.url()); return route.abort() }
        ;(confirm ? asked : posts).push(body)
        if (confirm) {
          if (server.hold) await server.hold
          if (body.revision !== server.revision) return status(409)
          return route.fulfill({ json: { prompt: server.prompt ?? passkeyPrompt() } }).catch(() => {})
        }
        const out = decide(body)
        if (server.lose) { server.lose = false; return status(503) }
        if (typeof out === 'number') return status(out, out === 403 ? 'Confirm this decision again\n' : undefined)
        return route.fulfill({ json: out })
      }
      if (r.resourceType() === 'document') return route.fulfill({ contentType: 'text/html',
        body: '<!doctype html><meta name="viewport" content="width=device-width"><link rel="stylesheet" href="panel.css"><div id="root"></div><script src="panel.js"></script>' })
      if (url.pathname.endsWith('/panel.js')) return route.fulfill({ contentType: 'application/javascript', body: asset('.js') })
      if (url.pathname.endsWith('/panel.css')) return route.fulfill({ contentType: 'text/css', body: asset('.css') })
      if (url.pathname === base + '/edits') return q.get('project') !== project ? status(404)
        : route.fulfill({ json: { project, project_id: projectId, revision: server.shown ?? server.revision, canEdit: server.canEdit, nodes } })
      if (url.pathname === base && q.get('project')) return route.fulfill({ json: { project: q.get('project'), nodes } })
      if (url.pathname === base + '/inbox') {
        reads.push(q.get('project'))
        if (server.status !== 200) return status(server.status)
        return route.fulfill({ json: { project, project_id: projectId, revision: server.revision, items: server.items, history: server.history } })
      }
      if (url.pathname === base + '/artifacts') return q.get('project') === projectId && q.get('bead') === 'wg-build'
        ? route.fulfill({ json: [{ path: 'reports/totals.html', size: 2048 }, { path: 'reports/old-copy.md', size: 11 }] }) : status(404)
      return status(404)
    })

    const inspector = page.locator('.strand-inspector')
    const panel = inspector.locator('.strand-decisions')
    const card = panel.locator('.strand-review')
    const form = panel.locator('form')
    const button = name => panel.getByRole('button', { name, exact: true })
    const act = target => touch ? target.tap() : target.click()
    const select = id => page.locator('.strand-viewport [data-card-id="' + id + '"]').first().click()
    const load = async fields => { reset(fields); await page.goto(origin + '/notes/kanban/_strand') }
    const refresh = () => page.getByRole('button', { name: 'Refresh', exact: true }).click()
    const says = text => panel.getByText(text).first().waitFor()
    // Capturing an element taller than the viewport would end touch emulation.
    const capture = async name => {
      if (!screenshots) return
      await page.screenshot({ path: join(screenshots, 'Strand-Decisions-' + (touch ? 'touch-' : 'mouse-') + name + '.png') })
    }

    try {
      // No verifier: everything is readable and nothing can be decided.
      await load({ items: [item({ actions: [], unavailable: closed('no_confirmation') }), foreign] })
      await says('Read-only.')
      assert.equal(await card.count(), 1)
      assert.doesNotMatch(await panel.innerText(), /Someone else/)
      assert.equal(await panel.locator('h3').innerText(), 'Needs you 1')
      for (const text of [/Ready for a decision/, /can’t use the result until a person approves/, /rule is set on this handoff/, /Version 222222222222/,
        /last decided at 111111111111 \(changes requested by robin\)/, /reports\/totals\.html changed/, /Releases Publish the package/,
        /Tell the team stays held/, /starts an agent/, /stops counting when any of these close: Tell the team/]) assert.match(await card.innerText(), text)
      assert.equal(await panel.locator('[data-decide], form, .primary').count(), 0)
      // Evidence opens through the private artifact route, only for exact matches.
      const link = card.getByRole('link', { name: 'Preview reports/totals.html' })
      await link.waitFor()
      assert.equal(await link.getAttribute('href'), base + '/artifact?' + new URLSearchParams({ project: projectId, bead: 'wg-build', path: 'reports/totals.html', publication: 'a'.repeat(64), view: 'preview' }))
      assert.equal(await card.getByRole('link').count(), 2)
      await says('the published copy differs')
      await says('not published to you')
      await act(panel.getByText('Decision history'))
      await panel.locator('.strand-decisions-history').getByText('Show the totals').waitFor()
      await panel.evaluate(el => el.scrollIntoView())
      await capture('read-only')
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
      assert.ok(await panel.evaluate(el => el.scrollWidth <= el.clientWidth))
      assert.deepEqual([asked.length, posts.length], [0, 0])
      await act(card.getByRole('button', { name: 'Build the package' }).first())
      await inspector.getByRole('heading', { name: 'Build the package' }).waitFor()
      await says('No review is waiting on this bead.')

      // Unconfigured projects stay silent, and an export is never even asked.
      await load({ status: 404 })
      await inspector.waitFor()
      await page.waitForTimeout(500)
      assert.equal(await panel.count(), 0)
      assert.doesNotMatch(await inspector.innerText(), /Loading reviews|Needs you/)
      assert.ok(reads.length)
      reads.length = 0
      await page.getByLabel('Strand project').selectOption(exported)
      await select('wg-use')
      await inspector.waitFor()
      await page.waitForTimeout(200)
      assert.deepEqual(reads, [])

      // Errors are announced, never echo the server, and can be retried.
      for (const [status, text] of [[401, 'Sign in again to see reviews.'], [503, 'Couldn’t load reviews.']]) {
        await load({ status })
        assert.match(await panel.getByRole('alert').innerText(), new RegExp(text))
        assert.doesNotMatch(await inspector.innerText(), /private detail/)
        server.status = 200
        await act(button('Retry reviews'))
        await card.waitFor()
      }
      server.status = 503
      server.shown = 'rev1b'
      await refresh()
      await says('Showing the last read.')
      assert.ok(await button('Approve').isDisabled())
      await load({ status: 403 })
      await says('You don’t have review access')
      assert.equal(await panel.getByRole('alert').count(), 0)

      // Only offered actions appear, and the others say why.
      await load({ items: [item({ actions: ['reject'], unavailable: { approve: 'too_early', request_changes: 'contributor', take_over: 'only_reviewer' } })] })
      await button('Reject').waitFor()
      assert.equal(await panel.locator('[data-decide]').count(), 1)
      for (const text of ['nothing to review yet', 'You worked on this', 'Nobody else could review']) await says(text)

      // An unknown prompt stops before anyone is asked to confirm.
      for (const prompt of ['sha256:' + 'ab'.repeat(32), '{"approved":true}']) {
        await load({ prompt })
        await act(button('Approve'))
        assert.equal(asked.length, 0)
        await act(button('Continue'))
        await says('doesn’t support. Nothing was recorded.')
        assert.deepEqual([asked.length, posts.length], [1, 0])
        assert.equal(await panel.getByRole('button', { name: /with passkey/ }).count(), 0)
      }

      // Approve takes a choice, a server check and a verified person, in that order.
      await load()
      await act(button('Approve'))
      assert.ok(await form.evaluate(el => document.activeElement === el))
      await act(button('Cancel'))
      assert.ok(await button('Approve').evaluate(el => document.activeElement === el))
      await act(button('Approve'))
      await act(button('Continue'))
      await button('Approve with passkey').waitFor()
      await capture('confirm')
      assert.ok((await form.innerText()).includes(version(2)))
      assert.deepEqual(asked, [{ project_id: projectId, revision: 'rev1', review: 'use-2', action: 'approve' }])
      assert.equal(posts.length, 0)
      await act(button('Approve with passkey'))
      await says('Approved.')
      assert.match(await panel.locator('[role=status].strand-decisions-note').first().innerText(), /Released Publish the package\. An agent was started on Publish the package/)
      assert.equal(posts.length, 1)
      const { confirmation, ...sent } = posts[0]
      assert.deepEqual(sent, asked[0])
      assert.ok(confirmation)
      await says('No review is waiting on this bead.')

      // Reviewing doesn't need permission to edit the project.
      await load({ canEdit: false })
      await act(button('Reject'))
      await act(button('Continue'))
      await act(button('Reject with passkey'))
      await says('Rejected.')
      assert.match(await page.locator('.strand-workspace').innerText(), /4 beads · Read-only/)

      // A passkey that can't verify the person sends nothing.
      await load()
      await cdp.send('WebAuthn.setUserVerified', { authenticatorId, isUserVerified: false })
      await act(button('Reject'))
      await act(button('Continue'))
      await act(button('Reject with passkey'))
      await says('Nothing was recorded.')
      assert.equal(posts.length, 0)
      await cdp.send('WebAuthn.setUserVerified', { authenticatorId, isUserVerified: true })

      // The other actions, including the required note.
      await load()
      await act(button('Request changes'))
      assert.ok(await button('Continue').isDisabled())
      await form.getByLabel('What needs to change').fill('Add the dates\nand the owner')
      await act(button('Continue'))
      await act(button('Request changes with passkey'))
      await says('Changes requested.')
      assert.equal(posts[0].note, 'Add the dates\nand the owner')
      await says('needs a new version before it can be decided again')
      assert.equal(await panel.locator('[data-decide]').count(), 0)
      await load()
      await act(button('Reject'))
      await form.getByLabel('Note (optional)').fill('   ')
      await act(button('Continue'))
      await act(button('Reject with passkey'))
      await says('Rejected.')
      assert.ok(!('note' in posts[0]))
      await load()
      await act(button('Take over'))
      await says('You could no longer review')
      await act(button('Continue'))
      await act(button('Take over with passkey'))
      await says('The bead is assigned to you.')

      // A lost answer is not a success. The same request settles it once.
      await load({ lose: true })
      await act(button('Approve'))
      await act(button('Continue'))
      await act(button('Approve with passkey'))
      await says('outcome unknown')
      assert.doesNotMatch(await panel.getByRole('alert').innerText(), /private detail|Approved\./)
      await act(button('Send it again'))
      await says('This was already recorded.')
      assert.deepEqual(posts[1], posts[0])

      // A project that moves on drops the prepared confirmation.
      await load()
      await act(button('Approve'))
      await form.getByLabel('Note (optional)').fill('Keep this note')
      await act(button('Continue'))
      await button('Approve with passkey').waitFor()
      server.revision = 'rev3'
      await refresh()
      await says('This view changed.')
      assert.equal(await button('Approve with passkey').count(), 0)
      assert.equal(await form.getByLabel('Note (optional)').inputValue(), 'Keep this note')
      // A new version closes the form. The note waits for the same gate.
      server.revision = 'rev4'
      server.items = [item({ review: 'use-3', version: version(3) })]
      await refresh()
      await says('The review you were deciding has changed.')
      await act(button('Approve'))
      assert.equal(await form.getByLabel('Note (optional)').inputValue(), 'Keep this note')
      assert.equal(posts.length, 0)

      // Leaving the bead while the server is checking cancels the rest.
      const gate = Promise.withResolvers()
      await load({ hold: gate.promise })
      await act(button('Approve'))
      await act(button('Continue'))
      await says('Nothing is recorded yet.')
      await select('wg-quiet')
      await inspector.getByRole('heading', { name: 'Nothing to review' }).waitFor()
      gate.resolve()
      await select('wg-use')
      await button('Approve').waitFor()
      assert.equal(await form.count(), 0)
      assert.equal(posts.length, 0)

      // A passkey answer that arrives after the view moved on is never sent,
      // even from a browser that ignores the cancellation.
      for (const leave of [false, true]) {
        await load()
        await page.evaluate(() => {
          const data = new Uint8Array(37).fill(5).buffer
          navigator.credentials.get = () => new Promise(resolve => {
            window.answerLate = () => resolve({ type: 'public-key', rawId: data, response: { authenticatorData: data, clientDataJSON: data, signature: data } })
          })
        })
        await act(button('Approve'))
        await act(button('Continue'))
        await act(button('Approve with passkey'))
        await says('Waiting for your passkey')
        if (leave) {
          await select('wg-quiet')
          await inspector.getByRole('heading', { name: 'Nothing to review' }).waitFor()
        } else {
          server.revision = 'rev5'
          await refresh()
          await says('This view changed.')
        }
        await page.evaluate(() => window.answerLate())
        await page.waitForTimeout(200)
        assert.equal(posts.length, 0)
      }

      // Decide only on what is shown: the same revision and no local drafts.
      await load({ shown: 'older' })
      await says('different versions of the project')
      assert.ok(await button('Approve').isDisabled())
      await load()
      await button('Approve').waitFor()
      await inspector.getByRole('button', { name: 'Edit draft' }).click()
      await inspector.getByLabel('Title', { exact: true }).fill('A different title')
      await says('Save or discard the drafts')
      assert.ok(await button('Approve').isDisabled())

      if (touch) {
        await load()
        await button('Approve').waitFor()
        const small = await panel.locator('.quiet, .primary, summary').evaluateAll(all => all.map(el => Math.round(el.getBoundingClientRect().height)).filter(h => h < 44))
        assert.deepEqual(small, [])
        await capture('actions')
      }
      assert.deepEqual(failures, [])
      console.log('Strand decisions passed with ' + (touch ? 'touch at 390px' : 'mouse at 1380px'))
    } catch (error) {
      console.error(failures, asked, posts.length, (await inspector.innerText().catch(() => '')).slice(0, 1500))
      throw error
    }
    await page.close()
  }
} finally {
  await browser.close()
}
