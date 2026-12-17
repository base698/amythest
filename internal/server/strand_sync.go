package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/remote"
	"github.com/base698/amythest/internal/strand/store"
)

// Stay below the HTTP server's five-minute write timeout, so a slow push can
// still send its reply.
const strandSyncWriteLimit = 4 * time.Minute

func (s *Server) mountStrandSync(views map[string]string) {
	raw := os.Getenv("AMYTHEST_STRAND_EDITS")
	if raw == "" || s.cfg.AuthMode != "private" || s.kanbanAuth == nil {
		return
	}
	// Only expose sync. The remote package's artifact and MCP handlers
	// have separate publication and credential requirements.
	projects := s.strandEditProjects(raw, views)
	byID := syncProjectsByID(projects)
	s.strandSyncEnabled = len(byID) > 0
	s.mux.Handle(remote.SyncPath, s.serveStrandSync(byID))
}

// The web route uses aliases. A replica pins the verified project ID, so
// two aliases for that ID must never select different grants or databases.
func syncProjectsByID(projects map[string]strandEditProject) map[string]strandEditProject {
	byID := make(map[string]strandEditProject, len(projects))
	for _, p := range projects {
		if _, duplicate := byID[p.id]; duplicate {
			return nil
		}
		byID[p.id] = p
	}
	return byID
}

func (s *Server) serveStrandSync(byID map[string]strandEditProject) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Path != remote.SyncPath || s.cfg.AuthMode != "private" || s.kanbanAuth == nil {
			http.NotFound(w, r)
			return
		}
		if len(byID) == 0 {
			http.Error(w, "Project configuration unavailable", http.StatusServiceUnavailable)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPatch {
			w.Header().Set("Allow", "GET, PATCH")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if len(r.Header.Values("Origin")) > 1 || !s.sameOrigin(r) {
			strandEditError(w, access.ErrForbidden)
			return
		}
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(q) != 1 || len(q["project"]) != 1 || q.Get("project") == "" {
			http.Error(w, "Expected one project ID", http.StatusBadRequest)
			return
		}
		p, ok := byID[q.Get("project")]
		if !ok {
			strandEditError(w, access.ErrForbidden)
			return
		}
		if !s.authorizeStrandSync(w, r, p) {
			return
		}
		if r.Method == http.MethodPatch && !checkStrandSyncPatch(w, r) {
			return
		}
		base, err := store.Open(r.Context(), p.repo)
		if err != nil {
			strandEditError(w, err)
			return
		}
		// Preserve the original proof. The protocol handler re-verifies it,
		// joins signed Reviews and Read, and uses ForRequest(...).Update
		// with the original revision under the enrolled writer's lock.
		if r.Method == http.MethodPatch {
			// The store journals an edit before it runs bd. Stopping there
			// because the client left would strand the journal, and every
			// read of this project would fail until an operator recovered
			// it. Finish the write. The client compares on its next read.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), strandSyncWriteLimit)
			defer cancel()
			r = r.WithContext(ctx)
		}
		service := remote.Server{ProjectID: p.id, Store: base, Authority: p.authority, SessionCookie: kanbanSessionCookie}
		service.Handler().ServeHTTP(w, r)
	})
}

// Refuse missing grants before opening bd. Never translate a token into
// a user session or allow a malformed Authorization to fall back to one.
func (s *Server) authorizeStrandSync(w http.ResponseWriter, r *http.Request, p strandEditProject) bool {
	var who access.Identity
	headers := r.Header.Values("Authorization")
	cookies := r.CookiesNamed(kanbanSessionCookie)
	if len(headers) != 0 {
		token, ok := strings.CutPrefix(headers[0], "Bearer ")
		if len(headers) != 1 || len(cookies) != 0 || !ok || token == "" || strings.ContainsAny(token, " \t\r\n,") {
			strandEditError(w, access.ErrUnauthenticated)
			return false
		}
		credential, err := p.authority.Verifier.Credential(token, time.Now())
		if err != nil {
			strandEditError(w, access.ErrUnauthenticated)
			return false
		}
		if credential.Kind != "agent" {
			strandEditError(w, access.ErrForbidden)
			return false
		}
		who = access.Client(credential.ClientID)
	} else {
		session, ok := s.verifiedKanbanSession(w, r, "sync Strand")
		if !ok {
			return false
		}
		if len(cookies) != 1 || r.Method == http.MethodPatch && len(r.Header.Values("X-CSRF-Token")) != 1 {
			strandEditError(w, access.ErrForbidden)
			return false
		}
		if r.Method == http.MethodPatch && !s.requireKanbanSessionCSRF(w, r, "sync Strand") {
			return false
		}
		who = access.User(session.User)
	}
	caps := p.authority.Grants(p.id)[who]
	if who == "" || !slices.Contains(caps, access.Read) || r.Method == http.MethodPatch && !slices.Contains(caps, access.Edit) {
		strandEditError(w, access.ErrForbidden)
		return false
	}
	return true
}

// Apply the web adapter's strict JSON checks before the protocol's typed
// decoder. A second spelling of a field must not change the selected edit.
func checkStrandSyncPatch(w http.ResponseWriter, r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
		return false
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	var fields map[string]json.RawMessage
	if err != nil || !decodeStrandEdit(data, &fields) {
		http.Error(w, "Invalid sync patch", http.StatusBadRequest)
		return false
	}
	for field := range fields {
		switch field {
		case "revision", "id", "title", "description", "acceptance_criteria", "priority":
		default:
			http.Error(w, "Invalid sync field", http.StatusBadRequest)
			return false
		}
	}
	var revision string
	if json.Unmarshal(fields["revision"], &revision) != nil || revision == "" || fields["id"] == nil || len(fields) < 3 {
		http.Error(w, "Expected revision, bead ID and content", http.StatusBadRequest)
		return false
	}
	if match := r.Header.Values("If-Match"); len(match) != 0 && (len(match) != 1 || match[0] != `"`+revision+`"`) {
		strandEditError(w, store.ErrStale)
		return false
	}
	r.Body = io.NopCloser(bytes.NewReader(data))
	return true
}
