import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { CardIcon } from './CardSignals'
import { ceremonyFor, type Ceremony } from './StrandDecisionsCeremony.ts'
import { StrandPasskeySetup } from './StrandPasskeySetup'
import {
  beginRoute, choiceProblem, gates, readHandoffs, routeChoice, RouteError, sameChoice, saveRoute,
  type Choice, type Gate, type Handoff, type Handoffs, type RouteRequest,
} from './StrandRoutesData.ts'
import type { Bead } from './strandViews.ts'
import './StrandRoutes.css'

type Props = {
  project: string; csrf?: string
  refresh: number // changes with every new read of the project
  initial?: string // the handoff named by a link
  hidden: boolean // a bead's details are on top; unsaved choices stay
  nodes: Map<string, Bead>
  onReview: (bead: string) => void; onSaved: () => void; onClose: () => void
}
type Edit = Choice & { base: Choice }
type Prepared = { request: RouteRequest; ceremony: Ceremony }
type Flow = { id: string; stage: 'checking' | 'ready' | 'confirming'; prepared?: Prepared }
type Note = { id: string; text: string; wanted?: Choice; saved?: boolean }

const labels: Record<Gate, string> = { approval: 'Approval', complete: 'Completion', milestone: 'Milestone' }
const message = (error: unknown) => error instanceof Error ? error.message : 'Something went wrong.'
const count = (n: number) => n + (n === 1 ? ' task' : ' tasks')
const brief = ({ gate, beads }: Choice) => labels[gate] + (gate === 'milestone' ? ' · ' + count(beads.length) : '')

function useHandoffs(project: string, refresh: number) {
  const [view, setView] = useState<Handoffs>()
  const [absent, setAbsent] = useState(false)
  const [problem, setProblem] = useState('')
  const [busy, setBusy] = useState(true)
  const [attempt, setAttempt] = useState(0)
  const generation = useRef(0)
  useEffect(() => {
    const controller = new AbortController()
    const started = ++generation.current
    setBusy(true)
    void readHandoffs(project, controller.signal).then(result => {
      // A read that began before a save must not replace its answer.
      if (controller.signal.aborted || started !== generation.current) return
      setBusy(false)
      setAbsent('absent' in result)
      setProblem('problem' in result ? result.problem : '')
      if ('view' in result) setView(result.view)
      else if (!('keep' in result && result.keep)) setView(undefined)
    })
    return () => controller.abort()
  }, [project, refresh, attempt])
  function accept(next: Handoffs) {
    generation.current++
    setBusy(false)
    setProblem('')
    setView(next)
  }
  return { view, absent, problem, busy, accept, reload: () => setAttempt(n => n + 1) }
}

