import { NOTES_BASE } from './mount'
import './StrandHistory.css'

type BeadRef = { project_id: string; bead: string }
type Binding = { id: string; session_id: string; version: number; by: string; bead: BeadRef }
type Route = {
  session_id: string
  parent_run_id?: string
  bead: BeadRef
  strand: BeadRef
  space: { machine: string; id: string }
  rule: string
}
type Evidence = {
  kind: 'message' | 'attachment' | 'commit' | 'review' | 'milestone'
  id: string
  run_id?: string
  source: 'exact' | 'suggested' | 'filed'
  filed_by?: string
  filing_version?: number
  media_hash?: string
}
type Run = {
  run_id: string
  session_id: string
  binding_id: string
  outcome?: string
  started_at?: string
  finished_at?: string
  duration_ms?: number
  route?: Route
  route_conflict?: boolean
  evidence?: Evidence[]
}
type WorkSession = {
  session_id: string
  collector: string
  agent: string
  provider_ref?: string
  project?: string
  current_project?: string
  bindings: Binding[]
  runs: Run[]
}
type Session = {
  strand_id?: string
  provider: string
  title?: string
  current_controller?: boolean
  former_controller?: boolean
  members?: { bead: string; helper?: boolean; queued?: boolean }[]
  work?: WorkSession[]
}

// JSON returned by sessionview.Build. Only the host knows the card and how
// to restore its Work tab. IDs passed to the callback are opaque, never URLs.
export type StrandHistoryData = {
  bead: BeadRef
  controller_scope?: string
  sessions: Session[]
  filed?: Evidence[]
}
export type WorkTarget = { bead: BeadRef; session_id?: string; run_id?: string }
type OpenWork = (target: WorkTarget) => void

// Reject network-path references, traversal and encoded separators in the
// mount. Evidence IDs, titles and metadata never become link destinations.
const workAPI = /^\/(?:[a-z0-9_~-][a-z0-9_.~-]*\/)*$/i.test(NOTES_BASE) ? NOTES_BASE + 'api/work' : null

function duration(ms?: number): string {
  if (ms == null || !Number.isSafeInteger(ms) || ms < 0) return 'Duration unknown'
  if (ms < 1000) return ms + ' ms'
  const seconds = Math.floor(ms / 1000)
  const parts = [Math.floor(seconds / 3600) + 'h', Math.floor(seconds / 60) % 60 + 'm', seconds % 60 + 's']
  return parts.slice(seconds >= 3600 ? 0 : seconds >= 60 ? 1 : 2).join(' ')
}

function runSummary(runs: Run[]): string {
  const outcomes = new Map<string, number>()
  let timed = 0, total = 0
  for (const run of runs) {
    const outcome = run.outcome || 'without outcome'
    outcomes.set(outcome, (outcomes.get(outcome) ?? 0) + 1)
    const ms = run.duration_ms
    if (ms != null && Number.isSafeInteger(ms) && ms >= 0) {
      timed++
      total += ms
    }
  }
  const counts = Array.from(outcomes, ([outcome, count]) => outcome + ' × ' + count)
  const measured = timed === runs.length ? duration(total) + ' total run time'
    : timed ? duration(total) + ' recorded (' + timed + ' of ' + runs.length + ' timed)' : 'Duration unknown'
  return runs.length + ' runs · ' + counts.join(', ') + ' · ' + measured
}

function timestamp(value: string) {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return null
  return <time dateTime={value}>{date.toISOString().slice(0, 19).replace('T', ' ')} UTC</time>
}

const evidenceKinds = {
  message: 'Message', attachment: 'Attachment', commit: 'Commit',
  review: 'Work review through output version', milestone: 'Milestone',
}

function mediaURL(item: Evidence) {
  return workAPI && item.media_hash && /^[a-f0-9]{64}$/.test(item.media_hash)
    ? workAPI + '/media/' + item.media_hash : null
}

function evidenceSummary(items: Evidence[]) {
  if (!items.length) return 'No evidence'
  const labels = [items.length + (items.length === 1 ? ' item' : ' items')]
  if (items.some(i => i.kind === 'commit' && mediaURL(i))) labels.push('diff available')
  if (items.some(i => i.kind === 'review' && i.source === 'exact')) labels.push('Work review')
  if (items.some(i => i.source === 'suggested')) labels.push('includes suggestions')
  return labels.join(' · ')
}

function EvidenceList({ items }: { items: Evidence[] }) {
  return <ul className="strand-evidence">
    {items.map(item => {
      const media = mediaURL(item)
      return <li key={JSON.stringify([item.kind, item.id, item.run_id])}>
        {item.source === 'suggested' && <strong>Suggested</strong>}
        <span>{evidenceKinds[item.kind]} <code>{item.id}</code></span>
        {item.source === 'filed' && item.run_id && <span>Source run <code>{item.run_id}</code></span>}
        {item.filed_by && <span>Filed by {item.filed_by} (v{item.filing_version})</span>}
        {item.kind === 'commit' && (media
          ? <a href={media + '?view=diff'} aria-label={'View diff for ' + item.id}>View diff</a>
          : <span>Diff unavailable</span>)}
        {item.kind === 'attachment' && media && <a href={media} aria-label={'Open attachment ' + item.id}>Open attachment</a>}
      </li>
    })}
  </ul>
}

