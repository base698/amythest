import { statusText } from '../../herdr/mods/strand/levels.js'
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { artifactHref } from './StrandArtifacts'
import { layoutGraph } from './strandLayout.ts'
import { waitSummary, type Bead, type Drafts, type Hierarchy } from './strandViews.ts'
import { graphColumns, graphScale, gestureZoom, zoomScroll } from './strandZoom.ts'

const statuses = { ready: 'Ready', in_progress: 'In progress', done: 'Done', verify: 'Verify', triage: 'Triage', backlog: 'Backlog' }

export function StrandGraph({ project, zoom, fitRequest, onZoomChange, scope, beads, selection, drafts, onSelect, tree, onDrill }: {
  project: string; zoom: number; fitRequest: number; scope: string; beads: Bead[]; selection: string; drafts: Drafts; onSelect: (id: string) => void
  tree: Hierarchy; onDrill: (id: string) => void; onZoomChange?: (zoom: number) => void
}) {
  const stage = useRef<HTMLDivElement>(null)
  const plot = useRef<HTMLDivElement>(null)
  const pan = useRef({ x: 0, y: 0 })
  const gestureValue = useRef<number | undefined>(undefined)
  const pendingScroll = useRef<{ x: number; y: number } | undefined>(undefined)
  const pendingAnchor = useRef<{ x: number; y: number; contentX: number; contentY: number } | undefined>(undefined)
  const [size, resize] = useState({ width: 0, height: 0 })
  useLayoutEffect(() => {
    const viewport = stage.current!.parentElement!
    let width = viewport.clientWidth, height = viewport.clientHeight
    const measure = () => {
      // Keep the same pan relative to the stage padding when the inspector opens.
      viewport.scrollBy((viewport.clientWidth - width) / 2, (viewport.clientHeight - height) / 2)
      width = viewport.clientWidth
      height = viewport.clientHeight
      resize(prev => (prev.width === width && prev.height === height ? prev : { width, height }))
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(viewport)
    return () => observer.disconnect()
  }, [])
  const cols = graphColumns(size.width)
  const graph = useMemo(() => layoutGraph(beads, cols), [beads, cols])
  const scale = graphScale(zoom, size, graph)
  const latest = useRef({ zoom, scale, onZoomChange, viewport: size, bounds: graph })
  latest.current = { zoom, scale, onZoomChange, viewport: size, bounds: graph }
  useLayoutEffect(() => {
    // Presets and Fit re-center the plot; only gesture changes retain a pan.
    const viewport = stage.current!.parentElement!
    if (zoom !== gestureValue.current) {
      viewport.scrollTo(viewport.clientWidth / 2, viewport.clientHeight / 2)
      pan.current = { x: 0, y: 0 }
      if (plot.current) plot.current.style.translate = ''
      gestureValue.current = undefined
    } else if (pendingAnchor.current && plot.current) {
      if (pendingScroll.current) viewport.scrollTo(pendingScroll.current.x, pendingScroll.current.y)
      // After React commits the new scale, compensate actual (possibly
      // clamped) scrolling with visual pan. Running before paint avoids drift.
      const anchor = pendingAnchor.current
      const now = plot.current.getBoundingClientRect()
      const rendered = now.width / graph.right
      if (rendered) {
        pan.current.x += (anchor.x - now.left - anchor.contentX * rendered) / rendered
        pan.current.y += (anchor.y - now.top - anchor.contentY * rendered) / rendered
        plot.current.style.translate = `${pan.current.x}px ${pan.current.y}px`
      }
    }
    pendingScroll.current = undefined
    pendingAnchor.current = undefined
  }, [zoom, fitRequest])
  useEffect(() => {
    const el = stage.current!
    const viewport = el.parentElement!
    let drag: { id: number; x: number; y: number; left: number; top: number } | undefined
    let moved = false
    const stop = () => {
      drag = undefined
      delete el.dataset.panning
    }
    const down = (event: PointerEvent) => {
      if (!event.isPrimary) {
        // A second finger hands control to pinch zoom.
        stop()
        moved = true
        return
      }
      moved = false
      if (event.button !== 0 || event.ctrlKey || event.metaKey || event.altKey) return
      drag = { id: event.pointerId, x: event.clientX, y: event.clientY, left: viewport.scrollLeft, top: viewport.scrollTop }
      // Capture on the original target so a tap still reaches its card or link.
      const target = event.target as Element
      target.setPointerCapture(event.pointerId)
    }
    const move = (event: PointerEvent) => {
      if (!drag || drag.id !== event.pointerId) return
      const dx = event.clientX - drag.x, dy = event.clientY - drag.y
      if (!moved && Math.hypot(dx, dy) < 5) return
      if (!moved) el.dataset.panning = 'true'
      moved = true
      viewport.scrollTo(drag.left - dx, drag.top - dy)
    }
    const end = (event: PointerEvent) => {
      if (drag?.id === event.pointerId) stop()
    }
    const click = (event: MouseEvent) => {
      if (!moved || !event.detail) return
      event.preventDefault()
      event.stopPropagation()
    }
    const preventDrag = (event: DragEvent) => { if (drag) event.preventDefault() }
    el.addEventListener('pointerdown', down)
    el.addEventListener('pointermove', move)
    el.addEventListener('lostpointercapture', end)
    el.addEventListener('dragstart', preventDrag)
    el.addEventListener('click', click, true)
    window.addEventListener('blur', stop)
    return () => {
      el.removeEventListener('pointerdown', down)
      el.removeEventListener('pointermove', move)
      el.removeEventListener('lostpointercapture', end)
      el.removeEventListener('dragstart', preventDrag)
      el.removeEventListener('click', click, true)
      window.removeEventListener('blur', stop)
    }
  }, [])
  useEffect(() => {
    const el = stage.current!
    const viewport = el.parentElement!
    let pinch: { distance: number; zoom: number; scale: number } | undefined
    const distance = (touches: TouchList) => Math.hypot(touches[0].clientX - touches[1].clientX,
      touches[0].clientY - touches[1].clientY)
    const change = (next: number, x: number, y: number) => {
      const current = latest.current
      if (!current.onZoomChange || next === current.zoom || !current.scale) return
      const rect = viewport.getBoundingClientRect()
      const pointer = { x: x - rect.left, y: y - rect.top }
      const plotRect = plot.current!.getBoundingClientRect()
      const renderedScale = plotRect.width / current.bounds.right
      if (renderedScale) pendingAnchor.current = { x, y, contentX: (x - plotRect.left) / renderedScale,
        contentY: (y - plotRect.top) / renderedScale }
      const offset = (value: number) => ({
        x: current.viewport.width / 2 + Math.max(0, (current.viewport.width - current.bounds.right * value) / 2),
        y: current.viewport.height / 2 + Math.max(0, (current.viewport.height - current.bounds.bottom * value) / 2),
      })
      pendingScroll.current = zoomScroll(pendingScroll.current || { x: viewport.scrollLeft, y: viewport.scrollTop },
        pointer, current.scale, next / 100, offset(current.scale), offset(next / 100))
      latest.current = { ...current, zoom: next, scale: next / 100 }
      gestureValue.current = next
      current.onZoomChange(next)
    }
    const wheel = (event: WheelEvent) => {
      if (!event.ctrlKey && !event.metaKey) return
      event.preventDefault()
      change(gestureZoom(latest.current.zoom, latest.current.scale, Math.exp(-event.deltaY * .01)),
        event.clientX, event.clientY)
    }
    const start = (event: TouchEvent) => {
      if (event.touches.length === 2) pinch = { distance: distance(event.touches),
        zoom: latest.current.zoom, scale: latest.current.scale }
    }
    const move = (event: TouchEvent) => {
      if (event.touches.length !== 2 || !pinch || !pinch.distance) return
      event.preventDefault()
      const x = (event.touches[0].clientX + event.touches[1].clientX) / 2
      const y = (event.touches[0].clientY + event.touches[1].clientY) / 2
      change(gestureZoom(pinch.zoom, pinch.scale, distance(event.touches) / pinch.distance), x, y)
    }
    const end = (event: TouchEvent) => { if (event.touches.length < 2) pinch = undefined }
    el.addEventListener('wheel', wheel, { passive: false })
    el.addEventListener('touchstart', start, { passive: true })
    el.addEventListener('touchmove', move, { passive: false })
    el.addEventListener('touchend', end)
    el.addEventListener('touchcancel', end)
    return () => {
      el.removeEventListener('wheel', wheel)
      el.removeEventListener('touchstart', start)
      el.removeEventListener('touchmove', move)
      el.removeEventListener('touchend', end)
      el.removeEventListener('touchcancel', end)
    }
  }, [])
  const { nodes } = tree
  return <div className="strand-stage" ref={stage}>
    <div className="strand-plot" ref={plot} style={{ zoom: scale, width: graph.right, height: graph.bottom }} aria-label="Dependency graph" role="group">
      <svg width={graph.right} height={graph.bottom} aria-hidden="true">
        <defs>
          {['blocks', 'handoff', 'related'].map(kind => <marker id={'arrow-' + kind} key={kind} markerWidth="6" markerHeight="6"
            refX="6" refY="3" orient="auto" viewBox="0 0 6 6">
            <path className={'strand-arrow ' + kind} d="M0 0L6 3L0 6Z" />
          </marker>)}
        </defs>
        {graph.edges.map((edge, i) => <path key={i} className={'strand-wire ' + edge.kind} data-type={edge.type}
          data-dim={!!selection && graph.positions.has(selection) && edge.from !== selection && edge.to !== selection}
          d={graph.path(edge)} markerEnd={'url(#arrow-' + edge.kind + ')'}>
          <title>{nodes.get(edge.from)?.title} → {nodes.get(edge.to)?.title} ({edge.type})</title>
        </path>)}
        {[...graph.outputs.keys()].map(id => <path key={id} className="strand-wire output"
          d={graph.path({ from: id, to: id }, true)} markerEnd="url(#arrow-related)" />)}
      </svg>
      {beads.map(n => {
        const point = graph.outputs.get(n.id)
        const file = n.outputs?.[0]
        if (!point || !file) return null
        const more = n.outputs!.length - 1
        return <div className="strand-point strand-output" key={'files-' + n.id}
          style={{ left: point.x, top: point.y, width: graph.width, height: graph.height }}>
          <a href={artifactHref({project, bead: n.id, ...file}, 'preview')} target="_blank" rel="noopener noreferrer" title={file.path}>
            <span>{/\.(png|jpg|gif|mp4|webm)$/i.test(file.path) ? 'Media' : 'Document'} ↗</span>
            <strong>{file.path.split('/').at(-1)}</strong>
          </a>
          <span>{file.path.split('/').at(-2) || 'Output'}</span>
          {!!more && <button type="button" onClick={() => onSelect(n.id)}>+{more} more</button>}
        </div>
      })}
      {beads.map(n => {
        const { x, y } = graph.positions.get(n.id)!
        const wait = waitSummary(n, nodes)
        // A flat graph also draws its own scope. That one is already open.
        const drill = tree.children.has(n.id) && n.id !== scope
        const count = n.childProgress
        const remaining = n.areaState?.remaining
        const left = remaining == null ? '' : remaining + (remaining === 1 ? ' task left' : ' tasks left')
        const { waiting, working } = tree.activity.get(n.id) || { waiting: 0, working: 0 }
        const state = wait || waiting ? 'waiting' : working ? 'in_progress' : count && count.completed === count.total ? 'done' : n.column
        const label = n.areaState ? statusText(n.areaState.column, 0, 0) : wait ? 'Waiting' : waiting ? waiting + ' waiting' : working ? working + ' in progress' : statuses[state as Bead['column']]
        const upstream = (n.dependencies?.length || 0) + (n.inputs?.length || 0)
        const hint = n.areaState && (n.areaState.active || n.areaState.blocked) ? [n.areaState.active+' working',n.areaState.blocked+' blocked'].join(' · ') : wait || (count ? count.completed + '/' + count.total + ' done' : upstream ? upstream + ' upstream' : n.assignee || '')
        return <div key={n.id} className="strand-point" style={{ left: x, top: y, width: graph.width, height: graph.height }}>
          <button type="button" className="strand-node" aria-pressed={drill ? undefined : n.id === selection}
            aria-label={drill ? ['Open ' + (n.title || n.id), label, left, hint].filter(Boolean).join(', ') : undefined}
            data-card-id={n.id} data-selected={n.id === selection} data-branch={drill} data-provider={n.provider}
            title={[n.title, wait].filter(Boolean).join('\n')} onClick={event => {
              // The second click of a double-click lands on the level just opened.
              if (event.detail > 1) return
              if (drill) onDrill(n.id)
              else onSelect(n.id)
            }}>
            <span><span>{drafts.has(n.id) ? 'Draft' : n.workgraph ? 'Strand' : n.card ? 'Card' : [n.provider || n.type, n.role, left].filter(Boolean).join(' · ')}</span>
              <span className="strand-lamp" data-state={state}>{label}</span>
            </span>
            <strong>{n.title || n.id}</strong>
            <span className={wait ? 'strand-wait' : ''}><span>{hint}</span>{drill && <span className="strand-open">Open ›</span>}</span>
          </button>
          {drill && <button type="button" className="strand-inspect" aria-label={'Inspect ' + (n.title || n.id)}
            aria-pressed={n.id === selection} onClick={() => onSelect(n.id)}>Inspect</button>}
        </div>
      })}
    </div>
  </div>
}
