import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { APP_MOUNT } from './mount.ts'
import { strandAPI, strandPath, strandRoute, type StrandRoute } from './strandViews.ts'

type Link = { project: string; bead: string }

// Discovery does not request any issue content. An optional, exact link from
// the active editor is resolved only against enabled whole-project sources.
export function useStrandNavigation(signedIn: boolean, card: string) {
  const [projects, setProjects] = useState<string[]>()
  const [bindings, setBindings] = useState(new Map<string, string>())
  const [returning, setReturning] = useState(false)
  const [link, setLink] = useState<(Link & { card: string }) | null>(null)
  const [route, setRoute] = useState(() => strandRoute(window.location))
  const origin = useRef('')
  const previous = useRef(route)
  const boardScroll = useRef<number | null>(null)

  useLayoutEffect(() => {
    if (!route) origin.current = window.location.href
    if (!route && boardScroll.current !== null) {
      window.scrollTo(0, boardScroll.current)
      boardScroll.current = null
    }
  })

  useEffect(() => {
    if (!signedIn) {
      setProjects(undefined)
      setBindings(new Map())
      setReturning(false)
      setLink(null)
      origin.current = ''
      return
    }
    const controller = new AbortController()
    // Choose a landing project only after both lists arrive. Otherwise a
    // fast project list can open a snapshot ahead of the user's favorites.
    const read = (url: string) => fetch(url, { signal: controller.signal, cache: 'no-store' })
      .then(r => r.ok ? r.json() : null).catch(() => null)
    void Promise.all([read(strandAPI + '?bindings'), read(strandAPI)]).then(([data, names]) => {
      if (controller.signal.aborted) return
      const boards = data && typeof data === 'object' && !Array.isArray(data) ? data : {}
      setBindings(new Map(Object.entries(boards as Record<string, string>).filter(([, id]) => typeof id === 'string')))
      setProjects(Array.isArray(names) ? names : [])
    })
    return () => controller.abort()
  }, [signedIn])

  useEffect(() => {
    setLink(null)
    if (!signedIn || !card || !projects?.length) return
    const controller = new AbortController()
    fetch(strandAPI + '?' + new URLSearchParams({ card }), { signal: controller.signal, cache: 'no-store' })
      .then(r => r.ok ? r.json() : null)
      .then((data: Link | null) => {
        if (!controller.signal.aborted && data?.bead && projects.includes(data.project)) setLink({ ...data, card })
      }).catch(() => {})
    return () => controller.abort()
  }, [signedIn, card, projects])

  function show(next: StrandRoute) {
    if (!route) {
      origin.current = window.location.href
      boardScroll.current = window.scrollY
    }
    previous.current = next
    setRoute(next)
  }
  function go(next: StrandRoute) {
    const path = strandPath(next)
    if (path === window.location.pathname + window.location.search) return
    show(next)
    window.history.pushState({}, '', path)
  }
  function back() {
    window.history.pushState({}, '', origin.current || APP_MOUNT + '/')
    setReturning(false)
    setRoute(strandRoute(window.location))
    return !!origin.current
  }
  function pop() {
    const next = strandRoute(window.location)
    if (next) {
      if (window.location.href === origin.current) setReturning(false)
      if (!route) boardScroll.current = window.scrollY
      previous.current = next
      setRoute(next)
      return true
    }
    if (!route) return false
    setReturning(false)
    setRoute(null)
    return window.location.href === origin.current
  }
  const start = projects?.length ? () => go(previous.current || { project: projects[0], scope: '', bead: '', view: 'board' }) : undefined
  const fromCard = link && link.card === card
    ? () => {
        setReturning(true)
        origin.current = window.location.href
        go({ project: link.project, bead: link.bead, view: 'graph', scope: '' })
      } : undefined
  return { projects, bindings, returning, route, start, fromCard, go, back, pop, last: previous.current }
}