function BindingInfo({ binding }: { binding: Binding }) {
  return <span>Binding <code>{binding.id}</code> (v{binding.version}) by {binding.by} on <code>{binding.bead.bead}</code></span>
}

function RunDetails({ run, binding, bead, onOpenWork, workLinks }: {
  run: Run; binding?: Binding; bead: BeadRef; onOpenWork?: OpenWork; workLinks: boolean
}) {
  const { run_id, session_id, route, evidence = [] } = run
  const snapshot = workLinks && workAPI && run_id.trim() ? workAPI + '/snapshot?' + new URLSearchParams({ run_id }) : null
  const outcome = run.outcome || 'No outcome recorded'
  const interrupted = ['interrupted', 'cancelled', 'abandoned', 'failure'].includes(outcome)
  return <details className="strand-run">
    <summary>
      <span className="strand-run-line">
        <strong className={interrupted ? 'strand-interrupted' : undefined}>{outcome}</strong>
        <code>{run_id}</code>
        <span className="strand-duration">{duration(run.duration_ms)}</span>
      </span>
      <span className="strand-run-line">
        {run.started_at && timestamp(run.started_at)}
        <span>{evidenceSummary(evidence)}</span>
      </span>
    </summary>
    <div className="strand-run-body">
      {binding && <BindingInfo binding={binding} />}
      {route && <>
        <span>Original Strand <code>{route.strand.bead}</code> in {route.space.id} on {route.space.machine} (route by {route.rule})</span>
        {route.parent_run_id && <span>Delegated by run <code>{route.parent_run_id}</code></span>}
      </>}
      {run.route_conflict && <span>Route omitted because it conflicts with the recorded run.</span>}
      {run.finished_at && <span>Finished {timestamp(run.finished_at)}</span>}
      {evidence.length > 0 && <EvidenceList items={evidence} />}
      {(onOpenWork || snapshot) && <div className="strand-history-actions">
        {onOpenWork && <button type="button" onClick={() => onOpenWork({ bead, session_id, run_id })}
          aria-label={'Open in Work, run ' + run_id}>Open in Work</button>}
        {snapshot && <a href={snapshot} aria-label={'Work snapshot (JSON) for ' + run_id}>Work snapshot (JSON)</a>}
      </div>}
    </div>
  </details>
}

function WorkSessionDetails({ work, bead, onOpenWork, workLinks }: {
  work: WorkSession; bead: BeadRef; onOpenWork?: OpenWork; workLinks: boolean
}) {
  const bindings = new Map(work.bindings.map(b => [b.id, b]))
  const used = new Set(work.runs.map(r => r.binding_id))
  return <div className="strand-work">
    <h5>Work session <code>{work.session_id}</code> on {work.collector}</h5>
    <p>Original project {work.project || 'unlabelled'}
      {work.current_project !== work.project && <> · Now {work.current_project || 'unlabelled'}</>}
    </p>
    {work.runs.length > 1 && <p>{runSummary(work.runs)}</p>}
    {work.bindings.filter(b => !used.has(b.id)).map(b =>
      <p key={b.id}><BindingInfo binding={b} /> · No runs recorded</p>)}
    {work.runs.map(run => <RunDetails key={run.run_id} run={run} binding={bindings.get(run.binding_id)}
      bead={bead} onOpenWork={onOpenWork} workLinks={workLinks} />)}
  </div>
}

export function StrandHistory({ data, onOpenWork, workLinks = !!onOpenWork }: {
  data: StrandHistoryData; onOpenWork?: OpenWork; workLinks?: boolean
}) {
  const { bead, sessions, controller_scope, filed = [] } = data
  return <section className="strand-history" aria-label={'Session history for ' + bead.project_id + '/' + bead.bead}>
    <div className="strand-heading">
      <div>
        {onOpenWork && <h3>Session history</h3>}
        <code>{bead.project_id}/{bead.bead}</code>
      </div>
      {onOpenWork && <button type="button" onClick={() => onOpenWork({ bead })}>Back to Work</button>}
    </div>
    {controller_scope && controller_scope !== bead.bead && <p>Controllers belong to <code>{controller_scope}</code>. Runs are for <code>{bead.bead}</code> only.</p>}
    {!sessions.length && <p>No sessions are linked to this bead.</p>}
    {sessions.map(session => <div className="strand-session"
      key={JSON.stringify([session.strand_id, session.strand_id ? null : session.work?.[0].session_id])}>
      <h4>{session.provider || 'Unknown provider'} {session.title && <span>{session.title}</span>}
        {session.strand_id && <code>{session.strand_id}</code>}
      </h4>
      <div className="strand-roles">
        {session.current_controller && <strong>Current controller</strong>}
        {session.former_controller && <span>Former controller</span>}
        {session.members?.map(m => <span key={m.bead}>
          {m.queued ? 'Queued member' : m.helper ? 'Helper' : 'Member'} of <code>{m.bead}</code>
        </span>)}
        {!session.current_controller && !session.former_controller && !session.members?.length && <span>Recorded in Work</span>}
      </div>
      {!session.work?.length && <p>No Work session recorded on this bead.</p>}
      {session.work?.map(work => <WorkSessionDetails key={work.session_id} work={work} bead={bead} onOpenWork={onOpenWork} workLinks={workLinks} />)}
    </div>)}
    {filed.length > 0 && <div className="strand-session">
      <h4>Filed separately</h4>
      <EvidenceList items={filed} />
    </div>}
  </section>
}
