import { boardFocusCandidate, boardLabel } from './boardOrganization.ts'
import type { FocusBoard, VaultTask } from './focusExperience.ts'
import type { Bead } from './strandViews.ts'

export type HomeLink = { title?: string; note?: string; url?: string; card?: string; project?: string; bead?: string; depth?: number }
export type HomeItem = {
  key: string; title: string; kind?: string; summary?: string; workspace?: string
  placement?: 'decision' | 'followup' | 'parked'
  links: HomeLink[]
}
export type Area = { name: string; board?: string; items: HomeItem[] }
export type Home = { revision: string; areas: Area[]; pins: string[] }
export type Row = HomeItem & { area: string; due?: string; task?: VaultTask; extra?: boolean; inactive?: boolean }
export type Group = { title: string; rows: Row[]; board?: string }
export type HomeData = {
  boards: FocusBoard[]; tasks: VaultTask[]
  graphs: Map<string, Bead[]>; notes: Map<string, string>
  warnings: string[]
}

export function isHome(location: Pick<Location, 'pathname' | 'search' | 'hash'>, notesBase: string) {
  const query = new URLSearchParams(location.search)
  return [notesBase, notesBase + 'strand', notesBase + 'strand/'].includes(location.pathname)
    && !query.has('project') && !query.has('view') && !location.hash.startsWith('#card-')
}

export function togglePin(home: Home, key: string): Home {
  return { ...home, pins: home.pins.includes(key) ? home.pins.filter(k => k !== key) : [...home.pins, key] }
}

export function webLink(raw: string) {
  try {
    const url = new URL(raw)
    if (!['https:', 'http:'].includes(url.protocol) || url.username || url.password) return
    return url
  } catch { return }
}

export function noteMatches(notes: Map<string, string>, query: string) {
  const phrase = query.toLowerCase().trim()
  const words = phrase.split(/\s+/)
  return [...notes].flatMap(([path, label]) => {
    const title = (label || path.split('/').at(-1) || '').toLowerCase()
    const folder = path.toLowerCase()
    if (!words.every(w => title.includes(w) || folder.includes(w))) return []
    const score = (folder.startsWith('archive/') ? 4 : 0)
      + (title === phrase ? 0 : title.startsWith(phrase) ? 1 : title.includes(phrase) ? 2 : 3)
    return [{ path, label, score }]
  }).sort((a,b) => a.score - b.score).slice(0, 30)
}

export function addLink(home: Home, name: string, board: string | undefined, link: { note: string } | { url: string }, title: string) {
  const area = home.areas.find(a => a.name === name)
  const existing = area?.items.find(i => i.links.some(l => 'note' in link ? l.note === link.note : l.url === link.url))
  if (existing) return { home, key: existing.key }
  const key = 'link:' + crypto.randomUUID()
  const item: HomeItem = { key, title, kind: 'note' in link ? 'Note' : 'Link', links: [link] }
  return {
    key, home: { ...home, areas: area
      ? home.areas.map(a => a === area ? { ...a, items: [...a.items, item] } : a)
      : [...home.areas, { name, board, items: [item] }] },
  }
}