export function StrandRoutes({ project, csrf, refresh, initial, hidden, nodes, onReview, onSaved, onClose }: Props) {
  const { view, absent, problem, busy, accept, reload } = useHandoffs(project, refresh)
  const [open, setOpen] = useState(initial)
  const [edits, setEdits] = useState<Record<string, Edit>>({})
  const [flow, setFlow] = useState<Flow>()
  const [saving, setSaving] = useState('')
  const [note, setNote] = useState<Note>()
  const run = useRef<AbortController>(undefined)
  const active = useRef(flow)
  active.current = flow
  const area = useRef<HTMLElement>(null)
  const pending = useRef(initial)
  const heading = useId()
  const routes = view?.routes || []
  const missing = initial && view && open === initial && !routes.some(r => r.id === initial)
  const shown = open === undefined && routes.length === 1 ? routes[0].id : open

  useEffect(() => {
    if (!initial) return
    pending.current = initial
    setOpen(initial)
  }, [initial])
  useEffect(() => {
    if (!view || !pending.current) return
    const toggle = [...area.current?.querySelectorAll<HTMLElement>('[data-route]') || []].find(b => b.dataset.route === pending.current)
    pending.current = undefined
    toggle?.scrollIntoView({ block: 'nearest' })
    toggle?.focus({ preventScroll: true })
  }, [view, initial])

  // A prepared confirmation belongs to one version of the project. Drop it
  // when the project or session changes, or when this panel is left.
  const basis = JSON.stringify([project, view?.revision, csrf, hidden, problem])
  useEffect(() => () => {
    run.current?.abort()
    if (!active.current) return
    setNote({ id: active.current.id, text: 'This view changed before you confirmed. Nothing was saved. Check your choice and save again.' })
    setFlow(undefined)
  }, [basis])

  const locked = !view?.canConfigure ? 'Read-only' : problem ? 'Saving is paused until the handoffs load again.'
    : !csrf ? 'Sign in again to save changes.' : !view.canConfirm ? 'Set up a passkey to save changes.' : ''

  function choose(route: Handoff, gate: Gate, picked: string[]) {
    const choice = routeChoice(route, gate, picked)
    setNote(undefined)
    setEdits(all => ({ ...all, [route.id]: { ...choice, base: all[route.id]?.base || { gate: route.gate, beads: route.beads } } }))
  }
  function reset(id: string) {
    setEdits(({ [id]: _, ...rest }) => rest)
    setNote(undefined)
  }
  function cancel() {
    run.current?.abort()
    setFlow(undefined)
  }
  async function check(route: Handoff, { gate, beads }: Choice) {
    if (!view || locked || !csrf || flow || saving || !route.editable || sameChoice(route, { gate, beads }) || choiceProblem(route, { gate, beads })) return
    const { id } = route
    const request: RouteRequest = { revision: view.revision, id, gate, beads }
    const controller = run.current = new AbortController()
    setNote(undefined)
    setFlow({ id, stage: 'checking' })
    try {
      const choice = ceremonyFor(await beginRoute(project, csrf, request, controller.signal))
      if (controller.signal.aborted) return
      if ('ceremony' in choice) return setFlow({ id, stage: 'ready', prepared: { request, ceremony: choice.ceremony } })
      setNote({ id, text: choice.problem + ' Nothing was saved.' })
    } catch (error) {
      if (controller.signal.aborted) return
      setNote({ id, text: message(error) + ' Nothing was saved.' })
    }
    setFlow(undefined)
  }
  // A separate click, because browsers only open a passkey prompt from one.
  async function confirm(prepared: Prepared) {
    if (locked || !csrf || saving) return
    const { request, ceremony } = prepared
    const { id, gate, beads } = request
    const controller = run.current = new AbortController()
    setFlow({ id, stage: 'confirming', prepared })
    let response: string
    try {
      response = await ceremony.confirm(controller.signal)
    } catch (error) {
      if (controller.signal.aborted) return
      setFlow(undefined)
      setNote({ id, text: message(error) + ' Nothing was saved.' })
      return
    }
    if (controller.signal.aborted) return
    setFlow(undefined)
    setSaving(id)
    try {
      accept(await saveRoute(project, csrf, request, response))
      setEdits(({ [id]: _, ...rest }) => rest)
      setNote({ id, text: 'Saved.', saved: true })
    } catch (error) {
      const unsettled = error instanceof RouteError && error.unsettled
      setNote({ id, text: message(error), ...(unsettled ? { wanted: { gate, beads } } : {}) })
      reload()
    }
    setSaving('')
    onSaved()
  }

  return <aside className="strand-inspector strand-routes" id="strand-handoffs" aria-labelledby={heading} aria-busy={busy} hidden={hidden} ref={area}>
    <header>
      <h2 id={heading}>Handoffs</h2>
      <button type="button" className="icon-button" aria-label="Close handoffs" onClick={onClose}><CardIcon name="close" /></button>
    </header>
    {absent ? <p>This project doesn’t support handoff settings.</p>
      : problem ? <p role="alert">{problem}{view && ' Showing the last read.'}{' '}
        <button type="button" className="quiet" onClick={reload}>Retry</button></p>
      : !view && <p role="status">Loading handoffs…</p>}
    {view && <>
      <p>Choose what has to happen before one bead can use another bead’s result.</p>
      {!view.canConfigure ? <p className="strand-routes-note"><b>Read-only.</b> You can see these settings but can’t change them.</p>
        : !view.canConfirm && <div className="strand-routes-note">
          <p><b>Set up a passkey first.</b> Each change needs one, so that a person confirms it.</p>
          <StrandPasskeySetup project={project} csrf={csrf || ''} onReady={reload} />
        </div>}
      {missing && <p className="strand-routes-note" role="status">The linked handoff isn’t in this project any more.</p>}
      {!routes.length && <p>No bead in this project hands a result to another.</p>}
      <ul>{routes.map(route => <li key={route.id}>
        <Route route={route} open={shown === route.id} onToggle={() => setOpen(shown === route.id ? '' : route.id)}
          edit={edits[route.id]} changed={!!edits[route.id] && !sameChoice(edits[route.id], route)}>
          <HandoffDetails route={route} edit={edits[route.id]} nodes={nodes} canConfigure={view.canConfigure} locked={locked}
            flow={flow?.id === route.id ? flow : undefined} saving={saving === route.id} occupied={!!flow || !!saving}
            note={note?.id === route.id ? note : undefined} fresh={!busy && !problem}
            onChoose={(gate, picked) => choose(route, gate, picked)} onReset={() => reset(route.id)} onCancel={cancel}
            onCheck={choice => void check(route, choice)} onConfirm={prepared => void confirm(prepared)} onReview={onReview} />
        </Route>
      </li>)}</ul>
    </>}
  </aside>
}

