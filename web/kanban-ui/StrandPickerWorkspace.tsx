import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { StrandPicker } from './StrandPicker.tsx'
import { activeProject, PickerError, previewPicker, readPicker, type Catalog } from './strandPickerClient.ts'
import type { PairingHost } from './StrandPairing.tsx'
import { pairing } from './strandPairing.ts'
import { selected, spaceKey, spaceLabel, type Change, type Intent, type Space } from './strandPicker.ts'
import type { StrandRoute } from './strandViews.ts'

type Props = {
  csrf: string; projects: string[]; route: StrandRoute; go: (next: StrandRoute) => void
  // The current pairing without its draft, or nothing once access ends.
  onPairing?: (host?: PairingHost) => void
}

export function StrandPickerWorkspace({ csrf, projects, route, go, onPairing }: Props) {
  const [data, setData] = useState<Catalog>()
  const [open, setOpen] = useState(false)
  const [dirty, setDirty] = useState(false)
  const [busy, setBusy] = useState(false)
  const [switching, setSwitching] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)
  const root = useRef<HTMLDivElement>(null)
  const pending = useRef<AbortController | null>(null)
  const writing = useRef(false)
  const workspace = useRef<Space | undefined>(undefined)
  const latest = useRef(route)
  const view = data?.view
  const saved = view && selected(view)
  const alias = data && activeProject(data)
  const row = view?.graphs.find(e => e.graph.project_id === saved?.graph.project_id && e.graph.bead === saved.graph.bead)
  const restore = saved && (alias !== route.project || route.bead !== saved.bead.bead || route.scope !== saved.graph.bead)
  const openBead = alias === route.project && saved && route.bead !== saved.bead.bead
    ? view?.current?.beads.find(b => b.ref.bead === route.bead)?.ref : undefined
  useLayoutEffect(() => { latest.current = route })

  function hide() {
    pending.current?.abort()
    workspace.current = undefined
    setData(undefined)
    setOpen(false)
  }

  const refresh = useCallback(async (space?: Space, switchingSpace = false) => {
    if (writing.current || document.hidden) return
    setSwitching(switchingSpace)
    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    try {
      const next = await readPicker(csrf, controller.signal, projects, space)
      if (controller.signal.aborted) return
      workspace.current = next.view?.space
      setData(next)
    } catch {
      if (!controller.signal.aborted) hide()
    } finally {
      if (pending.current === controller) setSwitching(false)
    }
  }, [csrf, projects])

  useEffect(() => {
    const check = () => { void refresh(workspace.current) }
    check()
    const timer = window.setInterval(check, 30000)
    window.addEventListener('focus', check)
    window.addEventListener('pageshow', check)
    document.addEventListener('visibilitychange', check)
    return () => {
      pending.current?.abort()
      writing.current = false
      window.clearInterval(timer)
      window.removeEventListener('focus', check)
      window.removeEventListener('pageshow', check)
      document.removeEventListener('visibilitychange', check)
    }
  }, [refresh])

  useEffect(() => {
    if (!dirty) return
    const warn = (e: BeforeUnloadEvent) => { e.preventDefault(); e.returnValue = true }
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [dirty])

  useEffect(() => {
    if (!open) return
    const outside = (e: PointerEvent) => { if (!root.current?.contains(e.target as Node)) setOpen(false) }
    document.addEventListener('pointerdown', outside)
    return () => document.removeEventListener('pointerdown', outside)
  }, [open])

  // Only the committed response to an explicit select may navigate. Polls,
  // previews and responses that outlive another navigation never call go.
  async function commit(change: Change) {
    if (writing.current || !view || change.revision !== view.revision) throw new PickerError(409)
    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    writing.current = true
    setBusy(true)
    try {
      const next = await readPicker(csrf, controller.signal, projects, view.space, change)
      if (controller.signal.aborted) return
      setData(next)
      const current = next.view && selected(next.view)
      const project = activeProject(next)
      if (change.op === 'select' && current && project && latest.current === route) {
        go({ project, view: route.view, scope: current.graph.bead, bead: current.bead.bead })
      }
    } catch (e) {
      if (!controller.signal.aborted) {
        if (e instanceof PickerError && [401, 403, 404, 503].includes(e.status)) hide()
        else {
          writing.current = false
          void refresh(view.space)
        }
      }
      throw e
    } finally {
      writing.current = false
      setBusy(false)
    }
  }

  const preview = useCallback(async (intent: Intent, signal: AbortSignal) => {
    try { return await previewPicker(csrf, signal, intent) }
    catch (e) {
      if (!signal.aborted && !writing.current && e instanceof PickerError) {
        if ([401, 403, 404, 503].includes(e.status)) hide()
        else if (e.status === 409) void refresh(intent.space)
      }
      throw e
    }
  }, [csrf, refresh])

  // A card's preview rechecks access instead of closing the picker, so a
  // failed read there can't discard text being typed here.
  const cardPreview = useCallback(async (intent: Intent, signal: AbortSignal) => {
    try { return await previewPicker(csrf, signal, intent) }
    catch (e) {
      if (!signal.aborted && e instanceof PickerError) void refresh(intent.space)
      throw e
    }
  }, [csrf, refresh])
  const openPicker = useCallback(() => {
    setOpen(true)
    trigger.current?.focus()
  }, [])
  const shared = useMemo(() => data && pairing(data), [data])
  useEffect(() => {
    onPairing?.(shared && { pairing: shared, preview: cardPreview, openPicker })
  }, [onPairing, shared, cardPreview, openPicker])
  useEffect(() => () => onPairing?.(undefined), [onPairing])

  if (!data) return null
  return <div className="sp-workspace" ref={root} onKeyDown={event => {
    if (open && event.key === 'Escape') {
      event.stopPropagation()
      setOpen(false)
      trigger.current?.focus()
    }
  }}>
    <button type="button" ref={trigger} aria-expanded={open} className="quiet sp-trigger"
      onClick={() => setOpen(!open)}>
      Workspace{view && ' · ' + spaceLabel(view.space)}{row && ' / ' + (row.title || row.graph.bead)}{dirty && ' · Draft'}
    </button>
    <div className="sp-dock" hidden={!open}>
      <label>Herdr workspace
        <select disabled={dirty || busy || switching} value={view ? spaceKey(view.space) : ''} onChange={e => {
          const dest = data.spaces.find(d => spaceKey(d.space) === e.target.value)
          if (dest) void refresh(dest.space, true)
        }}>
          <option value="" disabled>Choose a workspace</option>
          {data.spaces.map(d => <option key={spaceKey(d.space)} value={spaceKey(d.space)}>
            {spaceLabel(d.space)}{!d.online && ' (offline)'}</option>)}
        </select>
      </label>
      {switching && <p role="status">Loading workspace…</p>}
      {!switching && view && <StrandPicker key={JSON.stringify(data.projects)} view={view} onChange={commit} onDirty={setDirty}
        restore={restore} openBead={openBead} allowOverride onPreview={preview} previewEnabled={open} />}
    </div>
  </div>
}
