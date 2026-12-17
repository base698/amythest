// Issue links in the real card editor and Strand inspector, bundled in memory.
// The server is simulated and the test fails if anything else is requested.
// Pass a local playwright-core directory, and optionally one for screenshots.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { join } from 'node:path'
import { buildSync } from 'esbuild'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const screenshots = process.argv[3]
const origin = 'https://fixture.invalid'
const hub = 'https://git.corp.example/acme/app/issues/12', jira = 'https://work.corp.example/jira/browse/OPS-9'
const hubLine = `External issue: [GitHub acme/app#12](${hub})`, jiraLine = `External issue: [Jira OPS-9](${jira})`
const files = buildSync({
  stdin: { resolveDir: import.meta.dirname, loader: 'tsx', contents: `
    import { useState } from 'react'
    import { createRoot } from 'react-dom/client'
    import { CardEditor } from './App'
    import { saveCardPatch } from './cardEdits.ts'
    import { StrandViews } from './StrandWorkspace'
    const query = new URLSearchParams(location.search)
    window.patches = []
    function Board() {
      const [card, setCard] = useState({ id: 'c1', title: 'Ship the parser', description: ${JSON.stringify('Intro\n\n- [ ] Task\n\n' + jiraLine)},
        priority: 'p2', status: 'ready', labels: [], comments: [], attachments: [], createdAt: '2026-01-02T00:00:00Z', updatedAt: '2026-01-02T00:00:00Z' })
      const [error, setError] = useState('')
      return <CardEditor card={card} board="desk" error={error} busy={false} agents={{ agents: [], default: '' }} moveBoards={[]}
        readOnly={query.has('archived')} onClose={() => {}} onClearError={() => setError('')} onCardChange={setCard}
        onSave={async patch => {
          window.patches.push(patch)
          const result = await saveCardPatch(patch, async () => {
            if (window.conflict) throw Object.assign(new Error('changed'), { status: 409 })
            const { expectedDescription, ...fields } = patch
            return { ...card, ...fields }
          }, async () => ({ ...card, description: 'Newer text from someone else' }))
          setCard(result.card)
          if (result.conflict) setError('The description changed elsewhere.')
          return !result.conflict
        }} />
    }
    function Strand() {
      const [route, go] = useState({ project: query.get('project'), view: 'graph', scope: '', bead: query.get('bead') })
      return <StrandViews csrf="token" projects={['desk', 'export']} route={route} go={go} onReturn={() => {}} />
    }
    createRoot(document.getElementById('root')).render(query.has('project') ? <Strand /> : <Board />)
  ` },
  write: false, bundle: true, jsx: 'automatic', outdir: '.', minify: true, format: 'esm',
}).outputFiles
const asset = ext => files.find(f => f.path.endsWith(ext)).text

