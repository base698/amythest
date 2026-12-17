import { useCallback, useEffect, useRef, useState } from 'react'
import { NOTES_BASE } from './mount.ts'
import { RouteReview } from './StrandPicker.tsx'
import { refLabel, spaceLabel, type Intent, type Preview, type Ref } from './strandPicker.ts'
import { PickerError, previewPicker, readPicker } from './strandPickerClient.ts'
import { cardRef, pairing as summarize, relation, selectionKey, type Pairing } from './strandPairing.ts'
import { privateRead } from './strandArtifactSources.ts'
import { strandAPI, strandPath } from './strandViews.ts'
import './StrandPicker.css'

// What the one mounted picker shares with the card beside it.
export type PairingHost = {
  pairing: Pairing
  preview: (intent: Intent, signal: AbortSignal) => Promise<Preview>
  openPicker: () => void
}

const idle = async () => {}

// Read-only. Rendering makes no request; a route is read only after Preview
// route, and nothing here can pair, select, save or start anything.
export function StrandPairingCard({ pairing, bead, preview, openPicker, href }: {
  pairing: Pairing; bead?: Ref; preview: PairingHost['preview']; openPicker?: () => void; href?: string
}) {
  const [openFor, setOpenFor] = useState('')
  const { space, current } = pairing
  const at = current && bead && relation(pairing, bead)
  const route = at === 'selected' ? current!.selection : undefined
  const key = route ? selectionKey(route) : ''
  // A changed selection closes the preview and drops its one-time override.
  const open = !!key && openFor === key
  return <section className="sp-pairing" aria-label="Workspace pairing">
    <div className="sp-pairing-facts">
      <span><small>Workspace</small> {space ? <b>{spaceLabel(space)}{!pairing.online && ' · Offline'}</b> : 'None selected'}</span>
      {current && <>
        <span><small>Paired Strand</small> {current.title} <code>{refLabel(current.selection.graph)}</code></span>
        <span><small>Selected bead</small> {current.beadTitle} <code>{refLabel(current.selection.bead)}</code></span>
      </>}
      {route && <button type="button" className="quiet" aria-expanded={open} onClick={() => setOpenFor(open ? '' : key)}>
        {open ? 'Close preview' : 'Preview route'}</button>}
      {openPicker && <button type="button" className="quiet" onClick={openPicker}>Open picker</button>}
      {href && <a href={href} target="_blank" rel="noopener noreferrer">Open in Strand ↗</a>}
    </div>
    <p>{!space ? 'Choose a workspace in the Strand picker to see its pairing.'
      : pairing.stale ? 'The saved bead is unavailable. Select a graph root in the Strand picker.'
      : !current ? 'No Strand is selected in this workspace.'
      : !bead ? 'This card isn’t linked to a bead in an available project, so it has no route.'
      : at === 'selected' ? 'This bead is the workspace’s current selection.'
      : <>{at === 'inside' ? 'This bead is in the paired Strand but isn’t selected.' : 'This bead isn’t in the paired Strand.'}
          {' '}Select <code>{refLabel(bead)}</code> in the Strand picker to preview its route.</>}</p>
    {open && route && <div className="strand-picker"><div className="sp-editor">
      <RouteReview key={key} view={pairing} current={route} onPreview={preview} allowOverride locked={false} perform={idle} />
      <p>Preview only. This doesn’t start a session or save the override.</p>
    </div></div>}
  </section>
}

type Loaded = { card: string; csrf: string; pairing: Pairing; link?: { project: string; bead: string } }

async function get(url: string, signal: AbortSignal) {
  const response = await fetch(url, privateRead(signal))
  if (!response.ok) throw new PickerError(response.status)
  return response.json()
}

async function load(card: string, signal: AbortSignal): Promise<Loaded | undefined> {
  const aliases: unknown = await get(strandAPI, signal)
  if (!Array.isArray(aliases) || !aliases.length) return
  const { csrf } = await get(NOTES_BASE + 'api/auth/session', signal)
  const pairing = summarize(await readPicker(csrf, signal, aliases))
  // The server answers only for one unambiguous link to this exact card.
  const link = await get(strandAPI + '?' + new URLSearchParams({ card }), signal)
  return { card, csrf, pairing, link: typeof link?.bead === 'string' && aliases.includes(link.project) ? link : undefined }
}

// Work has no picker of its own. Without an authorized one this is empty and
// the rest of Work is unchanged.
export function WorkPairing({ card }: { card: string }) {
  const [loaded, setLoaded] = useState<Loaded>()
  const pending = useRef<AbortController | null>(null)
  const refresh = useCallback(async () => {
    if (document.hidden) return
    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    const next = await load(card, controller.signal).catch(() => undefined)
    if (!controller.signal.aborted) setLoaded(next)
  }, [card])
  const available = !!loaded
  useEffect(() => {
    const check = () => { void refresh() }
    check()
    window.addEventListener('focus', check)
    window.addEventListener('pageshow', check)
    document.addEventListener('visibilitychange', check)
    return () => {
      pending.current?.abort()
      window.removeEventListener('focus', check)
      window.removeEventListener('pageshow', check)
      document.removeEventListener('visibilitychange', check)
    }
  }, [refresh])
  // Recheck access while private state is shown, as the picker does.
  useEffect(() => {
    if (!available) return
    const timer = window.setInterval(() => { void refresh() }, 30000)
    return () => window.clearInterval(timer)
  }, [available, refresh])
  const csrf = loaded?.csrf || ''
  const preview = useCallback(async (intent: Intent, signal: AbortSignal) => {
    try { return await previewPicker(csrf, signal, intent) }
    catch (e) {
      if (!signal.aborted && e instanceof PickerError) void refresh()
      throw e
    }
  }, [csrf, refresh])
  if (!loaded || loaded.card !== card) return null
  const { pairing, link } = loaded
  const bead = link && cardRef(pairing, link.project, link.bead)
  return <StrandPairingCard pairing={pairing} bead={bead} preview={preview}
    href={bead && strandPath({ project: link.project, view: 'graph', scope: '', bead: link.bead })} />
}
