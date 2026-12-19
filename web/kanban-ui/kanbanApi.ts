import type { Card, Status } from './BoardView'
import { APP_MOUNT, BOARD_MOUNT, KANBAN_MOUNT } from './mount.ts'

export interface Session {
  user: string
  csrf: string
  hasAccess?: boolean
  areas?: boolean
}

export interface BoardSummary {
  name: string
  displayName: string
  description?: string
  workspace?: string
  icon?: string
  color?: string
  sortOrder: number
  pinned: boolean
  archived: boolean
  focusCardId?: string
  dispatchEnabled: boolean
  counts: Partial<Record<Status, number>>
}

export interface BoardData extends Omit<BoardSummary, 'counts'> {
  version: number
  cards: Card[]
}

export interface AgentCatalog {
  agents: string[]
  default: string
}

export const NO_AGENTS: AgentCatalog = { agents: [], default: '' }

export const statusOptions: Array<{ value: Status; label: string }> = [
  { value: 'triage', label: 'Triage' },
  { value: 'backlog', label: 'Backlog' },
  { value: 'ready', label: 'Ready' },
  { value: 'in_progress', label: 'In progress' },
  { value: 'verify', label: 'Verify' },
  { value: 'done', label: 'Done — archive' },
]

export const API_BASE = `${KANBAN_MOUNT}/api`

export async function api<T>(url: string, options: RequestInit = {}): Promise<T> {
  const response = await fetch(url, { credentials: 'same-origin', ...options })
  if (!response.ok) {
    // Error bodies are usually {error}, but proxies and empty 401s can
    // return non-JSON; those must not surface as JSON parse errors.
    let errorMessage = `Request failed (${response.status})`
    try {
      const value = await response.json()
      if (value?.error) errorMessage = value.error
    } catch {
      // keep the status-based message
    }
    throw Object.assign(new Error(errorMessage), { status: response.status })
  }
  return (response.status === 204 ? null : await response.json()) as T
}

export function displayName(name: string) {
  return name.charAt(0).toUpperCase() + name.slice(1).replaceAll('-', ' ')
}

// The done-date uses the browser's local calendar day, matching what the user
// sees; toISOString() would shift the date near midnight for non-UTC users.
export function localDateStamp() {
  const now = new Date()
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
}

export function message(error: unknown) {
  return error instanceof Error ? error.message : 'Something went wrong'
}

export function formatBytes(size: number) {
  if (size < 1024) return `${size} B`
  if (size < 1024 * 1024) return `${Math.round(size / 1024)} KB`
  return `${(size / (1024 * 1024)).toFixed(size % (1024 * 1024) === 0 ? 0 : 1)} MB`
}

// A board URL is <mount>/<board>, optionally followed by one label per path
// segment: /kanban/proof/1.0/bug shows only cards carrying both labels.
const BOARD_SUFFIX = /^\/([a-z0-9-]+)(?:\/(.*))?$/

function boardSuffix(pathname: string): RegExpMatchArray | null {
  if (!pathname.startsWith(`${BOARD_MOUNT}/`)) return null
  return pathname.slice(BOARD_MOUNT.length).match(BOARD_SUFFIX)
}

export function boardNameFromPath(pathname: string): string | null {
  if (pathname === APP_MOUNT + '/focus') return 'focus'
  const match = boardSuffix(pathname)
  return match ? match[1] : null
}

export function labelsFromPath(pathname: string): string[] {
  const match = boardSuffix(pathname)
  if (!match || !match[2]) return []
  const seen = new Set<string>()
  for (const segment of match[2].split('/')) {
    if (!segment) continue
    let decoded = segment
    try { decoded = decodeURIComponent(segment) } catch { /* keep the raw segment */ }
    const label = decoded.trim().toLowerCase()
    // Mirror the server's label rules so a junk URL cannot filter everything out.
    if (label && label.length <= 32) seen.add(label)
  }
  return [...seen]
}

export function boardPath(name: string, labels: string[] = []): string {
  const segments = [encodeURIComponent(name), ...labels.map((label) => encodeURIComponent(label))]
  return `${BOARD_MOUNT}/${segments.join('/')}`
}

export function safeNextPath(search: string): string | null {
  const value = new URLSearchParams(search).get('next')
  if (!value || !value.startsWith('/') || value.startsWith('//') || value.includes('\\')) return null
  try {
    const resolved = new URL(value, window.location.origin)
    if (resolved.origin !== window.location.origin) return null
    return resolved.pathname + resolved.search + resolved.hash
  } catch {
    return null
  }
}
