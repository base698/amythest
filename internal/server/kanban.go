package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/kanban/httpapi"
	"github.com/base698/amythest/internal/server/strandapi"
	"github.com/base698/amythest/internal/strand/boardstore"
	"github.com/base698/amythest/web"
)

// openBoardBackend opens migrated boards. Tests replace it.
var openBoardBackend = boardstore.OpenBackend

// mountKanban wires the kanban app at /kanban/ when credentials are
// configured. Boards live inside the vault at {vault}/kanban — the same
// markdown-canonical format as the original board server, and the wire
// API is identical so existing clients keep working.
//
// AMYTHEST_STRAND_BOARDS moves every client to the migrated boards in that
// directory instead. Any problem with it stops the server. Falling back to
// the Markdown boards would split new work between two stores.
func (s *Server) mountKanban() error {
	username, err := credentialEnv("AMYTHEST_USERNAME", "KANBAN_USERNAME")
	if err != nil {
		return err
	}
	password, err := credentialEnv("AMYTHEST_PASSWORD", "KANBAN_PASSWORD")
	if err != nil {
		return err
	}
	secret, err := credentialEnv("AMYTHEST_SESSION_SECRET", "KANBAN_SESSION_SECRET")
	if err != nil {
		return err
	}
	root := os.Getenv("KANBAN_ROOT")
	if root == "" {
		root = filepath.Join(s.cfg.Vault, "kanban")
	}
	strandBoards := os.Getenv("AMYTHEST_STRAND_BOARDS")
	if strandBoards != "" {
		if s.cfg.AuthMode != "private" || username == "" || password == "" || secret == "" {
			return errors.New("AMYTHEST_STRAND_BOARDS requires private authentication with a username, password and session secret")
		}
		if strandBoards, err = s.strandBoardsDir(strandBoards, root); err != nil {
			return err
		}
	}
	if os.Getenv("AMYTHEST_STRAND_AREAS") != "" && (username == "" || password == "" || secret == "") {
		return errors.New("areas require private authentication")
	}
	if username == "" || password == "" || secret == "" {
		slog.Info("kanban disabled: set KANBAN_USERNAME, KANBAN_PASSWORD, KANBAN_SESSION_SECRET to enable")
		return nil
	}

	var manager *auth.Manager
	if s.cfg.AuthMode == "private" {
		ttl := s.cfg.AuthSessionTTL
		if ttl == 0 {
			ttl = auth.DefaultSessionTTL
		}
		if ttl < 24*time.Hour || ttl > 365*24*time.Hour {
			return fmt.Errorf("auth_session_ttl must be between 24h and 8760h")
		}
		if s.cfg.AuthPublicURL != "" {
			u, e := url.Parse(s.cfg.AuthPublicURL)
			if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && !(s.cfg.AuthAllowHTTP && u.Scheme == "http")) {
				return fmt.Errorf("auth_public_url must be a canonical HTTPS URL")
			}
			if strings.TrimRight(u.Path, "/") != strings.TrimRight(s.cfg.BaseURL, "/") {
				return fmt.Errorf("auth_public_url path must match base_url")
			}
		}
		if s.cfg.AuthAllowHTTP {
			host, _, e := net.SplitHostPort(s.cfg.Listen)
			if e != nil || !(host == "localhost" || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()) {
				return fmt.Errorf("auth_allow_http requires a loopback listener")
			}
		}
		manager, err = auth.OpenManager(filepath.Join(s.cfg.DataDir, "auth.db"), username, password, []byte(secret), ttl)
	} else {
		manager, err = auth.NewManager(username, password, []byte(secret), 8*time.Hour)
	}
	if err != nil {
		return err
	}
	var store board.Backend
	if strandBoards != "" {
		store, err = openBoardBackend(strandBoards, time.Now)
		if err == nil && !board.Configured(store) {
			err = errors.New("no storage was opened")
		}
		if err != nil {
			_ = manager.Close()
			return fmt.Errorf("open AMYTHEST_STRAND_BOARDS: %w", err)
		}
	} else {
		store = board.NewStore(root, time.Now)
	}

	assets, err := fs.Sub(web.FS, "dist/kanban-ui")
	if err != nil {
		return err
	}
	s.kanbanAuth = manager
	if dir := os.Getenv("AMYTHEST_STRAND_AREAS"); dir != "" {
		if err = s.mountAreas(dir, root); err != nil {
			manager.Close()
			return err
		}
		store = s.kanban
	}
	handler := httpapi.New(httpapi.Config{
		Store:        store,
		Auth:         manager,
		Assets:       assets,
		Now:          time.Now,
		CookieSecure: os.Getenv("KANBAN_COOKIE_SECURE") == "true",
		Progress:     strandapi.Progress(os.Getenv("AMYTHEST_STRAND_SNAPSHOT"), s.cfg.AuthPublicURL, s.cfg.PreviousPublicURL()),
	})
	s.kanban = store
	s.kanbanAuth = manager
	if s.cfg.AuthMode == "private" {
		s.mux.HandleFunc("/kanban/api/reports", s.handleReport)
		s.mux.HandleFunc("/kanban/_report/{file}", s.handleReport)
	}
	s.owner = username
	s.mux.HandleFunc("/kanban/api/strand/home", s.strandHomeHandler())
	s.strand().MountViews(os.Getenv("AMYTHEST_STRAND_VIEWS"))
	s.strand().MountArtifacts(os.Getenv("AMYTHEST_STRAND_ARTIFACTS"))
	// Task lines inside notes offer move-to-board, so the renderer needs the
	// board list (and re-renders when it changes — see Engine.RenderSalt).
	s.engine.SetBoards(s.boardNames)
	s.mux.Handle("/kanban/", http.StripPrefix("/kanban", handler))
	// Strand has its own page shell. Serve only its UI routes here, keeping
	// the existing authenticated API, assets and old bookmarks on /kanban.
	// Other paths under strand/ can still identify notes in the vault.
	strandPage := func(w http.ResponseWriter, r *http.Request) {
		page := r.Clone(r.Context())
		page.URL.Path, page.URL.RawPath = "/", ""
		if page.Header.Get("X-Forwarded-Prefix") == "" {
			page.Header.Set("X-Forwarded-Prefix", s.base())
		}
		handler.ServeHTTP(w, page)
	}
	// The signed-in workspace is the application root. Reserve only the
	// Notes landing path, leaving existing note slugs and deep links alone.
	for _, route := range []string{"GET /notes", "GET /notes/{$}"} {
		s.mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			page := r.Clone(r.Context())
			page.URL.Path, page.URL.RawPath = "/", ""
			s.handleNote(w, page)
		})
	}
	for _, route := range []string{"GET /{$}", "GET /strand", "GET /strand/{$}", "GET /strand/boards/", "GET /strand/focus"} {
		s.mux.HandleFunc(route, strandPage)
	}
	if strandBoards != "" {
		slog.Info("kanban enabled", "storage", "strand")
	} else {
		slog.Info("kanban enabled", "root", root)
	}
	return nil
}

