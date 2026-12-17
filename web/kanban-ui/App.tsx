import { WorkPanel, WorkContext, useWorkEnabled } from './Work'
import { WorkProjects } from './WorkProject'
import { BoardWorkspace } from './BoardWorkspace'
import { Activity, FormEvent, useContext, useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties } from 'react'
import { BoardView, type Attachment, type Card, type Priority, type Status } from './BoardView'
import { BoardSelector, MAX_FAVORITE_BOARDS } from './BoardSelector.ts'
import {
  allLabelOptions,
  boardFilterURL,
  buildLabelOptions,
  filterCardsByLabels,
  filterSettingsFromSearch,
  type FilterMode,
} from './labels'
import { searchCards } from './cardSearch'
import { FocusNotes } from './FocusNotes'
import { FocusSearch } from './FocusSearch.ts'
import { Markdown } from './MarkdownView'
import { canvasImagesIn, toggleTaskLine } from './markdown'
import { APP_MOUNT, BOARD_MOUNT, KANBAN_MOUNT, NOTES_BASE, PROJECT_PATH, cardIdFromHash } from './mount.ts'
import { canFavoriteBoard, boardFocusCandidate, boardLabel, organizeBoards, selectedFocusCard } from './boardOrganization.ts'
import { applyFavoriteMutation, boardSummaryFromData, shouldLeaveAfterSettingsSave } from './boardUpdates.ts'
import {
  completeFocusTask,
  TaskCompletionError,
  FocusReviewSection,
  FocusTaskDialog,
  FocusTasksSection,
  focusEditorIdentity,
  focusEditorMatches,
  isEditorOperationBusy,
  runFocusDataRefresh,
  runFocusEditorMutation,
  settleFocusData,
  useDialogFocus,
  type TaskGroup,
  type VaultTask,
} from './focusExperience.ts'
import { CardFacts, CardIcon, CardProgress } from './CardSignals'
import { CardCanvas } from './CardCanvas'
import { ArtifactArea, ArtifactJump, useCardArtifacts } from './StrandArtifacts'
import { boardProject } from './strandArtifactSources.ts'
import { cardDraft, cardPatch, checklistPatch, replaceCard, saveCardPatch, type CardPatch } from './cardEdits.ts'
import { CardSections, type CardSection } from './CardSections'
import { ExternalIssues } from './ExternalIssues'
import './styles.css'
import './cards.css'
import './CardEditor.css'
import { StrandViews, type BoardSlot } from './StrandWorkspace'
import { strandPath, strandRoute, type StrandRoute } from './strandViews.ts'
import { useStrandNavigation } from './useStrandNavigation'

interface Session { user: string; csrf: string }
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
interface BoardData extends Omit<BoardSummary, 'counts'> { version: number; cards: Card[] }
interface DispatchRun { id: number; board: string; cardId: string; cardTitle: string; assignee: string; agent?: string; status: string; pid?: number; startedAt: string; outcome?: string; summary?: string; error?: string; cancelRequestedAt?: string }

interface AgentCatalog { agents: string[]; default: string }

const ACTIVE_RUN_STATUSES = ['starting', 'running']
const COMMENT_PAGE_SIZE = 10

const NO_AGENTS: AgentCatalog = { agents: [], default: '' }

// Describes what happens when a card names no agent: the assignee picks one if
// it matches a configured agent, otherwise the catalog default runs.
function defaultAgentLabel(catalog: AgentCatalog, assignee: string): string {
  const matched = catalog.agents.find((name) => name.toLowerCase() === assignee.trim().toLowerCase())
  if (matched) return `Default — from assignee (${matched})`
  return catalog.default ? `Default (${catalog.default})` : 'Default'
}

const statusOptions: Array<{ value: Status; label: string }> = [
  { value: 'triage', label: 'Triage' }, { value: 'backlog', label: 'Backlog' },
  { value: 'ready', label: 'Ready' }, { value: 'in_progress', label: 'In progress' },
  { value: 'verify', label: 'Verify' }, { value: 'done', label: 'Done — archive' },
]

const API_BASE = `${KANBAN_MOUNT}/api`

async function api<T>(url: string, options: RequestInit = {}): Promise<T> {
  const response = await fetch(url, { credentials: 'same-origin', ...options })
  if (!response.ok) {
    // Error bodies are usually {error}, but proxies and empty 401s can
    // return non-JSON; those must not surface as JSON parse errors.
    let message = `Request failed (${response.status})`
    try {
      const value = await response.json()
      if (value?.error) message = value.error
    } catch {
      // keep the status-based message
    }
    throw Object.assign(new Error(message), { status: response.status })
  }
  return (response.status === 204 ? null : await response.json()) as T
}

type Navigate = (path: string) => void
type HistoryMode = 'push' | 'replace' | 'none'

