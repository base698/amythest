package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/mcp"
	"github.com/base698/amythest/internal/server/strandapi"
	"github.com/base698/amythest/internal/strand/area"
	"github.com/base698/amythest/internal/strand/store"
)

const areaPath = "/kanban/api/strand/areas"

func (s *Server) mountAreas(dir, legacy string) error {
	if s.cfg.AuthMode != "private" || s.kanbanAuth == nil || os.Getenv("AMYTHEST_STRAND_BOARDS") != "" {
		return errors.New("areas require private authentication and exclusive storage")
	}
	dir, err := s.strandBoardsDir(dir, legacy)
	if err != nil {
		return err
	}
	catalog, err := area.Open(dir)
	if err != nil {
		return err
	}
	boards, err := catalog.Legacy()
	if err != nil {
		return err
	}
	s.kanban = boards
	s.areas = catalog
	s.mux.HandleFunc(areaPath, s.handleAreas)
	s.areaAgents = map[string]http.Handler{}
	for client := range strings.SplitSeq(os.Getenv("AMYTHEST_STRAND_AREA_AGENTS"), ",") {
		if id := strings.TrimSpace(client); id != "" {
			s.areaAgents[id] = mcp.AreaHandler(catalog, "agent:"+id)
		}
	}
	return nil
}
func (s *Server) handleAreas(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	who, ok := s.verifiedKanbanSession(w, r, "access areas")
	if !ok {
		return
	}
	if len(r.CookiesNamed(kanbanSessionCookie)) != 1 || len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Origin")) > 1 || !s.sameOrigin(r) {
		http.Error(w, "invalid session", 403)
		return
	}
	var v area.View
	var err error
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		if request := q.Get("request"); request != "" {
			v, err = s.areas.WatchRequest(r.Context(), q.Get("watch"), request, q.Get("until") == "receipt")
			if r.Context().Err() != nil {
				return // The viewer navigated away or stopped listening.
			}
		} else {
			v, err = s.areas.Read()
		}
	case http.MethodPost:
		if !s.requireKanbanSessionCSRF(w, r, "edit areas") {
			return
		}
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if typ != "application/json" {
			http.Error(w, "JSON required", 415)
			return
		}
		var change area.Change
		data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
		if e != nil || !strandapi.DecodeEdit(data, &change) {
			http.Error(w, "invalid change", 400)
			return
		}
		if change.Revision == "" {
			http.Error(w, "read the current revision first", 428)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		change.PreferDelta = r.Header.Get("X-Strand-Delta") == "1"
		v, err = s.areas.Apply(ctx, who.User, change)
		// Focus edits the underlying bead using the same preconditions as
		// Browse. Return just the saved card from that commit's snapshot.
		if err == nil && r.URL.Query().Get("response") == "card" && (change.Action == "edit" || change.Action == "comment") {
			if b := v.Find(v.Changed); b != nil {
				s.writeJSON(w, v.ProjectedCard(b))
				return
			}
		}
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", 405)
		return
	}
	switch {
	case err == nil:
		if r.Method == http.MethodGet && r.URL.Query().Get("history") == "1" {
			changes, e := s.areas.RecentChanges(v)
			if e != nil {
				http.Error(w, "Could not verify change history.", 503)
				return
			}
			s.writeJSON(w, changes)
			return
		}
		// A waiting CLI only needs its own bead. Avoid transferring the
		// entire catalog or walking the vault backlink index on every poll.
		if id := r.URL.Query().Get("watch"); id != "" && r.Method == http.MethodGet {
			b := v.Find(id)
			if b == nil {
				http.Error(w, "unknown bead", 404)
				return
			}
			result := area.View{Revision: v.Revision, Nodes: []*area.Bead{b}}
			if b.ID != id {
				result.Aliases = map[string]string{id: b.ID}
			}
			s.writeJSON(w, result)
			return
		}
		if slug := r.URL.Query().Get("note"); slug != "" && r.Method == http.MethodGet {
			items := []map[string]string{}
			for _, b := range v.Nodes {
				if slices.Contains(b.Notes, slug) {
					items = append(items, map[string]string{"id": b.ID, "title": b.Title, "parent": b.Parent})
				}
			}
			s.writeJSON(w, items)
			return
		}
		if s.db != nil && r.URL.Query().Get("compact") == "" {
			bases := []string{s.base(), s.cfg.AuthPublicURL, s.cfg.PreviousPublicURL()}
			for _, raw := range slices.Clone(bases) {
				if u, e := url.Parse(raw); e == nil && u.Host != "" {
					bases = append(bases, u.Path)
				}
			}
			refs, e := s.db.AreaLinks(r.Context(), bases...)
			if e == nil {
				for id, notes := range refs {
					if b := v.Find(id); b != nil {
						b.NoteBacklinks = append(b.NoteBacklinks, notes...)
					}
				}
			}
		}
		s.writeJSON(w, v)
	case errors.Is(err, store.ErrStale), errors.Is(err, store.ErrConflict):
		http.Error(w, "Strand changed. Refresh and review your changes.", 409)
	case errors.Is(err, area.ErrInvalid), errors.Is(err, store.ErrNotReady):
		http.Error(w, err.Error(), 422)
	default:
		slog.Error("Strand area operation failed", "error", err)
		http.Error(w, "area operation failed. Refresh before retrying.", 503)
	}
}