function Route({ route, edit, changed, open, onToggle, children }: {
  route: Handoff; edit?: Edit; changed: boolean; open: boolean; onToggle: () => void; children: ReactNode
}) {
  const body = useId()
  return <article className="strand-route">
    <h3><button type="button" data-route={route.id} aria-expanded={open} aria-controls={open ? body : undefined} onClick={onToggle}>
      <span><bdi>{route.sourceTitle || route.source}</bdi><i aria-hidden="true"> → </i><span className="visually-hidden"> to </span>
        <bdi>{route.receiverTitle || route.receiver}</bdi></span>
      <small>{brief(route)}{!route.editable && ' · Locked'}{changed && edit && <b> · Not saved</b>}</small>
    </button></h3>
    {open && <div id={body}>{children}</div>}
  </article>
}

function HandoffDetails({ route, edit, nodes, canConfigure, locked, flow, saving, occupied, note, fresh, onChoose, onReset, onCancel, onCheck, onConfirm, onReview }: {
  route: Handoff; edit?: Edit; nodes: Map<string, Bead>; canConfigure: boolean; locked: string
  flow?: Flow; saving: boolean; occupied: boolean; note?: Note; fresh: boolean
  onChoose: (gate: Gate, picked: string[]) => void; onReset: () => void; onCancel: () => void
  onCheck: (choice: Choice) => void; onConfirm: (prepared: Prepared) => void; onReview: (bead: string) => void
}) {
  const id = useId()
  const box = useRef<HTMLDivElement>(null)
  const said = useRef<HTMLParagraphElement>(null)
  const { source, receiver, tasks } = route
  const from = route.sourceTitle || source, to = route.receiverTitle || receiver
  const choice: Choice = edit || route
  const invalid = choiceProblem(route, choice)
  const changed = !sameChoice(choice, route)
  const ready = flow?.prepared
  const landed = note?.wanted && fresh && sameChoice(note.wanted, route)
  const lost = choice.beads.filter(bead => !tasks.some(t => t.id === bead)).map(bead => ({ id: bead, title: bead, done: false }))
  const name = (bead: string) => tasks.find(t => t.id === bead)?.title || bead
  // Remembered so that looking at another gate doesn't clear the tasks.
  const picked = useRef(choice.beads)
  if (choice.gate === 'milestone') picked.current = choice.beads
  useEffect(() => { if (flow?.stage === 'ready') box.current?.focus() }, [flow?.stage])
  useEffect(() => { if (note) said.current?.focus() }, [note])

  const meaning: Record<Gate, string> = {
    approval: `A person approves the result before ${to} can use it.`,
    complete: `${to} can use the result when every task in ${from} is closed.`,
    milestone: `${to} can use the result when the tasks you choose are closed.`,
  }
  const setting = ({ gate, beads }: Choice) => <>{labels[gate]}{gate === 'milestone' && <ul>{beads.map(b => <li key={b}>{name(b)}</li>)}</ul>}</>
  return <>
    <div className="strand-route-links">
      {nodes.has(receiver) ? <button type="button" className="quiet" onClick={() => onReview(receiver)}>Review {to} in Overview ›</button>
        : <p>{to} isn’t in this graph, so it can’t be opened here.</p>}
    </div>
    {!canConfigure || !route.editable ? <div className="strand-route-setting">
      <p><b>{labels[route.gate]}.</b> {meaning[route.gate].replace('the tasks you choose', 'these tasks')}</p>
      {route.gate === 'milestone' && <ul>{route.beads.map(b => <li key={b}>{name(b)}{tasks.find(t => t.id === b)?.done && <small> Done</small>}</li>)}</ul>}
      {!route.editable && <p>This handoff has started or closed, so its setting can’t change.</p>}
    </div> : ready ? <div className="strand-route-confirm" role="group" aria-labelledby={id + 'c'} tabIndex={-1} ref={box}>
      <h4 id={id + 'c'}>Confirm this change</h4>
      <dl><dt>Handoff</dt><dd>{from} → {to}</dd>
        <dt>Now</dt><dd>{setting(route)}</dd><dt>Change to</dt><dd>{setting(ready.request)}</dd></dl>
      <div className="strand-route-actions">
        <button type="button" className="primary" disabled={flow.stage !== 'ready' || !!locked} onClick={() => onConfirm(ready)}>Save with {ready.ceremony.label}</button>
        <button type="button" className="quiet" onClick={onCancel}>Cancel</button>
      </div>
      <p role="status">{flow.stage === 'confirming' ? 'Waiting for your passkey…' : 'Nothing is saved until you confirm.'}</p>
    </div> : <form aria-busy={saving || !!flow} onSubmit={event => { event.preventDefault(); onCheck({ gate: choice.gate, beads: choice.beads }) }}>
      <fieldset disabled={occupied}>
        <legend>When can {to} use this result?</legend>
        {gates.map(gate => <label key={gate} className="strand-route-choice">
          <input type="radio" name={id} value={gate} checked={choice.gate === gate} disabled={gate === 'milestone' && !tasks.length && route.gate !== gate}
            aria-labelledby={id + gate + 'n'} aria-describedby={id + gate} onChange={() => onChoose(gate, picked.current)} />
          <span><strong id={id + gate + 'n'}>{labels[gate]}</strong>
            <small id={id + gate}>{gate === 'milestone' && !tasks.length ? 'There are no tasks to choose from.' : meaning[gate]}</small></span>
        </label>)}
      </fieldset>
      {choice.gate === 'milestone' && <fieldset disabled={occupied} className="strand-route-tasks">
        <legend>Tasks that must be closed <small>{choice.beads.length} of {tasks.length} chosen</small></legend>
        {[...tasks, ...lost].map(task => <label key={task.id} className="strand-route-choice">
          <input type="checkbox" checked={choice.beads.includes(task.id)}
            onChange={event => onChoose('milestone', event.target.checked ? [...choice.beads, task.id] : choice.beads.filter(b => b !== task.id))} />
          <span>{task.title || task.id}{task.done ? <small>Done</small> : lost.includes(task) && <small>No longer available</small>}</span>
        </label>)}
      </fieldset>}
      {edit && !sameChoice(edit.base, route) && changed && <p role="status">Someone changed this handoff to {brief(route).toLowerCase()} since you started. Saving replaces that.</p>}
      <div className="strand-route-actions">
        <button type="submit" className="primary" disabled={occupied || !!locked || !changed || !!invalid}>Save</button>
        {changed && <button type="button" className="quiet" disabled={occupied} onClick={onReset}>Reset</button>}
      </div>
      <p role="status">{saving ? 'Saving…' : flow ? 'Checking with the server. Nothing is saved yet.' : locked || (changed ? invalid : '')}</p>
    </form>}
    {note && <p className="strand-routes-note" role={note.saved || landed ? 'status' : 'alert'} tabIndex={-1} ref={said}>
      {landed ? 'Saved. The server’s answer was lost, but the project now shows your choice.'
        : note.wanted ? note.text + (fresh ? ' The project doesn’t show your choice. Check it before saving again.' : ' Checking whether it was saved…') : note.text}</p>}
  </>
}
