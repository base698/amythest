// Exercise the built Focus page with a simulated vault and an imported board.
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import { readFileSync } from 'node:fs'

const { chromium } = createRequire(import.meta.url)(process.argv[2] || 'playwright-core')
const asset = file => readFileSync(new URL('../dist/kanban-ui/' + file, import.meta.url))
const daily = 'Daily-Notes/2026-12-21', loops = 'Tasks/Open-Loops'
const browser = await chromium.launch({ headless: true })
try {
  for (const mobile of [false, true]) {
    const page = await browser.newPage({ viewport: mobile ? {width:390,height:844} : {width:1360,height:880},
      isMobile:mobile, hasTouch:mobile, offline:true, serviceWorkers:'block' })
    page.setDefaultTimeout(5000)
    const notes = {
      [daily]: { slug:daily, version:'a'.repeat(64), markdown:'# 2026-12-21\r\n\r\n- [ ] Repeat\r\n- [ ] Repeat\r\n## Open Loops\r\nSee [[Open Loops]].' },
      [loops]: { slug:loops, version:'b'.repeat(64), markdown:'# Open Loops\n## First\n- [ ] Repeat\n## Next\n\n- [ ] Repeat\n## Closed\n- [x] Earlier' },
    }
    const card = { id:'k_fixture', title:'Import sheet', status:'triage', priority:'p1', labels:['sales'], description:'Keep this',
      comments:[], attachments:[], createdAt:'2026-01-01', updatedAt:'2026-01-02',
      bead:{id:'area-k_fixture', revision:'r1', content:'c1', discussion:'d1'} }
    const board = { name:'demo', displayName:'Demo', counts:{triage:1}, cards:[card] }
    const errors = [], writes = []
    let conflict = true, boardReads = 0
    page.on('pageerror', e => errors.push(e.message))
    await page.route('**/*', async route => {
      const r = route.request(), url = new URL(r.url()), path = url.pathname
      const json = value => route.fulfill({json:value})
      if (r.method() !== 'GET') {
        assert.equal(r.method(),'POST')
        assert.equal(r.headers()['x-csrf-token'],'fixture')
        const body = r.postDataJSON()
        writes.push(body)
        if (path === '/notes/api/tasks/toggle') {
          const {slug,line,done,expectedVersion} = body
          const note = notes[slug]
          assert.equal(expectedVersion,note.version)
          const lines = note.markdown.split('\n')
          assert.ok(lines[line-1].startsWith(done ? '- [ ]' : '- [x]'))
          note.version = String(writes.length).repeat(64)
          if (slug === loops && conflict) {
            conflict = false
            note.markdown = 'New text\n' + note.markdown
            return route.fulfill({status:409})
          }
          lines[line-1] = lines[line-1].replace(done ? '[ ]' : '[x]', done ? '[x]' : '[ ]')
          if (slug === daily && done) lines.splice(line-1, 0, '- [ ] Next occurrence')
          note.markdown = lines.join('\n')
          return json({ok:true})
        }
        assert.equal(path, '/notes/kanban/api/strand/areas')
        assert.equal(url.searchParams.get('response'), 'card')
        assert.equal(body.bead, card.bead.id)
        assert.equal(body.revision, card.bead.revision)
        if (body.action === 'comment') {
          assert.equal(body.expected, 'd1')
          card.bead.discussion = 'd2'
          card.comments.push({id:'1',author:'Tester',createdAt:'2026-12-21',body:body.text})
        } else {
          assert.equal(body.expected, card.bead.content)
          if (body.priority === 0) return route.fulfill({status:409})
          assert.deepEqual(body,{action:'edit',priority:3,dueDate:'2027-01-03',revision:'r1',bead:'area-k_fixture',expected:'c1'})
          card.dueDate = body.dueDate
          card.priority = 'p3'
          card.bead.content = 'c2'
        }
        card.bead.revision += 'x'
        return json(card)
      }
      if (path === '/notes/kanban/api/session') return json({user:'test',areas:true,csrf:'fixture',hasAccess:true})
      if (path === '/notes/kanban/api/boards') return json([board])
      if (path === '/notes/kanban/api/boards/demo') { boardReads++; return json(board) }
      if (path === '/notes/kanban/api/strand/home') return json({areas:[]})
      if (path === '/notes/api/notes') return json([{slug:daily}])
      if (path === '/notes/api/note') return json(notes[url.searchParams.get('slug')])
      if (path === '/notes/api/tasks') return json([{tasks:Object.values(notes).flatMap(n =>
        n.markdown.split('\n').flatMap((line,i) => line.startsWith('- [ ]') ? [{
          status:'open',text:line.slice(6),slug:n.slug,path:n.slug+'.md',version:n.version,line:i+1,priority:2,
        }] : []))}])
      if (r.resourceType()==='document') return route.fulfill({body:asset('index.html'),contentType:'text/html'})
      if (path.endsWith('main.js')) return route.fulfill({body:asset('main.js'),contentType:'application/javascript'})
      if (path.endsWith('main.css')) return route.fulfill({body:asset('main.css'),contentType:'text/css'})
      return route.fulfill({status:404})
    })
    await page.goto('https://fixture.invalid/notes/strand/focus?day=2026-12-21')
    const button = name => page.getByRole('button',{name,exact:true})
    const day = page.locator('.focus-day')
    const loop = page.locator('.loop-body')
    await page.locator('.focus-priority:enabled').waitFor()
    const initialReads = boardReads
    await day.getByRole('checkbox').nth(1).click()
    await day.locator('input:checked:enabled').waitFor()
    assert.equal(writes[0].line,4)
    assert.equal(writes[0].slug,daily)
    assert.equal(await day.getByRole('checkbox').first().isChecked(),false)
    await day.locator('input:checked').click()
    await page.locator('[data-focus-task="Daily-Notes/2026-12-21:5"]').waitFor()
    assert.equal(writes[1].line,5)
    assert.equal(writes[1].done,false)
    await button('Next').click()
    await loop.getByRole('checkbox').click()
    await page.getByText(/This note changed/).first().waitFor()
    assert.equal(writes[2].line,6)
    assert.equal(writes.length,3)
    await loop.getByRole('checkbox').click()
    await loop.locator('input:checked:enabled').waitFor()
    assert.equal(writes[3].line,7)
    assert.equal(writes[3].slug,loops)
    assert.equal(await page.locator('[data-focus-task="Tasks/Open-Loops:7"]').count(),0)
    await page.locator('[data-focus-task="Daily-Notes/2026-12-21:3"] input').click()
    await day.locator('input:checked:enabled').waitFor()
    assert.equal(writes[4].line,3)
    assert.ok(page.url().endsWith('/strand/focus?day=2026-12-21'))

    assert.equal(boardReads, initialReads)
    await page.locator('.focus-priority').click()
    await button('Edit card').click()
    const priority = page.getByLabel('Priority',{exact:true})
    await priority.selectOption('p3')
    const due=page.getByLabel('Due date',{exact:true})
    await due.fill('2027-01-03')
    await button('Save card').click()
    await button('Edit card').waitFor()
    assert.equal(card.priority,'p3')
    assert.equal(card.status,'triage')
    assert.equal(card.description,'Keep this')
    await page.getByLabel('Add comment').fill('Saved after editing')
    await button('Comment').click()
    await page.getByText('Saved after editing',{exact:true}).waitFor()
    await button('Edit card').click()
    assert.equal(await priority.inputValue(),'p3')
    assert.equal(await due.inputValue(),'2027-01-03')
    await priority.selectOption('p0')
    await button('Save card').click()
    await page.locator('.card-editor').getByText(/This bead changed/).waitFor()
    assert.equal(await priority.inputValue(),'p0')
    assert.equal(card.priority,'p3')
    assert.equal(writes.length,8)
    assert.deepEqual(errors,[])
    await page.close()
    console.log('Focus note and bead saves passed on ' + (mobile ? 'mobile' : 'desktop'))
  }
} finally { await browser.close() }
