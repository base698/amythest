import type { Dependency } from './strandViews.ts'

type LinkNode = {
  id: string; parent?: string; title: string; area: string; level: string
  column: string; status: string; original_id?: string; dependencies?: Dependency[]
}
export type LinkScope = 'project' | 'area' | 'all'

export function linkTargets(source: LinkNode, nodes: LinkNode[], aliases: Record<string,string>, requires: boolean) {
  const byID = new Map(nodes.map(n => [n.id,n]))
  const canonical = (id: string) => aliases[id] || id
  const oldIDs = new Map<string,string[]>()
  for (const [alias,id] of Object.entries(aliases)) {
    const values = oldIDs.get(id) || []
    values.push(alias)
    oldIDs.set(id,values)
  }
  function lineage(node: LinkNode) {
    const path = [node]
    for (let p = node.parent; p && path.length < byID.size;) {
      const parent = byID.get(canonical(p))
      if (!parent) break
      path.unshift(parent)
      p = parent.parent
    }
    return path
  }
  const home = lineage(source)
  const project = home.find(n => n.level === 'project')
  const excluded = new Set([source.id])
  if (requires) {
    // Walk dependents once. Requiring one of them would create a cycle.
    // A container also cannot finish while this bead is outstanding.
    const dependents = new Map<string,string[]>()
    function add(target: string, id: string) {
      const list = dependents.get(canonical(target)) || []
      list.push(id)
      dependents.set(canonical(target),list)
    }
    for (const node of nodes) {
      if (node.parent) add(node.parent,node.id)
      for (const d of node.dependencies || []) if (d.type === 'blocks') add(d.depends_on_id,node.id)
    }
    for (const id of excluded) for (const next of dependents.get(id) || []) excluded.add(next)
    for (const n of home) excluded.add(n.id)
  }
  for (const d of source.dependencies || []) excluded.add(canonical(d.depends_on_id))

  const rows = []
  for (const node of nodes) {
    if (excluded.has(node.id)) continue
    const path = lineage(node)
    if (path.some(n => n.status === 'discarded')) continue
    const local = !!project && path.some(n => n.id === project.id)
    const location = path.slice(0,-1).map(n => n.title).join(' / ')
    const ids = [node.id, ...(node.original_id ? [node.original_id] : []), ...(oldIDs.get(node.id) || [])].map(id => id.toLowerCase())
    const search = [node.title, location, ...ids].join(' ').toLowerCase()
    rows.push({node,local,location,ids,search})
  }
  const initial: LinkScope = requires && source.level === 'area' ? 'all'
    : project && !(requires && source.level === 'project') ? 'project' : 'area'
  return {initial,project,area:source.area,rows}
}

export function searchTargets(index: ReturnType<typeof linkTargets>, scope: LinkScope, text: string) {
  const query = text.trim().toLowerCase()
  const words = query.split(/\s+/)
  const found = index.rows.filter(row =>
    (scope === 'all' || (scope === 'area' ? row.node.area === index.area : row.local)) &&
    words.every(word => row.search.includes(word)))
  return found.sort((a,b) => Number(b.ids.includes(query)) - Number(a.ids.includes(query)) ||
    Number(a.node.column === 'done') - Number(b.node.column === 'done') ||
    Number(b.node.title.toLowerCase().startsWith(query)) - Number(a.node.title.toLowerCase().startsWith(query)) ||
    Number(b.local) - Number(a.local) || Number(a.node.level !== 'task') - Number(b.node.level !== 'task') ||
    a.node.title.localeCompare(b.node.title,undefined,{numeric:true}) || a.node.id.localeCompare(b.node.id))
}
