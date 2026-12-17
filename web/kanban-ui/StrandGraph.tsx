import { layoutGraph } from './strandLayout.ts'
import type { Bead, Drafts } from './strandViews.ts'

export function StrandGraph({ zoom, beads, selection, drafts, onSelect }: {
  zoom: number; beads: Bead[]; selection: string; drafts: Drafts; onSelect: (id: string) => void
}) {
  const graph = layoutGraph(beads)
  return <div className="strand-plot" style={{ zoom: zoom / 100, width: graph.right, height: graph.bottom }} aria-label="Dependency graph" role="group">
    <svg width={graph.right} height={graph.bottom} aria-hidden="true">
      <defs>
        {['blocks', 'related'].map(kind => <marker id={'arrow-' + kind} key={kind} markerWidth="7" markerHeight="7"
          refX="6" refY="3" orient="auto" viewBox="0 0 6 6">
          <path className={'strand-arrow ' + kind} d="M0 0L6 3L0 6Z" />
        </marker>)}
      </defs>
      {graph.edges.map((edge, i) => <path key={i} className={'strand-wire ' + edge.kind}
        data-dim={!!selection && edge.from !== selection && edge.to !== selection}
        d={graph.path(edge)} markerEnd={edge.kind !== 'parent' ? 'url(#arrow-' + edge.kind + ')' : undefined}>
        <title>{edge.from} → {edge.to} ({edge.type})</title>
      </path>)}
    </svg>
    {beads.map(n => {
      const { x, y } = graph.positions.get(n.id)!
      return <button type="button" key={n.id} className="strand-node" aria-pressed={n.id === selection}
        data-card-id={n.id} data-selected={n.id === selection} title={n.title}
        style={{ left: x, top: y, width: graph.width, height: graph.height }} onClick={() => onSelect(n.id)}>
        <span><code>{n.id}</code>{drafts.has(n.id) ? <b>Draft</b> : n.type}</span>
        <strong>{n.title || n.id}</strong>
        <span><span className="card-state" data-status={n.column}>{n.status.replaceAll('_', ' ')}</span>
          {n.blocked && <b className="strand-held">Blocked</b>}
          {n.childProgress && <span>{n.childProgress.completed}/{n.childProgress.total} done</span>}
        </span>
      </button>
    })}
  </div>
}
