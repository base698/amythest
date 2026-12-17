// Package server wires the HTTP routes for the notes site, APIs, kanban,
// and MCP endpoint. Handlers never touch the filesystem or database
// directly; they go through the vault/index/tasks/bases/kanban stores.
package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/base698/amythest/internal/bases"
	"github.com/base698/amythest/internal/canvas"
	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/index"
	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/kanban/httpapi"
	"github.com/base698/amythest/internal/logging"
	"github.com/base698/amythest/internal/markdown"
	"github.com/base698/amythest/internal/mcp"
	"github.com/base698/amythest/internal/presentation"
	"github.com/base698/amythest/internal/share"
	"github.com/base698/amythest/internal/tasks"
	"github.com/base698/amythest/internal/vault"
	"github.com/base698/amythest/internal/work"
	"github.com/base698/amythest/web"
)

type Server struct {
	work   *work.Store
	cfg    config.Config
	tmpl   *template.Template
	mux    *http.ServeMux
	engine *markdown.Engine
	db     *index.DB

	vault atomic.Pointer[vault.Vault]
	tree  atomic.Pointer[treeNode]

	rescanMu    sync.Mutex
	taskWriteMu sync.Mutex

	ready      readiness
	indexReady atomic.Bool
	handler    http.Handler       // mux, wrapped by the auth guard and gzip
	baseCtx    context.Context    // lifetime ctx for background workers (JWKS refresh, reconciles)
	baseCancel context.CancelFunc // cancels baseCtx during Close
	bgWG       sync.WaitGroup     // tracks background reconcile & share plugin goroutines
	shareSem   chan struct{}       // bounds concurrent share plugin runs

	// Coalescing state for scheduleFullReconcile. reconcileDelay is the quiet
	// period before a background pass; zero means the default (tests shorten it).
	reconcileMu      sync.Mutex
	reconcileRunning bool
	reconcilePending bool
	reconcileDelay   time.Duration

	chromaCSS         []byte
	chromaETag        string
	themesCSS         []byte
	themesETag        string
	staticETags       sync.Map // rel path -> quoted ETag
	hasStrandNotes    bool
	kanban            board.Backend // nil when kanban is not configured
	strandSyncEnabled bool
	strandOutputs     func(*http.Request, string, string) []strandArtifactEntry
	kanbanAuth        *auth.Manager  // gates vault writes when set
	catalog           *bases.Catalog // sqlite tabular data store
	share             *share.Store
	presentations     *presentation.Store
	canvases          *canvas.Store
	metrics           serverMetrics
}

// kanbanSessionCookie mirrors httpapi.SessionCookie without importing the
// package into every handler file.
const kanbanSessionCookie = httpapi.SessionCookie

func jsonDecode(r *http.Request, into any) error {
	return jsonDecodeLimit(r, into, 1<<20)
}

func jsonDecodeLimit(r *http.Request, into any, limit int64) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit))
	return dec.Decode(into)
}