export function App({ navigate = (path) => window.location.assign(path) }: { navigate?: Navigate } = {}) {
  const [session, setSession] = useState<Session | null>()
  const [boards, setBoards] = useState<BoardSummary[]>([])
  const [opening, setOpening] = useState(true)
  const [focusMode, setFocusMode] = useState(() => boardNameFromPath(window.location.pathname) === 'focus')
  const focusModeRef = useRef(focusMode)
  const [focusBoards, setFocusBoards] = useState<BoardData[]>([])
  const [focusTasks, setFocusTasks] = useState<VaultTask[]>([])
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
  const [jobsOpen, setJobsOpen] = useState(false)
  const [archiveOpen, setArchiveOpen] = useState(false)
  const [newBoardOpen, setNewBoardOpen] = useState(false)
  const [boardSettingsOpen, setBoardSettingsOpen] = useState(false)
  const [boardDirectoryOpen, setBoardDirectoryOpen] = useState(false)
  const [agents, setAgents] = useState<AgentCatalog>(NO_AGENTS)
  const [cardQuery, setCardQuery] = useState('')
  const strand = useStrandNavigation(!!session, focusEditor?.card.id || (editor && editor !== 'new' ? editor.id : ''))

  useEffect(() => {
    api<Session>(`${API_BASE}/session`).then((value) => {
	  const next = safeNextPath(window.location.search)
	  if (next) {
		navigate(next)
		return
	  }
      setSession(value)
      // The dispatcher was retired and Amythest serves no /dispatch routes,
      // so asking only produced a 404 in the console on every sign-in. The
      // dispatch UI below is gated on a non-empty catalog and stays hidden;
      // restore this fetch if dispatch ever comes back.
      setAgents(NO_AGENTS)
    }).catch(() => setSession(null))
  }, [])

  useEffect(() => {
    if (!session || !strand.projects) {
      setOpening(true)
      return
    }
    // A failed board list should surface as an error, never as a sign-out.
    void loadBoards(true).catch(err => setError(message(err))).finally(() => setOpening(false))
  }, [session, strand.projects])

  useEffect(() => {
    if (!session) return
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
  }, [session, boards, activeBoard, strand.route, board, focusMode])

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

  async function fetchFocusData(values?: BoardSummary[]) {
    const summaries = values ?? await api<BoardSummary[]>(`${API_BASE}/boards`)
    const active = organizeBoards(summaries).active
    const [boardResults, taskResult] = await Promise.all([
      Promise.allSettled(active.map((item) => api<BoardData>(`${API_BASE}/boards/${item.name}`))),
      api<TaskGroup[]>(`${NOTES_BASE}api/tasks?query=${encodeURIComponent('not done\nsort by priority, due')}`)
        .then((value): PromiseSettledResult<TaskGroup[]> => ({ status: 'fulfilled', value }))
        .catch((reason): PromiseSettledResult<TaskGroup[]> => ({ status: 'rejected', reason })),
    ])
    return { summaries, result: settleFocusData(active, boardResults, taskResult) }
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

  async function completeTask(task: VaultTask) {
    if (!session || focusBusy || busy || taskCompletingRef.current || !focusModeRef.current) return
    const navigation = navigationRequest.current
    taskCompletingRef.current = true
    setTaskCompleting(true)
    setTaskCompletionError('')
    try {
      await completeFocusTask(NOTES_BASE, task, session.csrf)
      if (navigation !== navigationRequest.current || !focusModeRef.current) return
      // Completing a recurring task can insert a line. Reload every version
      // before allowing another completion, including tasks from this note.
      setFocusTasks([])
      await refreshFocusData()
    } catch (caught) {
      if (navigation !== navigationRequest.current || !focusModeRef.current) return
      if (caught instanceof TaskCompletionError && caught.stale) {
        setFocusTasks([])
        await refreshFocusData()
      }
      if (navigation === navigationRequest.current && focusModeRef.current) setTaskCompletionError(message(caught))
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
      setJobsOpen(false)
      const path = `${APP_MOUNT}/focus`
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
    const request = async () => 'comment' in input
      ? { card: await mutate<Card>(path + '/comments', 'POST', { body: input.comment }), conflict: false }
      : saveCardPatch(input.patch, patch => mutate<Card>(path, 'PUT', patch),
        async () => (await api<BoardData>(url, { cache: 'no-store' })).cards.find(item => item.id === card.id))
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

  if (session === undefined || (session && opening && !strand.route)) return <div className="center-screen"><div className="spinner" aria-label="Loading" /></div>
  if (session === null) return <Login onLogin={async (value) => {
	const next = safeNextPath(window.location.search)
	if (next) {
	  navigate(next)
	  return
	}
	setSession(value)
  }} />

  const labelFilteredCards = board
    ? filterCardsByLabels(board.cards, activeLabels, filterMode, excludedLabels)
    : []
  const visibleCards = searchCards(labelFilteredCards, cardQuery)
  const organizedBoards = organizeBoards(boards)
  const activeSummary = boards.find((item) => item.name === activeBoard)
  const focusCard = board ? selectedFocusCard(board.cards, board.focusCardId) : undefined

  const aliases = new Map([...strand.bindings].map(([project, name]) => [name, project]))
  const alias = aliases.get(activeBoard) || (focusMode ? aliases.values().next().value : undefined)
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
  const focusView = <FocusView
          boards={focusBoards}
          busy={focusBusy || taskCompleting}
          tasks={focusTasks}
          taskError={[focusTaskError, taskCompletionError].filter(Boolean).join(' ')}
          onOpen={(name, card) => { if (!focusBusy && !busy) setFocusEditor({ board: name, card }) }}
          onOpenTask={(task) => { if (!focusBusy && !busy && !taskCompletingRef.current) { setTaskCompletionError(''); setFocusTask(task) } }}
          onCompleteTask={(task) => void completeTask(task)}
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
            {board && agents.agents.length > 0 && <label className="dispatch-toggle"><input aria-label="Dispatch Ready cards assigned to an agent" type="checkbox" checked={board.dispatchEnabled} onChange={async (event) => { try { setBoard(await mutate<BoardData>(`${API_BASE}/boards/${activeBoard}/settings`, 'PUT', { dispatchEnabled: event.target.checked })) } catch (caught) { setError(message(caught)) } }} /> Dispatch Ready cards assigned to an agent <small>{board.dispatchEnabled ? 'Eligible Ready cards may launch.' : 'Dispatch is off; no cards will launch.'}</small></label>}
            <button className="quiet" onClick={() => setBoardSettingsOpen(true)} type="button">Board settings</button>
            <button className="quiet" onClick={() => setArchiveOpen(true)} type="button">Archive</button>
            {agents.agents.length > 0 && <button className="quiet" onClick={() => setJobsOpen(true)} type="button">Jobs</button>}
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
      <StrandViews projects={strand.projects} route={route} go={navigateStrand} csrf={session.csrf}
        shell={unified ? {
          favorites: pinned, bindings: strand.bindings, boardData: board,
          focus: showingFocus ? focusView : undefined,
          onFocus: () => {
            if (strand.returning) { window.open(APP_MOUNT + '/focus', '_blank', 'noopener'); return }
            if (!showingFocus) void loadFocusView().then(ok => { if (ok) strand.pop() })
          },
          board: target && !strand.returning ? (done, selected, inspect) =>
            board?.name === target.name ? renderBoard(done, selected, inspect) : <p role="status">Loading board…</p> : undefined,
          actions: <>
            {target && !target.archived && <button type="button" className="board-favorite-button"
              aria-label={`${target.pinned ? 'Unfavorite' : 'Favorite'} ${boardLabel(target)}`}
              title={canStar ? 'Toggle favorite' : 'Unstar one of your three favorites first'}
              disabled={!canStar || favoriteBusy} aria-pressed={!!target.pinned}
              onClick={() => void setBoardFavorite(target.name, !target.pinned)}>{target.pinned ? '★' : '☆'}</button>}
            {!strand.returning && <button type="button" className="quiet" onClick={() => setBoardDirectoryOpen(true)}>Boards</button>}
            <div className="strand-account">
              <a href={NOTES_BASE}>↑ Notes</a>
              <button className="quiet" type="button" onClick={logout}>Sign out</button>
            </div>
          </>,
        } : undefined}
        returnLabel={strand.returning ? 'Return to card' : unified ? '' : 'Boards'} onReturn={() => {
          if (!strand.back() || (!board && !focusMode)) void loadBoards().catch(error => setError(message(error)))
        }} />
    </Activity>}
    <Activity mode={strand.route && (!unified || strand.returning) ? 'hidden' : 'visible'}>
    <div className={unified ? 'strand-dialogs' : 'app-shell'}>
      {!unified && <>
      <header className="topbar">
        <div className="brand"><span className="brand-mark">A</span><span>Strand</span></div>
        <BoardSelector
          activeBoard={focusMode ? '' : activeBoard}
          boards={boards}
          disabled={favoriteBusy}
          onFavorite={(name, favorite) => void setBoardFavorite(name, favorite)}
          onSelect={(name) => void selectBoard(name, 'push', [], { mode: 'or', excluded: [] })}
        />
        <nav className="board-tabs" aria-label="Pinned boards">
          <button className={focusMode ? 'active focus-tab' : 'focus-tab'} onClick={() => void loadFocusView()} type="button"><span aria-hidden="true">◎</span> Focus</button>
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
          <a className="notes-home-link" href={NOTES_BASE} aria-label="Up to Notes" title="Up to Notes">↑ Notes</a>
          <button className="quiet" onClick={logout} type="button">Sign out</button>
        </div>
      </header>
      <main data-dialog-restore tabIndex={-1}>
        {focusMode ? focusView : renderBoard()}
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
      {jobsOpen && <JobsPanel board={activeBoard} onClose={() => setJobsOpen(false)} onCancel={(id) => mutate<DispatchRun>(`${API_BASE}/dispatch/runs/${id}/cancel`, 'POST')} />}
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
        setJobsOpen(false)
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
          agents={agents}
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
          agents={agents}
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

function FocusView({ boards, tasks, taskError, busy, onOpen, onOpenTask, onCompleteTask, onRefresh }: {
  boards: BoardData[]
  tasks: VaultTask[]
  taskError: string
  busy: boolean
  onOpen: (board: string, card: Card) => void
  onOpenTask: (task: VaultTask) => void
  onCompleteTask: (task: VaultTask) => void
  onRefresh: () => void
}) {
  const [query, setQuery] = useState('')
  const [refresh, setRefresh] = useState(0)
  const candidates = boards.map((board) => ({
    board,
    staleFocus: Boolean(board.focusCardId && !board.cards.some((card) => card.id === board.focusCardId)),
    ...boardFocusCandidate(board.cards, board.focusCardId),
  }))
  const ranked = candidates.filter((item): item is typeof item & { card: Card } => Boolean(item.card)).slice().sort(compareFocusCandidates)
  const overall = ranked[0]
  return <section className="focus-page" aria-labelledby="focus-page-title">
    <header className="focus-page-header">
      <div><p className="eyebrow">Across active boards</p><h1 id="focus-page-title">Focus</h1><p>Selected focus cards come first. Suggestions leave your priorities unchanged.</p></div>
      <button className="quiet" disabled={busy} onClick={() => { setRefresh(v => v + 1); onRefresh() }} type="button">{busy ? 'Refreshing…' : 'Refresh'}</button>
    </header>
    <FocusSearch query={query} onChange={setQuery} notesBase={NOTES_BASE} boards={boards} tasks={tasks} busy={busy} taskError={taskError} onOpen={onOpen} onOpenTask={onOpenTask} onCompleteTask={onCompleteTask} />
    {!query.trim() && <>
    <FocusNotes refresh={refresh}>
      <FocusTasksSection tasks={tasks} busy={busy} error={taskError} onOpen={onOpenTask} onComplete={onCompleteTask} />
    </FocusNotes>
    {busy && boards.length === 0 ? <div className="center-screen"><div className="spinner" aria-label="Loading focus" /></div> : <>
      {overall ? <article className="overall-focus" style={overall.board.color ? { '--board-color': overall.board.color } as CSSProperties : undefined}>
        <div className="focus-card-kicker"><span aria-hidden="true">◎</span> Overall priority · {overall.explicit ? 'Selected focus' : 'Suggested next'}</div>
        <div className="focus-card-content"><div><p className="focus-board-name">{overall.board.icon} {boardLabel(overall.board)}</p><h2>{overall.card.title}</h2><FocusMeta card={overall.card} /></div><button className="primary" disabled={busy} onClick={() => void onOpen(overall.board.name, overall.card)} type="button">Open card</button></div>
      </article> : <div className="focus-empty"><h2>No executable focus candidates</h2><p>Select a focus card on a board, or add unblocked active work.</p></div>}
      <div className="focus-board-grid">
        {candidates.map((item) => <article className="board-focus-tile" key={item.board.name} style={item.board.color ? { '--board-color': item.board.color } as CSSProperties : undefined}>
          <header><span className="board-directory-icon">{item.board.icon || '▦'}</span><div><h2>{boardLabel(item.board)}</h2><span>{item.explicit ? 'Selected focus' : item.staleFocus ? 'Selected focus missing · Suggested next' : item.card ? 'Suggested next' : 'No candidate'}</span></div></header>
          {item.card ? <><h3>{item.card.title}</h3>{item.card.description && <p>{item.card.description}</p>}<FocusMeta card={item.card} /><button className="quiet" disabled={busy} onClick={() => void onOpen(item.board.name, item.card as Card)} type="button">Open on {boardLabel(item.board)}</button></> : <p className="muted">No explicit focus and no unblocked active card to suggest.</p>}
        </article>)}
      </div>
    </>}
    <FocusReviewSection boards={boards} busy={busy} onOpen={onOpen} />
    <WorkProjects boards={boards} onOpen={onOpen} />
    </>}
  </section>
}

function FocusMeta({ card }: { card: Card }) {
  return <div className="focus-card-meta"><span className={`priority-badge ${card.priority || 'p2'}`}>{(card.priority || 'p2').toUpperCase()}</span><span>{statusOptions.find((item) => item.value === card.status)?.label}</span><span>{card.assignee || 'Unassigned'}</span>{card.blocked && <span>Blocked</span>}{card.dueDate && <span>Due {card.dueDate}</span>}</div>
}

function compareFocusCandidates(left: { board: BoardData; card: Card; explicit: boolean }, right: { board: BoardData; card: Card; explicit: boolean }): number {
  if (left.explicit !== right.explicit) return left.explicit ? -1 : 1
  const priority = { p0: 0, p1: 1, p2: 2, p3: 3 }
  const priorityDifference = priority[left.card.priority || 'p2'] - priority[right.card.priority || 'p2']
  if (priorityDifference !== 0) return priorityDifference
  const leftDue = left.card.dueDate || '9999-12-31'
  const rightDue = right.card.dueDate || '9999-12-31'
  if (leftDue !== rightDue) return leftDue.localeCompare(rightDue)
  return left.board.sortOrder - right.board.sortOrder || boardLabel(left.board).localeCompare(boardLabel(right.board))
}

function CardSearch({ query, visible, total, onChange }: {
  query: string
  visible: number
  total: number
  onChange: (query: string) => void
}) {
  const searching = query.trim().length > 0
  return <div className="card-search">
    <label>
      <span className="eyebrow">Search cards</span>
      <input
        aria-label="Search cards"
        maxLength={200}
        onChange={(event) => onChange(event.target.value)}
        placeholder="Title, description, assignee, label, milestone…"
        type="search"
        value={query}
      />
    </label>
    {searching && <span className={`card-search-result${visible === 0 ? ' empty' : ''}`} role="status">
      {visible} of {total} card{total === 1 ? '' : 's'}
    </span>}
    {searching && <button className="quiet" onClick={() => onChange('')} type="button">Clear search</button>}
  </div>
}

function LabelFilter({ board, active, excluded, mode, onToggleInclude, onToggleExclude, onModeChange, onClear }: {
  board: BoardData
  active: string[]
  excluded: string[]
  mode: FilterMode
  onToggleInclude: (label: string) => void
  onToggleExclude: (label: string) => void
  onModeChange: (mode: FilterMode) => void
  onClear: () => void
}) {
  const [expanded, setExpanded] = useState(false)
  const [query, setQuery] = useState('')
  const allOptions = allLabelOptions(board.cards)
  const totalLabels = allOptions.length
  const visible = expanded || query
    ? buildLabelOptions(board.cards, active, excluded, Number.MAX_SAFE_INTEGER)
    : buildLabelOptions(board.cards, active, excluded, 12)
  const needle = query.trim().toLowerCase()
  const options = needle ? visible.filter((option) => option.label.includes(needle)) : visible
  if (totalLabels === 0 && active.length === 0 && excluded.length === 0) return null
  const matches = filterCardsByLabels(board.cards, active, mode, excluded).length
  const filtering = active.length > 0 || excluded.length > 0
  return <section className="label-filter" aria-label="Card label filters">
    <div className="label-filter-heading">
      <div>
        <span className="eyebrow">Labels</span>
        <span className="muted label-summary">Useful labels first · {totalLabels} total</span>
      </div>
      <div className="label-filter-actions">
        {active.length > 1 && <div className="filter-mode" aria-label="Label match mode" role="group">
          <button aria-pressed={mode === 'or'} onClick={() => onModeChange('or')} type="button">Any</button>
          <button aria-pressed={mode === 'and'} onClick={() => onModeChange('and')} type="button">All</button>
        </div>}
        {totalLabels > 12 && <button className="quiet" onClick={() => { setExpanded((current) => !current); setQuery('') }} type="button">{expanded ? 'Show top labels' : `More labels (${totalLabels - 12})`}</button>}
        {filtering && <button className="quiet" onClick={onClear} type="button">Clear filter</button>}
      </div>
    </div>
    {(expanded || query) && <input aria-label="Search labels" className="label-search" maxLength={32} placeholder="Search labels…" type="search" value={query} onChange={(event) => setQuery(event.target.value)} />}
    <div className="label-options">
      {options.map(({ label, count }) => {
        const selected = active.includes(label)
        const omitted = excluded.includes(label)
        return <span className={`label-option${selected ? ' included' : ''}${omitted ? ' excluded' : ''}`} key={label}>
          <button
            aria-label={`Include ${label} (${count} ${count === 1 ? 'card' : 'cards'})`}
            aria-pressed={selected}
            className="label-main"
            onClick={() => onToggleInclude(label)}
            type="button"
          >{label} <strong>{count}</strong></button>
          <button aria-label={`Exclude ${label}`} aria-pressed={omitted} className="label-exclude" onClick={() => onToggleExclude(label)} title={`Exclude ${label}`} type="button">−</button>
        </span>
      })}
      {options.length === 0 && <span className="muted">No labels match “{query}”.</span>}
    </div>
    {filtering && <div className={`filter-result${matches === 0 ? ' empty' : ''}`} role="status">
      {matches === 0 ? 'No cards match this filter.' : `${matches} of ${board.cards.length} cards`}
      {active.length > 0 && <span> Included ({mode === 'or' ? 'any' : 'all'}): {active.join(', ')}</span>}
      {excluded.length > 0 && <span> Excluded: {excluded.join(', ')}</span>}
    </div>}
  </section>
}

interface BoardFormInput {
  name: string
  displayName: string
  description: string
  workspace: string
  icon: string
  color: string
  sortOrder: number
  pinned: boolean
}

type BoardSettingsInput = Omit<BoardFormInput, 'name'> & { archived: boolean }

function NewBoardDialog({ canPin, onClose, onCreate }: { canPin: boolean; onClose: () => void; onCreate: (input: BoardFormInput) => Promise<void> }) {
  const [name, setName] = useState('')
  const [displayNameValue, setDisplayNameValue] = useState('')
  const [description, setDescription] = useState('')
  const [workspace, setWorkspace] = useState('')
  const [icon, setIcon] = useState('')
  const [color, setColor] = useState('')
  const [pinned, setPinned] = useState(canPin)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  return <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose() }}>
    <section className="modal compact-modal board-form-modal" role="dialog" aria-modal="true" aria-labelledby="new-board-title">
      <header><div><p className="eyebrow">Strand</p><h2 id="new-board-title">Create new board</h2></div><button className="icon-button" onClick={onClose} aria-label="Close" type="button">×</button></header>
      <form onSubmit={async (event) => {
        event.preventDefault()
        if (name.trim() === 'focus') { setError('“focus” is reserved for the global Focus view.'); return }
        setBusy(true); setError('')
        try { await onCreate({ name, displayName: displayNameValue, description, workspace, icon, color, sortOrder: 0, pinned }) } catch (caught) { setError(message(caught)) } finally { setBusy(false) }
      }}>
        {error && <div className="form-error" role="alert">{error}</div>}
        <div className="form-grid board-identity-grid">
          <label>Board slug<input autoFocus maxLength={64} pattern="[a-z0-9][a-z0-9-]{0,63}" placeholder="new-project" required value={name} onChange={(event) => setName(event.target.value)} /></label>
          <label>Display name<input maxLength={80} placeholder="New project" value={displayNameValue} onChange={(event) => setDisplayNameValue(event.target.value)} /></label>
        </div>
        <p className="hint">The slug is permanent. The display name can change later.</p>
        <WorkspaceSetting value={workspace} onChange={setWorkspace} />
        <label>Description<textarea maxLength={500} placeholder="What belongs on this board?" rows={3} value={description} onChange={(event) => setDescription(event.target.value)} /></label>
        <div className="form-grid board-appearance-grid">
          <label>Icon<input maxLength={32} placeholder="🚀 or short text" value={icon} onChange={(event) => setIcon(event.target.value)} /></label>
          <label>Color<input maxLength={7} pattern="#[0-9A-Fa-f]{6}" placeholder="#8b5cf6" value={color} onChange={(event) => setColor(event.target.value)} /></label>
        </div>
        <label className="checkbox-row"><input checked={pinned} disabled={!canPin && !pinned} onChange={(event) => setPinned(event.target.checked)} type="checkbox" /> Favorite this board</label>
        {!canPin && <p className="hint">You can favorite up to {MAX_FAVORITE_BOARDS} boards. Unfavorite one to make room.</p>}
        <div className="modal-actions"><button className="quiet" onClick={onClose} type="button">Cancel</button><button className="primary" disabled={busy} type="submit">{busy ? 'Creating…' : 'Create board'}</button></div>
      </form>
    </section>
  </div>
}

function BoardSettingsDialog({ board, canPin, onClose, onSave, onDelete }: { board: BoardData; canPin: boolean; onClose: () => void; onSave: (input: BoardSettingsInput) => Promise<void>; onDelete: () => Promise<boolean> }) {
  const [displayNameValue, setDisplayNameValue] = useState(board.displayName)
  const [description, setDescription] = useState(board.description || '')
  const [workspace, setWorkspace] = useState(board.workspace || '')
  const [icon, setIcon] = useState(board.icon || '')
  const [color, setColor] = useState(board.color || '')
  const [sortOrder, setSortOrder] = useState(board.sortOrder)
  const [pinned, setPinned] = useState(board.pinned)
  const [archived, setArchived] = useState(board.archived)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  return <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose() }}>
    <section className="modal compact-modal board-form-modal" role="dialog" aria-modal="true" aria-labelledby="board-settings-title">
      <header><div><p className="eyebrow">{board.name}</p><h2 id="board-settings-title">Board settings</h2></div><button className="icon-button" onClick={onClose} aria-label="Close" type="button">×</button></header>
      <form onSubmit={async (event) => {
        event.preventDefault()
        if (!board.archived && archived && !window.confirm(`Archive the “${boardLabel(board)}” board? Its cards remain intact and the board can be restored later.`)) return
        setBusy(true); setError('')
        try { await onSave({ displayName: displayNameValue, description, workspace, icon, color, sortOrder, pinned, archived }) } catch (caught) { setError(message(caught)); setBusy(false) }
      }}>
        {error && <div className="form-error" role="alert">{error}</div>}
        <label>Display name<input autoFocus maxLength={80} required value={displayNameValue} onChange={(event) => setDisplayNameValue(event.target.value)} /></label>
        <WorkspaceSetting value={workspace} onChange={setWorkspace} />
        <label>Description<textarea maxLength={500} rows={3} value={description} onChange={(event) => setDescription(event.target.value)} /></label>
        <div className="form-grid board-appearance-grid">
          <label>Icon<input maxLength={32} placeholder="🚀 or short text" value={icon} onChange={(event) => setIcon(event.target.value)} /></label>
          <label>Color<input maxLength={7} pattern="#[0-9A-Fa-f]{6}" placeholder="#8b5cf6" value={color} onChange={(event) => setColor(event.target.value)} /></label>
          <label>Sort order<input max={10000} min={-10000} type="number" value={sortOrder} onChange={(event) => setSortOrder(Number(event.target.value))} /></label>
        </div>
        <label className="checkbox-row"><input checked={pinned} disabled={!canPin && !pinned} onChange={(event) => setPinned(event.target.checked)} type="checkbox" /> Favorite this board</label>
        {!canPin && <p className="hint">You can favorite up to {MAX_FAVORITE_BOARDS} boards. Unfavorite one to make room.</p>}
        <label className={`checkbox-row archive-board-toggle${archived ? ' on' : ''}`}><input checked={archived} onChange={(event) => setArchived(event.target.checked)} type="checkbox" /> {archived ? 'Board is archived' : 'Archive this board'}</label>
        <p className="hint">Archiving is the normal lifecycle. Permanent deletion succeeds only when both the active board and its archive are empty.</p>
        <div className="modal-actions"><button className="danger-link" disabled={busy} onClick={async () => { setBusy(true); setError(''); try { if (!await onDelete()) setBusy(false) } catch (caught) { setError(message(caught)); setBusy(false) } }} type="button">Delete empty board…</button><span className="actions-spacer" /><button className="quiet" onClick={onClose} type="button">Cancel</button><button className="primary" disabled={busy} type="submit">{busy ? 'Saving…' : 'Save settings'}</button></div>
      </form>
    </section>
  </div>
}

