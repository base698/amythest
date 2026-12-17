import { useEffect, useRef, useState } from 'react'
import {
  canJump, change, matchesPreview, online, refKey, refLabel, rows, sameSelection, selected, spaceKey, spaceLabel,
  type Change, type Edit, type Entry, type Group, type Intent, type Jump, type PickerView, type Preview,
  type Ref, type Route, type Selection, type Space,
} from './strandPicker.ts'
import './StrandPicker.css'

export type StrandPickerProps = {
  view: PickerView
  // Publish the committed view before resolving. Reject on conflict.
  onChange: (change: Change) => Promise<void>
  onPreview: (intent: Intent, signal: AbortSignal) => Promise<Preview>
  allowOverride?: boolean
  onDirty?: (dirty: boolean) => void
  restore?: boolean
  openBead?: Ref
  previewEnabled?: boolean
  // Optional handoff to the host's confirmation step. Never start a session here.
  onUseRoute?: (intent: Intent, expected: Route) => Promise<void>
  jump?: Jump
}

export function StrandPicker(props: StrandPickerProps) {
  return <Picker key={spaceKey(props.view.space)} {...props} />
}

function Picker(props: StrandPickerProps) {
  const { view, onChange, jump, onDirty, openBead } = props
  const [group, setGroup] = useState<Group>(() => view.graphs.some(e => e.recent) ? 'Recent' : 'All graphs')
  const [query, setQuery] = useState('')
  const [edit, setEdit] = useState<Edit>()
  const [confirm, setConfirm] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const running = useRef(false)
  const current = selected(view)
  const active = view.graphs.find(e => view.current && refKey(view.current.graph) === refKey(e.graph))
  const conflict = edit && !sameSelection(current, edit.from)
  const connected = online(view, view.space)
  const list = rows(view, group, query)
  const locked = busy || !!conflict
  useEffect(() => {
    onDirty?.(!!edit)
    return () => onDirty?.(false)
  }, [edit, onDirty])

  async function perform(action: () => Promise<void>, failure: string) {
    if (locked || running.current) return
    running.current = true
    setBusy(true)
    setError('')
    try { await action() }
    catch { setError(failure) }
    finally {
      running.current = false
      setBusy(false)
    }
  }
  function apply(op: Change['op'], graph: Ref, bead?: Ref) {
    return perform(async () => {
      await onChange(change(view, edit, op, graph, bead))
      setEdit(undefined)
      setConfirm('')
      if (op === 'unpair') setGroup('All graphs')
    }, 'Could not save this change. Check the workspace and refresh before retrying.')
  }
  function unpair(e: Entry) {
    const key = JSON.stringify([view.revision, refKey(e.graph)])
    return confirm === key ? <div className="sp-confirm">
      <span>Remove this pairing and its routing preferences? Drafts, sessions, panes and history stay in place.</span>
      <button type="button" disabled={locked} onClick={() => setConfirm('')}>Cancel</button>
      <button type="button" disabled={locked} className="sp-remove" onClick={() => apply('unpair', e.graph)}>Confirm unpair</button>
    </div> : <button type="button" disabled={locked} aria-label={'Unpair ' + refLabel(e.graph)}
      onClick={() => setConfirm(key)}>Unpair</button>
  }

  return <section className="strand-picker" aria-label="Workspace Strands" aria-busy={busy}>
    <div className="sp-heading">
      <strong>Strands</strong><span>{spaceLabel(view.space)}{!connected && ' · Offline'}</span>
      {jump && (canJump(view, jump) && current
        ? <button type="button" disabled={locked} className="sp-action"
            onClick={() => perform(() => jump.focus(current), 'The linked pane changed. Check session in Herdr.')}>
            Jump to {spaceKey(jump.destination) === spaceKey(view.space) ? 'session' : jump.destination.id}
          </button>
        : <span>Check session in Herdr</span>)}
    </div>
    {error && <p role="alert">{error}</p>}
    {conflict && <div role="alert">
      The selection changed. Copy your unsaved draft for {refLabel(edit.from.bead)} before continuing.
      <textarea readOnly aria-label="Unsaved draft" value={edit.text} />
      <button type="button" onClick={() => setEdit(undefined)}>Discard local edit</button>
    </div>}
    <div className="sp-body">
      <div className="sp-index">
        <div className="sp-groups" role="group" aria-label="Graph list">
          {(['Recent', 'Pinned', 'All graphs'] as const).map(g => <button key={g} type="button" aria-pressed={g === group}
            onClick={() => { setGroup(g); setConfirm('') }}>{g}</button>)}
        </div>
        <input type="search" aria-label="Find a graph" placeholder="Title, project or bead ID" value={query}
          onKeyDown={e => { if (e.key === 'Enter') e.preventDefault() }}
          onChange={e => { setQuery(e.target.value); setConfirm('') }} />
        <ul aria-label={group}>
          {list.map(e => {
            const picked = e === active
            return <li key={refKey(e.graph)} data-selected={picked}>
              <button type="button" className="sp-graph" aria-pressed={picked}
                disabled={locked || !connected || !e.available || (picked && !e.stale)}
                onClick={() => apply('select', e.graph, e.stale ? e.graph : undefined)}>
                <strong>{e.title || e.graph.bead}</strong>
                <code>{refLabel(e.graph)}</code>
                <small>{!e.available ? 'Unavailable' : e.stale ? (e.paired ? 'Select graph root' : 'Pair at graph root') : !e.paired ? 'Pair and select' :
                  [picked && 'Selected', e.pinned && 'Pinned', e.launch && 'Launch here'].filter(Boolean).join(' · ') || 'Paired'}</small>
              </button>
              {e.paired && unpair(e)}
            </li>
          })}
        </ul>
        {!list.length && <p role="status">{query ? 'No matching graphs.' : group === 'Pinned'
          ? 'Pin a graph to set the workspace default.' : group === 'Recent' ? 'Choose a Strand in All graphs.' : 'No graphs available.'}</p>}
      </div>
      <div className="sp-editor">
        {!current || !active ? <p role="status">{view.current
          ? 'The saved bead is unavailable. Reconnect or select a graph root to continue.'
          : 'Select a Strand to return to its last bead and draft.'}</p> : <>
          <strong>{active.title || current.graph.bead}</strong>
          <code>{refLabel(current.graph)}</code>
          {props.restore && <div className="sp-restore">
            <button type="button" disabled={locked || !connected} className="sp-action"
              onClick={() => apply('select', current.graph, current.bead)}>Return to saved bead</button>
            {openBead && <button type="button" disabled={locked || !connected}
              onClick={() => apply('select', current.graph, openBead)}>Use open bead {openBead.bead}</button>}
          </div>}
          <label>Selected bead
            <select value={refKey(current.bead)} disabled={locked || !connected}
              onChange={e => {
                const target = view.current!.beads.find(b => refKey(b.ref) === e.target.value)
                if (target) void apply('select', current.graph, target.ref)
              }}>
              {view.current!.beads.map(b => <option key={refKey(b.ref)} value={refKey(b.ref)}>{b.title} · {b.ref.bead}</option>)}
            </select>
          </label>
          <label>Private draft
            <textarea rows={3} disabled={locked} value={conflict ? view.current!.draft : edit?.text ?? view.current!.draft}
              onChange={e => setEdit(e.target.value === view.current!.draft ? undefined : { from: current, text: e.target.value })} />
          </label>
          <div className="sp-save">
            <small>{edit ? 'Switching also saves this draft.' : 'Saved privately with this workspace.'}</small>
            <button type="button" disabled={locked || !edit} onClick={() => apply('save', current.graph)}>Save draft</button>
          </div>
          <details>
            <summary>Routing preferences</summary>
            <button type="button" disabled={locked || !connected} aria-pressed={active.pinned}
              onClick={() => apply(active.pinned ? 'unpin' : 'pin', current.graph)}>
              {active.pinned ? 'Unpin workspace default' : 'Pin as workspace default'}
            </button>
            <button type="button" disabled={locked || !connected} aria-pressed={active.launch}
              onClick={() => apply(active.launch ? 'unprefer' : 'prefer', current.graph)}>
              {active.launch ? 'Clear launch preference' : 'Prefer this workspace for launches'}
            </button>
          </details>
          {props.previewEnabled !== false && <RouteReview key={JSON.stringify([view.revision, refKey(current.graph), refKey(current.bead), props.allowOverride])}
            {...props} current={current} locked={locked} perform={perform} />}
        </>}
      </div>
    </div>
  </section>
}

