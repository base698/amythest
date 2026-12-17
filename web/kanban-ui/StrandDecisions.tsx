import { Fragment, useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { StrandArtifact, useStrandArtifacts } from './StrandArtifacts'
import { ceremonyFor, type Ceremony } from './StrandDecisionsCeremony.ts'
import {
  actions, beginDecision, DecisionError, decisionRequest, MAX_NOTE, noteProblem, readReviews, recordDecision,
  type Action, type BeadReviews, type DecisionRequest, type DecisionResult, type Effect, type Past, type Review, type Wait,
} from './StrandDecisionsData.ts'
import type { Bead } from './strandViews.ts'
import './StrandDecisions.css'

type Props = {
  project: string; projectId: string; bead: string
  // The store revision of the graph on screen. A decision has to match it.
  revision?: string
  csrf?: string; drafted: boolean; refresh: number
  nodes: Map<string, Bead>; onSelect: (id: string) => void
}

const requests: Record<string, { title: string; reason: string }> = {
  start: { title: 'Start this bead', reason: 'Work can’t start until a person approves it.' },
  spawn: { title: 'Start an agent on this bead', reason: 'No agent can be started here until a person approves it.' },
  handoff: { title: 'Use a handed-over result', reason: 'This bead can’t use the result until a person approves it.' },
  complete: { title: 'Complete this bead', reason: 'It can’t be closed until a person approves the result.' },
}
const states: Record<string, string> = {
  needs_you: 'Ready for a decision', early: 'Nothing to review yet', rejected: 'Rejected',
  changes_requested: 'Changes requested', void: 'Approval no longer counts',
}
const verbs: Record<Action, string> = {
  approve: 'Approve', reject: 'Reject', request_changes: 'Request changes', take_over: 'Take over',
}
const decided: Record<string, string> = {
  approve: 'Approved', reject: 'Rejected', request_changes: 'Changes requested', take_over: 'Taken over',
}
const reasons: Record<string, string> = {
  no_confirmation: 'This server can’t confirm that a person is deciding.',
  contributor: 'You worked on this, so someone else has to review it.',
  too_early: 'There is nothing to review yet.',
  decided: 'This version already has a decision.',
  no_grant: 'This needs Edit access, and Run for work that hasn’t started.',
  held: 'A review or prerequisite still holds this bead.',
  claimed: 'Someone else is working on it.',
  only_reviewer: 'Nobody else could review it afterwards.',
  already_yours: 'It’s already assigned to you.',
}
const effect: Record<Action, string> = {
  approve: 'Passes this gate for this version. It can’t be withdrawn.',
  reject: 'Keeps this gate closed for this version. It can’t be withdrawn.',
  request_changes: 'Keeps this gate closed for this version and records what you want changed. It can’t be withdrawn.',
  take_over: 'Assigns the bead to you. Every review stays open.',
}

const short = (version: string) => version.replace(/^sha256:/, '').slice(0, 12)
const person = (id: string) => id.replace(/^user:/, '') || 'someone unknown'
// A new version of the same gate keeps the note that was being written.
const gate = (item: Review) => JSON.stringify([item.request, item.source, item.required_by])
const message = (error: unknown) => error instanceof Error ? error.message : 'Something went wrong.'
const count = (n: number, noun: string) => n + ' ' + noun + (n === 1 ? '' : 's')

type State = { reviews?: BeadReviews; absent?: boolean; problem?: string; denied?: boolean }

function useReviews(project: string, projectId: string, bead: string, refresh: number) {
  const [state, setState] = useState<State>({})
  const [busy, setBusy] = useState(false)
  const [slow, setSlow] = useState(false)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    // An unconfigured project answers at once. Only mention a real wait.
    const timer = setTimeout(() => setSlow(true), 400)
    setBusy(true)
    void readReviews(project, projectId, bead, controller.signal).then(next => {
      if (controller.signal.aborted) return
      clearTimeout(timer)
      setSlow(false)
      setBusy(false)
      setState(old => 'keep' in next && next.keep ? { ...next, reviews: old.reviews } : next)
    })
    return () => { controller.abort(); clearTimeout(timer) }
  }, [project, projectId, bead, refresh, attempt])
  return { ...state, busy, slow, reload: () => setAttempt(n => n + 1) }
}

