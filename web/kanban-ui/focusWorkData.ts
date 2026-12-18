import type { Snapshot } from './Work'
import { localDay, shiftDay } from './work-project.ts'
import { githubCommitURL } from './work-artifacts.ts'

export function workDay(stamp: string) {
  const start = localDay(stamp)
  if (!start) return
  return { after: start.toISOString(), before: localDay(shiftDay(stamp, 1))!.toISOString() }
}

export type Activity = {
  project: string; key: string; run: string; kind: string; title: string
  at: string; url?: string; bead?: string; suggested?: boolean
}

// Show a commit once even when several panes discovered it. A repository
// observation is evidence of a change, not a claim about which tab made it.
export function dailyWork(data: Pick<Snapshot, 'artifacts' | 'documents'>) {
  const entries = new Map<string, Activity>()
  for (const a of data.artifacts) {
    if (a.input) continue
    const key = 'artifact:' + a.id
    if (entries.has(key) && a.attribution !== 'branch') continue
    entries.set(key, {
      key, project: a.project || '', run: a.run_id, at: a.created_at || '',
      kind: a.kind, title: a.title || (a.kind === 'pr' ? a.ref : a.kind),
      suggested: a.attribution === 'suggested' && !a.card_id,
      url: a.kind === 'commit' ? githubCommitURL(a.identity_key || '', a.ref) || undefined : undefined,
    })
  }
  for (const d of data.documents) {
    if (d.kind !== 'herdr' && d.kind !== 'observation') continue
    const project = d.project || ''
    const id = d.kind === 'herdr' ? JSON.stringify([project, d.body || d.title]) : d.key
    if (!entries.has(id)) entries.set(id, {
      key: d.key, project, run: d.run_id, kind: d.kind, title: d.title || 'Observation',
      at: d.created_at, bead: d.kind === 'herdr' ? d.body : undefined,
    })
  }
  const groups = new Map<string, Activity[]>()
  for (const row of [...entries.values()].sort((a,b) => b.at.localeCompare(a.at))) {
    const rows = groups.get(row.project) || []
    rows.push(row)
    groups.set(row.project, rows)
  }
  return groups
}
