import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { denied, privateRead, readCardSources, sourceKey, strandMount, type ArtifactSource } from './strandArtifactSources.ts'
import './StrandArtifacts.css'

export type StrandArtifactProps = { project: string; bead: string }
export type StrandArtifactFile = { publication?: string; path: string; size: number; goal?: boolean }
type ArtifactItem = StrandArtifactProps & StrandArtifactFile & { origin?: string }

const api = strandMount && strandMount + '/artifact'

function valid(value: unknown): value is string {
  return typeof value === 'string' && !!value.trim() && !/[\\:%?#\p{Cc}]/u.test(value) &&
    value.split('/').every(part => part && part !== '.' && part !== '..')
}

function isFile(file: unknown): file is StrandArtifactFile {
  if (file === null || typeof file !== 'object') return false
  const { path, size } = file as StrandArtifactFile
  return valid(path) && Number.isSafeInteger(size) && size >= 0
}

function bytes(size: number) {
  if (size < 1024) return size + ' B'
  if (size < 1024 ** 2) return (size / 1024).toFixed(1) + ' KiB'
  return (size / 1024 ** 2).toFixed(1) + ' MiB'
}

const kinds = { video: 'Videos', image: 'Images', audio: 'Audio', document: 'Documents', other: 'Other' }
type Kind = keyof typeof kinds

// Match the formats the private preview route serves as media.
export function artifactKind(path: string): Kind {
  const ext = /\.([a-z0-9]+)$/i.exec(path)?.[1].toLowerCase() || ''
  if (/^(mp4|webm)$/.test(ext)) return 'video'
  if (/^(png|jpe?g|gif|webp)$/.test(ext)) return 'image'
  if (/^(mp3|wav)$/.test(ext)) return 'audio'
  return /^(md|markdown|html?|txt)$/.test(ext) ? 'document' : 'other'
}

export function artifactHref({project, bead, path, size, goal, publication}: StrandArtifactProps & StrandArtifactFile, view: 'preview' | 'raw') {
  if (!api || !valid(project) || !valid(bead) || !isFile({ path, size })) return undefined
  if (publication !== undefined && !/^[0-9a-f]{64}$/.test(publication)) return undefined
  return api + '?' + new URLSearchParams({ project, bead, path, ...(publication ? {publication} : {}), view: goal === true && view === 'preview' ? 'goal' : view })
}

// Native links keep the server's response type, CSP and range support intact.
// A new tab also respects the private guard's frame denial.
export function StrandArtifact({ project, bead, path, size, origin, goal, publication }: ArtifactItem) {
  if (!api || !valid(project) || !valid(bead) || !isFile({ path, size })) return null
  const href = (view: 'raw' | 'preview') => artifactHref({project, bead, path, size, goal, publication}, view)
  const name = path + (origin ? ' from ' + origin : '')
  return <div className="strand-artifact">
    <div className="strand-artifact-name"><bdi>{path}</bdi><small>{bytes(size)}</small>
      {origin && <small>From <bdi>{origin}</bdi></small>}
    </div>
    <div className="strand-artifact-links">
      <a href={href('raw')} target="_blank" rel="noopener noreferrer" aria-label={'Raw ' + name}>Raw</a>
      <a href={href('preview')} target="_blank" rel="noopener noreferrer" aria-label={'Preview ' + name}>Preview
        <svg aria-hidden="true" viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" strokeWidth="1.6">
          <path d="M4 12 12 4M4 4h8v8" />
        </svg>
      </a>
    </div>
  </div>
}

// Nothing is requested until someone presses play.
export function StrandVideo(file: ArtifactItem) {
  const [failed, setFailed] = useState(false)
  const player = useRef<HTMLVideoElement>(null)
  const src = artifactHref(file, 'preview')
  // A card suspended behind another view keeps its DOM, including its players.
  useLayoutEffect(() => {
    const video = player.current
    return () => video?.pause()
  }, [src])
  if (!src) return null
  return <>
    <video ref={player} src={src} controls playsInline preload="none"
      aria-label={'Video ' + file.path + (file.origin ? ' from ' + file.origin : '')}
      onError={() => setFailed(true)}
      onPlay={({ currentTarget }) => {
        setFailed(false)
        currentTarget.closest('.strand-artifacts')?.querySelectorAll('video').forEach(v => { if (v !== currentTarget) v.pause() })
      }} />
    {failed && <p role="status">This video couldn’t be played here. Try Preview or Raw.</p>}
    <StrandArtifact {...file} />
  </>
}

type Result = StrandArtifactFile[] | string

// The catalog only advertises paths and sizes. Never follow URLs in metadata.
export async function loadStrandArtifacts({ project, bead }: StrandArtifactProps, signal: AbortSignal): Promise<Result> {
  if (!api || !valid(project) || !valid(bead)) return []
  const res = await fetch(api + 's?' + new URLSearchParams({ project, bead }), privateRead(signal))
  if (res.status === 404) return []
  if (denied(res.status)) return denied(res.status)
  if (!res.ok) throw new Error('Artifact list unavailable')
  const rows: unknown = await res.json()
  if (!Array.isArray(rows) || !rows.every(isFile)) throw new Error('Invalid artifact list')
  return rows.map(({ path, size, goal }) => ({ path, size, ...(goal === true ? { goal } : {}) }))
}

type Entry = { files: StrandArtifactFile[]; error?: string }
export type ArtifactCatalog = {
  scope: string; files: ArtifactItem[]; failed: { error: string; title?: string }[]
  checked: number; unchecked: number; settled: boolean; retry: () => void; more: () => void
}

const RELATED_BATCH = 6
const CONCURRENT_READS = 3
const none = new Map<string, Entry>()

// Read one bead's catalog and a bounded batch of its explicit links. A refresh
// replaces each list in place so it can't interrupt a video that is playing.
export function useStrandArtifacts(sources: ArtifactSource[], refresh = 0): ArtifactCatalog {
  const refs = sources.filter((s, i) => valid(s.project) && valid(s.bead) &&
    sources.findIndex(other => sourceKey(other) === sourceKey(s)) === i)
  const scope = JSON.stringify(refs.map(sourceKey))
  const [state, setState] = useState({ scope: '', limit: 0, entries: none })
  const [attempt, setAttempt] = useState(0)
  const loaded = useRef({ epoch: '', keys: new Set<string>() })
  // Drop another selection's files in this render, before any effect runs.
  const { limit, entries } = state.scope === scope ? state : { limit: 1 + RELATED_BATCH, entries: none }
  const wanted = refs.slice(0, limit)

  useEffect(() => {
    const epoch = refresh + scope
    if (loaded.current.epoch !== epoch) loaded.current = { epoch, keys: new Set() }
    const { keys } = loaded.current
    const queue = wanted.filter(s => !keys.has(sourceKey(s)))
    const controller = new AbortController()
    const { signal } = controller
    const put = (key: string, entry: (old?: Entry) => Entry) => {
      if (!signal.aborted) setState(old => {
        const base = old.scope === scope ? old : { scope, limit, entries: none }
        return { ...base, entries: new Map(base.entries).set(key, entry(base.entries.get(key))) }
      })
    }
    async function read() {
      for (let next = queue.shift(); next && !signal.aborted; next = queue.shift()) {
        const key = sourceKey(next)
        try {
          const result = await loadStrandArtifacts(next, signal)
          if (signal.aborted) return
          if (typeof result !== 'string') keys.add(key)
          put(key, () => typeof result === 'string' ? { files: [], error: result } : { files: result })
        } catch {
          put(key, old => ({ files: old?.files || [], error: 'Couldn’t load artifacts.' }))
        }
      }
    }
    for (let i = 0; i < CONCURRENT_READS; i++) void read()
    return () => controller.abort()
  }, [scope, limit, refresh, attempt])

  return {
    scope,
    // Keep the bead first, then its links in mapping order, whichever answers first.
    files: wanted.flatMap(({ project, bead, title }) => (entries.get(sourceKey({ project, bead }))?.files || [])
      .map(file => ({ ...file, project, bead, origin: title && title + ' · ' + project }))),
    failed: wanted.flatMap(s => {
      const error = entries.get(sourceKey(s))?.error
      return error ? [{ error, title: s.title }] : []
    }),
    checked: wanted.length,
    unchecked: refs.length - wanted.length,
    settled: wanted.every(s => entries.has(sourceKey(s))),
    retry: () => setAttempt(n => n + 1),
    more: () => setState({ scope, limit: limit + RELATED_BATCH, entries }),
  }
}

// A regular card has no bead of its own. Resolve it in its board's projection,
// then read the same catalogs. Without an enabled projection nothing is sent.
export function useCardArtifacts(project: string | undefined, board: string, card: string | undefined): ArtifactCatalog {
  const key = project && card ? JSON.stringify([project, board, card]) : ''
  const [lookup, setLookup] = useState<{ key: string; found: ArtifactSource[] | string }>()
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    if (!project || !card) return
    const controller = new AbortController()
    const { signal } = controller
    readCardSources(project, board, card, signal).catch(() => 'Couldn’t check this card’s artifacts.')
      .then(found => { if (!signal.aborted) setLookup({ key, found }) })
    return () => controller.abort()
  }, [key, attempt])
  const found = key && lookup?.key === key ? lookup.found : []
  const catalog = useStrandArtifacts(typeof found === 'string' ? [] : found)
  return typeof found === 'string' ? { ...catalog, failed: [{ error: found }], retry: () => setAttempt(n => n + 1) } : catalog
}