type Prepared = { request: DecisionRequest; ceremony: Ceremony }
type Draft = { review: string; action: Action; stage: 'edit' | 'checking' | 'ready' | 'confirming'; problem?: string; prepared?: Prepared }
type Sent = { request: DecisionRequest; confirmation: string; problem?: string }
type Outcome = { result: DecisionResult } | { refused: string }

// Reading never decides. A decision takes a chosen action, a server check of
// that exact request, a person's confirmation and one verified readback.
export function StrandDecisions({ project, projectId, bead, revision, csrf, drafted, refresh, nodes, onSelect }: Props) {
  const { reviews, absent, problem, denied, busy, slow, reload } = useReviews(project, projectId, bead, refresh)
  const [draft, setDraft] = useState<Draft>()
  const [sent, setSent] = useState<Sent>()
  const [outcome, setOutcome] = useState<Outcome>()
  const [notes, setNotes] = useState<Record<string, string>>({})
  const run = useRef<AbortController>(undefined)
  const area = useRef<HTMLElement>(null)
  const back = useRef('')
  const heading = useId()

  // A prepared confirmation belongs to one read of the project. Drop it when
  // the project, the session or a draft changes, or on leaving the bead.
  const basis = JSON.stringify([reviews?.revision, revision, csrf, drafted, problem])
  useEffect(() => () => {
    run.current?.abort()
    setDraft(d => d && d.stage !== 'edit'
      ? { review: d.review, action: d.action, stage: 'edit', problem: 'This view changed. Look at the review again before deciding.' } : d)
  }, [basis])

  useEffect(() => {
    if (draft || !back.current) return
    const target = [...area.current?.querySelectorAll<HTMLElement>('[data-decide]') || []].find(b => b.dataset.decide === back.current)
    back.current = ''
    target?.focus()
  }, [draft])

  if (absent) return null
  if (!reviews) {
    if (problem) return <section className="strand-decisions" aria-label="Reviews" aria-busy={busy}>
      {denied ? <p>{problem}</p> : <p role="alert">{problem} <button type="button" className="quiet" onClick={reload}>Retry reviews</button></p>}
    </section>
    return <p className="strand-decisions-wait" role="status">{slow ? 'Loading reviews…' : ''}</p>
  }

  const { items, history } = reviews
  const ready = items.filter(it => it.state === 'needs_you').length
  // The server leaves every action out when nobody can be verified.
  const unverified = items.length > 0 && items.every(it => !it.actions.length && actions.every(a => it.unavailable?.[a] === 'no_confirmation'))
  const offered = items.some(it => it.actions.length)
  const lock = !offered ? '' : problem ? 'Decisions are paused until the reviews load again.'
    : !csrf ? 'Sign in again to decide.'
    : drafted ? 'Save or discard the drafts in this project before deciding. They change what you see here.'
    : revision !== reviews.revision ? 'The reviews and this graph are from different versions of the project. Refresh before deciding.' : ''
  const active = items.find(it => it.review === draft?.review && it.actions.includes(draft.action)) ? draft : undefined

  const name: Name = (id, title) => {
    const label = title || nodes.get(id)?.title || id
    return id !== bead && nodes.has(id) ? <button type="button" className="strand-decisions-link" onClick={() => onSelect(id)}>{label}</button> : <b>{label}</b>
  }

  function open(item: Review, action: Action) {
    setOutcome(undefined)
    setDraft({ review: item.review, action, stage: 'edit' })
  }
  function cancel() {
    run.current?.abort()
    back.current = draft ? draft.review + ' ' + draft.action : ''
    setDraft(undefined)
  }
  async function check(item: Review, action: Action, note: string) {
    if (!reviews || lock || !csrf || sent || !item.actions.includes(action) || noteProblem(action, note)) return
    const request = decisionRequest(projectId, reviews.revision, item, action, note)
    const base = { review: item.review, action }
    const controller = run.current = new AbortController()
    setDraft({ ...base, stage: 'checking' })
    try {
      const choice = ceremonyFor(await beginDecision(project, csrf, request, controller.signal))
      if (controller.signal.aborted) return
      setDraft('ceremony' in choice ? { ...base, stage: 'ready', prepared: { request, ceremony: choice.ceremony } }
        : { ...base, stage: 'edit', problem: choice.problem + ' Nothing was recorded.' })
    } catch (error) {
      if (!controller.signal.aborted) setDraft({ ...base, stage: 'edit', problem: message(error) + ' Nothing was recorded.' })
    }
  }
  async function confirm(prepared: Prepared) {
    if (lock || sent) return
    const { request, ceremony } = prepared
    const base = { review: request.review, action: request.action }
    const controller = run.current = new AbortController()
    setDraft({ ...base, stage: 'confirming', prepared })
    let confirmation: string
    try {
      confirmation = await ceremony.confirm(controller.signal)
    } catch (error) {
      if (!controller.signal.aborted) setDraft({ ...base, stage: 'edit', problem: message(error) + ' Nothing was recorded.' })
      return
    }
    if (controller.signal.aborted) return
    setDraft(undefined)
    await send(request, confirmation)
  }
  async function send(request: DecisionRequest, confirmation: string) {
    if (!csrf) return
    setOutcome(undefined)
    setSent({ request, confirmation })
    try {
      const result = await recordDecision(project, csrf, request, confirmation, bead)
      setSent(undefined)
      setOutcome({ result })
      setNotes({})
    } catch (error) {
      const unsettled = error instanceof DecisionError && error.unsettled
      setSent(unsettled ? { request, confirmation, problem: message(error) } : undefined)
      if (!unsettled) setOutcome({ refused: message(error) })
    }
    reload()
  }

  return <section className="strand-decisions" aria-labelledby={heading} aria-busy={busy} ref={area}>
    <h3 id={heading}>{ready ? <>Needs you <small>{ready}</small></> : 'Reviews'}</h3>
    {problem && <p role="alert">{problem} Showing the last read. <button type="button" className="quiet" onClick={reload}>Retry reviews</button></p>}
    {unverified && <p className="strand-decisions-note"><b>Read-only.</b> This server has no way to confirm that a person is deciding,
      so nobody can approve, reject, request changes or take over here.</p>}
    {lock && !problem && <p className="strand-decisions-note" role="status">{lock}</p>}
    {draft && !active && <p className="strand-decisions-note" role="status">The review you were deciding has changed. Look at it again.</p>}
    {sent && (sent.problem ? <Unsettled sent={sent} problem={sent.problem} onResend={() => void send(sent.request, sent.confirmation)} onDismiss={() => setSent(undefined)} />
      : <p className="strand-decisions-note" role="status">Recording your decision…</p>)}
    {outcome && <OutcomeNote outcome={outcome} name={name} />}
    {!items.length && <p>No review is waiting on this bead.</p>}
    {items.map(item => <ReviewCard key={item.review} item={item} projectId={projectId} refresh={refresh} name={name}>
      {active?.review === item.review
        ? <DecisionForm item={item} draft={active} name={name} locked={!!lock} note={notes[gate(item)] || ''}
            onNote={note => setNotes({ ...notes, [gate(item)]: note })} onCancel={cancel}
            onCheck={note => void check(item, active.action, note)} onConfirm={prepared => void confirm(prepared)} />
        : !unverified && <Choices item={item} disabled={!!lock || !!sent || !!active} onChoose={action => open(item, action)} />}
    </ReviewCard>)}
    {!!history.length && <details className="strand-decisions-history">
      <summary>Decision history <small>{history.length}</small></summary>
      <ol>{[...history].reverse().map((entry, i) => <li key={i}><PastDecision entry={entry} name={name} /></li>)}</ol>
    </details>}
  </section>
}

