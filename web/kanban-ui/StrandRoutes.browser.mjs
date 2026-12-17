// Handoff settings in the real Strand workspace, bundled in memory. The server
// is simulated and the passkey is Chromium's virtual authenticator with a
// throwaway key. StrandPasskeySetup is replaced by a button.
// Pass a local playwright-core directory, and optionally one for screenshots.
import assert from 'node:assert/strict'
import { generateKeyPairSync, randomBytes } from 'node:crypto'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { build } from 'esbuild'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const screenshots = process.argv[3]
const origin = 'https://fixture.invalid', home = '/notes/kanban/_strand', api = '/notes/kanban/api/strand'
const { outputFiles } = await build({
  stdin: { resolveDir: import.meta.dirname, loader: 'tsx', contents: `
    import { createRoot } from 'react-dom/client'
    import { useEffect } from 'react'
    import './styles.css'
    import { StrandViews } from './StrandWorkspace'
    import { useStrandNavigation } from './useStrandNavigation'
    function Fixture() {
      const strand = useStrandNavigation(true, '')
      useEffect(() => {
        const pop = () => { strand.pop() }
        addEventListener('popstate', pop)
        return () => removeEventListener('popstate', pop)
      })
      return strand.route && <StrandViews csrf={new URLSearchParams(location.hash.slice(1)).has('signedout') ? undefined : 'token'}
        projects={strand.projects} route={strand.route} go={strand.go} onReturn={() => {}} returnLabel="" />
    }
    createRoot(document.getElementById('root')).render(<Fixture />)
  ` },
  plugins: [{ name: 'setup', setup(b) {
    b.onResolve({ filter: /\/StrandPasskeySetup$/ }, () => ({ path: 'setup', namespace: 'stub' }))
    b.onLoad({ filter: /.*/, namespace: 'stub' }, () => ({ loader: 'tsx', resolveDir: import.meta.dirname, contents: `
      export function StrandPasskeySetup({ project, csrf, onReady }) {
        return <button type="button" className="quiet" data-setup={project + ':' + csrf} onClick={onReady}>Stub setup</button>
      }` }))
  } }],
  write: false, bundle: true, jsx: 'automatic', outdir: '.', minify: true, format: 'esm',
})
const asset = ext => outputFiles.find(f => f.path.endsWith(ext)).text

const bead = (id, title, fields) => ({ id, title, type: 'task', status: 'open', column: 'ready', priority: 2, ...fields })
const nodes = [bead('wg-build', 'Build the package', { type: 'epic' }), bead('wg-use', 'Publish the package', { inputs: ['wg-build'] }), bead('wg-old', 'Archive notes')]
const route = fields => ({ id: 'flow/1', scope: 'wg', source: 'wg-build', sourceTitle: 'Build the package', receiver: 'wg-use', receiverTitle: 'Publish the package',
  gate: 'approval', beads: [], tasks: [{ id: 't1', title: 'Compile', done: true }, { id: 't2', title: 'Run the checks', done: false }, { id: 't3', title: 'Write the notes', done: false }],
  editable: true, ...fields })
const closed = route({ id: 'flow/2', receiver: 'wg-old', receiverTitle: 'Archive notes', gate: 'milestone', beads: ['t1'], editable: false })

