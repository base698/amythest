package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/store"
)

const strandEditsPath = "/kanban/api/strand/edits"

type strandEditSource struct {
	Repo      string                                  `json:"repo"`
	ProjectID string                                  `json:"project_id"`
	KeyHex    string                                  `json:"gate_key_hex"`
	Grants    map[access.Identity][]access.Capability `json:"grants"`
}

// The view map supplies routing aliases only. Never derive the repository,
// project ID, gate key or grants from an export, an issue prefix or a request.
func (s *Server) mountStrandEdits(views map[string]string) {
	raw := os.Getenv("AMYTHEST_STRAND_EDITS")
	if raw == "" || s.cfg.AuthMode != "private" || s.kanbanAuth == nil {
		return
	}
	projects := s.strandEditProjects(raw, views)
	if projects == nil {
		slog.Warn("Strand editing disabled: invalid project configuration")
	}
	s.mux.HandleFunc(strandEditsPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		session, ok := s.verifiedKanbanSession(w, r, "edit Strand")
		if !ok {
			return
		}
		cookies := r.CookiesNamed(kanbanSessionCookie)
		if len(cookies) != 1 || len(r.Header.Values("Authorization")) != 0 ||
			len(r.Header.Values("Origin")) > 1 || !s.sameOrigin(r) {
			strandEditError(w, access.ErrForbidden)
			return
		}
		proof := access.Proof{Cookie: cookies[0].Value}
		switch r.Method {
		case http.MethodGet:
		case http.MethodPatch:
			if !s.requireKanbanSessionCSRF(w, r, "edit Strand") {
				return
			}
			if len(r.Header.Values("X-CSRF-Token")) != 1 {
				strandEditError(w, access.ErrForbidden)
				return
			}
			proof.CSRF = r.Header.Get("X-CSRF-Token")
		default:
			w.Header().Set("Allow", "GET, PATCH")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		// Only an absent binding can fall back to the existing snapshot.
		// An explicitly configured but broken source must fail closed.
		if projects == nil {
			http.Error(w, "Project configuration unavailable", http.StatusServiceUnavailable)
			return
		}
		q, err := url.ParseQuery(r.URL.RawQuery)
		alias := q.Get("project")
		if err != nil || len(q) != 1 || len(q["project"]) != 1 || alias == "" {
			http.Error(w, "Expected one project", http.StatusBadRequest)
			return
		}
		p, found := projects[alias]
		if !found {
			http.NotFound(w, r)
			return
		}
		// Fail before even opening a database for a missing grant. Reviews
		// and Update check proof and authorization again under the store lock.
		caps := p.authority.Grants(p.id)[access.User(session.User)]
		canEdit := slices.Contains(caps, access.Edit)
		if !slices.Contains(caps, access.Read) || r.Method == http.MethodPatch && !canEdit {
			strandEditError(w, access.ErrForbidden)
			return
		}
		var patch *strandEditPatch
		if r.Method == http.MethodPatch {
			media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
				http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
				return
			}
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
			patch = new(strandEditPatch)
			if err != nil || !decodeStrandEdit(data, patch) || patch.Revision == "" || patch.Bead == "" {
				strandEditError(w, errStrandEditInvalid)
				return
			}
			if patch.ProjectID != p.id {
				strandEditError(w, access.ErrForbidden)
				return
			}
		}
		ctx := r.Context()
		base, err := store.Open(ctx, p.repo)
		if err != nil {
			strandEditError(w, err)
			return
		}
		if patch != nil {
			var cancel context.CancelFunc
			ctx, cancel = strandWriteContext(ctx)
			defer cancel()
		}
		client := base.ForRequest(p.authority, proof)
		next, err := strandEditSync(ctx, client, p.id, r.Header.Values("If-Match"), patch)
		if err != nil {
			strandEditError(w, err)
			return
		}
		w.Header().Set("ETag", `"`+next.revision+`"`)
		s.writeJSON(w, next.response(alias, canEdit))
	})
}

// strandWriteContext lets an accepted write finish after its client leaves. The
// store journals each write before it runs bd. Stopping there would strand the
// journal, and every read of the project would fail until an operator recovered
// it. Use it for one write, never for a read, and never to try a write again.
func strandWriteContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), strandSyncWriteLimit)
}

type strandEditProject struct {
	repo, id  string
	authority gates.Authority
}

func (s *Server) strandEditProjects(raw string, views map[string]string) map[string]strandEditProject {
	var config map[string]strandEditSource
	if !decodeStrandEdit([]byte(raw), &config) || len(config) == 0 {
		return nil
	}
	projects := make(map[string]strandEditProject)
	for alias, source := range config {
		project, ok := s.strandEditProject(source, views)
		if !ok || alias == "" || views[alias] == "" {
			return nil
		}
		projects[alias] = project
	}
	return projects
}