type Name = (id: string, title?: string) => ReactNode
const names = (ids: string[], name: Name) => ids.map((id, i) => <Fragment key={id}>{i > 0 && ', '}{name(id)}</Fragment>)

function ReviewCard({ item, projectId, refresh, name, children }: {
  item: Review; projectId: string; refresh: number; name: Name; children: ReactNode
}) {
  const title = useId()
  const request = requests[item.request] || { title: 'Review: ' + item.request, reason: 'A person has to approve this step.' }
  const settled = !['needs_you', 'early'].includes(item.state)
  return <article className="strand-review" aria-labelledby={title}>
    <header>
      <h4 id={title}>{request.title}</h4>
      <span data-state={item.state}>{states[item.state] || 'Unknown state'}</span>
    </header>
    <p>{request.reason} {item.source && <>The result comes from {name(item.source)}. </>}
      {!item.required_by ? 'The rule is set on this ' + (item.source ? 'handoff.' : 'bead.') : item.required_by === item.bead ? 'The rule covers this bead and everything inside it.'
        : <>The rule is set on {name(item.required_by)} and covers everything inside it.</>}</p>
    {item.state === 'early' && !!item.waiting_on?.length && <p>Finish or publish first: {names(item.waiting_on, name)}.</p>}
    {item.state === 'void' && <p>The reviewer has since lost Review access or worked on this bead.</p>}
    {item.decision && <PastDecision entry={item.decision} name={name} />}
    {settled && <p>It needs a new version before it can be decided again.</p>}
    <h5>What changed</h5>
    <Changes item={item} name={name} />
    <h5>{settled ? 'If a new version is approved' : 'If this is approved'}</h5>
    <Impact item={item} name={name} />
    <EvidenceList item={item} projectId={projectId} refresh={refresh} name={name} />
    {children}
  </article>
}

