import assert from 'node:assert/strict'
import test from 'node:test'
import { linkTargets, searchTargets, type LinkScope } from './areaLinkTargets.ts'

type Entry = Parameters<typeof linkTargets>[0]
const bead = (id:string, title:string, parent?:string, level='task', more:Partial<Entry>={}):Entry =>
  ({id,title,parent,level,area:'a',column:'open',status:'open',...more})
const requires = (id:string) => [{type:'blocks',depends_on_id:id}]
const area = bead('a','Studio',undefined,'area')
const project = bead('p','Workshop','a','project')
const source = bead('source','Cut wood','rack')
const nodes = [
  area,project,bead('rack','Tool rack','p','strand'),source,
  bead('kit','Prepare kit','p','task',{original_id:'abc-123'}),
  bead('done','Assemble bench','rack','task',{status:'closed',column:'done'}),
  bead('sibling','Other project','a','project'),bead('compass','Find compass','sibling'),
  bead('b','Garden',undefined,'area',{area:'b'}),bead('shed','Storage','b','project',{area:'b'}),
  bead('outside','Prepare kit','shed','task',{area:'b'}),
]
const ids = (index:ReturnType<typeof linkTargets>,query='',scope:LinkScope=index.initial) =>
  searchTargets(index,scope,query).map(r=>r.node.id)

test('project search covers direct and nested tasks and offers wider scopes',()=>{
  const index = linkTargets(source,nodes,{'old-card':'kit'},true)
  assert.equal(index.initial,'project')
  assert.deepEqual(ids(index),['kit','done'])
  assert.deepEqual(ids(index,'kit'),['kit'])
  assert.deepEqual(ids(index,'kit','all'),['kit','outside'])
  assert.deepEqual(ids(index,'compass','area'),['compass'])
  assert.deepEqual(ids(index,'kit garden','area'),[])
  assert.deepEqual(ids(index,'  KiT   gARDEn ','all'),['outside'])
  assert.deepEqual(ids(index,'ABC-123'),['kit'])
  assert.deepEqual(ids(index,'OLD-card'),['kit'])
  assert.deepEqual(ids(index,'DONE'),['done'])
  assert.equal(index.rows.find(r=>r.node.id==='done')?.location,'Studio / Workshop / Tool rack')
  assert.equal(linkTargets(project,nodes,{},true).initial,'area')
  assert.equal(linkTargets(area,nodes,{},true).initial,'all')
})

test('prevent duplicates, discarded branches and circular prerequisites across levels and aliases',()=>{
  const waiting = {...source,dependencies:requires('old-kit')}
  const graph = [...nodes.filter(n=>n!==source),waiting,
    bead('old','Obsolete','p','strand',{status:'discarded'}),bead('hidden','Old child','old'),
    bead('next','Needs cut wood','p','strand',{dependencies:requires('old-source')}),
    bead('child','Needs its strand','next'),bead('after','Last','p','task',{dependencies:requires('child')})]
  const aliases = {'old-kit':'kit','old-source':'source'}
  assert.deepEqual(ids(linkTargets(waiting,graph,aliases,true)),['done'])
  const related = ids(linkTargets(waiting,graph,aliases,false))
  assert.ok(related.includes('after'))
  assert.ok(!related.some(id=>['source','old','hidden','kit'].includes(id)))
})
