import { useEffect, useRef, useState } from 'react'
import { api } from './kanbanApi.ts'
import { noteSearchPath, type NoteSearchResult } from './FocusSearch.ts'
import { NOTES_BASE } from './mount.ts'

export function HomeSearch({ onAdd, base = NOTES_BASE, shortcutEnabled = true }: {
  onAdd?: (slug: string) => void; base?: string; shortcutEnabled?: boolean
}) {
  const input = useRef<HTMLInputElement>(null)
  const [query, setQuery] = useState('')
  const [matches, setMatches] = useState<NoteSearchResult[]>()
  const [failed, setFailed] = useState(false)
  const [archived, setArchived] = useState(false)
  const term = query.trim()
  function close() { setQuery(''); setMatches(undefined); setFailed(false) }
  useEffect(() => {
    function shortcut(e: KeyboardEvent) {
      if (document.querySelector('dialog[open]')) return
      if (shortcutEnabled && (e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        input.current?.focus()
        input.current?.select()
      } else if (e.key === 'Escape') close()
    }
    document.addEventListener('keydown', shortcut)
    return () => document.removeEventListener('keydown', shortcut)
  }, [shortcutEnabled])
  useEffect(() => {
    if (!term) return
    const controller = new AbortController()
    const timer = setTimeout(() => {
      const params = new URLSearchParams({ q: term })
      if (archived) params.set('include_archived', '1')
      api<NoteSearchResult[]>(base + 'api/search?' + params, { signal: controller.signal, cache: 'no-store' })
        .then(hits => { if (!controller.signal.aborted) setMatches(hits || []) })
        .catch(() => { if (!controller.signal.aborted) setFailed(true) })
    }, 160)
    return () => { clearTimeout(timer); controller.abort() }
  }, [term, archived, base])
  return <div className="home-search" role="search">
    <input type="search" ref={input} maxLength={200} aria-label="Search Amythest" placeholder="Search Amythest" value={query}
      onChange={e => { close(); setQuery(e.target.value) }} />
    {term && <section className="home-hits" aria-label="Search results">
      <div className="home-line"><label><input type="checkbox" checked={archived} onChange={e => {
        setArchived(e.target.checked); setMatches(undefined); setFailed(false)
      }} /> Include archived</label><button onClick={close}>Close</button></div>
      {failed ? <p role="alert">Search unavailable. Try again.</p> : !matches ? <p>Searching…</p> : !matches.length ? <p>No matches</p> :
        matches.map((hit, index) => <div className="home-hit" key={index}>
          <div className="home-line"><a href={noteSearchPath(base, hit)}>{hit.title || hit.slug}<small>{hit.kind}{hit.archived && ' · Archived'}</small></a>
            {onAdd && hit.kind === 'note' && hit.slug && <button onClick={() => { close(); onAdd(hit.slug) }}>Add to area</button>}
          </div>
        </div>)}
    </section>}
  </div>
}
