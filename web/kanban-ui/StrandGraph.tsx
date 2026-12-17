import { useLayoutEffect, useRef, useState } from 'react'
import { artifactHref } from './StrandArtifacts'
import { layoutGraph } from './strandLayout.ts'
import { waitSummary, type Bead, type Drafts, type Hierarchy } from './strandViews.ts'

const statuses = { ready: 'Ready', in_progress: 'In progress', done: 'Done', verify: 'Verify', triage: 'Triage', backlog: 'Backlog' }

export function StrandGraph({ project, zoom, scope, beads, selection, drafts, onSelect, tree, onDrill }: {
  project: string; zoom: number; scope: string; beads: Bead[]; selection: string; drafts: Drafts; onSelect: (id: string) => void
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
        const { waiting, working } = tree.activity.get(n.id) || { waiting: 0, working: 0 }
        const state = wait || waiting ? 'waiting' : working ? 'in_progress' : count && count.completed === count.total ? 'done' : n.column
        const label = wait ? 'Waiting' : waiting ? waiting + ' waiting' : working ? working + ' in progress' : statuses[state as Bead['column']]
        const upstream = (n.dependencies?.length || 0) + (n.inputs?.length || 0)
        const hint = wait || (count ? count.completed + '/' + count.total + ' done' : upstream ? upstream + ' upstream' : n.assignee || '')
        return <div key={n.id} className="strand-point" style={{ left: x, top: y, width: graph.width, height: graph.height }}>
          <button type="button" className="strand-node" aria-pressed={drill ? undefined : n.id === selection}
            aria-label={drill ? ['Open ' + (n.title || n.id), label, hint].filter(Boolean).join(', ') : undefined}
            data-card-id={n.id} data-selected={n.id === selection} data-branch={drill} data-provider={n.provider}
            title={[n.title, wait].filter(Boolean).join('\n')} onClick={event => {
              // The second click of a double-click lands on the level just opened.
              if (event.detail > 1) return
              if (drill) onDrill(n.id)
              else onSelect(n.id)
            }}>
            <span><span>{drafts.has(n.id) ? 'Draft' : n.workgraph ? 'Strand' : n.card ? 'Card' : [n.provider || n.type, n.role].filter(Boolean).join(' · ')}</span>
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
