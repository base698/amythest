import assert from 'node:assert/strict'
import test from 'node:test'
import { attachTask, addLink, buildHome, isHome, noteMatches, togglePin, webLink, type Home, type HomeData } from './homeModel.ts'

const home: Home = {
  revision: 'r', pins: ['guide'], areas: [{ name: 'Studio', board: 'lab', items: [
    { key: 'guide', title: 'Guide', links: [{note:'Notes/Plan'}] },
    { key: 'film', title: 'Film', links: [{project:'Film', bead:'root'}] },
    { key: 'choice', title: 'Decide', placement:'decision', links: [{card:'k_go'}] },
    { key: 'old', title: 'Earlier project', placement:'parked', links: [] },
  ] }],
}
const day='2026-10-09'
const data: HomeData = {
  boards: [{ name:'lab', focusCardId:'k_go', cards:[
    {id:'k_go',title:'Go?',dueDate:day,status:'verify'},
    {id:'k_other',title:'Other',status:'ready'},
  ] }],
  tasks: [{status:'open',text:'**Note** [[Plan|draft]]',slug:'Notes/Plan',line:5,due:day}],
  graphs:new Map([['Film',[{id:'root',title:'Film'}]],['Demo',[{id:'root',title:'Other film'}]]]),
  notes:new Map([['Notes/Plan','Guide']]), warnings:[],
} as HomeData

test('home keeps existing Focus, project, legacy and card paths', () => {
  for (const path of ['', '?tab=browse', 'strand/', 'strand', 'strand/?tab=browse&item=guide']) {
    assert.ok(isHome(new URL('https://host/notes/'+path), '/notes/'))
  }
  for (const path of ['strand/focus','strand/boards/lab','kanban/','strand/?project=Film','strand/?view=graph','strand/#card-k_go']) {
    assert.ok(!isHome(new URL('https://host/notes/'+path), '/notes/'))
  }
})

test('a due, selected decision appears once and quiet areas remain browsable', () => {
  const view = buildHome(home, data, day, day)
  assert.deepEqual(view.now.map(g=>g.title), ['Needs a decision','Pinned','Due soon'])
  assert.deepEqual(view.now.flatMap(g=>g.rows.map(r=>r.title)), ['Decide','Guide','Note draft'])
  assert.deepEqual(view.browse.map(g=>g.title), ['Studio','Demo'])
  assert.deepEqual(view.browse[0].rows.map(r=>r.title), ['Guide','Film','Decide','Earlier project','Other'])
  assert.equal(view.browse[1].rows[0].links[0].project, 'Demo')
  assert.equal(view.browse[0].rows.at(-1)?.extra, true)
  assert.equal(view.now[0].rows[0].due, day)
  assert.deepEqual(togglePin(home,'guide').pins, [])
  assert.deepEqual(home.pins,['guide'])
})

test('a transferred card stays attached and a finished decision leaves Now', () => {
  const moved = buildHome(home, {...data,boards:[{...data.boards[0],name:'new'}]}, day, day)
  assert.equal(moved.cards.get('k_go')?.board.name,'new')
  assert.equal(moved.now[0].rows[0].area,'Studio')
  const done = buildHome(home, {...data,boards:[{name:'lab',cards:[]}]}, day, day)
  assert.ok(!done.now.some(g=>g.title==='Needs a decision'))
  assert.equal(done.browse[0].rows[2].inactive,true)
})

test('links are references, deduplicated within an area, with opaque navigation keys', () => {
  const same=addLink(home,'Studio','lab',{note:'Notes/Plan'},'Plan')
  assert.equal(same.home,home)
  assert.equal(same.key,'guide')
  const url='https://example.org/?q=private'
  const added=addLink(home,'Art',undefined,{url},'Reference')
  assert.equal(added.home.areas.length,2)
  assert.ok(!added.key.includes('private'))
  assert.equal(added.home.areas[1].items[0].links[0].url,url)
  for(const v of ['file:///tmp/secret','javascript:alert(1)','//host','https://user:pw@host','data:text/html,x']) assert.equal(webLink(v),undefined)
  assert.equal(webLink(url)?.href,url)
})

test('the note picker prioritizes active exact titles over older copies and folder matches', () => {
  const notes=new Map([['Archive/Plan','My Plan'],['My-Planning/B','B'],['Project/Plan','My Plan']])
  assert.equal(noteMatches(notes,'my plan')[0].path,'Project/Plan')
})

test('attaching a task keeps one live reference in its campaign, even on retry', () => {
  const next = attachTask(home, 'lab', 'guide', 'k_other')
  assert.equal(attachTask(next, 'lab', 'guide', 'k_other'), next)
  assert.throws(() => attachTask(next, 'another', 'guide', 'k_other'))
  assert.equal(home.areas[0].items[0].links.length, 1)
  const view = buildHome(next, data, day, day)
  assert.equal(view.browse[0].rows.some(r => r.key === 'card:k_other'), false)
  assert.equal(view.browse[0].rows[0].links.at(-1)?.card, 'k_other')
})