function WorkspaceSetting({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  const { data } = useContext(WorkContext)
  const projects = [...new Set([...(data?.projects || []), ...(value ? [value] : [])])]
  return <><label>Herdr workspace<select value={value} onChange={e => onChange(e.target.value)}><option value="">No linked workspace</option>{projects.map(p => <option key={p} value={p}>{p}</option>)}</select></label>
    <p className="hint">Selecting this board also selects this workspace for Project and Unassigned output. This link is shared across browsers.</p></>
}

function BoardDirectory({ boards, activeBoard, onClose, onCreate, onSelect }: { boards: BoardSummary[]; activeBoard: string; onClose: () => void; onCreate: () => void; onSelect: (name: string) => Promise<void> }) {
  const organized = organizeBoards(boards)
  return <div className="modal-backdrop" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose() }}>
    <section className="modal board-directory" role="dialog" aria-modal="true" aria-labelledby="board-directory-title">
      <header><div><p className="eyebrow">Workspace</p><h2 id="board-directory-title">Boards</h2></div><div className="header-actions"><button className="primary" onClick={onCreate} type="button">New board</button><button className="icon-button" onClick={onClose} aria-label="Close" type="button">×</button></div></header>
      <div className="board-directory-list">
        {organized.active.map((item) => <button className={`board-directory-item${item.name === activeBoard ? ' active' : ''}`} key={item.name} onClick={() => void onSelect(item.name)} type="button">
          <span className="board-directory-icon" style={item.color ? { borderColor: item.color, color: item.color } : undefined}>{item.icon || '▦'}</span>
          <span><strong>{boardLabel(item)}</strong>{item.description && <small>{item.description}</small>}<small>{Object.values(item.counts).reduce((sum, count) => sum + (count || 0), 0)} active cards · {item.pinned ? 'Pinned' : 'Not pinned'}</small></span>
        </button>)}
      </div>
      {organized.archived.length > 0 && <details className="archived-boards"><summary>Archived boards ({organized.archived.length})</summary><div className="board-directory-list">{organized.archived.map((item) => <button className="board-directory-item archived" key={item.name} onClick={() => void onSelect(item.name)} type="button"><span className="board-directory-icon">{item.icon || '▦'}</span><span><strong>{boardLabel(item)}</strong><small>{item.description || 'Archived board'}</small></span></button>)}</div></details>}
    </section>
  </div>
}