func New(cfg config.Config) (*Server, error) {
	cfg.AuthMode = strings.ToLower(strings.TrimSpace(cfg.AuthMode))
	if cfg.Work.Enabled && cfg.AuthMode != "private" {
		return nil, errors.New("work requires private authentication")
	}
	// Canonicalize once so every consumer — the vault scanner, the no-follow
	// task writer, the kanban store, share — agrees on one symlink-free root.
	resolvedVault, err := filepath.EvalSymlinks(cfg.Vault)
	if err != nil {
		return nil, fmt.Errorf("resolve vault path %q: %w", cfg.Vault, err)
	}
	cfg.Vault = resolvedVault
	// Tests and embedders construct Config directly; probe paths must never
	// be empty mux patterns.
	if cfg.LivenessPath == "" {
		cfg.LivenessPath = "/probes/liveness"
	}
	if cfg.ReadinessPath == "" {
		cfg.ReadinessPath = "/probes/readiness"
	}
	tmpl, err := template.ParseFS(web.FS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	db, err := index.Open(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	catalog, err := bases.OpenCatalog(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	s := &Server{
		cfg:        cfg,
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
		shareSem:   make(chan struct{}, 4),
		tmpl:       tmpl,
		mux:        http.NewServeMux(),
		engine:     markdown.New(cfg.BaseURL),
		db:         db,
		catalog:    catalog,
	}
	initOK := false
	defer func() {
		if !initOK {
			_ = s.Close()
		}
	}()

	s.share = share.New(cfg.Vault, cfg.SharePlugins)
	s.presentations, err = presentation.New(filepath.Join(cfg.DataDir, "presentations"), cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	s.canvases, err = canvas.New(filepath.Join(cfg.DataDir, "canvases"))
	if err != nil {
		return nil, err
	}

	// Kanban comes up before the first index pass: it supplies the board list
	// the renderer bakes into move-to-board controls on note task lines, and
	// that list feeds render-cache invalidation.
	if err := s.mountKanban(); err != nil {
		return nil, err
	}

	if err := s.mountWork(); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.Rescan(); err != nil {
		return nil, err
	}
	s.indexReady.Store(true)
	s.ready.register("vault", func() error {
		if s.vault.Load() == nil {
			return errors.New("vault not loaded")
		}
		return nil
	})
	s.ready.register("index", func() error {
		if !s.indexReady.Load() {
			return errors.New("initial reconcile pending")
		}
		return nil
	})

	s.chromaCSS = []byte(markdown.ChromaCSS("github", "") +
		markdown.ChromaCSS("github-dark", `[data-theme="dark"]`))
	s.chromaETag = weakETag(s.chromaCSS)
	s.themesCSS = []byte(themesCSS(cfg.Themes))
	s.themesETag = weakETag(s.themesCSS)

	dist, err := fs.Sub(web.FS, "dist")
	if err != nil {
		return nil, err
	}
	staticFS := http.FileServerFS(dist)
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", s.staticAssetHandler(dist, staticFS)))
	s.mux.HandleFunc("GET /gen/themes.css", s.handleThemesCSS)
	s.mux.HandleFunc("GET /gen/chroma.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		if s.cfg.AuthMode == "private" {
			w.Header().Set("Cache-Control", "private, max-age=3600")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		w.Header().Set("ETag", s.chromaETag)
		if r.Header.Get("If-None-Match") == s.chromaETag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write(s.chromaCSS)
	})
	s.mux.HandleFunc("GET /health", s.handleHealthLegacy)
	s.mux.HandleFunc("GET "+cfg.LivenessPath, s.handleLiveness)
	s.mux.HandleFunc("GET "+cfg.ReadinessPath, s.handleReadiness)
	s.mux.HandleFunc("GET /metrics", s.handleMetrics)

	s.mux.HandleFunc("GET /api/search", s.handleSearch)
	s.mux.HandleFunc("GET /api/contentIndex", s.handleContentIndex)
	s.mux.HandleFunc("GET /api/note", s.handleNoteRaw)
	s.mux.HandleFunc("PUT /api/note", s.handleNoteWrite)
	s.mux.HandleFunc("GET /api/notes", s.handleNotesList)
	s.mux.HandleFunc("GET /api/bases", s.handleBasesList)
	s.mux.HandleFunc("GET /api/base", s.handleBaseData)
	s.mux.HandleFunc("GET /api/tasks", s.handleTasksAPI)
	s.mux.HandleFunc("POST /api/tasks/toggle", s.handleTaskToggle)
	s.mux.HandleFunc("POST /api/tasks/add", s.handleTaskAdd)
	s.mux.HandleFunc("POST /api/tasks/due", s.handleTaskDue)
	s.mux.HandleFunc("POST /api/tasks/recurrence", s.handleTaskRecurrence)
	s.mux.HandleFunc("POST /api/tasks/triage", s.handleTaskTriage)
	s.mux.HandleFunc("POST /api/tasks/file", s.handleTaskFileDisposition)
	s.mux.HandleFunc("POST /api/tasks/file/hide", s.handleTaskFileHide)
	s.mux.HandleFunc("POST /api/tasks/move-to-board", s.handleTaskMoveToBoard)
	s.mux.HandleFunc("POST /api/tasks/priority", s.handleTaskPriority)
	s.mux.HandleFunc("POST /api/tasks/cancel", s.handleTaskCancel)
	s.mux.HandleFunc("POST /api/tasks/purge", s.handleTaskPurge)
	s.mux.HandleFunc("POST /api/notes/property", s.handleNoteProperty)
	s.mux.HandleFunc("GET /tasks", s.handleTasksPage)
	s.mux.HandleFunc("GET /tasks/triage", s.handleTasksTriagePage)
	s.mux.HandleFunc("GET /share", s.handleSharePage)
	s.mux.HandleFunc("POST /api/share/upload", s.handleShareUpload)
	s.mux.HandleFunc("POST /api/share/text", s.handleShareText)
	s.mux.HandleFunc("GET /bases/", s.handleBases)
	s.mux.HandleFunc("GET /db", s.handleDB)
	s.mux.HandleFunc("GET /db/", s.handleDB)
	s.mux.HandleFunc("POST /api/db/query", s.handleDBQueryAPI)

	s.mux.HandleFunc("GET /assets/", s.handleAsset)
	s.mux.Handle("GET /presentations/", s.presentations)
	s.mountCanvas()
	s.mux.HandleFunc("GET /tags/", s.handleTags)
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		s.handleNote(w, r)
	})

	mcpDeps := mcp.Deps{
		Work:          s.work,
		DB:            s.db,
		Catalog:       s.catalog,
		Kanban:        s.kanban,
		Vault:         func() *vault.Vault { return s.vault.Load() },
		BaseURL:       s.base(),
		Rescan:        s.rescanWhileVaultLocked,
		Presentations: s.presentations,
	}
	jwtProtectsMCP := strings.ToLower(cfg.AuthMode) == "jwt" &&
		(cfg.AuthProtect == "" || cfg.AuthProtect == "mcp" || cfg.AuthProtect == "all")
	if cfg.AuthMode == "private" {
		mcpDeps.ReadOnly = true
		h := mcp.HandlerNoAuth(mcpDeps)
		s.mux.Handle("/mcp", h)
		s.mux.Handle("/mcp/", h)
	} else if jwtProtectsMCP {
		// JWT replaces the static token gate on the MCP surface; the guard
		// installed below authenticates it.
		h := mcp.HandlerNoAuth(mcpDeps)
		s.mux.Handle("/mcp", h)
		s.mux.Handle("/mcp/", h)
		slog.Info("mcp enabled at /mcp (jwt auth)")
	} else if h := mcp.Handler(mcpDeps); h != nil {
		s.mux.Handle("/mcp", h)
		s.mux.Handle("/mcp/", h)
		slog.Info("mcp enabled at /mcp")
	} else {
		slog.Info("mcp disabled: set AMYTHEST_MCP_TOKEN to enable")
	}

	if probeReq, err := http.NewRequest(http.MethodGet, "/kanban/api/strand", nil); err == nil {
		_, route := s.mux.Handler(probeReq)
		s.hasStrandNotes = route == "/kanban/api/strand"
	}

	s.handler = s.mux
	guard, err := s.buildAuthGuard(cfg)
	if err != nil {
		return nil, err
	}
	if guard != nil {
		s.handler = guard(s.mux)
		slog.Info("auth enabled", "mode", cfg.AuthMode, "protect", cfg.AuthProtect)
	}
	s.handler = gzipMiddleware(s.handler)
	initOK = true
	return s, nil
}

var hashedAssetRe = regexp.MustCompile(`-[A-Z0-9]{8}\.(js|css|woff2|ttf|png|svg)$`)

func weakETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

func (s *Server) staticAssetHandler(dist fs.FS, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name != "" && !strings.HasSuffix(name, "/") {
			var etag string
			if v, ok := s.staticETags.Load(name); ok {
				etag = v.(string)
			} else if b, err := fs.ReadFile(dist, name); err == nil {
				etag = weakETag(b)
				s.staticETags.Store(name, etag)
			}
			if etag != "" {
				w.Header().Set("ETag", etag)
				scope := "public"
				if s.cfg.AuthMode == "private" {
					scope = "private"
				}
				if hashedAssetRe.MatchString(name) {
					w.Header().Set("Cache-Control", scope+", max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", scope+", max-age=0, must-revalidate")
				}
				if r.Header.Get("If-None-Match") == etag {
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) Close() error {
	if s.baseCancel != nil {
		s.baseCancel()
	}
	s.bgWG.Wait()
	if s.work != nil {
		_ = s.work.Close()
	}
	if s.kanbanAuth != nil {
		_ = s.kanbanAuth.Close()
	}
	if s.catalog != nil {
		_ = s.catalog.Close()
	}
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// Rescan rebuilds the vault snapshot and reconciles the index. The shared vault
// lock serializes snapshots and commits across Amythest processes.
func (s *Server) Rescan() error {
	return tasks.WithVaultWriteLock(s.cfg.Vault, s.rescanWhileVaultLocked)
}

// rescanWhileVaultLocked is used by mutation helpers that already hold the
// shared vault lock, avoiding lock reentrancy while keeping their write and
// synchronous index commit in one critical section.
func (s *Server) rescanWhileVaultLocked() (err error) {
	s.rescanMu.Lock()
	defer s.rescanMu.Unlock()
	start := time.Now()
	defer func() {
		s.metrics.observeRescan(time.Since(start), err)
	}()
	v, err := vault.Scan(s.cfg.Vault)
	if err != nil {
		return err
	}
	if err := s.db.Reconcile(v, s.engine); err != nil {
		return err
	}
	s.vault.Store(v)
	s.tree.Store(buildTree(v, s.base()))
	slog.Debug("vault scan", "notes", len(v.Notes), "assets", len(v.Assets), "took", time.Since(start))
	return nil
}

// scheduleFullReconcile runs one background rescan that re-renders the whole
// corpus, coalescing concurrent requests into a single pass — a burst of
// uploads must not queue a burst of full reconciles.
//
// Callers are mutations that already indexed their own note incrementally
// (see indexShareUpload). What is left to do is global and not
// latency-critical: a new slug can make a [[Link]] elsewhere resolve, and only
// a re-render notices. InvalidateRenderCache is what forces that pass, since
// the incremental insert otherwise leaves the index looking up to date.
// A short quiet period first, because the pass takes the same in-process
// rescan lock the incremental publish needs: without it, the second upload of
// a burst would wait out the first upload's reconcile and we would have moved
// the stall rather than removed it. One full pass covers every write that
// preceded it, so batching a burst costs nothing but freshness lag.
const defaultFullReconcileDelay = 3 * time.Second

func (s *Server) scheduleFullReconcile() {
	if s.baseCtx != nil && s.baseCtx.Err() != nil {
		return
	}
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()
	s.reconcilePending = true
	if s.reconcileRunning {
		return // the in-flight pass will cover this write, or loop once more
	}
	s.reconcileRunning = true
	s.bgWG.Add(1)
	go s.fullReconcileLoop()
}

func (s *Server) fullReconcileLoop() {
	defer s.bgWG.Done()
	delay := s.reconcileDelay
	if delay <= 0 {
		delay = defaultFullReconcileDelay
	}
	for {
		timer := time.NewTimer(delay)
		var ctxDone <-chan struct{}
		if s.baseCtx != nil {
			ctxDone = s.baseCtx.Done()
		}
		select {
		case <-ctxDone:
			timer.Stop()
			s.reconcileMu.Lock()
			s.reconcileRunning = false
			s.reconcileMu.Unlock()
			return
		case <-timer.C:
		}
		s.reconcileMu.Lock()
		s.reconcilePending = false
		s.reconcileMu.Unlock()

		if s.baseCtx != nil && s.baseCtx.Err() != nil {
			s.reconcileMu.Lock()
			s.reconcileRunning = false
			s.reconcileMu.Unlock()
			return
		}
		if err := s.db.InvalidateRenderCache(); err != nil {
			slog.Warn("background reconcile invalidate", "err", err)
		} else if err := s.Rescan(); err != nil {
			slog.Warn("background reconcile", "err", err)
		}

		s.reconcileMu.Lock()
		done := !s.reconcilePending // nothing landed while we were reconciling
		s.reconcileRunning = !done
		s.reconcileMu.Unlock()
		if done {
			return
		}
	}
}

// RunRescanLoop rescans on the configured interval until ctx is done. The
// periodic rescan is the source of truth for freshness — no watcher to die.
func (s *Server) RunRescanLoop(ctx context.Context) {
	interval := s.cfg.RescanInterval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if s.presentations != nil {
				s.presentations.Cleanup()
			}
			if err := s.Rescan(); err != nil {
				slog.Error("rescan", "err", err)
			}
		}
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	s.metrics.inFlight.Add(1)
	defer s.metrics.inFlight.Add(-1)

	// Correlation id: honor the inbound header, generate otherwise, always
	// echo back, and attach a request-scoped logger to the context.
	header := s.cfg.RequestIDHeader
	if header == "" {
		header = "X-Request-Id"
	}
	requestID := sanitizeRequestID(r.Header.Get(header))
	if requestID == "" {
		requestID = logging.NewRequestID()
	}
	w.Header().Set(header, requestID)
	reqLogger := slog.Default().With("request_id", requestID)
	r = r.WithContext(logging.IntoContext(r.Context(), reqLogger))

	mw := &metricsResponseWriter{ResponseWriter: w, status: http.StatusOK}
	handler := s.handler
	if handler == nil {
		handler = s.mux
	}
	handler.ServeHTTP(mw, r)
	duration := time.Since(start)
	s.metrics.observeRequest(r.Method, mw.status, duration)

	// One structured access line per request; probes drop to debug so they
	// don't drown real traffic. Never logs headers, cookies, or tokens.
	level := slog.LevelInfo
	if s.isProbePath(r.URL.Path) {
		level = slog.LevelDebug
	}
	loggedPath := r.URL.Path
	if strings.HasPrefix(loggedPath, "/presentations/") {
		loggedPath = "/presentations/[private-view]"
	}
	reqLogger.Log(r.Context(), level, "request",
		"method", r.Method,
		"path", loggedPath,
		"status", mw.status,
		"duration_ms", duration.Milliseconds(),
		"bytes", mw.bytes,
	)
}

func (s *Server) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Debug("write json", "err", err)
	}
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	includeArchived := parseBoolParam(r.URL.Query().Get("include_archived"))
	options := index.SearchOptions{Limit: 10, IncludeArchived: includeArchived, StartDate: r.URL.Query().Get("start_date"), EndDate: r.URL.Query().Get("end_date"), Kind: r.URL.Query().Get("kind")}
	if r.URL.Query().Has("scope_slugs") {
		if err := json.Unmarshal([]byte(r.URL.Query().Get("scope_slugs")), &options.Slugs); err != nil || options.Slugs == nil || len(options.Slugs) > 10000 {
			http.Error(w, "Invalid search scope", http.StatusBadRequest)
			return
		}
	}
	results, err := s.db.SearchWithOptions(q, options)
	if err != nil {
		slog.Warn("search", "err", err)
		http.Error(w, "Search failed: check date and source filters", http.StatusBadRequest)
		return
	}
	if results == nil {
		results = []index.SearchResult{}
	}
	for i := range results {
		results[i].Excerpt = snippetHTML(results[i].Excerpt)
	}
	s.writeJSON(w, results)
}

// snippetHTML escapes the raw FTS excerpt (note content is untrusted) and
// only then turns the store's control-character markers into highlights.
func snippetHTML(excerpt string) string {
	escaped := html.EscapeString(excerpt)
	escaped = strings.ReplaceAll(escaped, "\x02", "<b>")
	return strings.ReplaceAll(escaped, "\x03", "</b>")
}

// parseBoolParam accepts the common truthy query-string spellings; anything
// else (including empty/absent) is false, preserving default behavior.
func parseBoolParam(v string) bool {
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (s *Server) handleContentIndex(w http.ResponseWriter, r *http.Request) {
	ci, err := s.db.ContentIndex()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if s.cfg.AuthMode != "private" {
		w.Header().Set("Cache-Control", "public, max-age=60")
	}
	s.writeJSON(w, ci)
}

func sanitizeRequestID(v string) string {
	if len(v) == 0 || len(v) > 128 {
		return ""
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return ""
		}
	}
	return v
}
