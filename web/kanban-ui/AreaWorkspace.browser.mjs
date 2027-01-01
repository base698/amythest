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
    const proof = {area:'archived-db',column:'blocked'}
    nodes.push(node('proof','Proof',undefined,'area',{...proof,status:'deferred'}),
      node('general','Proof · General','proof','project',{...proof,remaining_tasks:1}),
      node('voices','Better voices','general','task',{...proof,status:'backlog',comments:[{author:'test',text:'Kept history',at:'2026-11-18'}]}))
    const errors = [], writes = [], watches = []
    const column_order = {}
    let finishMove, finishEdit
    page.setDefaultTimeout(4500)
    page.on('pageerror', e => errors.push(e.message))
    await page.route('**/*', async route => {
      const r = route.request(), path = new URL(r.url()).pathname
      if (path === '/kanban/api/session') return route.fulfill({json:{user:'test',areas:true,csrf:'fixture'}})
      if (path === '/kanban/api/strand/areas') {
        const query = new URL(r.url()).searchParams
        if (query.has('watch')) {
          watches.push(Object.fromEntries(query))
          return route.fulfill({json:{revision:'r'+writes.length,nodes:nodes.filter(n=>n.id===query.get('watch'))}})
        }
        if (new URL(r.url()).searchParams.get('history')==='1') return route.fulfill({json:[
          {actor:'Reviewer',at:'2026-12-21T12:00:00Z',action:'edit',fields:{t:['content']}},
          {actor:'Other editor',at:'2026-12-21T11:00:00Z',action:'edit',fields:{x:['content']}},
        ]})
        if (r.method() === 'POST') {
          const change = r.postDataJSON()
          assert.equal(r.headers()['x-csrf-token'],'fixture')
          assert.equal(change.revision, 'r'+writes.length)
          const task = nodes.find(n => n.id===change.bead)
          if (change.action==='reorder') {
            assert.equal(r.headers()['x-strand-delta'],'1')
            const key=task.column+'/'+task.parent
            const order=column_order[key] ||= nodes.filter(n=>n.parent===task.parent && n.column===task.column).map(n=>n.id)
            assert.ok(change.target!==task.id && order.includes(change.target))
            order.splice(order.indexOf(task.id),1)
            order.splice(order.indexOf(change.target)+Number(change.kind==='after'),0,task.id)
            writes.push(change)
            return route.fulfill({json:{manual_actions:true,column_moves:true,column_order,aliases:{},repositories:{},
              nodes:[],order:nodes.map(n=>n.id),delta_base:change.revision,revision:'r'+writes.length,changed:task.id}})
          }
          if (change.action==='edit') {
            assert.equal(r.headers()['x-strand-delta'],'1')
            if ('dueDate' in change) {
              assert.deepEqual(Object.keys(change).sort(),['action','bead','dueDate','expected','revision'])
              assert.equal(change.expected,task.versions.content)
              task.dueDate=change.dueDate
              task.versions.content='due'+writes.length
              writes.push(change)
              return route.fulfill({json:{manual_actions:true,column_moves:true,aliases:{},repositories:{},
                nodes:[task],order:nodes.map(n=>n.id),delta_base:change.revision,revision:'r'+writes.length,changed:task.id}})
            }
            assert.deepEqual(Object.keys(change).sort(),['action','bead','description','expected','revision'])
            assert.equal(change.expected,task.versions.content)
            if (change.expected==='before') {
              task.versions.content='concurrent'
              task.title='New title in other window'
              task.description='Saved elsewhere'
              writes.push({action:'external'})
              return route.fulfill({status:409,body:'Stale'})
            }
            assert.equal(change.expected,'concurrent')
            await new Promise(resolve=>{finishEdit=resolve})
            task.description=change.description
            task.versions.content='saved'
            writes.push(change)
            return route.fulfill({json:{manual_actions:true,column_moves:true,aliases:{},repositories:{},
              history_head:"new",nodes:[task],order:nodes.map(n=>n.id),delta_base:change.revision,revision:'r'+writes.length,changed:task.id}})
          }
          if (change.action==='preview-delete') {
            const items=[task]
            const children=nodes.filter(n=>n.parent===task.id)
            if (change.cascade) items.push(...children)
            const deletion={revision:change.revision, items,cascade:change.cascade,confirm:'checked-'+items.length,
              moves:change.cascade?[]:children, destination:nodes.find(n=>n.id===task.parent),links:['Outside (y) requires Walk (x)']}
            if (task.requests?.[0]?.state==='approved' && !task.requests[0].received_at) {
              deletion.reason='The requesting session “demo” must collect the answer on “Calibrate IMU” (t).\nRelease the active claim on “Walk every direction” (x).'
              delete deletion.confirm
            }
            return route.fulfill({json:{deletion}})
          }
          if (change.action==='column') {
            if (task.id==='voices') return route.fulfill({status:422,body:'invalid area operation: resolve the prerequisite first'})
            const status={open:'open',working:'in_progress',blocked:'blocked',review:'review',done:'closed'}[change.status]
            assert.ok(status)
            if (change.status==='working') await new Promise(resolve=>{finishMove=resolve})
            Object.assign(task,{column:change.status,status})
          }
          writes.push(change)
          if (change.action==='link') (task.dependencies ||= []).push({type:change.kind,depends_on_id:change.target})
          if (change.action==='status') {
            if (task.review_only) {
              assert.equal(change.status,'done')
              Object.assign(task,{status:'review',column:'review',schedule:''})
            } else if (change.status === 'archive') {
              assert.equal(task.level,'area')
              Object.assign(task,{status:'deferred',column:'blocked'})
            } else {
              assert.equal(change.status,'ready')
              Object.assign(task,{status:'open',column:'open'})
            }
          }
          if (change.action==='new') {
            const parent=nodes.find(n=>n.id===change.parent)
            nodes.push(node('added',change.title,change.parent,change.level,{area:parent.area}))
          }
          if (change.action==='close') Object.assign(task,{status:'closed',column:'done'})
          if (change.action==='reopen') Object.assign(task,{status:'open',column:'open'})
          if (change.action==='delete') {
            assert.equal(change.confirm,'checked-2')
            assert.equal(change.cascade,true)
            for (const n of nodes.slice()) if (n.parent===task.id||n===task) nodes.splice(nodes.indexOf(n),1)
          }
          if (change.action === 'move') task.parent = change.parent
          if (change.action === 'ack') task.requests[0].seen_by = 'owner'
          if (change.action === 'decide') Object.assign(task.requests[0],{state:'approved',by:'owner',choice:change.choice})
        }
        return route.fulfill({json:{nodes,manual_actions:true,column_moves:true,column_order,aliases:{k_test:'t','a0000000000-0000000000000001':'t'},repositories:{},revision:'r'+writes.length,
          changed:writes.at(-1)?.action==='delete'?'p':writes.at(-1)?.action==='new'?'added':writes.at(-1)?.bead}})
      }
      if (r.resourceType()==='document') return route.fulfill({body:assets('index.html'),contentType:'text/html'})
      if (path.endsWith('main.js')) return route.fulfill({body:assets('main.js'),contentType:'application/javascript'})
      if (path.endsWith('main.css')) return route.fulfill({body:assets('main.css'),contentType:'text/css'})
      return route.fulfill({status:404})
    })
    const button = name => page.getByRole('button',{name,exact:true})
    const inspector=page.locator('.area-inspector')
    await page.goto(base+'?tab=browse')
    await page.getByText('Robotics',{exact:true}).waitFor()
    await page.getByText('3 tasks remaining',{exact:true}).waitFor()
    const archive = button('Archived areas · 1')
    assert.equal(await archive.getAttribute('aria-expanded'),'false')
    assert.equal(await page.locator('.card-title').filter({hasText:'Proof'}).count(),0)
    await button('Expand all').click()
    assert.equal(await page.locator('.card-title').filter({hasText:/Proof|Better voices/}).count(),0)
    await button('One level').click()
    await button('Graph').click()
    assert.equal(await page.locator('.strand-node').count(),1)
    await button('Board').click()
    const hierarchy = page.getByLabel('Search this hierarchy',{exact:true})
    await page.goto(base+'?tab=browse&area=general')
    await hierarchy.fill(' A0000000000-0000000000000001 ')
    await button('Open Calibrate IMU ↵').waitFor()
    await hierarchy.press('Enter')
    await inspector.getByText('Calibrate IMU',{exact:true}).waitFor()
    assert.equal(new URL(page.url()).searchParams.get('area'),'p')
    assert.equal(new URL(page.url()).searchParams.get('bead'),'t')
    assert.equal(await hierarchy.inputValue(),'')
    assert.equal(writes.length,0)
    await page.goto(base+'?tab=browse')
    await hierarchy.fill('Better voices')
    assert.equal(await page.locator('.card-title').count(),0)
    await hierarchy.fill('')
    await archive.click()
    await button('Inspect Proof').click()
    await inspector.getByText('area · Archived',{exact:true}).waitFor()
    await button('Revive area').waitFor()
    assert.equal(writes.length,0)
    await button('Close details').click()
    await archive.click()
    await page.getByText('Robotics',{exact:true}).click()
    await page.getByText('Lab-Rover',{exact:true}).click()
    await page.getByText('1 task remaining',{exact:true}).waitFor()
    assert.equal(await page.locator('.area-remaining').count(),1)
    await button('No strand · 2').click()
    assert.equal(await page.locator('.card-title').count(),2)
    await button('No strand · 2').click()
    await button('Graph').click()
    assert.equal(await page.locator('.strand-node').count(),3)
    await page.getByRole('button',{name:/Open Gait, .*1 task left/}).waitFor()
    await button('Expand all').click()
    assert.equal(await page.locator('.strand-node').count(),4)
    await button('Board').click()
    await page.getByText('Calibrate IMU',{exact:true}).click()
    assert.equal(await page.locator('select[name="parent"] option[value="general"]').count(),0)
    await page.getByLabel('Move to',{exact:true}).selectOption('s')
    await button('Move').click()
    await button('Remove from strand').click()
    await button('Close details').click()
    assert.deepEqual(writes.map(w=>w.parent),['s','p'])
    await page.goto(base+'kanban/robotics#card-k_test')
    await page.locator('.area-inspector h2').getByText('Calibrate IMU').waitFor()
    const t = nodes.find(n=>n.id==='t')
    t.requests = [{id:'req',session:'demo',author:'test',question:'Where should we begin?',state:'pending',options:['Lab','Staging'],report:'a'.repeat(64)}]
    await button('Reload').click()
    const approve = button('Approve choice')
    await approve.waitFor()
    assert.ok(await approve.isDisabled())
    assert.equal(await button('Close bead').count(),0)
    assert.equal(await button('Delete bead…').count(),0)
    assert.equal(await page.getByText('Open full report ↗').getAttribute('href'),'/kanban/_report/'+'a'.repeat(64)+'.html')
    await button('Acknowledge').click()
    await page.getByText('Acknowledged by owner',{exact:false}).waitFor()
    assert.equal(await button('Close bead').count(),0)
    assert.equal(await button('Delete bead…').count(),0)
    await page.getByLabel('Staging').check()
    assert.equal(writes.length,3)
    await approve.click()
    await page.getByText('Approved · Staging').waitFor()
    await inspector.getByText('Awaiting delivery').waitFor()
    await page.getByText('How to collect in Terminal').click()
    assert.equal(await inspector.locator('.area-receipt code').textContent(),'amy strand wait -bead t -session demo -request req')
    await page.getByText('How to collect in Terminal').click()
    assert.deepEqual(writes.slice(2).map(w=>[w.action,w.request,w.choice]),[['ack','req',undefined],['decide','req',2]])
    await button('Close bead').click()
    await button('Reopen bead').waitFor()
    await button('Delete bead…').click()
    await page.getByText('Deletion blocked').waitFor()
    const holds = inspector.getByRole('alert')
    assert.match(await holds.innerText(),/must collect the answer/)
    assert.match(await holds.innerText(),/Release the active claim/)
    assert.ok(await button('Delete 1 bead').isDisabled())
    assert.equal(writes.length,5)
    if(process.env.AMY_REVIEW_SHOTS) await page.screenshot({path:process.env.AMY_REVIEW_SHOTS+'/holds-'+(mobile?'mobile':'desktop')+'.png'})
    await button('Cancel').click()
    t.requests[0].received_at='2026-12-21T13:40:17Z'
    await inspector.getByText(/Received ·/).waitFor()
    assert.deepEqual(watches.at(-1),{watch:'t',request:'req',until:'receipt'})
    assert.equal(await inspector.locator('.area-receipt').count(),0)
    await button('Delete bead…').click()
    await button('Delete 1 bead').waitFor()
    assert.ok(await button('Delete 1 bead').isEnabled())
    await button('Cancel').click()
    await button('Reopen bead').click()
    await button('Close bead').waitFor()
    assert.equal(t.requests[0].state,'approved')
    assert.equal(t.status,'open')
    t.requests.push({id:'single',session:'demo',author:'test',question:'Proceed?',state:'pending',options:['Proceed']})
    await button('Reload').click()
    await button('Approve').waitFor()
    assert.ok(await button('Approve').isEnabled())
    assert.equal(writes.length,6)
    t.requests.pop()
    await page.goto(base+'?tab=browse&area=p&bead=s')
    await button('Delete bead…').click()
    await button('Delete 1 bead').waitFor()
    const cascade=page.getByRole('checkbox',{name:/Cascade delete/})
    assert.ok(!await cascade.isChecked())
    await cascade.check()
    await button('Delete 2 beads').waitFor()
    const preview=page.getByRole('group',{name:'Deletion preview'})
    await preview.getByText('Walk every direction',{exact:false}).first().waitFor()
    assert.ok((await preview.innerText()).includes('Outside (y)'))
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
    if(process.env.AMY_REVIEW_SHOTS) await page.screenshot({path:process.env.AMY_REVIEW_SHOTS+'/'+(mobile?'mobile':'desktop')+'.png'})
    await button('Cancel').click()
    assert.equal(writes.length,6)
    await button('Delete bead…').click()
    await cascade.check()
    await button('Delete 2 beads').click()
    await page.locator('.area-inspector').waitFor({state:'detached'})
    assert.equal(writes.length,7)
    assert.ok(nodes.some(n=>n.id==='y') && !nodes.some(n=>n.id==='x'||n.id==='s'))

    // Open project under a migrated archived area, with a task in the inspector.
    await page.goto(base+'?tab=browse&area=general&bead=voices')
    await inspector.getByText('Kept history').waitFor()
    assert.match(await inspector.innerText(), /Read-only.*Proof is archived/)
    assert.equal(await button('Edit').count(),0)
    assert.equal(await button('Delete bead…').count(),0)
    await button('Close details').click()
    assert.ok(await button('+ New').isDisabled())
    assert.match(await page.locator('#area-restriction').innerText(), /Proof is archived.*Revive area/)
    assert.equal(await page.locator('form.strand-trail').count(),0)
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth))
    if(process.env.AMY_REVIEW_SHOTS) await page.screenshot({path:process.env.AMY_REVIEW_SHOTS+'/archive-'+(mobile?'mobile':'desktop')+'.png'})
    await button('View area').click()
    await inspector.getByText(/Individually deferred tasks/).waitFor()
    assert.equal(writes.length,7)
    await button('Revive area').click()
    await page.locator('#area-restriction').waitFor({state:'detached'})
    await button('Close details').click()
    if (!mobile) await page.getByText('Better voices',{exact:true}).click()
    await button('+ New').click()
    await page.getByLabel('Title',{exact:true}).fill('Test Bead')
    await button('Create').click()
    await inspector.locator('h2').getByText('Test Bead').waitFor()
    assert.deepEqual(writes.slice(7),[
      {action:'status',bead:'proof',status:'ready',revision:'r7'},
      {action:'new',title:'Test Bead',level:'task',parent:'general',status:'ready',revision:'r8'},
    ])
    // A rolled-up Done column must still accept children under an open project.
    const general=nodes.find(n=>n.id==='general')
    Object.assign(general,{column:'done',status:'open'})
    await page.goto(base+'?tab=browse&area=general')
    await button('+ New').click()
    await button('Cancel').click()
    for(const status of ['closed','discarded']) {
      general.status=status
      await page.reload()
      await page.locator('#area-restriction').waitFor()
      assert.match(await page.locator('#area-restriction').innerText(), new RegExp('General is '+status))
      assert.ok(await button('+ New').isDisabled())
    }
    assert.equal(writes.length,9)
    general.status='open'
    await page.goto(base+'?tab=browse&area=general')
    const column = name=>page.locator('[data-column="'+name+'"]')
    const card = name=>page.locator('article.card').filter({hasText:name})
    const picker = page.getByLabel('Board column',{exact:true})
    await card('Test Bead').waitFor()
    if (mobile) {
      await card('Test Bead').locator('.card-open').click()
      await picker.selectOption('working')
    } else {
      await card('Test Bead').locator('.card-open').dragTo(column('working').locator('.column-header'))
    }
    await column('working').locator('[aria-busy=true]').waitFor({state:'attached'})
    assert.equal(writes.length,9)
    if(mobile) assert.equal(await picker.inputValue(),'working')
    assert.ok(await page.getByText('Moving to Working…').count())
    if (process.env.AMY_REVIEW_SHOTS) await page.screenshot({path:process.env.AMY_REVIEW_SHOTS+'/moving-'+(mobile?'mobile':'desktop')+'.png'})
    finishMove()
    await column('working').locator('[aria-busy=false]').waitFor({state:'attached'})
    if (mobile) {
      await picker.selectOption('blocked')
      await button('Close details').click()
    } else {
      // Dropping over an existing task changes column without reparenting.
      await card('Test Bead').dragTo(card('Better voices'))
    }
    await column('blocked').locator('[aria-busy=false]').filter({hasText:'Test Bead'}).waitFor({state:'attached'})
    assert.equal(nodes.find(n=>n.id==='added').parent,'general')
    await card('Better voices').locator('.card-open').click()
    await picker.selectOption('open')
    await inspector.getByRole('alert').filter({hasText:'resolve the prerequisite first'}).waitFor()
    assert.equal(await column('blocked').locator('.card').count(),2)
    assert.equal(writes.length,11)
    assert.deepEqual(writes.slice(9).map(x=>[x.action,x.status,x.bead]),[['column','working','added'],['column','blocked','added']])
    if (!mobile) {
      nodes.push(node('nested','New strand','general','strand', {area:general.area}))
      await page.reload()
      await card('Test Bead').dragTo(card('New strand'))
      await inspector.getByText('Test Bead',{exact:true}).waitFor()
      assert.deepEqual(writes[11],{action:'move',bead:'added',parent:'nested',revision:'r11'})
    }
    nodes.push(node('scan','Scan course','p','strand'),node('gps','Check GPS','scan','task'),
      node('sibling','Other project','r','project'),node('nav','Calibrate compass','sibling','task'))
    await page.goto(base+'?tab=browse&area=p&bead=t')
    const search = inspector.getByRole('combobox',{name:'Search beads'})
    const scope = inspector.getByLabel('Search scope',{exact:true})
    const choices = inspector.getByRole('listbox').getByRole('option')
    const before = writes.length
    assert.equal(await scope.inputValue(),'project')
    await search.click()
    await choices.first().waitFor()
    assert.deepEqual(await choices.locator('strong').allTextContents(),['Check GPS','Outdoor navigation','Scan course'])
    assert.ok(await button('Link').isDisabled())
    if (process.env.AMY_REVIEW_SHOTS) await page.screenshot({path:process.env.AMY_REVIEW_SHOTS+'/picker-'+(mobile?'mobile':'desktop')+'.png'})
    await search.press('ArrowDown')
    await search.press('Enter')
    assert.equal(await search.inputValue(),'Outdoor navigation')
    assert.ok(await button('Link').isEnabled())
    await search.fill('compass')
    assert.ok(await button('Link').isDisabled())
    await scope.selectOption('area')
    assert.deepEqual(await choices.locator('strong').allTextContents(),['Calibrate compass'])
    await search.fill('Better voices')
    await button('Search all areas').click()
    assert.equal(await scope.inputValue(),'all')
    assert.equal(await search.inputValue(),'Better voices')
    assert.equal(await choices.count(),1)
    await search.press('Escape')
    assert.equal(await choices.count(),0)
    await search.fill('gps')
    if (mobile) await choices.first().tap()
    else await choices.first().click()
    assert.equal(await search.inputValue(),'Check GPS')
    assert.equal(writes.length,before)
    await button('Link').click()
    await inspector.getByRole('button',{name:'Robotics / Lab-Rover / Scan course / Check GPS'}).waitFor()
    assert.deepEqual(writes.slice(before),[{action:'link',bead:'t',target:'gps',kind:'blocks',revision:'r'+before}])
    await search.click()
    assert.equal(await choices.filter({hasText:'Check GPS'}).count(),0)
    await inspector.getByLabel('Link type').selectOption('related')
    assert.equal(await scope.inputValue(),'project')
    assert.ok(await button('Link').isDisabled())
    // A stale description must keep the draft while showing the latest
    // contents. Explicit reconciliation must never restore an old title.
    const edited=nodes.find(n=>n.id==='t')
    edited.versions={content:'before'}
    edited.card={id:'original',dueDate:'2026-12-25'}
    await page.reload()
    await button('Edit').click()
    const body=inspector.getByLabel('Description',{exact:true})
    assert.ok(await button('Save').isDisabled())
    await body.fill('Keep my draft')
    await button('Save').click()
    await inspector.getByText('Saved elsewhere',{exact:true}).waitFor()
    assert.equal(await body.inputValue(),'Keep my draft')
    assert.ok(await button('Save').isDisabled())
    await button('Keep my edits').click()
    assert.equal(await inspector.getByLabel('Title',{exact:true}).inputValue(),'New title in other window')
    await button('Save').click()
    await button('Saving…').waitFor()
    for (let i=0; !finishEdit && i<100; i++) await page.waitForTimeout(10)
    assert.ok(finishEdit)
    finishEdit()
    await inspector.getByText('Keep my draft',{exact:true}).waitFor()
    assert.equal(edited.title,'New title in other window')
    await inspector.getByText('Recent changes',{exact:true}).click()
    await inspector.getByText('Reviewer',{exact:true}).waitFor()
    assert.equal(await inspector.getByText('Other editor',{exact:true}).count(),0)
    await inspector.getByRole('button',{name:'Robotics / Lab-Rover / Scan course / Check GPS'}).waitFor()
    await button('Edit').click()
    assert.ok(await button('Save').isDisabled())
    const due=inspector.getByLabel('Due date',{exact:true})
    assert.equal(await due.inputValue(),'2026-12-25')
    await due.fill('2027-01-03')
    await button('Save').click()
    await inspector.locator('time[datetime="2027-01-03"]').waitFor()
    await button('Edit').click()
    assert.equal(await due.inputValue(),'2027-01-03')
    await button('Clear due date').click()
    await button('Save').click()
    await button('Edit').waitFor()
    assert.equal(writes.at(-1).dueDate,'')
    assert.equal(await inspector.locator('.area-due').count(),0)
    Object.assign(edited,{review_only:true,manual_reason:'Waiting for prerequisites to close · GPS (review)',claimable:false,column:'blocked'})
    await page.reload()
    await inspector.getByText(/Waiting for prerequisites to close/).waitFor()
    assert.equal(await button('Claim').count(),0)
    assert.equal(await button('Close bead').count(),0)
    await button('Send to Review').click()
    await inspector.locator('.area-kind').filter({hasText:/task · review/i}).waitFor()
    assert.equal(await button('Close bead').count(),0)
    assert.equal(await picker.inputValue(),'review')
    assert.deepEqual(await picker.locator('option:disabled').evaluateAll(options=>options.map(o=>o.value)),['working','done'])
    assert.equal(writes.at(-1).status,'done')
    // A backlog card can move above a strand without being assigned to it.
    nodes.push(node('order','Order','r','project'), node('plan','Plan','order','strand'),
      node('one','First task','order','task'), node('two','Last task','order','task',{status:'backlog',schedule:'backlog'}))
    await page.goto(base+'?tab=browse&area=order&bead=two')
    const position = inspector.getByLabel('Position in Open')
    const titles = () => column('open').locator('.card-title').allTextContents()
    await position.waitFor()
    assert.equal(await position.inputValue(),'2')
    const count = writes.length
    if (mobile) await position.selectOption({label:'1 of 3'})
    else await card('Last task').locator('.card-open').dragTo(card('Plan'),{targetPosition:{x:30,y:6}})
    await page.waitForFunction(()=>document.querySelector('.area-position select')?.value==='0')
    assert.deepEqual(writes[count],{action:'reorder',bead:'two',kind:'before',target:'plan',revision:'r'+count})
    assert.deepEqual(await titles(),['Last task','Plan','First task'])
    await page.reload()
    await position.waitFor()
    assert.deepEqual(await titles(),['Last task','Plan','First task'])
    if (mobile) await position.selectOption({label:'3 of 3'})
    else await card('Last task').dragTo(card('First task'),{targetPosition:{x:30,y:65}})
    await page.waitForFunction(()=>document.querySelector('.area-position select')?.value==='2')
    assert.deepEqual(writes[count+1],{action:'reorder',bead:'two',kind:'after',target:'one',revision:'r'+(count+1)})
    assert.deepEqual(await titles(),['Plan','First task','Last task'])
    assert.equal(nodes.find(n=>n.id==='two').status,'backlog')
    if (!mobile) {
      await button('No strand · 2').click()
      assert.deepEqual(await titles(),['First task','Last task'])
      await card('Last task').dragTo(column('open').locator('.column-header'))
      await page.waitForFunction(()=>document.querySelector('.area-position select')?.value==='0')
      await button('No strand · 2').click()
      assert.deepEqual(await titles(),['Plan','Last task','First task'])
      await card('Last task').dragTo(card('Plan'))
      await page.waitForURL('**/?tab=browse&area=plan&bead=two')
      assert.deepEqual(writes[count+3],{action:'move',bead:'two',parent:'plan',revision:'r'+(count+3)})
    }
    await page.goto(base+'?tab=browse&area=&bead=proof')
    await page.locator('.card-title').filter({hasText:'Proof'}).waitFor({state:'attached'})
    assert.equal(await archive.count(),0)
    await inspector.getByLabel('Set status',{exact:true}).selectOption('archive')
    await button('Inspect Proof').waitFor()
    assert.equal(await page.locator('.card-title').filter({hasText:'Proof'}).count(),0)
    assert.equal(writes.at(-1).status,'archive')

    // A long Done column should neither stretch a fresh board nor hide search hits.
    const completed = Array.from({length:62}, (_,i)=>node('d'+i,'Trial '+(i+1),'trials','task',{column:'done',status:'closed'}))
    nodes.push(node('trials','Field tests','r','project'),node('active','Check battery','trials','task'),...completed)
    const trials = base+'?tab=browse&area=trials'
    await page.goto(trials)
    const done = column('done')
    const toggle = done.getByRole('button',{name:/Done \(62\)/})
    const doneIDs = () => done.locator('.card').evaluateAll(cards=>cards.map(c=>c.dataset.bead))
    const next = done.getByRole('button',{name:'Next'})
    const previous = done.getByRole('button',{name:'Previous'})
    const beforePaging = writes.length
    assert.equal(await toggle.getAttribute('aria-expanded'),'false')
    assert.deepEqual(await doneIDs(),[])
    assert.equal(await page.locator('.strand-toolbar [role=status]').innerText(),'1 of 63 shown')
    assert.ok((await done.boundingBox()).width < (await column('open').boundingBox()).width)
    if (process.env.AMY_REVIEW_SHOTS) await page.screenshot({path:process.env.AMY_REVIEW_SHOTS+'/collapsed-'+(mobile?'mobile':'desktop')+'.png'})
    await toggle.click()
    assert.ok(await previous.isDisabled())
    assert.equal(await toggle.getAttribute('aria-expanded'),'true')
    const all = await doneIDs()
    assert.equal(all.length,10)
    if (process.env.AMY_REVIEW_SHOTS) await page.screenshot({path:process.env.AMY_REVIEW_SHOTS+'/done-'+(mobile?'mobile':'desktop')+'.png'})
    await toggle.press('PageDown')
    assert.equal((await doneIDs())[0],'d10')
    await toggle.press('PageUp')
    assert.deepEqual(await doneIDs(),all)
    await done.locator('.card').last().scrollIntoViewIfNeeded()
    for (let i=2;i<=7;i++) {
      await next.click()
      assert.equal(await done.locator('[aria-live]').innerText(),'Page '+i+' of 7')
      all.push(...await doneIDs())
      assert.ok(await page.locator('.strand-viewport').evaluate(el=>el.scrollTop<20))
    }
    assert.deepEqual(all,completed.map(n=>n.id))
    assert.ok(await next.isDisabled())
    await previous.click()
    assert.equal((await doneIDs())[0],'d50')
    await toggle.click()
    assert.deepEqual(await doneIDs(),[])
    await hierarchy.fill('Trial 62')
    assert.deepEqual(await doneIDs(),['d61'])
    assert.equal(await next.count(),0)
    await hierarchy.clear()
    assert.equal(await toggle.getAttribute('aria-expanded'),'false')
    assert.equal(await page.locator('.strand-viewport').evaluate(el=>el.scrollLeft),0)
    await page.goto(trials+'&bead=d61')
    await inspector.getByText('Trial 62',{exact:true}).waitFor()
    assert.deepEqual(await doneIDs(),['d60','d61'])
    assert.equal(await inspector.getByLabel('Position in Done').locator('option').count(),62)
    await button('Close details').click()
    assert.equal(writes.length,beforePaging)
    nodes.splice(nodes.indexOf(completed[60]),2)
    await button('Reload').click()
    await done.getByRole('button',{name:'Collapse Done (60)'}).waitFor()
    assert.equal((await doneIDs())[0],'d50')
    assert.ok(await next.isDisabled())
    nodes.push(...completed.slice(-2))
    await page.goto(trials+'&bead=d61')
    await button('Close details').click()
    if (!mobile) {
      await done.locator('[data-bead=d61]').dragTo(done.locator('.column-header'))
      await page.locator('[data-column=done] .card:first-child[data-bead=d61]').waitFor()
      assert.equal(writes.at(-1).target,'d60')
      await toggle.click()
      await card('Check battery').dragTo(done.locator('.column-header'))
      await done.getByRole('button',{name:'Expand Done (63)'}).waitFor()
      assert.deepEqual(await doneIDs(),[])
      assert.equal(writes.at(-1).status,'done')
    }
    assert.deepEqual(errors,[])
    await page.close()
  }
} finally { await browser.close() }