function ArchivePanel({ board, onClose, onRestore }: { board: string; onClose: () => void; onRestore: (card: Card) => Promise<void> }) {
  const [query, setQuery] = useState('')
  const [cards, setCards] = useState<Card[]>([])
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      api<Card[]>(`${API_BASE}/boards/${board}/archive?q=${encodeURIComponent(query)}&limit=100`, { signal: controller.signal })
        .then((value) => { if (!controller.signal.aborted) { setCards(value); setError('') } })
        .catch((caught) => { if (!controller.signal.aborted) setError(message(caught)) })
    }, query ? 180 : 0)
    return () => {
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [board, query])
  return <div className="modal-backdrop"><section className="modal archive-panel" role="dialog" aria-modal="true" aria-labelledby="archive-title"><header><div><p className="eyebrow">{displayName(board)} board</p><h2 id="archive-title">Archive</h2></div><button className="icon-button" onClick={onClose} aria-label="Close" type="button">×</button></header><label>Search archived cards<input aria-label="Search archived cards" maxLength={200} role="searchbox" value={query} onChange={(event) => setQuery(event.target.value)} /></label>{error && <div className="form-error" role="alert">{error}</div>}{cards.length === 0 ? <p className="muted">No archived cards match.</p> : cards.map((card) => <article className="job" key={card.id}><div><strong>{card.title}</strong>{card.labels.map((label) => <span className="label" key={label}>{label}</span>)}</div>{card.description && <p>{card.description}</p>}<p>Created {new Date(card.createdAt).toLocaleDateString()} · Updated {new Date(card.updatedAt).toLocaleDateString()} · Archived {card.doneAt ? new Date(card.doneAt).toLocaleDateString() : 'unknown'}</p><button aria-label={`Restore ${card.title}`} className="primary" disabled={busy === card.id} onClick={async () => { setBusy(card.id); setError(''); try { await onRestore(card); setCards((current) => current.filter((item) => item.id !== card.id)) } catch (caught) { setError(message(caught)) } finally { setBusy('') } }} type="button">{busy === card.id ? 'Restoring…' : 'Restore to Triage'}</button></article>)}</section></div>
}