function Changes({ item: { version, changes }, name }: { item: Review; name: Name }) {
  const { basis, since, beads = [], unexplained } = changes
  return <>
    <p>Version <code title={version}>{short(version)}</code>
      {since && <>, last decided at <code title={since.version}>{short(since.version)}</code> ({(decided[since.action] || 'Decided').toLowerCase()} by {person(since.by)})</>}.
      {basis === 'first' && ' This gate has never been decided, so there is nothing to compare with.'}
      {basis === 'unavailable' && ' That decision was made outside the inbox, so the differences aren’t known.'}
      {unexplained && ' The version moved with no visible difference, for example because work was reopened.'}</p>
    {since?.note && <blockquote>{since.note}</blockquote>}
    {!!beads.length && <ul>{beads.map(change => <li key={change.bead}>{name(change.bead, change.title)}: {change.what.join(', ')}
      {!!change.files?.length && <ul>{change.files.map(f => <li key={f.path}><bdi>{f.path}</bdi> {f.what}</li>)}</ul>}
    </li>)}</ul>}
  </>
}

function waitText({ kind, bead }: Wait, name: Name): ReactNode {
  const other = bead ? name(bead) : 'another bead'
  switch (kind) {
    case 'review': return 'another review'
    case 'handoff': return <>a handoff from {other}</>
    case 'prerequisite': return other
    case 'ancestor': return <>its parent {other}</>
    case 'status': return 'its status in Beads'
    case 'bd': return 'Beads to mark it ready'
    default: return 'another hold'
  }
}

function Impact({ item: { impact }, name }: { item: Review; name: Name }) {
  const waits = (e: Effect) => !!e.waiting?.length && <> Waiting on {e.waiting.map((w, i) => <Fragment key={i}>{i > 0 && ', '}{waitText(w, name)}</Fragment>)}.</>
  return <>
    {impact.releases.length ? <ul aria-label="Released">{impact.releases.map(e => <li key={e.bead}>Releases {name(e.bead, e.title)}.
      {e.ready ? ' Nothing else is known to hold it.' : waits(e) || ' It still isn’t ready to start.'}
      {e.may_stay_blocked && ' It stays blocked if someone also blocked it by hand.'}</li>)}</ul> : <p>No bead is released.</p>}
    {!!impact.held.length && <ul aria-label="Still held">{impact.held.map(e => <li key={e.bead}>{name(e.bead, e.title)} stays held.{waits(e)}</li>)}</ul>}
    {impact.starts && <p>Approving also starts an agent on {name(impact.starts)}.</p>}
    {!!impact.lapses_when_closed?.length && <p>The approval stops counting when any of these close: {names(impact.lapses_when_closed, name)}.</p>}
  </>
}

