import { Activity, Fragment, isValidElement, useState, type ReactNode } from 'react'
import { API_BASE, api } from './kanbanApi.ts'
import type { Card, Comment } from './BoardView'
import { CardIcon, CardProgress } from './CardSignals'
import { CardSections, type CardSection } from './CardSections'
import { ExternalIssues } from './ExternalIssues'
import { StrandCanvas } from './StrandCanvas'
import { StrandDecisions } from './StrandDecisions'
import { StrandEdits, type StrandEditsProps } from './StrandEdits.tsx'
import { Markdown } from './MarkdownView'
import { StrandHistoryInspector } from './StrandHistoryInspector'
import { BOARD_MOUNT, NOTES_BASE } from './mount.ts'
import { StrandNotesInspector } from '../src/strandNotesInspector'
import { ArtifactArea, ArtifactJump, useStrandArtifacts } from './StrandArtifacts'
import { beadSources } from './strandArtifactSources.ts'
import { asCard, waitReasons, isPrerequisite, linkError, reaches, strandPath, type Bead, type Draft, type Hierarchy } from './strandViews.ts'

type Props = {
  pairing?: ReactNode
  node: Bead; hierarchy: Hierarchy; draft?: Draft; hidden: boolean
  source?: { project: string; projectId?: string; revision: number }
  editable: boolean; saveControl: ReactNode
  onSelect: (id: string) => void; onScope: (id: string) => void; onReveal: () => void
  onEdit: (patch?: Draft) => void
}

