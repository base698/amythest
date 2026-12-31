import { AreaWorkspace, areaRoute } from './AreaWorkspace'
import { WorkAgents } from './WorkAgents'
import { Activity, useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { BoardWorkspace } from './BoardWorkspace'
import { BoardView, type Attachment, type Card, type Status } from './BoardView'
import { BoardSelector, MAX_FAVORITE_BOARDS } from './BoardSelector.ts'
import {
  boardFilterURL,
  filterCardsByLabels,
  filterSettingsFromSearch,
  type FilterMode,
} from './labels'
import { searchCards } from './cardSearch'
import { APP_MOUNT, NOTES_BASE, PROJECT_PATH, cardIdFromHash } from './mount.ts'
import { canFavoriteBoard, boardLabel, organizeBoards, selectedFocusCard } from './boardOrganization.ts'
import { applyFavoriteMutation, boardSummaryFromData, shouldLeaveAfterSettingsSave } from './boardUpdates.ts'
import {
  toggleFocusTask,
  flattenOpenTasks,
  type TaskLocation,
  TaskCompletionError,
  FocusTaskDialog,
  focusEditorIdentity,
  focusEditorMatches,
  runFocusDataRefresh,
  runFocusEditorMutation,
  settleFocusData,
  type VaultTask,
} from './focusExperience.ts'
import { boardProject } from './strandArtifactSources.ts'
import { replaceCard, saveBeadCard, saveCardPatch, type CardPatch } from './cardEdits.ts'
import { StrandViews, type BoardSlot } from './StrandWorkspace'
import { strandPath, strandRoute, type StrandRoute } from './strandViews.ts'
import { useStrandNavigation } from './useStrandNavigation'
import { HomeSearch } from './HomeSearch'
import { CommandBar } from '../src/CommandBar'
import { StrandHome } from './StrandHome'
import { isHome } from './homeModel.ts'
import { fetchFocusData, fetchFocusTasks } from './focusData.ts'
import { FocusView } from './FocusView'
import { CardSearch, LabelFilter } from './BoardFilters'
import { ArchivePanel, BoardDirectory, BoardSettingsDialog, Login, NewBoardDialog } from './BoardDialogs'
import { CardEditor } from './CardEditor'
import {
  API_BASE,
  api,
  boardNameFromPath,
  boardPath,
  displayName,
  labelsFromPath,
  message,
  safeNextPath,
  statusOptions,
  type BoardData,
  type BoardSummary,
  type Session,
} from './kanbanApi'
import './styles.css'
import './cards.css'
import './CardEditor.css'

export { CardEditor, boardNameFromPath, labelsFromPath, boardPath, safeNextPath }
export type { BoardSummary }

type Navigate = (path: string) => void
type HistoryMode = 'push' | 'replace' | 'none'

export function App({ navigate = (path) => window.location.assign(path) }: { navigate?: Navigate } = {}) {
  // The home page owns its history. Board, graph and Focus links are ordinary navigations.
  const [home] = useState(() => isHome(window.location, NOTES_BASE))
  const [session, setSession] = useState<Session | null>()
  const [boards, setBoards] = useState<BoardSummary[]>([])
  const [opening, setOpening] = useState(true)
  const [focusMode, setFocusMode] = useState(() => boardNameFromPath(window.location.pathname) === 'focus')
  const focusModeRef = useRef(focusMode)
  const [focusBoards, setFocusBoards] = useState<BoardData[]>([])
  const [focusTasks, setFocusTasks] = useState<VaultTask[]>([])
  const [noteRefresh, setNoteRefresh] = useState<Record<string, number>>({})
  const [focusTaskError, setFocusTaskError] = useState('')
  const [taskCompleting, setTaskCompleting] = useState(false)
  const taskCompletingRef = useRef(false)
  const [taskCompletionError, setTaskCompletionError] = useState('')
  const [focusBusy, setFocusBusy] = useState(false)
  const [focusEditor, setFocusEditor] = useState<{ board: string; card: Card } | null>(null)
  const focusEditorRef = useRef(focusEditor)
  focusEditorRef.current = focusEditor
  const [focusTask, setFocusTask] = useState<VaultTask | null>(null)
  const [activeBoard, setActiveBoard] = useState(() => {
    const requested = boardNameFromPath(window.location.pathname)
    return requested && requested !== 'focus' ? requested : 'proof'
  })
  const [activeLabels, setActiveLabels] = useState<string[]>(() => labelsFromPath(window.location.pathname))
  const [filterMode, setFilterMode] = useState<FilterMode>(() => filterSettingsFromSearch(window.location.search).mode)
  const [excludedLabels, setExcludedLabels] = useState<string[]>(() => filterSettingsFromSearch(window.location.search).excluded)
  const [board, setBoard] = useState<BoardData | null>(null)
  const [editor, setEditor] = useState<Card | 'new' | null>(null)
  const [error, setError] = useState('')
  const navigationRequest = useRef(0)
  const focusDataRequest = useRef(0)
  const [busy, setBusy] = useState(false)
  const [favoriteBusy, setFavoriteBusy] = useState(false)
  const [archiveOpen, setArchiveOpen] = useState(false)
  const [newBoardOpen, setNewBoardOpen] = useState(false)
  const [boardSettingsOpen, setBoardSettingsOpen] = useState(false)
  const [boardDirectoryOpen, setBoardDirectoryOpen] = useState(false)
  const [cardQuery, setCardQuery] = useState('')
  const showAreas = !!session?.areas && areaRoute(window.location)
  const agents = home && new URLSearchParams(window.location.search).get('tab') === 'agents'
  const strand = useStrandNavigation(!!session && !showAreas && !agents, focusEditor?.card.id || (editor && editor !== 'new' ? editor.id : ''))

  useEffect(() => {
    api<Session>(`${API_BASE}/session`).then((value) => {
      const next = safeNextPath(window.location.search)
      if (next) {
        navigate(next)
        return
      }
      setSession(value)
    }).catch(() => setSession(null))
  }, [])

  useEffect(() => {
    if (!session || !strand.projects) {
      setOpening(true)
      return
    }
    if (home) { setOpening(false); return }
    // A failed board list should surface as an error, never as a sign-out.
    void loadBoards(true).catch(err => setError(message(err))).finally(() => setOpening(false))
  }, [session, strand.projects, home])

  useEffect(() => {
    if (!session || home) return
    const handlePopState = () => {
      if (strand.pop()) {
        ++navigationRequest.current
        if (!strandRoute(window.location) && !board && !focusMode) {
          void loadBoards().catch(error => setError(message(error)))
        }
        return
      }
      setEditor(null)
      setFocusEditor(null)
      setFocusTask(null)
      const name = boardNameFromPath(window.location.pathname)
      if (name === 'focus') {
        void loadFocusView(undefined, 'none')
        return
      }
      if (!name || !boards.some((item) => item.name === name)) return
      focusModeRef.current = false
      setFocusMode(false)
      // Back/forward must restore the label filter as well as the board.
      setActiveLabels(labelsFromPath(window.location.pathname))
      const settings = filterSettingsFromSearch(window.location.search)
      setFilterMode(settings.mode)
      setExcludedLabels(settings.excluded)
      void selectBoard(name, 'none', labelsFromPath(window.location.pathname), settings, cardIdFromHash(window.location.hash))
    }
    window.addEventListener('popstate', handlePopState)
    return () => window.removeEventListener('popstate', handlePopState)
  }, [session, boards, activeBoard, strand.route, board, focusMode, home])

  function closeCard() {
    setEditor(null)
    setError('')
    if (cardIdFromHash(window.location.hash)) {
      window.history.replaceState(window.history.state, '', window.location.pathname + window.location.search)
    }
  }

  const directBoard = strand.route?.view === 'board' && !strand.returning && strand.bindings.get(strand.route.project)
  useEffect(() => {
    if (!session || !directBoard) return
    void selectBoard(directBoard, 'none', [], { mode: 'or', excluded: [] })
    return () => { ++navigationRequest.current }
  }, [directBoard, session])

  const labelFilteredCards = useMemo(
    () => (board ? filterCardsByLabels(board.cards, activeLabels, filterMode, excludedLabels) : []),
    [board, activeLabels, filterMode, excludedLabels],
  )
  const visibleCards = useMemo(
    () => searchCards(labelFilteredCards, cardQuery),
    [labelFilteredCards, cardQuery],
  )
  const organizedBoards = useMemo(() => organizeBoards(boards), [boards])

  async function loadBoards(initial = false) {
    if (!session) return
    const values = await api<BoardSummary[]>(`${API_BASE}/boards`)
    setBoards(values)
    if (strandRoute(window.location)) return
    const requested = boardNameFromPath(window.location.pathname)
    const activeBoards = organizeBoards(values).active
    if (requested === 'focus') {
      const fallback = activeBoards.some((item) => item.name === activeBoard) ? activeBoard : activeBoards[0]?.name
      if (fallback) setActiveBoard(fallback)
      await loadFocusView(values, 'replace')
      return
    }
    const landing = initial && !requested && !window.location.hash &&
      [APP_MOUNT, APP_MOUNT + '/', PROJECT_PATH].includes(window.location.pathname)
    const bound = landing ? activeBoards.find(b => strand.projects?.some(p => strand.bindings.get(p) === b.name)) : undefined
    if (landing && !bound && strand.projects?.length) {
      // A project-only installation can have no local boards at all.
      const project = strand.projects[0]
      const view = new URLSearchParams(window.location.search).get('view') === 'graph' ? 'graph' : 'board'
      window.history.replaceState({}, '', strandPath({ project, view, scope: '', bead: '' }))
      strand.pop()
      return
    }
    const matched = Boolean(requested) && values.some((item) => item.name === requested)
    const fallback = activeBoards.find(b => b.name === activeBoard) || activeBoards[0]
    const name = matched ? requested! : (bound || fallback)?.name
    // Only honour a label filter that came in on a URL naming a real board.
    if (name) await selectBoard(
      name,
      'replace',
      matched ? labelsFromPath(window.location.pathname) : [],
      matched ? filterSettingsFromSearch(window.location.search) : { mode: 'or', excluded: [] },
      matched || !requested ? cardIdFromHash(window.location.hash) : '',
    )
    else {
      setBoard(null)
      setBoardDirectoryOpen(true)
      window.history.replaceState({}, '', `${APP_MOUNT}/`)
    }
  }

  function applyFocusData(summaries: BoardSummary[], result: ReturnType<typeof settleFocusData>, updateBoards: boolean) {
    if (updateBoards) setBoards(summaries)
    setFocusBoards(result.boards as BoardData[])
    setFocusTasks(result.tasks)
    setFocusTaskError(result.taskError)
    if (result.boardError) setError(result.boardError)
  }

  async function refreshFocusData(): Promise<boolean> {
    if (!focusModeRef.current) return false
    const request = ++focusDataRequest.current
    const navigation = navigationRequest.current
    focusEditorRef.current = null
    setFocusEditor(null)
    setFocusTask(null)
    setError('')
    setFocusBusy(true)
    try {
      return await runFocusDataRefresh({
        request: () => fetchFocusData(),
        isCurrent: () => request === focusDataRequest.current && navigation === navigationRequest.current,
        apply: ({ summaries, result }) => applyFocusData(summaries, result, true),
      })
    } catch (caught) {
      if (request === focusDataRequest.current && navigation === navigationRequest.current) setError(message(caught))
      return false
    } finally {
      if (request === focusDataRequest.current) setFocusBusy(false)
    }
  }

  async function completeTask(task: TaskLocation, done = true) {
    if (!session || focusBusy || busy || taskCompletingRef.current || !focusModeRef.current) return
    const navigation = navigationRequest.current
    const request = focusDataRequest.current
    const current = () => navigation === navigationRequest.current && request === focusDataRequest.current && focusModeRef.current
    taskCompletingRef.current = true
    setTaskCompleting(true)
    setTaskCompletionError('')
    try {
      try {
        await toggleFocusTask(NOTES_BASE, task, done, session.csrf)
      } catch (caught) {
        if (!current()) return
        setTaskCompletionError(message(caught))
        if (!(caught instanceof TaskCompletionError && caught.stale)) return
      }
      if (!current()) return
      // Recurrence or another editor can shift every line of this note.
      // Reload its preview and task coordinates without refetching boards.
      setFocusTask(null)
      setNoteRefresh(v => ({ ...v, [task.slug]: (v[task.slug] ?? 0) + 1 }))
      const tasks = flattenOpenTasks(await fetchFocusTasks())
      if (current()) {
        setFocusTasks(tasks)
        setFocusTaskError('')
      }
    } catch {
      if (current()) {
        setFocusTasks([])
        setFocusTaskError('Could not reload open tasks. Refresh Focus to check the latest state.')
      }
    } finally {
      taskCompletingRef.current = false
      setTaskCompleting(false)
    }
  }

  async function loadFocusView(values?: BoardSummary[], historyMode: HistoryMode = 'push'): Promise<boolean> {
    const request = ++navigationRequest.current
    const focusRequest = ++focusDataRequest.current
    setError('')
    setFocusBusy(true)
    try {
      const { summaries, result } = await fetchFocusData(values)
      if (request !== navigationRequest.current || focusRequest !== focusDataRequest.current) return false
      applyFocusData(summaries, result, !values)
      focusModeRef.current = true
      setFocusMode(true)
      setEditor(null)
      setFocusEditor(null)
      setFocusTask(null)
      setArchiveOpen(false)
      const path = `${APP_MOUNT}/focus` + (historyMode === 'replace' ? window.location.search : '')
      if (historyMode !== 'none' && `${window.location.pathname}${window.location.search}` !== path) {
        window.history[historyMode === 'replace' ? 'replaceState' : 'pushState']({}, '', path)
      }
      return true
    } catch (caught) {
      if (request === navigationRequest.current && focusRequest === focusDataRequest.current) setError(message(caught))
      return false
    } finally {
      if (focusRequest === focusDataRequest.current) setFocusBusy(false)
    }
  }

  async function selectBoard(
    name: string,
    historyMode: HistoryMode = 'push',
    labels: string[] = activeLabels,
    settings: { mode: FilterMode; excluded: string[] } = { mode: filterMode, excluded: excludedLabels },
    linkedCardId = '',
  ): Promise<boolean> {
    const request = ++navigationRequest.current
    ++focusDataRequest.current
    focusModeRef.current = false
    setError('')
    try {
      const value = await api<BoardData>(`${API_BASE}/boards/${name}`)
      if (request !== navigationRequest.current) return false
      setFocusMode(false)
      if (name !== activeBoard) setCardQuery('')
      setActiveBoard(name)
      setActiveLabels(labels)
      setFilterMode(settings.mode)
      setExcludedLabels(settings.excluded)
      setBoard(value)
      // Resolve shared links against this response, never the previous board
      // or a stale copy left in memory when navigating back from Focus.
      if (linkedCardId) {
        const linked = value.cards.find(item => item.id === linkedCardId)
        if (linked) setEditor(linked)
        else setError(`Card ${linkedCardId} is not on this board — it may have been archived or moved.`)
      }
      const path = boardFilterURL(name, labels, settings.mode, settings.excluded) + (linkedCardId ? `#card-${linkedCardId}` : '')
      if (historyMode !== 'none' && `${window.location.pathname}${window.location.search}${window.location.hash}` !== path) {
        window.history[historyMode === 'replace' ? 'replaceState' : 'pushState']({}, '', path)
      }
      return true
    } catch (caught) {
      if (request === navigationRequest.current) setError(message(caught))
      return false
    }
  }

  // Label filters live in the URL so a filtered board is linkable and survives
  // reload, back, and forward.
  function applyLabelFilter(labels: string[], mode = filterMode, excluded = excludedLabels) {
    setActiveLabels(labels)
    setFilterMode(mode)
    setExcludedLabels(excluded)
    const path = boardFilterURL(activeBoard, labels, mode, excluded)
    if (`${window.location.pathname}${window.location.search}` !== path) window.history.pushState({}, '', path)
    if (strand.route) strand.pop()
  }

  function toggleIncludedLabel(label: string) {
    const labels = activeLabels.includes(label)
      ? activeLabels.filter((item) => item !== label)
      : [...activeLabels, label]
    applyLabelFilter(labels, filterMode, excludedLabels.filter((item) => item !== label))
  }

  function toggleExcludedLabel(label: string) {
    const excluded = excludedLabels.includes(label)
      ? excludedLabels.filter((item) => item !== label)
      : [...excludedLabels, label]
    applyLabelFilter(activeLabels.filter((item) => item !== label), filterMode, excluded)
  }

  async function mutate<T>(url: string, method: string, body?: unknown): Promise<T> {
    if (!session) throw new Error('Authentication required')
    return api<T>(url, {
      method,
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': session.csrf },
      body: body === undefined ? undefined : JSON.stringify(body),
    })
  }

  async function refresh() {
    await selectBoard(activeBoard, 'none', activeLabels, { mode: filterMode, excluded: excludedLabels })
    await loadBoardCounts()
  }
  async function loadBoardCounts() { setBoards(await api<BoardSummary[]>(`${API_BASE}/boards`)) }

  // A card response includes the current fields, comments and attachments.
  // Keep the open reader and compact card in sync, including in Focus.
  function applyCard(updated: Card) {
    if (focusEditor) {
      const target = focusEditorIdentity(focusEditor)
      setFocusEditor(current => focusEditorMatches(current, target)
        ? updated.status === 'done' ? null : { board: target.board, card: updated }
        : current)
      setFocusBoards(current => current.map(item => item.name === target.board ? replaceCard(item, updated) : item))
    } else {
      if (updated.status === 'done') closeCard()
      else setEditor(current => current && current !== 'new' && current.id === updated.id ? updated : current)
      setBoard(current => current?.name === activeBoard ? replaceCard(current, updated) : current)
    }
  }

  async function writeCard(input: { patch: CardPatch } | { comment: string }): Promise<boolean> {
    const card = focusEditor?.card ?? editor
    if (!card || card === 'new') return false
    const url = `${API_BASE}/boards/${focusEditor?.board ?? activeBoard}`
    const path = `${url}/cards/${card.id}`
    const request = async () => {
      if (session?.areas) return saveBeadCard(`${API_BASE}/strand/areas`, card, input, session.csrf)
      if ('comment' in input) return { card: await mutate<Card>(path + '/comments', 'POST', { body: input.comment }), conflict: false }
      return saveCardPatch(input.patch, patch => mutate<Card>(path, 'PUT', patch),
        async () => (await api<BoardData>(url, { cache: 'no-store' })).cards.find(item => item.id === card.id))
    }
    const apply = (result: Awaited<ReturnType<typeof request>>) => {
      applyCard(result.card)
      if (result.conflict) setError('The description changed elsewhere. Review the latest version before trying again.')
      if (result.card.status !== card.status) void loadBoardCounts().catch(error => setError(message(error)))
    }
    setBusy(true); setError('')
    try {
      if (focusEditor) {
        const result = await runFocusEditorMutation({
          target: focusEditorIdentity(focusEditor), request,
          current: () => focusEditorRef.current, applyIfCurrent: apply,
        })
        return !result.conflict
      }
      const result = await request()
      apply(result)
      return !result.conflict
    } catch (caught) {
      setError(message(caught))
      return false
    } finally { setBusy(false) }
  }

  async function setCardBlocked(card: Card, blocked: boolean) {
    try {
      await mutate(`${API_BASE}/boards/${activeBoard}/cards/${card.id}`, 'PUT', { blocked })
      await refresh()
    } catch (caught) { setError(message(caught)) }
  }

  async function setFocusCard(cardId: string) {
    try {
      const updated = await mutate<BoardData>(`${API_BASE}/boards/${activeBoard}/settings`, 'PATCH', { focusCardId: cardId })
      setBoard(updated)
      await loadBoardCounts()
    } catch (caught) { setError(message(caught)) }
  }

  async function setBoardFavorite(name: string, favorite: boolean) {
    setFavoriteBusy(true)
    setError('')
    try {
      const updated = await mutate<BoardData>(`${API_BASE}/boards/${name}/settings`, 'PATCH', { pinned: favorite })
      setBoards((current) => applyFavoriteMutation(current, null, name, updated).summaries)
      setBoard((current) => applyFavoriteMutation([], current, name, updated).board)
    } catch (caught) {
      setError(message(caught))
    } finally {
      setFavoriteBusy(false)
    }
  }

  async function moveCard(card: Card, status: Status, beforeId?: string) {
    if (status === 'done' && !window.confirm(`Archive “${card.title}” as done?`)) return
    try {
      await mutate(`${API_BASE}/boards/${activeBoard}/cards/${card.id}/move`, 'POST', { status, beforeId })
      await refresh()
    } catch (caught) { setError(message(caught)) }
  }

  async function logout() {
    try { await mutate(`${API_BASE}/logout`, 'POST') } finally { setSession(null); setBoard(null); setBoards([]) }
  }

  if (agents && session) return <WorkAgents session={session} logout={logout} />
  if (showAreas && session) return <AreaWorkspace session={session} logout={logout} />
  if (session === undefined || (session && opening && !strand.route)) return <div className="center-screen"><div className="spinner" aria-label="Loading" /></div>
  if (session === null) return <Login onLogin={async (value) => {
    const next = safeNextPath(window.location.search)
    if (next) {
      navigate(next)
      return
    }
    setSession(value)
  }} />

  if (home) return <StrandHome session={session} projects={strand.projects || []} bindings={strand.bindings} logout={logout} />

  const activeSummary = boards.find((item) => item.name === activeBoard)
  const focusCard = board ? selectedFocusCard(board.cards, board.focusCardId) : undefined

  const aliases = new Map([...strand.bindings].map(([project, name]) => [name, project]))
  const alias = focusMode ? undefined : aliases.get(activeBoard)
  const implicit: StrandRoute | undefined = alias && strand.projects?.includes(alias)
    ? { project: alias, view: 'board', scope: '', bead: '' } : undefined
  const current = strand.route || implicit
  const unified = !!current && strand.bindings.size > 0
  const showingFocus = focusMode && !strand.route
  const target = boards.find(b => b.name === strand.bindings.get(current?.project || ''))
  const canStar = target && canFavoriteBoard(boards, target.name, MAX_FAVORITE_BOARDS)
  const pinned = organizedBoards.pinned.flatMap(b => aliases.get(b.name) || [])
  const navigateStrand = (next: StrandRoute) => {
    const name = strand.bindings.get(next.project)
    if (name && next.view === 'board' && !next.bead && !next.scope && !strand.returning) {
      void selectBoard(name, 'push', [], { mode: 'or', excluded: [] }).then(ok => { if (ok) strand.pop() })
    } else {
      ++navigationRequest.current
      strand.go(next)
    }
  }
  const commandBar = <CommandBar active="Strand" base={NOTES_BASE} access={session.hasAccess}
    logout={logout} onFocus={() => {
      if (strand.returning) { window.open(APP_MOUNT + '/focus', '_blank', 'noopener'); return }
      void loadFocusView().then(ok => { if (ok) strand.pop() })
    }} search={<HomeSearch />} />
  const focusView = <FocusView access={session.hasAccess} logout={logout}
    boards={focusBoards}
    busy={focusBusy || taskCompleting}
    tasks={focusTasks}
    taskError={[focusTaskError, taskCompletionError].filter(Boolean).join(' ')}
    onOpen={(name, card) => { if (!focusBusy && !busy) setFocusEditor({ board: name, card }) }}
    onOpenTask={(task) => { if (!focusBusy && !busy && !taskCompletingRef.current) { setTaskCompletionError(''); setFocusTask(task) } }}
    noteRefresh={noteRefresh}
    onCompleteTask={completeTask}
    onRefresh={() => { setTaskCompletionError(''); void refreshFocusData() }}
  />
  const renderBoard = (done: Card[] = [], selected = '', inspect?: Parameters<BoardSlot>[2]) => {
    const archived = filterCardsByLabels(done, activeLabels, filterMode, excludedLabels)
    const cards = [...visibleCards, ...searchCards(archived, cardQuery)]
    return (
      <>
        <div className="board-toolbar" style={board?.color ? { '--board-color': board.color } as CSSProperties : undefined}>
          {!inspect && <div className="board-heading">
            <p className="eyebrow">Board</p>
            <h1>{board?.icon && <span className="board-heading-icon" aria-hidden="true">{board.icon}</span>}{board ? boardLabel(board) : boardLabel({ name: activeBoard })}</h1>
            {board?.description && <p className="board-description">{board.description}</p>}
            {board?.archived && <span className="archived-board-badge">Archived board · read carefully before editing cards</span>}
          </div>}
          <div className="toolbar-actions">
            <button className="quiet" onClick={() => setBoardSettingsOpen(true)} type="button">Board settings</button>
            <button className="quiet" onClick={() => setArchiveOpen(true)} type="button">Archive</button>
            <button className="quiet" onClick={refresh} type="button">Refresh</button>
            {!board?.archived && <button className="primary new-card-button" onClick={() => setEditor('new')} type="button"><span aria-hidden="true">＋</span> New card</button>}
          </div>
        </div>
        {board ? <BoardWorkspace key={board.name} board={board} onSettings={() => setBoardSettingsOpen(true)} onOpen={(_name, card) => setEditor(card)}>
          {focusCard && <section className="focus-card" aria-labelledby="focus-card-title">
            <div className="focus-card-kicker"><span aria-hidden="true">◎</span> Current focus</div>
            <div className="focus-card-content">
              <div>
                <h2 id="focus-card-title">{focusCard.title}</h2>
                {focusCard.description && <p>{focusCard.description}</p>}
                <div className="focus-card-meta"><span>{statusOptions.find((item) => item.value === focusCard.status)?.label}</span><span>{focusCard.assignee || 'Unassigned'}</span>{focusCard.dueDate && <span>Due {focusCard.dueDate}</span>}</div>
              </div>
              <div className="focus-card-actions"><button className="primary" onClick={() => setEditor(focusCard)} type="button">Open focus card</button><button className="quiet" onClick={() => void setFocusCard('')} type="button">Clear focus</button></div>
            </div>
          </section>}
          {board && board.focusCardId && !focusCard && <div className="error-banner" role="status">The selected focus card is no longer active.<button onClick={() => void setFocusCard('')} type="button">Clear focus</button></div>}
          {board && <CardSearch
            query={cardQuery}
            visible={cards.length}
            total={labelFilteredCards.length + archived.length}
            onChange={setCardQuery}
          />}
          {board && <LabelFilter
            board={board}
            active={activeLabels}
            excluded={excludedLabels}
            mode={filterMode}
            onToggleInclude={toggleIncludedLabel}
            onToggleExclude={toggleExcludedLabel}
            onModeChange={(next) => applyLabelFilter(activeLabels, next, excludedLabels)}
            onClear={() => applyLabelFilter([], 'or', [])}
          />}
          <BoardView cards={cards}
            includeDone={!!inspect} selectedCard={selected} focusCardId={board.focusCardId} readOnly={board.archived} onFocus={(card) => void setFocusCard(board.focusCardId === card.id ? '' : card.id)} onMove={moveCard} onOpen={card => card.status === 'done' ? inspect?.(card.id) : setEditor(card)} onBlockedChange={setCardBlocked} />
          {!board.archived && <button aria-label="New card" className="fab-new-card" onClick={() => setEditor('new')} type="button">＋</button>}
        </BoardWorkspace> : <div className="center-screen"><div className="spinner" /></div>}
      </>
    )
  }
  const route = current || strand.last
  return (
    <>
      {route && <Activity mode={current ? 'visible' : 'hidden'}>
        <StrandViews commandBar={current && commandBar} projects={strand.projects} route={route} go={navigateStrand} csrf={session.csrf}
          shell={unified ? {
            favorites: pinned, bindings: strand.bindings, boardData: board,
            board: target && !strand.returning ? (done, selected, inspect) =>
              board?.name === target.name ? renderBoard(done, selected, inspect) : <p role="status">Loading board…</p> : undefined,
            actions: <>
              {target && !target.archived && <button type="button" className="board-favorite-button"
                aria-label={`${target.pinned ? 'Unfavorite' : 'Favorite'} ${boardLabel(target)}`}
                title={canStar ? 'Toggle favorite' : 'Unstar one of your three favorites first'}
                disabled={!canStar || favoriteBusy} aria-pressed={!!target.pinned}
                onClick={() => void setBoardFavorite(target.name, !target.pinned)}>{target.pinned ? '★' : '☆'}</button>}
              {!strand.returning && <button type="button" className="quiet" onClick={() => setBoardDirectoryOpen(true)}>Boards</button>}
            </>,
          } : undefined}
          returnLabel={strand.returning ? 'Return to card' : unified ? '' : 'Boards'} onReturn={() => {
            if (!strand.back() || (!board && !focusMode)) void loadBoards().catch(error => setError(message(error)))
          }} />
      </Activity>}
      <Activity mode={strand.route && (!unified || strand.returning) ? 'hidden' : 'visible'}>
        {showingFocus && focusView}
        <div className={unified || showingFocus ? 'strand-dialogs' : 'app-shell'}>
          {!unified && !showingFocus && <>
            {!current && commandBar}
            <header className="topbar">
              <a className="brand" href={NOTES_BASE} aria-label="Strand home"><span className="brand-mark">A</span><span>Strand</span></a>
              <BoardSelector
                activeBoard={focusMode ? '' : activeBoard}
                boards={boards}
                disabled={favoriteBusy}
                onFavorite={(name, favorite) => void setBoardFavorite(name, favorite)}
                onSelect={(name) => void selectBoard(name, 'push', [], { mode: 'or', excluded: [] })}
              />
              <nav className="board-tabs" aria-label="Pinned boards">
                {strand.start && <button className="strand-tab" type="button" onClick={() => { ++navigationRequest.current; strand.start?.() }}>Strand</button>}
                {[...organizedBoards.pinned, ...(!activeSummary?.pinned && activeSummary && !activeSummary.archived ? [activeSummary] : [])].map((item) => (
                  <button className={!focusMode && item.name === activeBoard ? 'active' : ''} key={item.name} onClick={() => selectBoard(item.name, 'push', [], { mode: 'or', excluded: [] })} type="button">
                    {item.icon && <span className="board-tab-icon" aria-hidden="true">{item.icon}</span>}
                    {boardLabel(item)} <span className="board-count">{Object.values(item.counts).reduce((sum, count) => sum + (count || 0), 0)}</span>
                  </button>
                ))}
                <button className="boards-button" onClick={() => setBoardDirectoryOpen(true)} type="button">Boards <span className="board-count">{organizedBoards.active.length}</span></button>
              </nav>
              <div className="top-actions">
                <button className="quiet" onClick={() => setNewBoardOpen(true)} type="button">New board</button>
              </div>
            </header>
            <main data-dialog-restore tabIndex={-1}>
              {renderBoard()}
            </main>
          </>}
          {error && <div className="error-banner" role="alert">{error}<button onClick={() => setError('')} type="button">Dismiss</button></div>}
          {boardDirectoryOpen && <BoardDirectory
            boards={boards}
            activeBoard={focusMode ? '' : activeBoard}
            onClose={() => setBoardDirectoryOpen(false)}
            onCreate={() => { setBoardDirectoryOpen(false); setNewBoardOpen(true) }}
            onSelect={async (name) => { if (await selectBoard(name, 'push', [], { mode: 'or', excluded: [] })) { strand.pop(); setBoardDirectoryOpen(false) } }}
          />}
          {boardSettingsOpen && board && <BoardSettingsDialog
            board={board}
            canPin={board.pinned || organizedBoards.pinned.length < MAX_FAVORITE_BOARDS}
            onClose={() => setBoardSettingsOpen(false)}
            onDelete={async () => {
              if (!window.confirm(`Permanently delete the empty “${boardLabel(board)}” board? Archived or active cards prevent deletion.`)) return false
              await mutate(`${API_BASE}/boards/${activeBoard}`, 'DELETE')
              const values = await api<BoardSummary[]>(`${API_BASE}/boards`)
              setBoards(values)
              setBoardSettingsOpen(false)
              const next = organizeBoards(values).active[0] || organizeBoards(values).archived[0]
              if (next) await selectBoard(next.name, 'replace', [], { mode: 'or', excluded: [] })
              else {
                setBoard(null)
                setBoardDirectoryOpen(true)
                window.history.replaceState({}, '', `${APP_MOUNT}/`)
              }
              return true
            }}
            onSave={async (input) => {
              const updated = await mutate<BoardData>(`${API_BASE}/boards/${activeBoard}/settings`, 'PATCH', input)
              setBoard(updated)
              await loadBoardCounts()
              setBoardSettingsOpen(false)
              if (shouldLeaveAfterSettingsSave(board.archived, updated.archived)) {
                const next = organizeBoards(await api<BoardSummary[]>(`${API_BASE}/boards`)).active.find((item) => item.name !== updated.name)
                if (next) await selectBoard(next.name, 'replace', [], { mode: 'or', excluded: [] })
                setBoardDirectoryOpen(true)
              }
            }}
          />}
          {archiveOpen && <ArchivePanel board={activeBoard} onClose={() => setArchiveOpen(false)} onRestore={async (card) => {
            await mutate(`${API_BASE}/boards/${activeBoard}/archive/${card.id}/restore`, 'POST', { status: 'triage' })
            await refresh()
          }} />}
          {newBoardOpen && <NewBoardDialog canPin={organizedBoards.pinned.length < MAX_FAVORITE_BOARDS} onClose={() => setNewBoardOpen(false)} onCreate={async (input) => {
            const created = await mutate<BoardData>(`${API_BASE}/boards`, 'POST', input)
            navigationRequest.current++
            setBoards((current) => [...current, boardSummaryFromData(created, {})])
            focusModeRef.current = false
            setFocusMode(false)
            setActiveBoard(created.name)
            setBoard(created)
            setEditor(null)
            setArchiveOpen(false)
            window.history.pushState({}, '', boardPath(created.name))
            strand.pop()
            setNewBoardOpen(false)
          }} />}
          {focusTask && <FocusTaskDialog task={focusTask} notesBase={NOTES_BASE} busy={taskCompleting} error={taskCompletionError} onComplete={(task) => void completeTask(task)} onClose={() => setFocusTask(null)} />}
          {focusEditor && (
            <CardEditor
              key={`${focusEditor.board}:${focusEditor.card.id}`}
              board={focusEditor.board}
              boardTitle={focusBoards.find(b => b.name === focusEditor.board)?.displayName}
              error={error}
              workspace={focusBoards.find(b => b.name === focusEditor.board)?.workspace}
              card={focusEditor.card}
              busy={busy || focusBusy}
              onClose={() => { if (!busy) { setFocusEditor(null); setError('') } }}
              onGraph={strand.fromCard}
              strandProject={boardProject(strand.bindings, strand.projects, focusEditor.board)}
              openOnBoardHref={`${boardPath(focusEditor.board)}#card-${encodeURIComponent(focusEditor.card.id)}`}
              onClearError={() => setError('')}
              onCardChange={applyCard}
              onSave={patch => writeCard({ patch })}
              onComment={comment => writeCard({ comment })}
              onDelete={async () => {
                const target = focusEditorIdentity(focusEditor)
                if (!window.confirm(`Permanently delete “${focusEditor.card.title}”? This cannot be undone.`)) return
                setBusy(true); setError('')
                try {
                  await runFocusEditorMutation({
                    target,
                    request: () => mutate(`${API_BASE}/boards/${target.board}/cards/${target.cardId}`, 'DELETE'),
                    current: () => focusEditorRef.current,
                    applyIfCurrent: () => setFocusEditor((current) => focusEditorMatches(current, target) ? null : current),
                    refresh: refreshFocusData,
                  })
                } catch (caught) { setError(message(caught)) } finally { setBusy(false) }
              }}
              onUpload={async (file) => {
                const target = focusEditorIdentity(focusEditor)
                if (!session) throw new Error('Authentication required')
                const body = new FormData()
                body.append('file', file)
                return api<Attachment>(`${API_BASE}/boards/${target.board}/cards/${target.cardId}/attachments`, {
                  method: 'POST', headers: { 'X-CSRF-Token': session.csrf }, body,
                })
              }}
              onDeleteAttachment={(attachment) => {
                const target = focusEditorIdentity(focusEditor)
                return mutate(`${API_BASE}/boards/${target.board}/cards/${target.cardId}/attachments/${attachment.id}`, 'DELETE')
              }}
              moveBoards={organizedBoards.active.filter((item) => item.name !== focusEditor.board)}
              onMoveBoard={async (destinationBoard) => {
                const target = focusEditorIdentity(focusEditor)
                if (!window.confirm(`Move “${focusEditor.card.title}” from ${displayName(target.board)} to ${displayName(destinationBoard)}?`)) return
                setBusy(true); setError('')
                try {
                  await runFocusEditorMutation({
                    target,
                    request: () => mutate(`${API_BASE}/boards/${target.board}/cards/${target.cardId}/board`, 'POST', { destinationBoard, confirm: true }),
                    current: () => focusEditorRef.current,
                    applyIfCurrent: () => setFocusEditor((current) => focusEditorMatches(current, target) ? null : current),
                    refresh: refreshFocusData,
                  })
                } catch (caught) { setError(message(caught)) } finally { setBusy(false) }
              }}
            />
          )}
          {editor && (
            <CardEditor
              key={`${activeBoard}:${editor === 'new' ? 'new' : editor.id}`}
              board={activeBoard}
              boardTitle={board?.displayName}
              error={error}
              workspace={board?.workspace}
              card={editor === 'new' ? undefined : editor}
              busy={busy}
              readOnly={Boolean(board?.archived)}
              onGraph={strand.fromCard}
              strandProject={boardProject(strand.bindings, strand.projects, activeBoard)}
              onClose={closeCard}
              onClearError={() => setError('')}
              onCardChange={applyCard}
              onSave={async patch => {
                if (editor !== 'new') return writeCard({ patch })
                setBusy(true); setError('')
                try {
                  await mutate(`${API_BASE}/boards/${activeBoard}/cards`, 'POST', patch)
                  closeCard()
                  await refresh()
                  return true
                } catch (caught) { setError(message(caught)); return false } finally { setBusy(false) }
              }}
              onComment={editor === 'new' || board?.archived ? undefined : comment => writeCard({ comment })}
              onDelete={editor === 'new' || board?.archived ? undefined : async () => {
                if (!window.confirm(`Permanently delete “${editor.title}”? This cannot be undone.`)) return
                setBusy(true); setError('')
                try {
                  await mutate(`${API_BASE}/boards/${activeBoard}/cards/${editor.id}`, 'DELETE')
                  closeCard(); await refresh()
                } catch (caught) { setError(message(caught)) } finally { setBusy(false) }
              }}
              onUpload={editor === 'new' || board?.archived ? undefined : async (file) => {
                if (!session) throw new Error('Authentication required')
                const body = new FormData()
                body.append('file', file)
                return api<Attachment>(`${API_BASE}/boards/${activeBoard}/cards/${editor.id}/attachments`, {
                  method: 'POST', headers: { 'X-CSRF-Token': session.csrf }, body,
                })
              }}
              onDeleteAttachment={editor === 'new' || board?.archived ? undefined : async (attachment) => {
                await mutate(`${API_BASE}/boards/${activeBoard}/cards/${editor.id}/attachments/${attachment.id}`, 'DELETE')
              }}
              moveBoards={board?.archived ? [] : organizedBoards.active.filter((item) => item.name !== activeBoard)}
              onMoveBoard={editor === 'new' || board?.archived ? undefined : async (destinationBoard) => {
                if (!window.confirm(`Move “${editor.title}” from ${displayName(activeBoard)} to ${displayName(destinationBoard)}?`)) return
                setBusy(true); setError('')
                try {
                  await mutate(`${API_BASE}/boards/${activeBoard}/cards/${editor.id}/board`, 'POST', { destinationBoard, confirm: true })
                  closeCard()
                  await refresh()
                  setBoards(await api<BoardSummary[]>(`${API_BASE}/boards`))
                } catch (caught) { setError(message(caught)) } finally { setBusy(false) }
              }}
            />
          )}
        </div>
      </Activity>
    </>
  )
}