function JobsPanel({ board, onClose, onCancel }: { board: string; onClose: () => void; onCancel: (id: number) => Promise<DispatchRun> }) {
  const [runs, setRuns] = useState<DispatchRun[]>([])
  const [logs, setLogs] = useState<Record<number, string>>({})
  const [busy, setBusy] = useState(0)
  const [error, setError] = useState('')
  const load = () => api<DispatchRun[]>(`${API_BASE}/dispatch/runs?board=${encodeURIComponent(board)}&limit=100`)
  useEffect(() => {
    let active = true
    const refresh = () => load().then((value) => { if (active) setRuns(value) }).catch(() => {})
    void refresh()
    const timer = window.setInterval(refresh, 5000)
    return () => { active = false; window.clearInterval(timer) }
  }, [board])
  // Active runs auto-tail so a running job shows progress without a click.
  useEffect(() => {
    let active = true
    const tail = () => {
      for (const run of runs.filter((item) => ACTIVE_RUN_STATUSES.includes(item.status))) {
        void api<{ log: string }>(`${API_BASE}/dispatch/runs/${run.id}/log?tail=200000`)
          .then((value) => { if (active) setLogs((current) => (current[run.id] === undefined ? current : { ...current, [run.id]: value.log })) })
          .catch(() => {})
      }
    }
    const timer = window.setInterval(tail, 5000)
    return () => { active = false; window.clearInterval(timer) }
  }, [runs])
  async function stop(run: DispatchRun) {
    if (!window.confirm(`Stop the worker for "${run.cardTitle}"? The card returns to Backlog and partial work stays on the review branch.`)) return
    setBusy(run.id); setError('')
    try { await onCancel(run.id); setRuns(await load()) } catch (caught) { setError(message(caught)) } finally { setBusy(0) }
  }
  return <div className="modal-backdrop"><section className="modal jobs-panel" role="dialog" aria-modal="true" aria-labelledby="jobs-title">
    <header><h2 id="jobs-title">Jobs</h2><button className="icon-button" onClick={onClose} aria-label="Close" type="button">×</button></header>
    {error && <div className="form-error" role="alert">{error}</div>}
    {runs.length === 0 ? <p className="muted">No dispatch runs for this board.</p> : runs.map((run) => {
      const active = ACTIVE_RUN_STATUSES.includes(run.status)
      return <article className="job" key={run.id}>
        <div><strong>{run.cardTitle}</strong> <span className={`job-status ${run.status}`}>{run.status}</span>{run.cancelRequestedAt && active && <span className="job-status cancelling"> stopping…</span>}</div>
        <p>{run.assignee}{run.agent ? ` · ${run.agent}` : ''}{run.pid ? ` · PID ${run.pid}` : ''} · {new Date(run.startedAt).toLocaleString()}{active && ` · ${elapsed(run.startedAt)} elapsed`}</p>
        {(run.outcome || run.error) && <p>{run.outcome || run.error}</p>}
        <button className="quiet" type="button" onClick={async () => { const value = await api<{ log: string }>(`${API_BASE}/dispatch/runs/${run.id}/log?tail=200000`); setLogs((current) => ({ ...current, [run.id]: value.log })) }}>{logs[run.id] === undefined ? 'View log' : 'Refresh log'}</button>
        {active && <button aria-label={`Stop ${run.cardTitle}`} className="danger" disabled={busy === run.id} onClick={() => stop(run)} type="button">{busy === run.id ? 'Stopping…' : 'Stop'}</button>}
        {logs[run.id] !== undefined && <pre>{logs[run.id]}</pre>}
      </article>
    })}
  </section></div>
}