const count = (n: number, noun: string) => n + ' ' + noun + (n === 1 ? '' : 's')
const videosIn = (files: ArtifactItem[]) => files.filter(f => artifactKind(f.path) === 'video')

// Say up front that a card has videos. Place this in the same tab panel.
export function ArtifactJump({ catalog }: { catalog: ArtifactCatalog }) {
  const videos = videosIn(catalog.files).length
  if (!videos) return null
  return <button type="button" className="strand-artifact-jump" aria-label={'Go to ' + count(videos, 'video')} onClick={event => {
    const area = event.currentTarget.closest('[role=tabpanel]')?.querySelector<HTMLElement>('.strand-artifacts')
    area?.scrollIntoView({ block: 'start' })
    area?.focus({ preventScroll: true })
  }}>
    <svg aria-hidden="true" viewBox="0 0 16 16" width="13" height="13" fill="currentColor"><path d="M4 2.5v11l9-5.5z" /></svg>
    {count(videos, 'video')}
  </button>
}

export function StrandArtifacts({ project, bead }: StrandArtifactProps) {
  return <ArtifactArea catalog={useStrandArtifacts([{ project, bead }])} />
}

// A key change resets the previous bead's filters along with its files.
export function ArtifactArea({ catalog }: { catalog: ArtifactCatalog }) {
  return <ArtifactBrowser key={catalog.scope} {...catalog} />
}

