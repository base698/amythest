import type { Snapshot } from './Work'

const rank = { working: 0, blocked: 1, idle: 2, done: 3 }
const key = (s: { collector: string; session_id: string }) => JSON.stringify([s.collector, s.session_id])
const kind = (agent?: string) => agent?.trim().toLowerCase() || 'unknown'

export function inventory(data: Snapshot, query: string) {
  const terms = query.toLowerCase().trim().split(/\s+/).filter(Boolean)
  const matches = (...values: (string | undefined)[]) => {
    const text = values.join(' ').toLowerCase()
    return terms.every(term => text.includes(term))
  }
  const machines = new Map(data.machines.map(m => [m.collector, m]))
  const sessions = new Map(data.sessions.map(s => [key(s), s]))
  const active = new Map(data.runs.filter(r => !r.finished_at && !r.historical).map(r => [key(r), r.id]))
  const history = data.sessions.flatMap(s => {
    const machine = machines.get(s.collector)?.name || s.collector
    const agent = kind(s.agent)
    return matches(machine, s.collector, agent, s.title, s.provider_ref, s.session_id, s.project, s.status)
      ? [{ ...s, agent, machine }] : []
  })
  const slots = data.slots.flatMap(s => {
    if (s.status === 'gone') return []
    const agent = kind(sessions.get(key(s))?.agent)
    const run = s.active_run_id || active.get(key(s))
    return matches(machines.get(s.collector)?.name, s.collector, agent, s.tab, s.pane, s.project, s.status,
      s.binding?.card_id, s.session_id, run) ? [{ ...s, agent, run }] : []
  }).sort((a, b) => {
    const order = (s: typeof a) => s.run ? -1 : rank[s.status as keyof typeof rank] ?? 4
    return order(a) - order(b) || (b.last_output_at || '').localeCompare(a.last_output_at || '') || a.pane.localeCompare(b.pane)
  })
  // A stream can report a slot before the first machine heartbeat.
  for (const s of data.slots) {
    if (s.status !== 'gone' && !machines.has(s.collector)) {
      machines.set(s.collector, { collector: s.collector, name: s.collector, online: false, syncing: false })
    }
  }
  return { slots, history, machines: [...machines.values()] }
}

export type AgentSlot = ReturnType<typeof inventory>['slots'][number]
