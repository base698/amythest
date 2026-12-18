package server

import (
	"net/http"

	"github.com/base698/amythest/internal/canvas"
	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/index"
	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/server/strandapi"
	"github.com/base698/amythest/internal/vault"
	"github.com/base698/amythest/internal/work"
)

// strand lazily initializes the Strand API handler bound to this Server so
// both New(cfg) and lightweight test Server literals share one wiring path.
func (s *Server) strand() *strandapi.Handler {
	s.strandOnce.Do(func() {
		s.strandAPI = strandapi.New(strandapi.Host{
			Mux:                func() *http.ServeMux { return s.mux },
			Config:             func() config.Config { return s.cfg },
			Base:               s.base,
			Kanban:             func() board.Backend { return s.kanban },
			KanbanAuth:         func() *auth.Manager { return s.kanbanAuth },
			Canvases:           func() *canvas.Store { return s.canvases },
			Work:               func() *work.Store { return s.work },
			DB:                 func() *index.DB { return s.db },
			Vault:              func() *vault.Vault { return s.vault.Load() },
			RescanMu:           &s.rescanMu,
			RequireSession:     s.requireKanbanSession,
			RequireSessionCSRF: s.requireKanbanSessionCSRF,
			VerifiedSession:    s.verifiedKanbanSession,
			SameOrigin:         s.sameOrigin,
			SetSyncEnabled:     func(v bool) { s.strandSyncEnabled = v },
			SyncEnabled:        func() bool { return s.strandSyncEnabled },
		})
		s.strandAPI.Search = s.strandSearch
	})
	return s.strandAPI
}