function elapsed(startedAt: string): string {
  const seconds = Math.max(0, Math.floor((Date.now() - new Date(startedAt).getTime()) / 1000))
  if (seconds < 60) return `${seconds}s`
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m`
  return `${Math.floor(seconds / 3600)}h ${Math.floor((seconds % 3600) / 60)}m`
}

function Login({ onLogin }: { onLogin: (session: Session) => Promise<void> }) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  async function submit(event: FormEvent) {
    event.preventDefault(); setBusy(true); setError('')
    try { await onLogin(await api<Session>(`${API_BASE}/login`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ username, password }) })) }
    catch (caught) { setError(message(caught)) } finally { setBusy(false) }
  }
  return (
    <div className="login-page">
      <form className="login-card" onSubmit={submit}>
        <span className="brand-mark large">A</span>
        <p className="eyebrow">Private workspace</p>
        <h1>Strand</h1>
        <p className="muted">Sign in to manage the note-backed boards.</p>
        {error && <div className="form-error" role="alert">{error}</div>}
        <label>Username<input autoComplete="username" value={username} onChange={(event) => setUsername(event.target.value)} /></label>
        <label>Password<input autoComplete="current-password" type="password" value={password} onChange={(event) => setPassword(event.target.value)} /></label>
        <button className="primary full" disabled={busy} type="submit">{busy ? 'Signing in…' : 'Sign in'}</button>
      </form>
    </div>
  )
}

export function CardEditor({ card, board, boardTitle, error, workspace, busy, agents, readOnly = false, openOnBoardHref, strandProject,
  onGraph, onClose, onClearError, onCardChange, onSave, onDelete, onComment, onUpload, onDeleteAttachment, moveBoards, onMoveBoard }: {
  card?: Card; board: string; boardTitle?: string; error: string; workspace?: string; busy: boolean; agents: AgentCatalog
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
  const newestComments = [...(card?.comments || [])].reverse().sort((a, b) => Date.parse(b.createdAt) - Date.parse(a.createdAt))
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
                      disabled={readOnly || operationBusy}
                      onClick={() => setDraft({ ...draft, blocked: !blocked })}
                      title="Blocked cards have a red border. Automation skips them after you save."
                      type="button"
                    ><CardIcon name="block" size={14} /> Blocked</button>
                  </div>
                  <div className="property-pair">
                    <label>Status<select value={status} onChange={event => setDraft({ ...draft, status: event.target.value as Status })}>
                      {statusOptions.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
                    </select></label>
                    <label>Priority<select aria-label="Priority" value={priority} onChange={event => setDraft({ ...draft, priority: event.target.value as Priority })}>
                      <option value="p0">P0 · Critical</option><option value="p1">P1 · High</option>
                      <option value="p2">P2 · Normal</option><option value="p3">P3 · Low</option>
                    </select></label>
                  </div>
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
                  {onUpload && <button type="button" className="attach-file" disabled={operationBusy || attachments.length >= 10}
                    aria-expanded={attachOpen} onClick={() => { setAttachmentFile(null); setAttachmentError(''); setAttachOpen(!attachOpen) }}>
                    <CardIcon name="file" />{attachOpen ? 'Cancel' : 'Attach file'}
                  </button>}
                </div>
                {attachments.length > 0 && <ul>{attachments.map((attachment) => <li key={attachment.id}>
                  <div><a aria-label={`Download ${attachment.filename}`} href={`${API_BASE}/boards/${board}/cards/${card.id}/attachments/${attachment.id}`}>{attachment.filename}</a><span>{formatBytes(attachment.size)}</span></div>
                  {onDeleteAttachment && <button aria-label={`Delete ${attachment.filename}`} className="quiet" disabled={operationBusy} onClick={async () => {
                    if (operationBusy) return
                    resumeFocus.current = dialogRef.current?.querySelector('.attach-file') ?? null
                    setAttachmentBusy(attachment.id); setAttachmentError('')
                    try { await onDeleteAttachment(attachment); onCardChange({ ...card, attachments: attachments.filter(item => item.id !== attachment.id) }) }
                    catch (caught) { setAttachmentError(message(caught)) } finally { setAttachmentBusy('') }
                  }} type="button">Delete</button>}
                </li>)}</ul>}
                {attachmentError && <div className="form-error" role="alert">{attachmentError}</div>}
                {onUpload && attachOpen && <form className="attachment-upload" onSubmit={async (event) => {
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
          {editing && card && (onDelete || (onMoveBoard && moveBoards.length > 0)) && <details className="card-actions edit-extra">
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

function displayName(name: string) { return name.charAt(0).toUpperCase() + name.slice(1).replaceAll('-', ' ') }
// The done-date uses the browser's local calendar day, matching what the user
// sees; toISOString() would shift the date near midnight for non-UTC users.
function localDateStamp() {
  const now = new Date()
  return `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`
}
function message(error: unknown) { return error instanceof Error ? error.message : 'Something went wrong' }
function formatBytes(size: number) {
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