const placements = {
  here: 'Opened here', preferred: 'Launch preference', paired: 'Only paired workspace', once: 'This launch only',
}

type RouteReviewProps = Pick<StrandPickerProps, 'onPreview' | 'allowOverride' | 'onUseRoute'> & {
  view: Pick<PickerView, 'spaces'>; current: Selection; locked: boolean
  perform: (action: () => Promise<void>, failure: string) => Promise<void>
}

// Reading a route is display-only. Callers key this by the full selection.
export function RouteReview({ view, current, onPreview, allowOverride, onUseRoute, locked, perform }: RouteReviewProps) {
  const [once, setOnce] = useState<Space>()
  const [preview, setPreview] = useState<Preview>()
  const [failed, setFailed] = useState(false)
  const [attempt, retry] = useState(0)
  // The parent keys this component by the complete selection. A change of
  // selection discards the temporary override and aborts the preceding read.
  useEffect(() => {
    const abort = new AbortController()
    const intent: Intent = once ? { ...current, override: once } : current
    setPreview(undefined)
    setFailed(false)
    async function load() {
      try {
        const next = await onPreview(intent, abort.signal)
        if (!matchesPreview(intent, next)) throw new Error()
        if (!abort.signal.aborted) setPreview(next)
      } catch {
        if (!abort.signal.aborted) setFailed(true)
      }
    }
    void load()
    return () => abort.abort()
  }, [onPreview, once, attempt])
  function choose(space?: Space) {
    setPreview(undefined)
    setOnce(space)
    retry(n => n + 1)
  }
  const ready = preview && !preview.problem && online(view, preview.route.space)
  return <section className="sp-route" aria-label="Launch preview">
    <strong>{onUseRoute ? 'New launch' : 'Launch preview'}</strong>
    <div role="status">
      {!preview ? failed ? <>Could not verify routing. <button type="button" onClick={() => choose(once)}>Retry</button></> : 'Checking route…' :
        <>
          <span>Named bead <code>{refLabel(preview.route.bead)}</code></span>
          <span>Strand <code>{refLabel(preview.route.strand)}</code></span>
          {preview.problem === 'choose'
            ? <span>Choose a workspace. {preview.choices?.map(s => spaceLabel(s) + (online(view, s) ? '' : ' (offline)')).join(', ')}</span>
            : <span><b>{spaceLabel(preview.route.space)}</b> · {placements[preview.placement!]}
                {!ready && (preview.problem === 'missing' ? ' · Missing' : ' · Offline')}</span>}
        </>}
    </div>
    {allowOverride && <label>Override for this launch only
      <select disabled={locked} value={once ? spaceKey(once) : ''}
        onChange={e => choose(view.spaces.find(d => d.online && spaceKey(d.space) === e.target.value)?.space)}>
        <option value="">Use routing preferences</option>
        {once && !view.spaces.some(d => spaceKey(d.space) === spaceKey(once)) &&
          <option disabled value={spaceKey(once)}>{spaceLabel(once)} (unavailable)</option>}
        {view.spaces.map(d => <option key={spaceKey(d.space)} value={spaceKey(d.space)} disabled={!d.online}>
          {spaceLabel(d.space)}{!d.online && ' (offline)'}</option>)}
      </select>
    </label>}
    {onUseRoute && <button type="button" className="sp-action" disabled={locked || !ready}
      onClick={() => {
        if (!ready || !preview) return
        const intent = once ? { ...current, override: once } : current
        choose()
        void perform(() => onUseRoute(intent, preview.route), 'Route unavailable. Check the destination again.')
      }}>Review launch</button>}
  </section>
}
