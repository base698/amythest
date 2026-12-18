// Package strandapi implements Amythest's private Strand HTTP endpoints:
// project views, artifacts, board projections, canvas attachments, live edits,
// passkey enrollment, decision inbox, notes publishing, pairing, handoff routes,
// and agent sync.
package strandapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"github.com/base698/amythest/internal/canvas"
	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/index"
	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/kanban/httpapi"
	"github.com/base698/amythest/internal/search"
	"github.com/base698/amythest/internal/server/httpx"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/notelinks"
	"github.com/base698/amythest/internal/vault"
	"github.com/base698/amythest/internal/work"
)

const kanbanSessionCookie = httpapi.SessionCookie

// Host provides the minimal server callbacks needed by Strand HTTP handlers.
type Host struct {
	Mux                func() *http.ServeMux
	Config             func() config.Config
	Base               func() string
	Kanban             func() board.Backend
	KanbanAuth         func() *auth.Manager
	Canvases           func() *canvas.Store
	Work               func() *work.Store
	DB                 func() *index.DB
	Vault              func() *vault.Vault
	RescanMu           *sync.Mutex
	RequireSession     func(w http.ResponseWriter, r *http.Request, action string) bool
	RequireSessionCSRF func(w http.ResponseWriter, r *http.Request, action string) bool
	VerifiedSession    func(w http.ResponseWriter, r *http.Request, action string) (auth.Session, bool)
	SameOrigin         func(r *http.Request) bool
	SetSyncEnabled     func(bool)
	SyncEnabled        func() bool
}

// Handler mounts and serves all Strand HTTP routes.
type Handler struct {
	h       Host
	Outputs func(*http.Request, string, string) []ArtifactEntry
	// Search answers the Strand endpoint's ?q= requests with the server's
	// global search, so Strand and Notes return the same results. records
	// are the caller's readable Strand records from the snapshot already
	// loaded for this request.
	Search    func(r *http.Request, who access.Identity, records []notelinks.Record) ([]search.Hit, error)
	notesLoad notesLoad
	// Snapshot views (alias to path) and the aliases the live library
	// serves, for ViewRecords. Board views are not here.
	viewSources map[string]string
	viewLive    map[string]bool
}

// New constructs a Strand Handler bound to the given Host.
func New(h Host) *Handler {
	return &Handler{h: h}
}

func (s *Handler) mux() *http.ServeMux { return s.h.Mux() }
func (s *Handler) cfg() config.Config  { return s.h.Config() }
func (s *Handler) base() string        { return s.h.Base() }
func (s *Handler) kanban() board.Backend {
	if s.h.Kanban == nil {
		return nil
	}
	return s.h.Kanban()
}
func (s *Handler) kanbanAuth() *auth.Manager {
	if s.h.KanbanAuth == nil {
		return nil
	}
	return s.h.KanbanAuth()
}
func (s *Handler) canvases() *canvas.Store {
	if s.h.Canvases == nil {
		return nil
	}
	return s.h.Canvases()
}
func (s *Handler) work() *work.Store {
	if s.h.Work == nil {
		return nil
	}
	return s.h.Work()
}
func (s *Handler) db() *index.DB {
	if s.h.DB == nil {
		return nil
	}
	return s.h.DB()
}
func (s *Handler) vault() *vault.Vault {
	if s.h.Vault == nil {
		return nil
	}
	return s.h.Vault()
}
func (s *Handler) rescanMu() *sync.Mutex { return s.h.RescanMu }

func (s *Handler) requireKanbanSession(w http.ResponseWriter, r *http.Request, action string) bool {
	return s.h.RequireSession(w, r, action)
}

func (s *Handler) requireKanbanSessionCSRF(w http.ResponseWriter, r *http.Request, action string) bool {
	return s.h.RequireSessionCSRF(w, r, action)
}

func (s *Handler) verifiedKanbanSession(w http.ResponseWriter, r *http.Request, action string) (auth.Session, bool) {
	return s.h.VerifiedSession(w, r, action)
}

func (s *Handler) sameOrigin(r *http.Request) bool {
	return s.h.SameOrigin(r)
}

func (s *Handler) setSyncEnabled(v bool) {
	if s.h.SetSyncEnabled != nil {
		s.h.SetSyncEnabled(v)
	}
}

func (s *Handler) syncEnabled() bool {
	if s.h.SyncEnabled == nil {
		return false
	}
	return s.h.SyncEnabled()
}

func (s *Handler) writeJSON(w http.ResponseWriter, v any) {
	httpx.WriteJSON(w, v)
}

func parseBoolParam(v string) bool {
	return httpx.ParseBoolParam(v)
}

func snippetHTML(excerpt string) string {
	return httpx.SnippetHTML(excerpt)
}

func canvasError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, canvas.ErrNotFound):
		writeCanvasJSON(w, http.StatusNotFound, map[string]string{"error": "canvas not found"})
	case errors.Is(err, canvas.ErrConflict):
		writeCanvasJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, canvas.ErrInvalid):
		writeCanvasJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		writeCanvasJSON(w, http.StatusInternalServerError, map[string]string{"error": "canvas storage failed"})
	}
}

func writeCanvasJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