// Home is an index. Card IDs survive transfers. Graph identities always
// include the project. Cross-references do not change task counts.
export function buildHome(home: Home, data: HomeData, today: string, through: string) {
  const cards = new Map(data.boards.flatMap(board => board.cards.map(card => [card.id, { board, card }] as const)))
  const groups = new Map<string, Group>()
  const all = new Map<string, Row>()
  const byCard = new Map<string, Row>()
  const mappedProjects = new Set<string>()
  const group = (title: string, board?: string) => {
    let section = groups.get(title)
    if (!section) {
      section = { title, rows: [], board }
      groups.set(title, section)
    }
    return section
  }
  const add = (g: Group, row: Row) => {
    g.rows.push(row)
    all.set(row.key, row)
    for (const ref of row.links) {
      if (ref.card && !byCard.has(ref.card)) byCard.set(ref.card, row)
      if (ref.project) mappedProjects.add(ref.project)
    }
  }
  for (const area of home.areas) {
    const g = group(area.name, area.board)
    for (const item of area.items) {
      const ids = item.links.flatMap(l => l.card ? [l.card] : [])
      const due = ids.flatMap(id => cards.get(id)?.card.dueDate || []).sort()[0]
      const inactive = !!ids.length && !ids.some(id => cards.has(id)) && !item.links.some(l => l.project) && item.placement !== 'parked'
        && !!area.board && data.boards.some(b => b.name === area.board)
      add(g, { ...item, area: area.name, due, inactive })
    }
  }
  const focus: Row[] = [], suggested: Row[] = [], review: Row[] = []
  for (const board of data.boards) {
    const area = home.areas.find(a => a.board === board.name)
    const g = group(area?.name || boardLabel(board), board.name)
    const candidate = boardFocusCandidate(board.cards, board.focusCardId)
    for (const c of board.cards) {
      if (c.status === 'done') continue
      let row = byCard.get(c.id)
      if (!row) {
        row = { key: 'card:' + c.id, area: g.title, title: c.title, summary: c.description, kind: 'Card',
          links: [{ card: c.id }], due: c.dueDate, extra: !!area?.items.length }
        add(g, row)
      }
      if (candidate.card === c) (candidate.explicit ? focus : suggested).push(row)
      if (c.status === 'verify') review.push(row)
    }
  }
  for (const [project, nodes] of data.graphs) {
    if (mappedProjects.has(project)) continue
    const roots = nodes.filter(n => !n.parent && !n.archived && n.column !== 'done')
    const g = group(project)
    if (!roots.length) add(g, { key: 'graph:' + project, area: project, title: project, kind: 'Strand', links: [{ project }] })
    for (const root of roots) add(g, {
      key: 'root:' + JSON.stringify([project, root.id]), area: project, title: root.title,
      kind: 'Strand', links: [{ project, bead: root.id }], summary: root.description,
    })
  }
  const available = [...all.values()].filter(r => !r.inactive && r.placement !== 'parked')
  const dates = available.filter(r => r.due && r.due <= through && r.placement !== 'decision')
  for (const task of data.tasks) {
    if (!task.due || task.due > through || task.status !== 'open') continue
    const plain = task.text.replace(/\[\[([^\]|]+)\|?([^\]]*)\]\]/g, (_, path, alias) => alias || path)
      .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1').replaceAll('**', '')
    dates.push({ key: 'task:' + JSON.stringify([task.slug, task.line]), area: data.notes.get(task.slug) || task.slug,
      title: plain, kind: 'Vault task', task, due: task.due, links: [{ note: task.slug }] })
  }
  const now: Group[] = []
  const used = new Set<string>()
  function collect(title: string, list: Row[], max = Infinity) {
    const rows: Row[] = []
    for (const r of list) {
      if (used.has(r.key) || r.inactive || (r.placement === 'parked' && !home.pins.includes(r.key))) continue
      used.add(r.key)
      rows.push(r)
      if (rows.length === max) break
    }
    if (rows.length) now.push({ title, rows })
  }
  collect('Needs a decision', available.filter(r => r.placement === 'decision'))
  collect('Pinned', home.pins.flatMap(key => all.get(key) || []))
  collect('Follow up', available.filter(r => r.placement === 'followup'))
  collect('Selected in Focus', focus)
  collect('Due soon', dates.filter(r => r.due! >= today).sort((a, b) => a.due!.localeCompare(b.due!)), 4)
  collect('Overdue', dates.filter(r => r.due! < today).sort((a, b) => b.due!.localeCompare(a.due!)), 3)
  if (!now.length) collect('Suggested next', suggested, 4)
  collect('Needs review', review, 3)
  return { now, browse: [...groups.values()], cards }
}

// Link the original card by ID. A campaign can share a task with another
// project without copying it, changing its status or moving it between boards.
export function attachTask(home: Home, board: string, key: string, card: string): Home {
  const area = home.areas.find(a => a.board === board && a.items.some(i => i.key === key))
  const item = area?.items.find(i => i.key === key)
  if (!area || !item || !card) throw new Error('This item has changed. Refresh and check the board.')
  if (item.links.some(l => l.card === card)) return home
  return { ...home, areas: home.areas.map(a => a !== area ? a :
    { ...a, items: a.items.map(i => i !== item ? i : { ...i, links: [...i.links, { card }] }) }) }
}