type EvidenceProps = { item: Review; projectId: string; refresh: number; name: Name }

function EvidenceList(props: EvidenceProps) {
  const { evidence, state } = props.item
  const files = evidence.reduce((n, e) => n + (e.files?.length || 0), 0)
  const [open, setOpen] = useState(state === 'needs_you' && files > 0)
  return <details className="strand-decisions-evidence" open={open} onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>Evidence <small>{count(evidence.length, 'bead')}, {count(files, 'file')}</small></summary>
    {open && <EvidenceFiles {...props} />}
  </details>
}

// Require a server match on the complete selection and the reader’s own
// catalog. Equal paths and sizes alone cannot identify reviewed bytes.
function EvidenceFiles({ item: { evidence }, projectId, refresh, name }: EvidenceProps) {
  const sources = evidence.filter(e => e.files?.length).map(e => ({ project: projectId, bead: e.bead, title: e.title || e.bead }))
  const catalog = useStrandArtifacts(sources, refresh)
  const missing = !catalog.settled ? 'checking…' : catalog.unchecked || catalog.failed.length ? 'not checked.' : 'not published to you.'
  return <>
    <ul>{evidence.map(e => <li key={e.bead}>
      {name(e.bead, e.title)} <small>{e.status.replaceAll('_', ' ')}</small>
      {e.files?.map(file => {
        const found = catalog.files.find(f => f.bead === e.bead && f.path === file.path)
        return e.publication && found?.size === file.size ? <StrandArtifact publication={e.publication} key={file.path} project={projectId} bead={e.bead} {...file} goal={found.goal} />
          : <p key={file.path}><bdi>{file.path}</bdi>: {found ? 'the published copy differs or cannot be verified for this review.' : missing}</p>
      })}
    </li>)}</ul>
    {!!sources.length && <p>Links open the published copy.</p>}
    {!!catalog.failed.length && <p role="alert">{catalog.failed[0].error} <button type="button" className="quiet" onClick={catalog.retry}>Retry evidence</button></p>}
    {catalog.settled && catalog.unchecked > 0 && <button type="button" className="quiet" onClick={catalog.more}>Check more files</button>}
  </>
}

function Choices({ item, disabled, onChoose }: { item: Review; disabled: boolean; onChoose: (action: Action) => void }) {
  const open = actions.filter(a => item.actions.includes(a))
  const closed = actions.filter(a => !item.actions.includes(a))
  return <>
    {!!open.length && <div className="strand-decisions-actions" role="group" aria-label="Decide">
      {open.map(a => <button key={a} type="button" className="quiet" data-decide={item.review + ' ' + a} disabled={disabled}
        onClick={() => onChoose(a)}>{verbs[a]}</button>)}
    </div>}
    {!!closed.length && <ul className="strand-decisions-closed" aria-label="Unavailable">
      {closed.map(a => <li key={a}><b>{verbs[a]}</b>: {reasons[item.unavailable?.[a] || ''] || 'Not available.'}</li>)}
    </ul>}
  </>
}