// strandBoardsDir returns the resolved directory. It has to exist already, so
// that a missing mount can't become an empty set of boards, and nothing else
// may serve, index, export or write what is in it.
func (s *Server) strandBoardsDir(raw, legacy string) (string, error) {
	if !filepath.IsAbs(raw) || !strandapi.PrivatePairDir(raw) {
		return "", errors.New("AMYTHEST_STRAND_BOARDS must be the absolute path of an existing directory that only its owner can access")
	}
	dir, err := filepath.EvalSymlinks(raw)
	if err != nil {
		return "", fmt.Errorf("resolve AMYTHEST_STRAND_BOARDS: %w", err)
	}
	// Settings that don't parse are disabled where they are used.
	var views map[string]string
	var exports, repos, libraries []string
	if json.Unmarshal([]byte(os.Getenv("AMYTHEST_STRAND_VIEWS")), &views) == nil {
		for _, path := range views {
			if !strings.HasPrefix(path, "board:") {
				exports = append(exports, path)
			}
		}
	}
	var edits map[string]strandapi.EditSource
	if json.Unmarshal([]byte(os.Getenv("AMYTHEST_STRAND_EDITS")), &edits) == nil {
		for _, source := range edits {
			repos = append(repos, source.Repo)
		}
	}
	var library struct {
		Source strandapi.EditSource `json:"source"`
	}
	if json.Unmarshal([]byte(os.Getenv("AMYTHEST_STRAND_LIBRARY")), &library) == nil {
		libraries = append(libraries, library.Source.Repo)
	}
	type place struct {
		name  string
		paths []string
	}
	avoid := []place{
		{"the vault", []string{s.cfg.Vault}},
		{"the Markdown boards", []string{legacy}},
		{"the data directory", []string{s.cfg.DataDir}},
		{"Work storage", []string{s.cfg.Work.DB, s.cfg.Work.MediaDir}},
		{"AMYTHEST_STRAND_VIEWS", exports},
		{"AMYTHEST_STRAND_EDITS", repos},
		{"AMYTHEST_STRAND_LIBRARY", libraries},
	}
	for _, name := range []string{"AMYTHEST_STRAND_SNAPSHOT", "AMYTHEST_STRAND_INBOX", "AMYTHEST_STRAND_PAIRING", "AMYTHEST_STRAND_SHARED_DIR", "AMYTHEST_STRAND_LINKS"} {
		avoid = append(avoid, place{name, []string{os.Getenv(name)}})
	}
	for _, p := range avoid {
		for _, path := range p.paths {
			if path == "" {
				continue
			}
			real, err := strandapi.EditExportPath(path)
			if err != nil || strandapi.PairContains(dir, real) || strandapi.PairContains(real, dir) {
				return "", fmt.Errorf("AMYTHEST_STRAND_BOARDS must be separate from %s", p.name)
			}
		}
	}
	return dir, nil
}

func credentialEnv(current, legacy string) (string, error) {
	a, b := os.Getenv(current), os.Getenv(legacy)
	if a != "" && b != "" && a != b {
		return "", fmt.Errorf("conflicting %s and %s", current, legacy)
	}
	if a != "" {
		return a, nil
	}
	return b, nil
}
