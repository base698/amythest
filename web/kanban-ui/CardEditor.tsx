import { Activity, FormEvent, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { Attachment, Card, Priority, Status } from './BoardView'
import { WorkPanel, useWorkEnabled } from './Work'
import { Markdown } from './MarkdownView'
import { canvasImagesIn, toggleTaskLine } from './markdown'
import { boardLabel } from './boardOrganization.ts'
import { isEditorOperationBusy, useDialogFocus } from './focusExperience.ts'
import { CardFacts, CardIcon, CardProgress } from './CardSignals'
import { CardCanvas } from './CardCanvas'
import { ArtifactArea, ArtifactJump, useCardArtifacts } from './StrandArtifacts'
import { cardDraft, cardPatch, checklistPatch, type CardPatch } from './cardEdits.ts'
import { CardSections, type CardSection } from './CardSections'
import { ExternalIssues } from './ExternalIssues'
import { strandRoute } from './strandViews.ts'
import {
  API_BASE,
  NO_AGENTS,
  displayName,
  formatBytes,
  localDateStamp,
  message,
  statusOptions,
  type AgentCatalog,
  type BoardSummary,
} from './kanbanApi'

const COMMENT_PAGE_SIZE = 10

// Describes what happens when a card names no agent: the assignee picks one if
// it matches a configured agent, otherwise the catalog default runs.
function defaultAgentLabel(catalog: AgentCatalog, assignee: string): string {
  const matched = catalog.agents.find((name) => name.toLowerCase() === assignee.trim().toLowerCase())
  if (matched) return `Default — from assignee (${matched})`
  return catalog.default ? `Default (${catalog.default})` : 'Default'
}

export function CardEditor({ card, board, boardTitle, error, workspace, busy, agents = NO_AGENTS, readOnly = false, openOnBoardHref, strandProject,
  onGraph, onClose, onClearError, onCardChange, onSave, onDelete, onComment, onUpload, onDeleteAttachment, moveBoards, onMoveBoard }: {
  card?: Card; board: string; boardTitle?: string; error: string; workspace?: string; busy: boolean; agents?: AgentCatalog
  onGraph?: () => void; readOnly?: boolean; openOnBoardHref?: string; strandProject?: string; onClose: () => void; onClearError: () => void; onCardChange: (card: Card) => void
  onSave: (input: CardPatch) => Promise<boolean>; onDelete?: () => Promise<void>; onComment?: (body: string) => Promise<boolean>
  onUpload?: (file: File) => Promise<Attachment>; onDeleteAttachment?: (attachment: Attachment) => Promise<void>
  moveBoards: BoardSummary[]; onMoveBoard?: (destinationBoard: string) => Promise<void>
}) {
  const workEnabled = useWorkEnabled()
  const [section, setSection] = useState<CardSection>('details')
  const editorTab = section === 'work' && !workEnabled ? 'details' : section
  const [editing, setEditing] = useState(!card)
  const [base, setBase] = useState(() => cardDraft(card))
  const [draft, setDraft] = useState(base)
  const { title, description, dueDate, milestone, priority, status, agent, blocked, labels } = draft
  const formId = useId()
  const descriptionInput = useRef<HTMLTextAreaElement>(null)
  function formatText(before: string, after = '') {
    const input = descriptionInput.current
    if (!input) return
    const { selectionStart: start, selectionEnd: end } = input
    const selected = description.slice(start, end)
    const prefix = before.startsWith('- ') && start && description[start - 1] !== '\n' ? '\n' + before : before
    const formatted = prefix + selected + after
    if (description.length + formatted.length - selected.length > input.maxLength) return
    setDraft({ ...draft, description: description.slice(0, start) + formatted + description.slice(end) })
    requestAnimationFrame(() => {
      input.focus()
      input.setSelectionRange(start + prefix.length, end + prefix.length)
    })
  }
  const [descriptionView, setDescriptionView] = useState<'preview' | 'write'>('write')
  const [customAssignee, setCustomAssignee] = useState('')
  const [custom, setCustom] = useState(false)
  const assigneeChoice = custom ? 'custom' : draft.assignee
  const patch = cardPatch(base, draft)
  const editDirty = editing && Object.keys(patch).length > 0
  const conflict = editing && card && base.description !== card.description
  const [canvasDirty, setCanvasDirty] = useState(false)
  const [canvasBusy, setCanvasBusy] = useState(false)
  const [comment, setComment] = useState('')
  const [visibleCommentCount, setVisibleCommentCount] = useState(COMMENT_PAGE_SIZE)
  const newestComments = useMemo(
    () => [...(card?.comments || [])].reverse().sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt)),
    [card?.comments],
  )
  useEffect(() => setVisibleCommentCount(COMMENT_PAGE_SIZE), [board, card?.id])
  const artifacts = useCardArtifacts(strandProject, board, card?.id)
  const attachments = card?.attachments || []
  const [attachOpen, setAttachOpen] = useState(false)
  const [attachmentFile, setAttachmentFile] = useState<File | null>(null)
  const [attachmentBusy, setAttachmentBusy] = useState('')
  const [attachmentError, setAttachmentError] = useState('')
  const [destinationBoard, setDestinationBoard] = useState('')
  const operationBusy = isEditorOperationBusy(busy || canvasBusy, attachmentBusy)
  const otherDraft = Boolean(comment || attachmentFile || canvasDirty)
  const dirty = editDirty || otherDraft
  const canDiscard = () => !operationBusy && (!dirty || window.confirm('Discard unsaved changes on this card?'))
  const close = () => { if (canDiscard()) onClose() }
  const dialogRef = useDialogFocus(editing && card ? cancelEdit : close, operationBusy)
  const scrollRef = useRef<HTMLDivElement>(null)
  const editButton = useRef<HTMLButtonElement>(null)
  const returnToEdit = useRef(false)
  const resumeFocus = useRef<HTMLElement | null>(null)

  // Activity suspends the dialog while inspecting a linked graph. Restore its
  // own scroll on resume, but still start at the top on a real tab change.
  const readerPosition = useRef<{ section: CardSection; editing: boolean; y: number } | null>(null)
  useLayoutEffect(() => {
    const el = scrollRef.current
    const prev = readerPosition.current
    const resume = prev && prev.section === editorTab && prev.editing === editing
    const remember = () => { readerPosition.current = { section: editorTab, editing, y: el?.scrollTop || 0 } }
    if (resume) {
      el?.scrollTo(0, prev.y)
      return remember
    }
    el?.scrollTo(0, 0)
    if (editing) dialogRef.current?.querySelector<HTMLTextAreaElement>('.title-input')?.focus()
    else if (returnToEdit.current) {
      returnToEdit.current = false
      editButton.current?.focus()
    }
    return remember
  }, [editorTab, editing])
  useLayoutEffect(() => {
    if (operationBusy || !resumeFocus.current) return
    // A conflict can reorder the tasks. Don't refocus the old row if the
    // request failed and that row now refers to a different task.
    if (error) dialogRef.current?.querySelector<HTMLElement>('.card-save-error')?.focus()
    else if (document.activeElement === document.body) resumeFocus.current.focus({ preventScroll: true })
    resumeFocus.current = null
  }, [operationBusy, error])

  // Browser history can change both the board and the card under an editor.
  // Keep the original route and the mounted draft if navigation is declined.
  useEffect(() => {
    if (!dirty && !operationBusy) return
    const url = window.location.href
    const guardHistory = (event: PopStateEvent) => {
      if ((!operationBusy && strandRoute(window.location)) || canDiscard()) return
      event.stopImmediatePropagation()
      window.history.pushState({}, '', url)
    }
    const guardUnload = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = true }
    window.addEventListener('beforeunload', guardUnload)
    window.addEventListener('popstate', guardHistory, true)
    return () => {
      window.removeEventListener('beforeunload', guardUnload)
      window.removeEventListener('popstate', guardHistory, true)
    }
  }, [dirty, operationBusy])

  function beginEdit() {
    const snapshot = cardDraft(card)
    setBase(snapshot)
    setDraft(snapshot)
    const isCustom = !!snapshot.assignee && !['Hermes', 'Owner'].includes(snapshot.assignee)
    setCustom(isCustom)
    setCustomAssignee(isCustom ? snapshot.assignee : '')
    setDescriptionView('write')
    setDestinationBoard('')
    setEditing(true)
  }

  function finishEdit() {
    onClearError()
    returnToEdit.current = true
    setEditing(false)
  }

  function cancelEdit() {
    if (!card) return close()
    if (!operationBusy && (!editDirty || window.confirm('Discard your card edits?'))) finishEdit()
  }

  async function submit(event: FormEvent) {
    event.preventDefault()
    if (readOnly || operationBusy || conflict) return
    if (otherDraft && status === 'done' && !window.confirm('Archive this card and discard other unsaved drafts?')) return
    if (card && !editDirty) return finishEdit()
    resumeFocus.current = dialogRef.current?.querySelector('.modal-actions .primary') ?? null
    const saved = await onSave(card ? patch : cardPatch(undefined, draft))
    if (saved && card && status !== 'done') finishEdit()
  }

  function toggleChecklist(line: number, checked: boolean) {
    if (!card || readOnly || operationBusy) return
    const update = checklistPatch(card.description, line, checked, localDateStamp())
    if (!update) return
    resumeFocus.current = document.activeElement as HTMLElement
    void onSave(update)
  }

  function resolveConflict(latest: string, useLatest: boolean) {
    setBase({ ...base, description: latest })
    if (useLatest) setDraft({ ...draft, description: latest })
    setDescriptionView('write')
    onClearError()
    requestAnimationFrame(() => dialogRef.current?.querySelector<HTMLTextAreaElement>('textarea[aria-label="Description"]')?.focus())
  }

  return (
    <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) close() }}>
      <section className={`modal card-editor${editing ? ' editing' : ''}`} ref={dialogRef} role="dialog" tabIndex={-1} aria-modal="true" aria-labelledby="card-editor-title">
        <header>
          <div className="card-location">
            <CardIcon name="board" />{boardTitle || displayName(board)}
            {editing && <h2 id="card-editor-title">{card ? 'Edit card' : 'New card'}</h2>}
            {readOnly && <span>Archived</span>}
            {card && !editing && <span className="card-state" data-status={card.status}>{statusOptions.find(item => item.value === card.status)?.label}</span>}
            {card?.blocked && !editing && <span className="blocked-flag">Blocked</span>}
          </div>
          <div className="header-actions">
            {onGraph && <button className="quiet" disabled={operationBusy} type="button" onClick={onGraph}>Graph</button>}
            {openOnBoardHref && <a aria-disabled={operationBusy} className="quiet button-link" href={openOnBoardHref} onClick={(event) => { if (operationBusy) event.preventDefault() }} tabIndex={operationBusy ? -1 : 0}>Open on board</a>}
            {!readOnly && !editing && <button ref={editButton} className="quiet edit-card" disabled={operationBusy} type="button" onClick={beginEdit}><CardIcon name="edit" size={15} /> Edit card</button>}
            <button className="icon-button" disabled={operationBusy} onClick={close} aria-label="Close" type="button"><CardIcon name="close" size={19} /></button>
          </div>
        </header>
        {error && <div className="form-error card-save-error" role="alert" tabIndex={-1}>{error}</div>}
        <div className="card-scroll" ref={scrollRef}>
          {!editing && card && <h2 id="card-editor-title">{card.title}</h2>}
          {card && !editing && <CardSections selected={editorTab} workEnabled={workEnabled} disabled={operationBusy} cardId={card.id} onSelect={setSection} />}
          {card && workEnabled && <div id="card-panel-work" role="tabpanel" aria-labelledby="card-tab-work" hidden={editing || editorTab !== 'work'}>
            <Activity mode={!editing && editorTab === 'work' ? 'visible' : 'hidden'}>
              <WorkPanel card={card.id} workspace={workspace} readOnly={readOnly} />
            </Activity>
          </div>}
          {card && <div id="card-panel-canvas" role="tabpanel" aria-labelledby="card-tab-canvas" hidden={editing || editorTab !== 'canvas'}>
            <Activity mode={!editing && editorTab === 'canvas' ? 'visible' : 'hidden'}>
              <CardCanvas board={board} workspace={workspace} card={card} readOnly={readOnly} busy={operationBusy} onDirtyChange={setCanvasDirty} onSaving={setCanvasBusy} />
            </Activity>
          </div>}
          {editing && (
            <form id={formId} onSubmit={submit} onKeyDown={event => {
              if (event.key === 'Enter' && (event.metaKey || event.ctrlKey) && !event.nativeEvent.isComposing) {
                event.preventDefault()
                event.currentTarget.requestSubmit()
              }
            }}>
              <fieldset className="editor-fields" disabled={readOnly || operationBusy}>
                <div className="card-writing">
                  <label className="title-field">
                    <span className="visually-hidden">Title</span>
                    <textarea aria-label="Title" rows={1} className="title-input" maxLength={200}
                      placeholder="What needs doing?" required value={title}
                      onKeyDown={event => {
                        if (event.key === 'Enter' && !event.metaKey && !event.ctrlKey && !event.nativeEvent.isComposing) {
                          event.preventDefault()
                          descriptionInput.current?.focus()
                        }
                      }}
                      onChange={event => setDraft({ ...draft, title: event.target.value.replace(/[\r\n]+/g, ' ') })} />
                  </label>
                  <div className="description-field">
                    {conflict && <div className="description-conflict">
                      <label>Latest saved description<textarea readOnly rows={5} value={card.description} /></label>
                      <p>Your draft is below. Merge any changes you need. Saving your draft will replace the latest description.</p>
                      <button className="quiet" type="button" onClick={() => resolveConflict(card.description, true)}>Use latest</button>
                      <button className="quiet" type="button" onClick={() => resolveConflict(card.description, false)}>Keep my draft</button>
                    </div>}
                    <div className="description-head">
                      <span className="description-label">Description</span>
                      <div className="view-toggle" role="group" aria-label="Description view">
                        <button aria-pressed={descriptionView === 'write'} onClick={() => setDescriptionView('write')} type="button">Edit</button>
                        <button aria-pressed={descriptionView === 'preview'} onClick={() => setDescriptionView('preview')} type="button">Preview</button>
                      </div>
                    </div>
                    <div className="card-compose">
                    {descriptionView === 'write' && <div className="card-format" role="group" aria-label="Markdown formatting">
                      <button type="button" aria-label="Bold" title="Bold" onClick={() => formatText('**', '**')}><b>B</b></button>
                      <button type="button" aria-label="Italic" title="Italic" onClick={() => formatText('*', '*')}><i>I</i></button>
                      <span className="format-break" />
                      <button type="button" aria-label="Bulleted list" title="Bulleted list" onClick={() => formatText('- ')}><CardIcon name="list" /></button>
                      <button type="button" aria-label="Checklist" title="Checklist" onClick={() => formatText('- [ ] ')}><CardIcon name="check" /></button>
                      <button type="button" aria-label="Insert link" title="Insert link" onClick={() => formatText('[', '](https://)')}><CardIcon name="link" /></button>
                      <small>Markdown</small>
                    </div>}
                    {descriptionView === 'write'
                      ? <textarea ref={descriptionInput} aria-label="Description" maxLength={10000} placeholder="Add details, links or a checklist…" rows={6} value={description} onChange={(event) => setDraft({ ...draft, description: event.target.value })} />
                      : description.trim()
                        ? <div className="description-preview"><Markdown text={description} onToggleTask={(line, done) => {
                          setDraft({ ...draft, description: toggleTaskLine(description, line, done, localDateStamp()) })
                        }} /></div>
                        : <p className="description-empty muted">No description yet — switch to Edit to add one. Markdown and <code>- [ ]</code> task lists are supported.</p>}
                  </div>
                  </div>
                  <ExternalIssues text={description} saved={card ? base.description : ''} limit={10000}
                    onChange={description => setDraft({ ...draft, description })} />
                </div>
                <aside className="card-properties" aria-label="Card properties">
                  <div className="properties-head"><h3>Properties</h3>
                    <button
                      aria-pressed={blocked}
                      className={`blocked-chip${blocked ? ' on' : ''}`}
                      disabled={!!card?.bead || readOnly || operationBusy}
                      onClick={() => setDraft({ ...draft, blocked: !blocked })}
                      title="Blocked cards have a red border. Automation skips them after you save."
                      type="button"
                    ><CardIcon name="block" size={14} /> Blocked</button>
                  </div>
                  <div className="property-pair">
                    <label>Status<select disabled={!!card?.bead} value={status} onChange={event => setDraft({ ...draft, status: event.target.value as Status })}>
                      {statusOptions.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                    </select></label>
                    <label>Priority<select aria-label="Priority" value={priority} onChange={event => setDraft({ ...draft, priority: event.target.value as Priority })}>
                      <option value="p0">P0 · Critical</option><option value="p1">P1 · High</option>
                      <option value="p2">P2 · Normal</option><option value="p3">P3 · Low</option>
                    </select></label>
                  </div>
                  {card?.bead ? <>
                    <label>Due date<input type="date" max="9999-12-31" value={dueDate} onChange={event => setDraft({ ...draft, dueDate: event.target.value })} /></label>
                    <p className="hint">Open the board to change this bead’s status or links.</p>
                  </> : <>
                  <label>Assignee<select value={assigneeChoice} onChange={event => {
                    const value = event.target.value
                    setCustom(value === 'custom')
                    setDraft({ ...draft, assignee: value === 'custom' ? customAssignee : value })
                  }}>
                    <option value="">Unassigned</option><option value="Owner">Owner</option>
                    <option value="Hermes">Hermes</option><option value="custom">Someone else…</option>
                  </select></label>
                  {assigneeChoice === 'custom' && <label className="assignee-custom">Custom assignee<input aria-label="Custom assignee" maxLength={80} value={customAssignee} onChange={event => { setCustomAssignee(event.target.value); setDraft({ ...draft, assignee: event.target.value }) }} /></label>}
                  <div className="property-pair">
                    <label>Due date<input aria-label="Due date" type="date" value={dueDate} onChange={event => setDraft({ ...draft, dueDate: event.target.value })} /></label>
                    <label>Milestone<input maxLength={32} placeholder="Optional" value={milestone} onChange={event => setDraft({ ...draft, milestone: event.target.value })} /></label>
                  </div>
                  <label>Labels<input placeholder="Separate with commas" value={labels} onChange={event => setDraft({ ...draft, labels: event.target.value })} /></label>
                  {labels.trim() && <div className="edit-labels">{labels.split(',').map((label, index) => label.trim() && (
                    <button type="button" className="label" key={index} aria-label={'Remove label ' + label.trim()}
                      onClick={() => setDraft({ ...draft, labels: labels.split(',').filter((_, i) => i !== index).map(v => v.trim()).join(', ') })}>
                      {label.trim()} <CardIcon name="close" size={12} />
                    </button>
                  ))}</div>}
                {agents.agents.length > 0 && <label>Agent <span className="hint">which backend and model runs this card</span>
                  <select aria-label="Agent" value={agent} onChange={(event) => setDraft({ ...draft, agent: event.target.value })}>
                    <option value="">{defaultAgentLabel(agents, draft.assignee)}</option>
                    {agents.agents.map((name) => <option key={name} value={name}>{name}</option>)}
                  </select>
                </label>}
                  </>}
                </aside>
              </fieldset>
            </form>
          )}
          {card && <div id="card-panel-details" role="tabpanel" aria-labelledby="card-tab-details" className="card-overview" hidden={editing || editorTab !== 'details'}>
            <CardFacts card={card} fileCount={attachments.length} commentCount={newestComments.length}
              onJump={section => dialogRef.current?.querySelector<HTMLElement>(`.${section}`)?.focus()}
              onReview={() => {
                if (operationBusy) return
                setSection('work')
                dialogRef.current?.querySelector<HTMLElement>('#card-tab-work')?.focus()
              }}
            />
            <div className="card-story">
              <ArtifactJump catalog={artifacts} />
              <CardProgress card={card} />
              {card.description.trim() ?
                <Markdown text={card.description} onToggleTask={readOnly || operationBusy ? undefined : toggleChecklist} />
              : <p className="muted">No description yet.</p>}
              {!editing && <ExternalIssues text={card.description}
                readOnly={readOnly ? 'This board is archived, so links can’t change. You can still open and copy them.' : undefined}
                onStart={operationBusy ? undefined : () => {
                  beginEdit()
                  requestAnimationFrame(() => dialogRef.current?.querySelector<HTMLElement>('.external-issues-add input')?.focus())
                }}
                summary={{ title: card.title, status: statusOptions.find(item => item.value === card.status)?.label || card.status }} />}
              {!editing && editorTab === 'details' && <ArtifactArea catalog={artifacts} />}
              <section tabIndex={-1} className="attachments" aria-labelledby="attachments-title">
                <div className="attachment-heading">
                  <h3 id="attachments-title">Attachments ({attachments.length})</h3>
                  {!card.bead && onUpload && <button type="button" className="attach-file" disabled={operationBusy || attachments.length >= 10}
                    aria-expanded={attachOpen} onClick={() => { setAttachmentFile(null); setAttachmentError(''); setAttachOpen(!attachOpen) }}>
                    <CardIcon name="file" />{attachOpen ? 'Cancel' : 'Attach file'}
                  </button>}
                </div>
                {attachments.length > 0 && <ul>{attachments.map((attachment) => <li key={attachment.id}>
                  <div><a aria-label={`Download ${attachment.filename}`} href={`${API_BASE}/boards/${board}/cards/${card.id}/attachments/${attachment.id}`}>{attachment.filename}</a><span>{formatBytes(attachment.size)}</span></div>
                  {!card.bead && onDeleteAttachment && <button aria-label={`Delete ${attachment.filename}`} className="quiet" disabled={operationBusy} onClick={async () => {
                    if (operationBusy) return
                    resumeFocus.current = dialogRef.current?.querySelector('.attach-file') ?? null
                    setAttachmentBusy(attachment.id); setAttachmentError('')
                    try { await onDeleteAttachment(attachment); onCardChange({ ...card, attachments: attachments.filter(item => item.id !== attachment.id) }) }
                    catch (caught) { setAttachmentError(message(caught)) } finally { setAttachmentBusy('') }
                  }} type="button">Delete</button>}
                </li>)}</ul>}
                {attachmentError && <div className="form-error" role="alert">{attachmentError}</div>}
                {!card.bead && onUpload && attachOpen && <form className="attachment-upload" onSubmit={async (event) => {
                  event.preventDefault()
                  if (operationBusy) return
                  if (!attachmentFile) return
                  if (attachmentFile.size > 10 * 1024 * 1024) { setAttachmentError('Attachment must be at most 10 MiB.'); return }
                  resumeFocus.current = dialogRef.current?.querySelector('.attach-file') ?? null
                  setAttachmentBusy('upload'); setAttachmentError('')
                  try {
                    const uploaded = await onUpload(attachmentFile)
                    onCardChange({ ...card, attachments: [...attachments, uploaded] })
                    setAttachmentFile(null)
                    setAttachOpen(false)
                  }
                  catch (caught) { setAttachmentError(message(caught)) } finally { setAttachmentBusy('') }
                }}>
                  <label>Choose attachment<input aria-label="Choose attachment" disabled={operationBusy || attachments.length >= 10} onChange={(event) => setAttachmentFile(event.target.files?.[0] || null)} type="file" /></label>
                  <button className="quiet" disabled={operationBusy || !attachmentFile || attachments.length >= 10} type="submit">{attachmentBusy === 'upload' ? 'Uploading…' : 'Upload attachment'}</button>
                  <p className="hint">Up to 10 files per card, 10 MiB each.</p>
                </form>}
              </section>
              <section tabIndex={-1} className="comments" aria-labelledby="card-comments-title">
                <h3 id="card-comments-title">Comments{newestComments.length > 0 ? ` (${newestComments.length})` : ''}</h3>
                {onComment && <form className="comment-form" onSubmit={async (event) => {
                  event.preventDefault()
                  if (operationBusy || !comment.trim()) return
                  resumeFocus.current = event.currentTarget.querySelector('textarea')
                  if (await onComment(comment)) setComment('')
                }}>
                  <textarea aria-label="Add comment" disabled={operationBusy} maxLength={2000} placeholder="Add a comment…" rows={3} value={comment} onChange={(event) => setComment(event.target.value)} />
                  <button className="quiet" disabled={operationBusy || !comment.trim()} type="submit">Comment</button>
                </form>}
                {newestComments.length === 0 ? <p className="muted">No comments yet.</p> : newestComments.slice(0, visibleCommentCount).map((item) => <article key={item.id}>
                  <strong>{item.author}</strong><time dateTime={item.createdAt}>{new Date(item.createdAt).toLocaleString()}</time><p>{item.body}</p>
                  {typeof location !== 'undefined' && canvasImagesIn(item.body, location.href).map((c) => <a className="md-canvas" href={c.href} key={c.src} rel="noreferrer" target="_blank"><img src={c.src} alt="Canvas" loading="lazy" /></a>)}
                </article>)}
                {visibleCommentCount < newestComments.length && <button className="quiet comments-load-more" type="button" onClick={() => setVisibleCommentCount((count) => count + COMMENT_PAGE_SIZE)}>Load more comments ({newestComments.length - visibleCommentCount} remaining)</button>}
              </section>
            </div>
          </div>}
          {editing && card && !card.bead && (onDelete || (onMoveBoard && moveBoards.length > 0)) && <details className="card-actions edit-extra">
            <summary>{onMoveBoard && moveBoards.length ? onDelete ? 'Move or delete card' : 'Move to another board' : 'Delete card'}</summary>
            {onMoveBoard && moveBoards.length > 0 && <div className="move-board-row">
              <select aria-label="Destination board" disabled={operationBusy} value={destinationBoard} onChange={(event) => setDestinationBoard(event.target.value)}><option value="">Move to another board…</option>{moveBoards.map((item) => <option key={item.name} value={item.name}>{boardLabel(item)}</option>)}</select>
              <button className="quiet" disabled={operationBusy || !destinationBoard} onClick={() => { if (canDiscard()) void onMoveBoard(destinationBoard) }} type="button">Move card</button>
            </div>}
            {onMoveBoard && moveBoards.length > 0 && <p className="hint">Moving preserves the card ID, content, attachments, and history.</p>}
            {onDelete && <button className="danger-link" disabled={operationBusy} onClick={() => { if (canDiscard()) void onDelete() }} type="button">Delete card…</button>}
          </details>}
        </div>
        {editing && <div className="modal-actions edit-footer">
          <span aria-live="polite">{editDirty ? 'Unsaved changes' : ''}</span>
          <button className="quiet" disabled={operationBusy} onClick={cancelEdit} type="button">Cancel</button>
          {!readOnly && <button className="primary" disabled={operationBusy || conflict} type="submit" form={formId}>{busy ? 'Saving…' : card ? 'Save card' : 'Create card'}</button>}
        </div>}
      </section>
    </div>
  )
}