const FIRST_VIDEOS = 3
const VIDEO_STEP = 6
const SMALL_LIST = 8
const FILE_STEP = 24

function ArtifactBrowser({ files, failed, checked, unchecked, settled, retry, more }: ArtifactCatalog) {
  const [filter, setFilter] = useState<{ kind?: Kind; query: string }>({ query: '' })
  const [extra, setExtra] = useState({ videos: 0, files: 0 })
  const area = useRef<HTMLElement>(null)
  const reveal = useRef<{ list: string; index: number }>(undefined)

  // Continue from the first new item when its "Show more" button moves away.
  useLayoutEffect(() => {
    if (!reveal.current) return
    const { list, index } = reveal.current
    reveal.current = undefined
    area.current?.querySelector(list)?.querySelectorAll<HTMLElement>(':scope > li')[index]?.focus()
  }, [extra])

  const tally = new Map<Kind, number>()
  for (const { path } of files) tally.set(artifactKind(path), (tally.get(artifactKind(path)) || 0) + 1)
  const large = files.length > SMALL_LIST
  const kind = large && filter.kind && tally.has(filter.kind) ? filter.kind : undefined
  const query = large ? filter.query.trim().toLowerCase() : ''
  const matches = files.filter(f => (!kind || artifactKind(f.path) === kind) &&
    (!query || f.path.toLowerCase().includes(query) || f.origin?.toLowerCase().includes(query)))
  const videos = videosIn(matches)
  const others = matches.filter(f => artifactKind(f.path) !== 'video')
  const videoLimit = (kind === 'video' ? VIDEO_STEP : FIRST_VIDEOS) + extra.videos
  const fileLimit = SMALL_LIST + extra.files
  const total = tally.get('video') || 0

  function narrow(next: Partial<typeof filter>) {
    setFilter({ ...filter, ...next })
    setExtra({ videos: 0, files: 0 })
  }
  const item = (file: ArtifactItem) => JSON.stringify([file.project, file.bead, file.path])

  if (!files.length && !failed.length && !(settled && unchecked)) return null
  return <section className="strand-artifacts" aria-label="Artifacts" ref={area} tabIndex={-1}>
    <div className="strand-artifacts-head">
      <h3>Artifacts</h3>
      {(total > 0 || large) && <small>
        {[total && count(total, 'video'), files.length > total && count(files.length - total, total ? 'other file' : 'file')].filter(Boolean).join(' · ')}
      </small>}
    </div>
    {large && <div className="strand-artifact-filters">
      {tally.size > 1 && <div role="group" aria-label="Artifact type">
        <button type="button" aria-pressed={!kind} onClick={() => narrow({ kind: undefined })}>All {files.length}</button>
        {(Object.keys(kinds) as Kind[]).map(key => tally.has(key) &&
          <button type="button" key={key} aria-pressed={kind === key} onClick={() => narrow({ kind: key })}>{kinds[key]} {tally.get(key)}</button>)}
      </div>}
      <input type="search" aria-label="Filter artifacts by name" placeholder="Filter by name" value={filter.query}
        onChange={event => narrow({ query: event.target.value })} />
    </div>}
    {large && !matches.length && <p role="status">No artifacts match this filter.</p>}
    {!!videos.length && <ul className="strand-artifact-videos" aria-label="Videos">
      {videos.slice(0, videoLimit).map(file => <li key={item(file)} tabIndex={-1}><StrandVideo {...file} /></li>)}
    </ul>}
    {videos.length > videoLimit && <button type="button" onClick={() => {
      reveal.current = { list: '.strand-artifact-videos', index: videoLimit }
      setExtra({ ...extra, videos: extra.videos + VIDEO_STEP })
    }}>Show {count(Math.min(VIDEO_STEP, videos.length - videoLimit), 'more video')} <small>({videos.length - videoLimit} left)</small></button>}
    {!!others.length && <ul className="strand-artifact-files" aria-label="Files">
      {others.slice(0, fileLimit).map(file => <li key={item(file)} tabIndex={-1}><StrandArtifact {...file} /></li>)}
    </ul>}
    {others.length > fileLimit && <button type="button" onClick={() => {
      reveal.current = { list: '.strand-artifact-files', index: fileLimit }
      setExtra({ ...extra, files: extra.files + FILE_STEP })
    }}>Show {count(Math.min(FILE_STEP, others.length - fileLimit), 'more file')} <small>({others.length - fileLimit} left)</small></button>}
    {!!failed.length && <p role="status">
      {[...new Set(failed.map(f => f.error))].map(error => {
        const from = failed.flatMap(f => f.error === error && f.title ? [f.title] : [])
        return error + (from.length ? ' (' + from.slice(0, 3).join(', ') + (from.length > 3 ? ' and ' + (from.length - 3) + ' more' : '') + ')' : '')
      }).join(' ')} <button type="button" onClick={retry}>Retry</button>
    </p>}
    {settled && unchecked > 0 && <p>
      {!files.length && `No published files in the first ${count(checked, 'linked item')}. `}
      <button type="button" onClick={more}>Check {count(Math.min(RELATED_BATCH, unchecked), 'more linked item')}</button>
    </p>}
  </section>
}