export function StrandInspector({ pairing, node, hierarchy, draft, hidden, source, editable, saveControl, onSelect, onScope, onEdit, onReveal }: Props) {
  const [posted, setPosted] = useState<Comment[]>([])
  const [section, setSection] = useState<CardSection>('details')
  const [editing, setEditing] = useState(!!draft)
  const [target, setTarget] = useState('')
  const [kind, setKind] = useState('blocks')
  const { nodes, children, ordered } = hierarchy
  const card = asCard(node)
  const comments = [...(card.comments || []), ...posted.filter(p => !card.comments?.some(c => c.id === p.id))]
  const waits = waitReasons(node, nodes)
  // The workspace passes its session and draft base in the existing edit
  // control. Its history refresh counter is not a store revision.
  const edits = isValidElement<StrandEditsProps>(saveControl) && saveControl.type === StrandEdits &&
    saveControl.props.bead === node.id ? saveControl.props : undefined
  const libraryId = source && !source.projectId && edits?.current?.project === source.project && edits.current.revision
    ? edits.current.canvas_project_id : undefined
  const canvasCSRF = libraryId ? edits?.csrf : editable && edits?.current?.canEdit && edits.current.project === source?.project &&
    edits.current.project_id === source.projectId && edits.current.revision ? edits.csrf : undefined
  // The shared library keeps artifact and Canvas lookups on the view alias.
  const reviewProject = source?.projectId || edits?.current?.review_project_id
  const saved = edits?.base?.nodes.find(n => n.id === node.id)?.description ?? (draft ? '' : node.description || '')
  const nested = children.get(node.id) || []
  const links = node.dependencies || []
  const error = target ? linkError(nodes, node, target, kind) : ''
  const artifacts = useStrandArtifacts(section === 'details' && source
    ? beadSources(source.projectId || source.project, node) : [], source?.revision)

  function link(id: string, label: string, remove?: () => void) {
    const other = nodes.get(id)
    return <div className="strand-relation">
      {other ? <button type="button" onClick={() => onSelect(id)}>
        <small>{label} · {id}</small>{other.title || id}
      </button> : <span><small>{label} · Outside this snapshot</small>{id}</span>}
      {remove && <button type="button" className="icon-button" aria-label={'Remove link to ' + id} onClick={remove}>
        <CardIcon name="close" />
      </button>}
    </div>
  }

  return <aside className="strand-inspector" aria-label="Selected bead">
    <header>
      <button className="strand-locate" type="button" title="Locate selected bead" aria-label="Locate selected bead" onClick={onReveal}>
        <CardIcon name="focus" size={14} /><code>{node.id}</code>
      </button>
      {draft && <b>Draft</b>}
      <button className="icon-button" type="button" aria-label="Clear selection" onClick={() => onSelect('')}><CardIcon name="close" /></button>
    </header>
    {hidden && <button className="quiet" type="button" onClick={onReveal}>Reveal selected bead</button>}
    <h2>{card.title}</h2>
    <div className="strand-facts">
      <span className="card-state" data-status={node.column}>{node.status.replaceAll('_', ' ')}</span>
      <span>{node.type}</span><span>P{node.priority}</span>
      {node.archived && <span>Archived</span>}
      {!!waits.length && <span className="strand-held">{node.card ? 'Blocked' : 'Waiting'}</span>}
      {node.assignee && <span>{node.assignee}</span>}
      {node.card && source && edits?.csrf && !node.archived && <button type="button" className="quiet" onClick={() => {
        setSection('details')
        requestAnimationFrame(() => document.getElementById('strand-comment')?.focus())
      }}>Comment{comments.length ? ' · ' + comments.length : ''}</button>}
    </div>
    {!!waits.length && <section className="strand-reasons">
      <h3>{node.card ? 'Why this card is blocked' : 'What’s holding this up'}</h3>
      {waits.map(({ id, label, title }, i) => <p key={i}>{label}{' '}
        {id ? <button type="button" onClick={() => onSelect(id)}>{title} ›</button> : title}
      </p>)}
      {waits.some(w => w.kind === 'approval') && !reviewProject &&
        <p>This snapshot does not include approval decisions. Check the source Strand for the latest review.</p>}
      {node.card && <p>The board records a flag only. Check the original card and its comments for context.</p>}
    </section>}
    {pairing}
    <CardSections prefix="strand" cardId={node.id} selected={section} workEnabled={false} disabled={false} onSelect={setSection} />
    <div role="tabpanel" id="strand-panel-canvas" aria-labelledby="strand-tab-canvas" hidden={section !== 'canvas'}>
      <Activity mode={section === 'canvas' ? 'visible' : 'hidden'}>
        <StrandCanvas library={!!libraryId} source={source && libraryId ? { ...source, projectId: libraryId } : source} bead={node.id} title={card.title} card={node.card}
          text={[card.description, ...comments.map(c => c.body)].join('\n')}
          csrf={canvasCSRF} dirty={!!edits?.base || !!draft} />
      </Activity>
    </div>
    <div role="tabpanel" id="strand-panel-details" aria-labelledby="strand-tab-details" hidden={section !== 'details'}>
      {source && reviewProject && <StrandDecisions key={JSON.stringify([source.project, reviewProject, node.id])}
        project={source.project} projectId={reviewProject} bead={node.id} refresh={source.revision}
        revision={edits?.current?.revision}
        csrf={edits?.csrf} drafted={!!draft || !!edits?.base} nodes={nodes} onSelect={onSelect} />}
      <ArtifactJump catalog={artifacts} />
      <div className="card-story"><CardProgress card={card} /></div>
      {node.card?.doneAt && <p>Archived <time dateTime={node.card.doneAt}>{new Date(node.card.doneAt).toLocaleDateString()}</time></p>}
      {!!node.related?.length && <section className="strand-related">
        <h3>Related work · {node.related.length}</h3>
        {node.related.map(item => <article key={JSON.stringify([item.project, item.bead])}>
          <small>{item.project} · {item.state.replaceAll('_', ' ')}</small>
          <a href={strandPath({ project: item.project, view: 'graph', scope: '', bead: item.bead })}
            target="_blank" rel="noopener noreferrer">{item.title} ↗</a>
          {item.note && <p>{item.note}</p>}
        </article>)}
      </section>}
      <div className="strand-actions">
        {(nested.length > 0 || node.type === 'epic') && <button className="quiet" type="button" onClick={() => onScope(node.id)}>Open subgraph ({nested.length})</button>}
        <button className="quiet" type="button" aria-expanded={editing} onClick={() => setEditing(!editing)}>
          <CardIcon name="edit" size={14} />{editing ? 'Preview' : 'Edit draft'}
        </button>
      </div>
      {editing ? <div className="strand-edit">
        <p>{editable ? 'Save this bead to publish supported changes.' : 'Read-only project. Drafts stay in this tab.'}</p>
        <label>Title<input value={node.title} onChange={e => onEdit({ title: e.target.value })} /></label>
        <label>Description<textarea rows={4} value={node.description || ''} onChange={e => onEdit({ description: e.target.value })} /></label>
        {node.type !== 'epic' && node.type !== 'gate' &&
          <button type="button" className="quiet" onClick={() => onEdit({ type: 'epic' })}>Promote to Strand</button>}
        <label>Parent<select aria-label="Parent" value={node.parent || ''} onChange={e => onEdit({ parent: e.target.value })}>
          <option value="">Project root</option>
          {node.parent && !nodes.has(node.parent) && <option value={node.parent}>{node.parent} (outside snapshot)</option>}
          {ordered.filter(n => n.id === node.parent || (n.type === 'epic' && !reaches(nodes, n.id, node.id, 'parent') &&
            !links.some(d => d.depends_on_id === n.id))).map(n => <option key={n.id} value={n.id}>{n.title} · {n.id}</option>)}
        </select></label>
        {draft && <button className="quiet" type="button" onClick={() => onEdit()}>Discard bead draft</button>}
      </div> : card.description && <div className="card-story"><Markdown text={card.description} /></div>}
      <ExternalIssues text={node.description || ''} saved={saved} limit={node.card && 10000}
        readOnly={!editable ? 'This is a read-only snapshot, so links can’t change. You can still open and copy them.'
          : node.archived || ['closed', 'archived'].includes(node.status) ? 'This bead is closed, so its links can’t change. You can still open and copy them.'
          : !source ? 'Refresh the project or resolve the draft conflict before changing links.' : undefined}
        onChange={description => onEdit(description === saved && Object.keys(draft || {}).every(k => k === 'description')
          ? undefined : { description })}
        summary={draft ? undefined : { title: card.title, status: node.status.replaceAll('_', ' ') }} />
      {saveControl}
      <ArtifactArea catalog={artifacts} />
      {node.card && <section className="strand-card-comments">
        {node.column !== 'done' && <a target="_blank" rel="noopener noreferrer"
          href={`${BOARD_MOUNT}/${encodeURIComponent(node.card.board)}#card-${encodeURIComponent(node.card.id)}`}>
          Edit card ↗
        </a>}
        <h3>Comments · {comments.length}</h3>
        {source && edits?.csrf && !node.archived && <CommentForm board={node.card.board} id={node.card.id}
          csrf={edits.csrf} onSaved={setPosted} done={node.column === 'done'} />}
        {comments.map(comment => <article key={comment.id}>
          <strong>{comment.author}</strong>{' '}
          <time dateTime={comment.createdAt}>{new Date(comment.createdAt).toLocaleString()}</time>
          <p>{comment.body}</p>
        </article>)}
      </section>}
      {section === 'details' && source &&
        <Fragment key={JSON.stringify([source.project, node.id, source.revision])}>
          <StrandHistoryInspector project={source.project} projectId={source.projectId} bead={node.id} />
          {!draft && !edits?.base && edits?.current?.project === source.project &&
            edits.current.project_id === source.projectId &&
            <StrandNotesInspector base={NOTES_BASE} current={edits.current} bead={node.id}
              csrf={source.projectId ? canvasCSRF : edits.csrf} />}
        </Fragment>}
      {node.parent && link(node.parent, node.parent === hierarchy.root?.id ? 'Project' : 'Parent')}
      {!!node.inputs?.length && <><h3>Handoffs</h3>
        {node.inputs.map(id => <div key={id}>{link(id, 'Input from')}</div>)}</>}
      <h3>Dependencies</h3>
      {editing && <form className="strand-edit" onSubmit={event => {
        event.preventDefault()
        if (!target || error) return
        onEdit({ dependencies: [...links, { type: kind, depends_on_id: target }] })
        setTarget('')
      }}>
        <label>Relationship<select aria-label="Relationship" value={kind} onChange={e => setKind(e.target.value)}>
          <option value="blocks">Depends on</option>
          <option value="discovered-from">Discovered from</option>
        </select></label>
        <label>Target<select aria-label="Target" value={target} onChange={e => setTarget(e.target.value)}>
          <option value="">Choose a bead…</option>
          {ordered.filter(n => n.id !== node.id).map(n => <option key={n.id} value={n.id}>{n.title} · {n.id}</option>)}
        </select></label>
        {error && <span role="alert">{error}</span>}
        <button className="quiet" type="submit" disabled={!target || !!error}>Add link</button>
      </form>}
      {!links.length && <p>No outgoing links.</p>}
      {links.map((d, i) => <div key={i}>
        {link(d.depends_on_id, d.type === 'blocks' ? 'Depends on' : isPrerequisite(d.type) ? 'Depends on · ' + d.type : d.type,
          editing ? () => onEdit({ dependencies: links.filter((_, index) => index !== i) }) : undefined)}
      </div>)}
      {ordered.map(other => {
        const edge = other.dependencies?.find(d => d.depends_on_id === node.id)
        return edge && <div key={other.id}>{link(other.id, isPrerequisite(edge.type) ? 'Blocks' : 'Incoming · ' + edge.type)}</div>
      })}
      {nested.length > 0 && <><h3>Children</h3>
        {nested.map(n => <div key={n.id}>{link(n.id, n.type)}</div>)}</>}
    </div>
  </aside>
}

