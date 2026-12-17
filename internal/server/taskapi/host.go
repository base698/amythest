// Package taskapi implements Amythest's HTTP task mutation and triage handlers.
package taskapi

import (
	"net/http"
	"sync"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/server/httpx"
	"github.com/base698/amythest/internal/vault"
)

// Host provides the minimal server dependencies needed by task mutation handlers.
type Host struct {
	Vault                  func() *vault.Vault
	Kanban                 func() board.Backend
	TaskWriteMu            *sync.Mutex
	RequireSession         func(w http.ResponseWriter, r *http.Request, action string) bool
	Rescan                 func() error
	RescanWhileVaultLocked func() error
}

// Handler serves the /api/tasks/* mutation endpoints.
type Handler struct {
	h Host
}

// New creates a Handler backed by the given Host callbacks.
func New(h Host) *Handler {
	return &Handler{h: h}
}

// Register mounts all task mutation endpoints on mux.
func (s *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/tasks/toggle", s.HandleToggle)
	mux.HandleFunc("POST /api/tasks/add", s.HandleAdd)
	mux.HandleFunc("POST /api/tasks/due", s.HandleDue)
	mux.HandleFunc("POST /api/tasks/recurrence", s.HandleRecurrence)
	mux.HandleFunc("POST /api/tasks/triage", s.HandleTriage)
	mux.HandleFunc("POST /api/tasks/file", s.HandleFileDisposition)
	mux.HandleFunc("POST /api/tasks/file/hide", s.HandleFileHide)
	mux.HandleFunc("POST /api/tasks/move-to-board", s.HandleMoveToBoard)
	mux.HandleFunc("POST /api/tasks/priority", s.HandlePriority)
	mux.HandleFunc("POST /api/tasks/cancel", s.HandleCancel)
	mux.HandleFunc("POST /api/tasks/purge", s.HandlePurge)
}

func (s *Handler) writeJSON(w http.ResponseWriter, v any) {
	httpx.WriteJSON(w, v)
}

func (s *Handler) requireSession(w http.ResponseWriter, r *http.Request, action string) bool {
	return s.h.RequireSession(w, r, action)
}

func (s *Handler) vault() *vault.Vault {
	return s.h.Vault()
}

func (s *Handler) kanban() board.Backend {
	if s.h.Kanban == nil {
		return nil
	}
	return s.h.Kanban()
}
