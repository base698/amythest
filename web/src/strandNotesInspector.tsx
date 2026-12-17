import { useEffect, useState } from "react"
import {
  attachStrandMessage, linkLabel, strandHref, inspectorLinks, strandSearch,
  type BoardSnapshot, type Hit, type Links,
} from "./strandNotes.ts"

// Decode only the five entities emitted by Go html.EscapeString.
// React always receives text, even for a message containing tags.
function plainExcerpt(snippet: string) {
  return snippet.replace(/<\/?b>/g, "").replaceAll("&lt;", "<").replaceAll("&gt;", ">")
    .replaceAll("&#34;", '"').replaceAll("&#39;", "'").replaceAll("&amp;", "&")
}

type Props = { base: string; current: BoardSnapshot; bead: string; csrf?: string }

// Remount all private state, including pending attachment choices, whenever
// the host's verified selection changes.
export function StrandNotesInspector(props: Props) {
  return <Panel key={JSON.stringify([props.base, props.current.project, props.current.project_id, props.bead, props.current.revision])} {...props} />
}

function Panel({ base, csrf, current, bead }: Props) {
  const [page, setPage] = useState<Links>()
  const [refresh, setRefresh] = useState(0)
  const [query, setQuery] = useState("")
  const [hits, setHits] = useState<Hit[]>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState("")
  useEffect(() => {
    const request = new AbortController()
    setPage(undefined)
    if (current.project && bead) void inspectorLinks(base, current, bead, request.signal)
      .then(p => { if (!request.signal.aborted) setPage(p) })
      .catch(() => { if (!request.signal.aborted) setPage(undefined) })
    return () => request.abort()
  }, [base, current, bead, refresh])
  const project_id = page?.self.project_id
  const enabled = !!csrf && !!page?.etag && !!page.self.can_attach
  useEffect(() => {
    if (!enabled || !project_id || !page?.etag || !query.trim()) return
    const request = new AbortController()
    const etag = page.etag
    const timer = setTimeout(() => {
      void strandSearch(base, query.trim(), false, request.signal, { project_id, etag }).then(rows => {
        if (!request.signal.aborted) setHits(rows.filter(row => row.can_attach &&
          (row.kind === "message" || row.kind === "work") && !page?.backlinks.some(link => link.url === row.url)))
      }).catch(() => { if (!request.signal.aborted) { setPage(undefined); setError("Message search unavailable. Refresh to retry.") } })
    }, 200)
    return () => { clearTimeout(timer); request.abort() }
  }, [base, query, page, enabled, project_id])

  async function attach(hit: Hit) {
    if (!csrf || !project_id || !page?.revision || !page.etag || busy) return
    setBusy(true)
    setError("")
    try {
      await attachStrandMessage(base, { project: current.project, project_id, bead, revision: page.revision }, hit, csrf, page.etag)
      setHits(undefined)
      setQuery("")
      setRefresh(v => v + 1)
    } catch {
      setHits(undefined)
      setPage(undefined)
      setError("Could not attach the message. Refresh to check access and retry.")
    } finally { setBusy(false) }
  }

  if (!page) return error ? <p role="alert">{error}</p> : null
  return <section aria-label="Notes and messages">
    {([["Links", page.forward], ["Backlinks", page.backlinks]] as const).map(([title, items]) =>
      items.length > 0 && <div key={title}><h3>{title}</h3><ul>{items.map(item =>
        <li key={item.url}><a href={strandHref(base, item.url)}>{linkLabel(item)}</a></li>
      )}</ul></div>)}
    {enabled && <details>
      <summary>Attach a message</summary>
      <label>Search messages <input type="search" disabled={busy} value={query} onChange={e => {
        setQuery(e.target.value); setHits(undefined); setError("")
      }} /></label>
      {error && <p role="alert">{error}</p>}
      {hits && !hits.length && <p role="status">No new messages found.</p>}
      {hits && <ul>{hits.map(hit => <li key={hit.url}>
        <a href={strandHref(base, hit.url)}>{linkLabel(hit)} {hit.date}</a>
        <p>{plainExcerpt(hit.excerpt)}</p>
        <button className="quiet" type="button" disabled={busy} onClick={() => void attach(hit)}>Attach</button>
      </li>)}</ul>}
    </details>}
  </section>
}