function CommentForm({ board, id, csrf, done, onSaved }: {
  board: string; id: string; csrf: string; done: boolean; onSaved: (items: Comment[]) => void
}) {
  const [body, setBody] = useState('')
  const [busy, setBusy] = useState(false)
  const tooLong = new TextEncoder().encode(body.trim()).length > 2000
  const [error, setError] = useState('')
  return <form onSubmit={async event => {
    event.preventDefault()
    if (!body.trim() || busy || tooLong) return
    setBusy(true)
    setError('')
    try {
      const saved = await api<Card>(API_BASE + '/boards/' + encodeURIComponent(board) + '/cards/' + encodeURIComponent(id) + '/comments', {
        method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
        body: JSON.stringify({ body: body.trim() }),
      })
      if (saved.id !== id || !saved.comments?.length) throw new Error()
      onSaved(saved.comments)
      setBody('')
    } catch {
      setError('Could not confirm the comment. Refresh to check the card before retrying.')
    } finally { setBusy(false) }
  }}>
    <textarea id="strand-comment" rows={3} aria-label="Add a comment" placeholder="Add a comment…"
      required disabled={busy} value={body} onChange={e => setBody(e.target.value)} maxLength={2000} />
    <div><small>{tooLong ? 'Shorten this comment to 2,000 bytes.' : done ? 'This card stays done.' : ''}</small>
      <button className="primary" disabled={busy || !body.trim() || tooLong}>
        {busy ? 'Posting…' : 'Post comment'}
      </button>
    </div>
    {error && <p role="alert">{error}</p>}
  </form>
}
