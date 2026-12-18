import { useEffect, useState, type ReactNode } from 'react'
import { DayActivity } from './FocusWork'
import { localDay, shiftDay } from './work-project'
import { useWorkEnabled } from './Work'
import { Markdown } from './MarkdownView'
import { NOTES_BASE } from './mount.ts'
import { dailyNotes, loopsSlug, loopSections } from './focusNoteData.ts'
import { localDateStamp } from '../src/slashCommands.ts'
import { linkNote } from '../src/noteBeadDialog.ts'
import { entries } from '../src/noteBeads.ts'
import '../src/pickBead.css'
import '../src/noteBeadDialog.css'
import './FocusNotes.css'

function useNote(slug: string, refresh: number) {
  const [note, setNote] = useState<{slug: string; markdown?: string; error?: string}>()
  useEffect(() => {
    if (!slug) return
    const controller = new AbortController()
    const {signal} = controller
    fetch(NOTES_BASE + 'api/note?' + new URLSearchParams({ slug }), {signal, cache: 'no-store'})
      .then(async r => {
        if (!r.ok) throw new Error()
        const data = await r.json()
        if (data.slug !== slug || typeof data.markdown !== 'string') throw new Error()
        if (!signal.aborted) setNote({slug, markdown: data.markdown})
      }).catch(() => { if (!signal.aborted) setNote({slug, error: 'This note is unavailable.'}) })
    return () => controller.abort()
  }, [slug, refresh])
  return note?.slug === slug ? note : undefined
}

function Day({ slug, refresh, areas, hasNote, close }: { areas: Map<string,string>; hasNote: boolean; slug: string; refresh: number; close: () => void }) {
  const [saved, update] = useState(0)
  const note = useNote(hasNote ? slug : '', refresh + saved)
  const stamp = slug.split('/')[1]
  // The panel already supplies the date and an Open Loops section.
  const preview = note?.markdown?.replace(new RegExp('^# ' + stamp + '\\s*\\n'), '')
    .replace(/\n## Open Loops\s+See \[\[Open Loops\]\]\.\s*$/, '')
  return <section className="focus-day" aria-label="Daily note">
    <header><h2>{new Date(stamp + 'T12:00:00').toLocaleDateString(undefined, { dateStyle: 'full' })}</h2>
      {note?.markdown !== undefined && <button className="quiet" type="button" onClick={async () => {
        if (await linkNote(NOTES_BASE, slug)) update(n => n + 1)
      }}>Link bead</button>}{hasNote && <a href={NOTES_BASE + slug}>Open daily note ↗</a>}
      <button type="button" className="quiet" onClick={close}>Close</button></header>
    {!hasNote ? <p className="muted">No daily note for this date.</p> :
      preview !== undefined ? <Markdown text={preview} /> : <p role="status">{note?.error || 'Loading note…'}</p>}
    <DayActivity stamp={stamp} refresh={refresh} areas={areas} />
  </section>
}

export function FocusNotes({ refresh, children, areas }: { areas: Map<string,string>; refresh: number; children: ReactNode }) {
  const workEnabled = useWorkEnabled()
  const [notes, setNotes] = useState<string[]>()
  const [day, setDay] = useState(() => {
    const date = new URLSearchParams(location.search).get('day')
    return date && localDay(date) ? 'Daily-Notes/' + date : ''
  })
  function selectDay(slug: string) {
    setDay(slug)
    const url = new URL(location.href)
    if (slug) url.searchParams.set('day', slug.split('/')[1])
    else url.searchParams.delete('day')
    history.replaceState(history.state, '', url)
  }
  const [tab, setTab] = useState('')
  const [failed, setFailed] = useState(false)
  const [saved, update] = useState(0)
  const note = useNote(loopsSlug, refresh + saved)
  const sections = loopSections(note?.markdown || '')
  const active = sections.find(s => s.title === tab) || sections[0]
  const missing = entries(active?.body || '',true).filter(row => !row.linked).length
  useEffect(() => {
    const controller = new AbortController()
    fetch(NOTES_BASE + 'api/notes', {signal: controller.signal, cache: 'no-store'})
      .then(async r => {
        if (!r.ok) throw new Error()
        const list = dailyNotes(await r.json())
        if (!controller.signal.aborted) { setFailed(false); setNotes(list) }
      }).catch(() => { if (!controller.signal.aborted) setFailed(true) })
    return () => controller.abort()
  }, [refresh])
  const today = localDateStamp(new Date())
  const yesterday = shiftDay(today, -1)
  // Work can exist without a Markdown file. Leave the vault untouched.
  const days = notes && workEnabled ? [...new Set(['Daily-Notes/' + today, 'Daily-Notes/' + yesterday, ...notes])] : notes
  return <>
    <nav className="focus-days" aria-label="Daily notes">
      <strong>Daily notes</strong>
      {failed ? <span>Couldn’t load days</span> : !days ? 'Loading…' : !days.length ? 'No daily notes yet' :
        <>{days.slice(0, 3).map(slug => {
          const stamp = slug.split('/')[1]
          const date = new Date(stamp + 'T12:00:00')
          const label = date.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' })
          return <a key={slug} href={notes?.includes(slug) ? NOTES_BASE + slug : '?day=' + stamp} aria-current={day === slug ? 'page' : undefined}
            title={stamp} onClick={e => {
              if (e.ctrlKey || e.metaKey || e.shiftKey || e.altKey) return
              e.preventDefault()
              selectDay(day === slug ? '' : slug)
            }}>{stamp === today ? 'Today' : stamp === yesterday ? 'Yesterday' : label}</a>
        })}
        {days.length > 3 && <select aria-label="Choose a daily note" value={day} onChange={e => selectDay(e.target.value)}>
          <option value="">All dates</option>
          {days.map(slug => <option key={slug} value={slug}>{slug.split('/')[1]}</option>)}
        </select>}</>}
    </nav>
    {day && <Day key={day} areas={areas} hasNote={!!notes?.includes(day)} slug={day} refresh={refresh} close={() => selectDay('')} />}
    <div className="focus-desk">
      <section className="focus-loops" aria-label="Open Loops">
        <header><h2>Open Loops</h2>
          {active && <button type="button" className="quiet" onClick={async () => {
            if (await linkNote(NOTES_BASE, loopsSlug, active.title)) update(n => n + 1)
          }}>Link bead{missing > 0 && <span> · {missing} unlinked</span>}</button>}
          {note?.markdown !== undefined && <a href={NOTES_BASE + loopsSlug}>Open note ↗</a>}</header>
        {!note ? <p role="status">Loading loops…</p> : note.error ? <p>{note.error}</p> : !active ? <p>No open loops.</p> : <>
          <div className="loop-tabs">{sections.map((s, i) => <button type="button" key={i}
            aria-pressed={s === active} onClick={() => setTab(s.title)}>{s.title}</button>)}</div>
          <div key={active.title} className="loop-body"><Markdown text={active.body} /></div>
        </>}
      </section>
      {children}
    </div>
  </>
}