const browser = await chromium.launch({ headless: true, args: ['--disable-background-networking'] })
try {
  for (const touch of [false, true]) {
    const page = await browser.newPage({ viewport: touch ? { width: 390, height: 844 } : { width: 1380, height: 900 },
      hasTouch: touch, isMobile: touch, offline: true, serviceWorkers: 'block', colorScheme: 'dark' })
    page.setDefaultTimeout(4000)
    const failures = []
    page.on('pageerror', e => failures.push(e.message))
    const credentialId = randomBytes(16), cdp = await page.context().newCDPSession(page)
    await cdp.send('WebAuthn.enable')
    const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', { options: { protocol: 'ctap2', transport: 'internal',
      hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true } })
    await cdp.send('WebAuthn.addCredential', { authenticatorId, credential: { credentialId: credentialId.toString('base64'), isResidentCredential: true, rpId: 'fixture.invalid',
      privateKey: generateKeyPairSync('ec', { namedCurve: 'P-256' }).privateKey.export({ type: 'pkcs8', format: 'der' }).toString('base64'), userHandle: 'dXNlcg==', signCount: 0 } })

    const server = {}
    const reset = fields => Object.assign(server, { status: 200, revision: 'rev1', routes: [route(), closed], canConfirm: true, canConfigure: true,
      prompt: undefined, lose: '', asked: [], posts: [], reads: 0, projectReads: 0 }, fields)
    const answer = () => ({ project: 'desk', revision: server.revision, routes: server.routes, canConfirm: server.canConfirm, canConfigure: server.canConfigure })
    await page.route('**/*', async r => {
      const request = r.request(), url = new URL(request.url()), project = url.searchParams.get('project')
      if (url.origin !== origin) { failures.push('Outside request: ' + url); return r.abort() }
      if (url.pathname === '/main.js') return r.fulfill({ contentType: 'application/javascript', body: asset('.js') })
      if (url.pathname === '/main.css') return r.fulfill({ contentType: 'text/css', body: asset('.css') })
      if (request.isNavigationRequest()) return r.fulfill({ contentType: 'text/html',
        body: '<!doctype html><meta name="viewport" content="width=device-width"><link rel="stylesheet" href="/main.css"><div id="root"></div><script type="module" src="/main.js"></script>' })
      if (url.pathname === api && !project) return r.fulfill({ json: url.search ? {} : ['desk', 'plain', 'cards'] })
      if (url.pathname === api + '/edits') {
        if (project === 'desk') server.projectReads++
        return r.fulfill({ json: { project, project_id: project + '-id', revision: 'p' + server.revision, canEdit: true,
          nodes: project === 'cards' ? [bead('c1', 'A card', { card: { board: 'cards', id: 'c1' } })] : nodes } })
      }
      if (url.pathname === api + '/routes' && request.method() === 'GET') {
        server.reads++
        return project === 'desk' && server.status === 200 ? r.fulfill({ json: answer() }) : r.fulfill({ status: project === 'desk' ? server.status : 404, body: 'private detail' })
      }
      if (url.pathname.startsWith(api + '/routes') && request.method() === 'POST') {
        assert.equal(request.headers()['x-csrf-token'], 'token')
        const body = request.postDataJSON()
        if (url.pathname.endsWith('/confirm')) {
          server.asked.push(body)
          return r.fulfill({ json: { prompt: server.prompt || JSON.stringify({ publicKey: { challenge: randomBytes(32).toString('base64url'), timeout: 60000,
            rpId: 'fixture.invalid', userVerification: 'required', allowCredentials: [{ type: 'public-key', id: credentialId.toString('base64url') }] } }) } })
        }
        server.posts.push(body)
        if (body.revision !== server.revision) return r.fulfill({ status: 409 })
        if (server.lose !== 'before') {
          server.revision += 'x'
          server.routes = server.routes.map(x => x.id === body.id ? { ...x, gate: body.gate, beads: body.beads } : x)
        }
        return server.lose ? r.fulfill({ status: 502, body: 'private detail' }) : r.fulfill({ json: answer() })
      }
      return r.fulfill({ status: 404 })
    })

    const panel = page.getByRole('complementary', { name: 'Handoffs' }), details = page.getByRole('complementary', { name: 'Selected bead' })
    const open = page.locator('.strand-handoffs')
    const button = name => panel.getByRole('button', { name, exact: true })
    const radio = name => panel.getByRole('radio', { name, exact: true }), task = name => panel.getByRole('checkbox', { name })
    const says = text => panel.getByText(text).first().waitFor()
    const act = target => touch ? target.tap() : target.click()
    const load = async (fields, query = '?project=desk&view=graph&routes=flow%2F1') => {
      reset(fields)
      await page.goto('about:blank')
      await page.goto(origin + home + query)
    }
    const param = name => page.evaluate(n => new URLSearchParams(location.search).get(n), name)
    const capture = async name => {
      for (const el of [page.locator('html'), panel]) assert.ok(await el.evaluate(e => e.scrollWidth <= e.clientWidth), name + ' fits')
      if (screenshots) await page.screenshot({ path: join(screenshots, `handoffs-${touch ? 'phone' : 'desktop'}-${name}.png`) })
    }

    // The link opens its handoff and keeps the project, its tabs and its graph.
    await load()
    await radio('Approval').waitFor()
    assert.ok(await radio('Approval').isChecked())
    assert.equal(await panel.locator('[data-route][aria-expanded=true]').getAttribute('data-route'), 'flow/1')
    assert.equal(await page.getByLabel('Strand project').inputValue(), 'desk')
    assert.ok(await page.getByRole('navigation', { name: 'Strand views' }).isVisible())
    assert.ok(await page.locator('.strand-viewport').isVisible())
    await capture('link')

    // Review the affected bead, come back, and use the browser's own history.
    await radio('Completion').check()
    await act(button('Review Publish the package in Overview ›'))
    await details.getByRole('heading', { name: 'Publish the package' }).waitFor()
    assert.deepEqual([await panel.count(), await param('bead'), await param('project')], [0, 'wg-use', 'desk'])
    await act(details.getByRole('button', { name: 'Clear selection' }))
    assert.ok(await radio('Completion').isChecked(), 'An unsaved choice survives looking at the bead')
    await page.goBack()
    await details.waitFor()
    await page.goBack()
    await panel.waitFor()
    assert.equal(await param('routes'), 'flow/1')
    await act(button('Close handoffs'))
    assert.deepEqual([await panel.count(), await param('routes'), await param('project'), await param('view')], [0, null, 'desk', 'graph'])
    await act(open)
    await panel.waitFor()

    // Milestone needs a task, a server check and a verified person.
    await load()
    await radio('Milestone').check()
    await says('Choose at least one task.')
    assert.ok(await button('Save').isDisabled())
    await task('Write the notes').check()
    await task('Compile').check()
    await panel.getByText('2 of 3 chosen').scrollIntoViewIfNeeded()
    await capture('milestone')
    const before = server.projectReads
    await act(button('Save'))
    await button('Save with passkey').waitFor()
    const wanted = { revision: 'rev1', id: 'flow/1', gate: 'milestone', beads: ['t1', 't3'] }
    assert.deepEqual([server.asked, server.posts], [[wanted], []])
    await capture('confirm')
    await act(button('Save with passkey'))
    await says('Saved.')
    assert.equal(server.posts.length, 1)
    const { response, ...sent } = server.posts[0]
    assert.deepEqual(sent, wanted)
    assert.equal(JSON.parse(response).type, 'public-key')
    await page.waitForTimeout(200)
    assert.ok(server.projectReads > before, 'The project is read again after a save')
    assert.equal(await panel.locator('[data-route="flow/1"] small').innerText(), 'Milestone · 2 tasks')

    // Cancelling, an unknown prompt and an unverified person send nothing.
    await load()
    await radio('Completion').check()
    await act(button('Save'))
    await act(button('Cancel'))
    assert.ok(await radio('Completion').isChecked())
    server.prompt = '{"approved":true}'
    await act(button('Save'))
    await says('doesn’t support. Nothing was saved.')
    server.prompt = undefined
    await cdp.send('WebAuthn.setUserVerified', { authenticatorId, isUserVerified: false })
    await act(button('Save'))
    await act(button('Save with passkey'))
    await says('Nothing was saved.')
    await cdp.send('WebAuthn.setUserVerified', { authenticatorId, isUserVerified: true })
    assert.deepEqual(server.posts, [])

    // A project that moves on drops the confirmation and shows both changes.
    await act(button('Save'))
    await button('Save with passkey').waitFor()
    Object.assign(server, { revision: 'rev2', routes: [route({ gate: 'milestone', beads: ['t2'] }), closed] })
    await act(page.getByRole('button', { name: 'Refresh', exact: true }))
    await says('This view changed before you confirmed.')
    await says('Someone changed this handoff to milestone · 1 task')
    assert.equal(await button('Save with passkey').count(), 0)
    assert.deepEqual(server.posts, [])

    // A lost answer is settled by reading, never by sending it again.
    for (const [lose, text] of [['after', 'the project now shows your choice'], ['before', 'The project doesn’t show your choice']]) {
      await load({ lose })
      await radio('Completion').check()
      await act(button('Save'))
      await act(button('Save with passkey'))
      await says(text)
      assert.equal(server.posts.length, 1)
      assert.doesNotMatch(await panel.innerText(), /private detail/)
    }

    // Setup, read-only, locked, signed-out and unsupported projects.
    await load({ canConfirm: false })
    await radio('Completion').check()
    await says('Set up a passkey first.')
    assert.ok(await button('Save').isDisabled())
    assert.equal(await button('Stub setup').getAttribute('data-setup'), 'desk:token')
    await capture('setup')
    server.canConfirm = true
    await act(button('Stub setup'))
    await button('Stub setup').waitFor({ state: 'detached' })
    assert.ok(await radio('Completion').isChecked() && await button('Save').isEnabled(), 'Setup keeps the choice')

    await load({ canConfigure: false, canConfirm: false })
    await says('Read-only.')
    assert.equal(await panel.locator('input, .primary, [data-setup]').count(), 0)
    await act(panel.locator('[data-route="flow/2"]'))
    await says('This handoff has started or closed')
    await load({}, '?project=desk&view=graph&routes=flow%2F2')
    await says('This handoff has started or closed')
    assert.equal(await panel.locator('input, .primary').count(), 0)
    await capture('locked')
    await load({}, '?project=desk&view=graph&routes=flow%2F1#signedout')
    await radio('Completion').check()
    await says('Sign in again to save changes.')
    assert.ok(await button('Save').isDisabled())

    await load({}, '?project=desk&view=graph&routes=gone')
    await says('The linked handoff isn’t in this project any more.')
    await load({}, '?project=plain&view=graph')
    await act(open)
    await says('This project doesn’t support handoff settings.')
    await load({}, '?project=cards&view=graph&routes=flow%2F1')
    await page.getByText('A card').first().waitFor()
    assert.equal(await open.count() + await panel.count() + server.reads, 0, 'A board has no handoffs')

    // A failed refresh keeps the last read but pauses saving.
    await load()
    await radio('Completion').check()
    server.status = 503
    await act(page.getByRole('button', { name: 'Refresh', exact: true }))
    await says('Showing the last read.')
    assert.ok(await button('Save').isDisabled())
    server.status = 200
    await act(button('Retry'))
    await panel.getByText('Showing the last read.').waitFor({ state: 'detached' })
    assert.ok(await button('Save').isEnabled())
    assert.deepEqual(failures, [])
    console.log('Strand handoffs passed with ' + (touch ? 'touch at 390px' : 'mouse at 1380px'))
    await page.close()
  }
} finally {
  await browser.close()
}
