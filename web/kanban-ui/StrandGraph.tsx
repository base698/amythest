import { useLayoutEffect, useRef, useState } from 'react'
import { layoutGraph } from './strandLayout.ts'
import { waitSummary, type Bead, type Drafts, type Hierarchy } from './strandViews.ts'

const statuses = { ready: 'Ready', in_progress: 'Working', done: 'Done', verify: 'Verify', triage: 'Triage', backlog: 'Backlog' }

export function StrandGraph({ zoom, beads, selection, drafts, onSelect, tree, onDrill }: {
  zoom: number; beads: Bead[]; selection: string; drafts: Drafts; onSelect: (id: string) => void
  tree: Hierarchy; onDrill: (id: string) => void
}) {
  const stage = useRef<HTMLDivElement>(null)
  const [size, resize] = useState({ width: 0, height: 0 })
  useLayoutEffect(() => {
    const viewport = stage.current!.parentElement!
    const measure = () => resize({ width: viewport.clientWidth, height: viewport.clientHeight })
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(viewport)
    return () => observer.disconnect()
  }, [])
  const columns = Math.max(1, Math.floor((size.width / (zoom / 100 || 1) - 20) / 270))
  const graph = layoutGraph(beads, columns)
  const min = !graph.edges.length ? 1 : size.width < 600 ? .7 : .55
  const scale = zoom ? zoom / 100 : Math.max(min, Math.min(1, size.width / graph.right, size.height / graph.bottom))
  const { nodes } = tree
  return <div className="strand-stage" ref={stage}>
    <div className="strand-plot" style={{ zoom: scale, width: graph.right, height: graph.bottom }} aria-label="Dependency graph" role="group">
      <svg width={graph.right} height={graph.bottom} aria-hidden="true">
        <defs>
          {['blocks', 'handoff', 'related'].map(kind => <marker id={'arrow-' + kind} key={kind} markerWidth="6" markerHeight="6"
            refX="6" refY="3" orient="auto" viewBox="0 0 6 6">
            <path className={'strand-arrow ' + kind} d="M0 0L6 3L0 6Z" />
          </marker>)}
        </defs>
        {graph.edges.map((edge, i) => <path key={i} className={'strand-wire ' + edge.kind}
          data-dim={!!selection && graph.positions.has(selection) && edge.from !== selection && edge.to !== selection}
          d={graph.path(edge)} markerEnd={'url(#arrow-' + edge.kind + ')'}>
          <title>{nodes.get(edge.from)?.title} → {nodes.get(edge.to)?.title} ({edge.type})</title>
        </path>)}
      </svg>
      {beads.map(n => {
        const { x, y } = graph.positions.get(n.id)!
        const wait = waitSummary(n, nodes)
        const drill = n.workgraph && tree.children.has(n.id)
        const count = n.childProgress
        const { waiting, working } = tree.activity.get(n.id) || { waiting: 0, working: 0 }
        const state = wait || waiting ? 'waiting' : working ? 'in_progress' : count && count.completed === count.total ? 'done' : n.column
        const label = wait ? 'Waiting' : waiting ? waiting + ' waiting' : working ? working + ' working' : statuses[state as Bead['column']]
        const upstream = (n.dependencies?.length || 0) + (n.inputs?.length || 0)
        const hint = wait || (count ? count.completed + '/' + count.total + ' done' : upstream ? upstream + ' upstream' : n.assignee || '')
        return <div key={n.id} className="strand-point" style={{ left: x, top: y, width: graph.width, height: graph.height }}>
          <button type="button" className="strand-node" aria-pressed={n.id === selection}
            data-card-id={n.id} data-selected={n.id === selection} data-branch={!!drill}
            title={[n.title, wait].filter(Boolean).join('\n')} onClick={() => onSelect(n.id)}>
            <span><span>{drafts.has(n.id) ? 'Draft' : n.workgraph ? 'Workgraph' : n.card ? 'Card' : n.type}</span>
              <span className="strand-lamp" data-state={state}>{label}</span>
            </span>
            <strong>{n.title || n.id}</strong>
            <span className={wait ? 'strand-wait' : ''}><span>{hint}</span></span>
          </button>
          {drill && <button type="button" className="strand-enter" aria-label={'Open ' + n.title}
            onClick={() => onDrill(n.id)}>Open ›</button>}
        </div>
      })}
    </div>
  </div>
}