const browser = await chromium.launch({ headless: true, args: ['--disable-background-networking'] })
try {
  for (const touch of [false, true]) {
    const context = await browser.newContext({ viewport: touch ? { width: 390, height: 844 } : { width: 1280, height: 900 },
      hasTouch: touch, isMobile: touch, offline: true, serviceWorkers: 'block', colorScheme: 'dark' })
    await context.grantPermissions(['clipboard-read', 'clipboard-write'], { origin })
    const page = await context.newPage()
    page.setDefaultTimeout(4000)
    const failures = [], writes = []
    let refuse = false, beads
    page.on('pageerror', e => failures.push(e.message))
    await context.route('**/*', route => {
      const request = route.request(), url = new URL(request.url())
      if (url.origin !== origin) { failures.push('Outbound request: ' + url); return route.abort() }
      if (url.pathname === '/main.js') return route.fulfill({ contentType: 'application/javascript', body: asset('.js') })
      if (url.pathname === '/main.css') return route.fulfill({ contentType: 'text/css', body: asset('.css') })
      if (request.isNavigationRequest()) return route.fulfill({ contentType: 'text/html',
        body: '<!doctype html><meta name="viewport" content="width=device-width"><link rel="stylesheet" href="/main.css"><div id="root"></div><script type="module" src="/main.js"></script>' })
      const project = url.searchParams.get('project')
      if (url.pathname.endsWith('/api/strand/edits') && project === 'desk') {
        if (request.method() === 'PATCH') {
          const patch = request.postDataJSON()
          writes.push(patch)
          if (refuse) return route.fulfill({ status: 409 })
          beads.nodes.find(n => n.id === patch.bead).description = patch.description
          beads.revision += 'x'
        }
        return route.fulfill({ json: beads })
      }
      if (url.pathname.endsWith('/api/strand') && project === 'export') return route.fulfill({ json: { project: 'export', nodes: beads.nodes } })
      return route.fulfill({ status: 404 })
    })
    const shot = async name => {
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), name + ' fits the screen')
      if (screenshots) await page.screenshot({ path: join(screenshots, `${touch ? 'phone' : 'desktop'}-${name}.png`) })
    }
    const panel = page.locator('.external-issues'), rows = panel.getByRole('listitem')
    const address = panel.getByLabel('Issue address'), addLink = panel.getByRole('button', { name: 'Add link' })
    const button = name => page.getByRole('button', { name, exact: true })
    const clipboard = () => page.evaluate(() => navigator.clipboard.readText())
    const open = async query => { await page.goto(origin + '/' + query); await panel.waitFor() }

    // Board card: read, copy, add through the draft, then save.
    await open('')
    const link = panel.getByRole('link', { name: 'Jira OPS-9' })
    assert.deepEqual(await link.evaluate(a => [a.href, a.target, a.rel, a.referrerPolicy]), [jira, '_blank', 'noopener noreferrer', 'no-referrer'])
    await button('Copy link to Jira OPS-9').click()
    await panel.getByRole('button', { name: 'Copy link to Jira OPS-9' }).filter({ hasText: 'Copied' }).waitFor()
    assert.equal(await clipboard(), jira)
    await button('Copy summary').click()
    await panel.getByRole('button', { name: 'Copy summary' }).filter({ hasText: 'Copied' }).waitFor()
    assert.match(await clipboard(), /^Ship the parser \([^)]+\)\n- Jira OPS-9: https:\/\/work\.corp\.example\/jira\/browse\/OPS-9$/)
    assert.equal(await address.count(), 0, 'Links change only in the editor')
    await panel.scrollIntoViewIfNeeded()
    await shot('card')

    await button('Link issue').click()
    await page.waitForFunction(() => document.activeElement?.matches('.external-issues-add input'))
    await address.fill('http://git.corp.example/acme/app/issues/12')
    await address.press('Enter')
    await panel.getByRole('alert').filter({ hasText: 'https://' }).waitFor()
    await address.fill(jira + '?focusedId=1')
    await addLink.click()
    await panel.getByRole('alert').filter({ hasText: 'already linked' }).waitFor()
    await address.fill(hub + '?token=private#note')
    await panel.getByText('GitHub acme/app#12 on git.corp.example').waitFor()
    await button('Save card').click()
    assert.equal(await address.evaluate(i => i.validity.customError), true, 'Save waits for an address still in the box')
    assert.deepEqual(await page.evaluate(() => window.patches), [])
    await address.press('Enter')
    await rows.nth(1).getByText('Not saved').waitFor()
    assert.deepEqual(await page.evaluate(() => window.patches), [], 'Enter adds a link without saving the card')
    await panel.scrollIntoViewIfNeeded()
    await shot('editor')
    const text = `Intro\n\n- [ ] Task\n\n${jiraLine}`
    assert.equal(await page.getByLabel('Description', { exact: true }).inputValue(), `${text}\n\n${hubLine}`)

    // A newer description stops the save and keeps the draft.
    await page.evaluate(() => { window.conflict = true })
    await button('Save card').click()
    await page.getByLabel('Latest saved description').waitFor()
    assert.equal(await button('Save card').isDisabled(), true)
    assert.equal(await rows.count(), 2)
    assert.deepEqual(await page.evaluate(() => window.patches), [{ description: `${text}\n\n${hubLine}`, expectedDescription: text }])
    await page.evaluate(() => { window.conflict = false })
    await button('Keep my draft').click()
    await button('Remove link to Jira OPS-9').click()
    await button('Save card').click()
    await button('Link issue').waitFor()
    assert.deepEqual(await page.evaluate(() => window.patches[1]),
      { description: `Intro\n\n- [ ] Task\n\n${hubLine}`, expectedDescription: 'Newer text from someone else' })
    assert.equal(await panel.getByText('Not saved').count(), 0)

    await open('?archived')
    await panel.getByText('This board is archived').waitFor()
    assert.equal(await address.count() + await button('Link issue').count() + await panel.getByRole('button', { name: /^Remove/ }).count(), 0)
    assert.equal(await button('Copy link to Jira OPS-9').count(), 1)

    // Strand bead: the same steps through the bead draft.
    beads = { project: 'desk', project_id: 'pid', revision: 'rev', canEdit: true, nodes: [
      { id: 'wg-a', title: 'Parse input', type: 'task', status: 'open', column: 'ready', priority: 2, description: 'Intro' },
      { id: 'wg-b', title: 'Old work', type: 'task', status: 'closed', column: 'done', priority: 2, description: jiraLine },
    ] }
    await open('?project=desk&bead=wg-a')
    await panel.getByText('No external issues linked.').waitFor()
    await address.fill(hub)
    await addLink.click()
    await rows.getByText('Not saved').waitFor()
    assert.equal(await button('Copy summary').count(), 0, 'A summary never reports an unsaved draft')
    await button('Remove link to GitHub acme/app#12').click()
    await button('Save bead').waitFor({ state: 'detached' })
    await address.fill(hub)
    await address.press('Enter')
    await panel.scrollIntoViewIfNeeded()
    await shot('bead')
    refuse = true
    await button('Save bead').click()
    await page.locator('.strand-inspector').getByRole('alert').filter({ hasText: 'The project changed' }).waitFor()
    assert.equal(await rows.getByText('Not saved').count(), 1, 'A refused save keeps the draft')
    refuse = false
    await button('Save bead').click()
    await rows.getByText('Not saved').waitFor({ state: 'detached' })
    const patch = { project_id: 'pid', revision: 'rev', bead: 'wg-a', description: 'Intro\n\n' + hubLine }
    assert.deepEqual(writes, [patch, patch])

    for (const [query, reason] of [['?project=desk&bead=wg-b', 'This bead is closed'], ['?project=export&bead=wg-b', 'read-only snapshot']]) {
      await open(query)
      await panel.getByText(reason).waitFor()
      assert.equal(await address.count() + await panel.getByRole('button', { name: /^Remove/ }).count(), 0)
      assert.equal(await panel.getByRole('link', { name: 'Jira OPS-9' }).count(), 1)
    }
    await panel.scrollIntoViewIfNeeded()
    await shot('snapshot')

    // Without clipboard access the text is offered for manual copying.
    await page.evaluate(() => { navigator.clipboard.writeText = () => Promise.reject(new Error('denied')) })
    await button('Copy link to Jira OPS-9').click()
    assert.equal(await panel.getByLabel('Copy link to Jira OPS-9 manually').inputValue(), jira)
    assert.equal(writes.length, 2)
    assert.deepEqual(failures, [])
    await context.close()
  }
} finally {
  await browser.close()
}
console.log('External issue links: ok')