// An export need not exist yet. Resolve its nearest existing ancestor (e.g.
// /var on macOS) and keep the missing suffix. A broken symlink or permission
// error makes the binding unsafe rather than falling back to a lexical path.
func strandEditExportPath(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for parent := absolute; ; parent = filepath.Dir(parent) {
		_, err := os.Lstat(parent)
		if errors.Is(err, os.ErrNotExist) && parent != filepath.Dir(parent) {
			continue
		}
		if err != nil {
			return "", err
		}
		real, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return "", err
		}
		suffix, err := filepath.Rel(parent, absolute)
		if err != nil {
			return "", err
		}
		return filepath.Join(real, suffix), nil
	}
}

func (s *Server) strandEditProject(src strandEditSource, views map[string]string) (strandEditProject, bool) {
	var p strandEditProject
	key, err := hex.DecodeString(src.KeyHex)
	if err != nil || len(key) != 32 || [32]byte(key) == [32]byte{} ||
		src.ProjectID == "" || strings.TrimSpace(src.ProjectID) != src.ProjectID ||
		!filepath.IsAbs(src.Repo) || len(src.Grants) == 0 {
		return p, false
	}
	repo, err := filepath.EvalSymlinks(src.Repo)
	if err != nil {
		return p, false
	}
	// Exports can live beside a repository, but never use an export as
	// the repo or let its path overlap the store's private data directory.
	private := filepath.Join(repo, ".beads")
	for _, path := range append(slices.Collect(maps.Values(views)), os.Getenv("AMYTHEST_STRAND_SNAPSHOT")) {
		if path == "" {
			continue
		}
		path, err := strandEditExportPath(path)
		if err != nil {
			return p, false
		}
		if rel, err := filepath.Rel(path, private); err == nil && filepath.IsLocal(rel) {
			return p, false
		}
		if rel, err := filepath.Rel(private, path); err == nil && filepath.IsLocal(rel) {
			return p, false
		}
	}
	policy := access.New(s.kanbanAuth)
	for id, caps := range src.Grants {
		if policy.SetGrant(id, src.ProjectID, caps...) != nil {
			return p, false
		}
	}
	p.repo, p.id = repo, src.ProjectID
	p.authority = gates.Authority{
		Key: [32]byte(key), Verifier: s.kanbanAuth,
		Grants: func(id string) map[access.Identity][]access.Capability {
			if id != src.ProjectID {
				return nil
			}
			return maps.Clone(src.Grants)
		},
		// Deliberately no Confirm. This service cannot decide or waive gates.
	}
	return p, true
}

var (
	errStrandEditInvalid     = errors.New("invalid Strand edit")
	errStrandEditUnsupported = errors.New("unsupported Strand edit")
)

func strandEditError(w http.ResponseWriter, err error) {
	var held *access.HeldError
	switch {
	case errors.Is(err, access.ErrUnauthenticated):
		http.Error(w, "Sign in again", http.StatusUnauthorized)
	case errors.Is(err, access.ErrForbidden), errors.Is(err, access.ErrUnconfirmed), errors.Is(err, access.ErrUnknown),
		errors.Is(err, gates.ErrAuthority), errors.Is(err, gates.ErrSelf), errors.Is(err, store.ErrProject):
		http.Error(w, "Project access denied", http.StatusForbidden)
	case errors.Is(err, store.ErrStale), errors.Is(err, store.ErrConflict), errors.Is(err, access.ErrStale),
		errors.Is(err, store.ErrNotReady), errors.As(err, &held):
		http.Error(w, "Project changed or held. Refresh before saving.", http.StatusConflict)
	case errors.Is(err, errStrandEditInvalid):
		http.Error(w, "Expected a single bead, project ID, revision and supported changes", http.StatusBadRequest)
	case errors.Is(err, errStrandEditUnsupported):
		http.Error(w, "Only title, description and new local prerequisite or provenance links can be saved", http.StatusUnprocessableEntity)
	default:
		// Neither bd stderr nor a failed verification is safe to return.
		http.Error(w, "Could not verify the project. Refresh before retrying.", http.StatusServiceUnavailable)
	}
}

// Reject duplicate fields, nulls, trailing objects and unknown fields instead
// of silently accepting a partial edit or ambiguous authority configuration.
func decodeStrandEdit(data []byte, into any) bool {
	if !utf8.Valid(data) || !json.Valid(data) {
		return false
	}
	tokens := json.NewDecoder(bytes.NewReader(data))
	_, patch := into.(*strandEditPatch)
	var check func(int) bool
	check = func(depth int) bool {
		token, err := tokens.Token()
		if err != nil || token == nil {
			return false
		}
		if token != json.Delim('{') && token != json.Delim('[') {
			return true
		}
		seen := map[string]bool{}
		for tokens.More() {
			if token == json.Delim('{') {
				key, err := tokens.Token()
				field, ok := key.(string)
				if err != nil || !ok || seen[field] {
					return false
				}
				// Config aliases and identity keys are case-sensitive.
				// Reject encoding/json's case aliases for struct fields.
				if (patch || depth == 1) && field != strings.ToLower(field) {
					return false
				}
				seen[field] = true
			}
			if !check(depth + 1) {
				return false
			}
		}
		_, err = tokens.Token()
		return err == nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	return check(0) && dec.Decode(into) == nil
}
