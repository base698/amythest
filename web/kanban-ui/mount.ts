// Browser routes and the API share the Notes prefix. Old bookmarks keep
// their original history and still use the same session and API.
export function strandMounts(pathname: string) {
  const match = pathname.match(/^(.*?\/)(strand|kanban|canvas)(?:\/|$)/)
  // At the app root there is no /strand or /kanban suffix to strip.
  const root = !match && pathname.endsWith('/')
  const notes = match?.[1] || (root ? pathname : '/')
  const api = notes + 'kanban'
  const clean = root || match?.[2] === 'strand' || match?.[2] === 'canvas'
  const app = clean ? notes + 'strand' : api
  return { notes, api, app, boards: clean ? app + '/boards' : app, project: clean ? app + '/' : api + '/_strand' }
}

export function kanbanMountFromPathname(pathname: string): string {
  return strandMounts(pathname).api
}

export const { notes: NOTES_BASE, api: KANBAN_MOUNT, app: APP_MOUNT, boards: BOARD_MOUNT, project: PROJECT_PATH } =
  strandMounts(typeof window === 'undefined' ? '/kanban' : window.location.pathname)

// cardIdFromHash reads the "#card-<id>" fragment carried by the reference link
// a task move writes into the source note, so the board can open that card.
export function cardIdFromHash(hash: string): string {
  const match = /^#card-([A-Za-z0-9_-]+)$/.exec(hash || '')
  if (!match) return ''
  try { return decodeURIComponent(match[1]) } catch { return match[1] }
}