function DecisionForm({ item, draft, note, locked, name, onNote, onCheck, onConfirm, onCancel }: {
  item: Review; draft: Draft; note: string; locked: boolean; name: Name
  onNote: (note: string) => void; onCheck: (note: string) => void; onConfirm: (prepared: Prepared) => void; onCancel: () => void
}) {
  const { action, stage, problem, prepared } = draft
  const box = useRef<HTMLFormElement>(null)
  const id = useId()
  const invalid = noteProblem(action, note)
  const waiting = stage === 'checking' || stage === 'confirming'
  const lost = action === 'take_over' ? item.impact.cannot_review_after_take_over || [] : []
  useEffect(() => { if (!waiting) box.current?.focus() }, [stage, problem])
  return <form className="strand-decisions-form" aria-labelledby={id} aria-busy={waiting} tabIndex={-1} ref={box}
    onSubmit={event => { event.preventDefault(); if (stage === 'edit') onCheck(note) }}>
    <h5 id={id}>{verbs[action]}</h5>
    <p>{effect[action]}</p>
    {!!lost.length && <p>You could no longer review {names(lost, name)}.</p>}
    {prepared ? <dl>
      <dt>Bead</dt><dd>{item.title || item.bead} <code>{item.bead}</code></dd>
      <dt>Version</dt><dd><code>{item.version}</code></dd>
      {prepared.request.note && <><dt>Note</dt><dd>{prepared.request.note}</dd></>}
    </dl> : <label>{action === 'request_changes' ? 'What needs to change' : 'Note (optional)'}
      <textarea rows={3} value={note} required={action === 'request_changes'} disabled={waiting} aria-describedby={id + 'n'}
        onChange={event => onNote(event.target.value)} />
      <small id={id + 'n'}>{note && invalid ? invalid : 'Stays in the inbox. It isn’t written to the bead, and agents don’t see it.'}</small>
    </label>}
    {problem && <p role="alert">{problem}</p>}
    <div className="strand-decisions-actions">
      {prepared ? <button type="button" className="primary" disabled={waiting || locked} onClick={() => onConfirm(prepared)}>
        {verbs[action]} with {prepared.ceremony.label}</button>
        : <button type="submit" className="primary" disabled={waiting || locked || !!invalid}>Continue</button>}
      <button type="button" className="quiet" onClick={onCancel}>Cancel</button>
    </div>
    <p role="status">{stage === 'checking' ? 'Checking with the server. Nothing is recorded yet.'
      : stage === 'confirming' ? 'Waiting for your passkey…' : stage === 'ready' ? 'Nothing is recorded until you confirm.' : ''}</p>
  </form>
}

function Unsettled({ sent, problem, onResend, onDismiss }: { sent: Sent; problem: string; onResend: () => void; onDismiss: () => void }) {
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => box.current?.focus(), [])
  return <div className="strand-decisions-note" role="alert" tabIndex={-1} ref={box}>
    <p><b>{verbs[sent.request.action]}: outcome unknown.</b> {problem} It may have been recorded. Sending the same request again is safe and can’t decide twice.</p>
    <div className="strand-decisions-actions">
      <button type="button" className="quiet" onClick={onResend}>Send it again</button>
      <button type="button" className="quiet" onClick={onDismiss}>Dismiss</button>
    </div>
  </div>
}

function OutcomeNote({ outcome, name }: { outcome: Outcome; name: Name }) {
  const box = useRef<HTMLDivElement>(null)
  useEffect(() => box.current?.focus(), [])
  if ('refused' in outcome) return <div className="strand-decisions-note" role="alert" tabIndex={-1} ref={box}>{outcome.refused}</div>
  const { decision, replayed, released, started } = outcome.result
  const approved = decision.action === 'approve'
  return <div className="strand-decisions-note" role="status" tabIndex={-1} ref={box}>
    <b>{decided[decision.action]}.</b>{replayed && ' This was already recorded.'}
    {approved && !decision.current && ' It no longer counts for the current version.'}
    {approved && (released.length ? <> Released {names(released, name)}.</> : ' No bead was released.')}
    {decision.action === 'take_over' ? ' The bead is assigned to you. Every review stays open.' : !approved && ' The gate stays closed for this version.'}
    {started && <> {started.state === 'started' ? <>An agent was started on {name(started.bead)}.</>
      : <>Starting an agent on {name(started.bead)} may or may not have worked. Check before starting one yourself.</>}</>}
  </div>
}

function PastDecision({ entry, name }: { entry: Past; name: Name }) {
  const at = entry.at ? new Date(entry.at) : undefined
  return <div className="strand-decisions-past">
    <p><b>{decided[entry.action] || 'Decided'}</b> by {person(entry.by)}{' '}
      {at && !Number.isNaN(at.getTime()) ? <time dateTime={entry.at}>{at.toLocaleString()}</time> : 'at an unknown time'}</p>
    <p>{requests[entry.request]?.title || entry.request}{entry.source && <> from {name(entry.source)}</>} · Version <code title={entry.version}>{short(entry.version)}</code>
      {' · '}{entry.current ? 'Still applies' : 'No longer applies'}</p>
    {entry.note && <blockquote>{entry.note}</blockquote>}
  </div>
}
