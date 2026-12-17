import { useEffect, useState } from 'react'
import { KANBAN_MOUNT } from './mount'
import './StrandArtifacts.css'

export type StrandArtifactProps = { project: string; bead: string }
export type StrandArtifactFile = { path: string; size: number }

// The origin and endpoint never come from a bead, filename or API response.
const api = /^\/(?:[a-z0-9_~-][a-z0-9_.~-]*\/)*kanban$/i.test(KANBAN_MOUNT)
  ? KANBAN_MOUNT + '/api/strand/artifact' : ''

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

export function artifactHref({project, bead, path, size}: StrandArtifactProps & StrandArtifactFile, view: 'preview' | 'raw') {
  if (!api || !valid(project) || !valid(bead) || !isFile({ path, size })) return undefined
  return api + '?' + new URLSearchParams({ project, bead, path, view })
}

// Native links keep the server's response type, CSP and range support intact.
// A new tab also respects the private guard's frame denial.
export function StrandArtifact({ project, bead, path, size }: StrandArtifactProps & StrandArtifactFile) {
  if (!api || !valid(project) || !valid(bead) || !isFile({ path, size })) return null
  const href = (view: 'raw' | 'preview') => artifactHref({project, bead, path, size}, view)
  return <div className="strand-artifact">
    <div className="strand-artifact-name"><bdi>{path}</bdi><small>{bytes(size)}</small></div>
    <div className="strand-artifact-links">
      <a href={href('raw')} target="_blank" rel="noopener noreferrer" aria-label={'Raw ' + path}>Raw</a>
      <a href={href('preview')} target="_blank" rel="noopener noreferrer" aria-label={'Preview ' + path}>Preview
        <svg aria-hidden="true" viewBox="0 0 16 16" width="13" height="13" fill="none" stroke="currentColor" strokeWidth="1.6">
          <path d="M4 12 12 4M4 4h8v8" />
        </svg>
      </a>
    </div>
  </div>
}

type Result = StrandArtifactFile[] | string

// The catalog only advertises paths and sizes. Never follow URLs in metadata.
export async function loadStrandArtifacts({ project, bead }: StrandArtifactProps, signal: AbortSignal): Promise<Result> {
  if (!api || !valid(project) || !valid(bead)) return []
  const res = await fetch(api + 's?' + new URLSearchParams({ project, bead }), {
    signal, credentials: 'same-origin', mode: 'same-origin', cache: 'no-store', redirect: 'error',
  })
  if (res.status === 404) return []
  if (res.status === 401) return 'Sign in again to view artifacts.'
  if (res.status === 403) return 'You don’t have access to these artifacts.'
  if (!res.ok) throw new Error('Artifact list unavailable')
  const rows: unknown = await res.json()
  if (!Array.isArray(rows) || !rows.every(isFile)) throw new Error('Invalid artifact list')
  return rows.map(({ path, size }) => ({ path, size }))
}

// A key change removes the previous bead's file names before the next paint.
export function StrandArtifacts({ project, bead }: StrandArtifactProps) {
  return <ArtifactList key={JSON.stringify([project, bead])} project={project} bead={bead} />
}

function ArtifactList({ project, bead }: StrandArtifactProps) {
  const [result, setResult] = useState<Result>([])
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    loadStrandArtifacts({ project, bead }, signal).then(rows => {
      if (!signal.aborted) setResult(rows)
    }).catch(() => {
      if (!signal.aborted) setResult('Couldn’t load artifacts.')
    })
    return () => controller.abort()
  }, [project, bead, attempt])

  if (!result.length) return null
  return <section className="strand-artifacts" aria-label="Artifacts">
    <h3>Artifacts</h3>
    {typeof result === 'string'
      ? <p role="status">{result} <button type="button" onClick={() => setAttempt(n => n + 1)}>Retry</button></p>
      : result.map(file => <StrandArtifact key={file.path} project={project} bead={bead} path={file.path} size={file.size} />)}
  </section>
}
