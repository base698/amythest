package server

import (
	"errors"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/inbox"
	"github.com/base698/amythest/internal/strand/store"
)

const (
	strandInboxPath    = "/kanban/api/strand/inbox"
	strandInboxConfirm = strandInboxPath + "/confirm"
)

// Only the host may supply a ceremony or an agent launcher.
type strandInboxOptions struct {
	Ceremony   inbox.Ceremony
	Start      inbox.Start
	passkeys   map[string]*strandPasskey
	enrollment *strandEnrollment
	library    *strandLibrary
}

type strandInboxView struct {
	Project string `json:"project"`
	inbox.Queue
}

// mountStrandInbox needs the enrolled projects of AMYTHEST_STRAND_EDITS and a
// private folder in AMYTHEST_STRAND_INBOX for the decision log.
func (s *Server) mountStrandInbox(views map[string]string, opts strandInboxOptions) {
	root, raw := os.Getenv("AMYTHEST_STRAND_INBOX"), os.Getenv("AMYTHEST_STRAND_EDITS")
	if root == "" || (raw == "" && opts.library == nil) || s.cfg.AuthMode != "private" || s.kanbanAuth == nil {
		return
	}
	projects := map[string]strandEditProject{}
	if raw != "" {
		projects = s.strandEditProjects(raw, views)
		if projects == nil {
			return
		}
	}
	// Check one set of credentials per physical project before expanding the
	// library to its aliases. All roots deliberately share the same grants.
	if l := opts.library; l != nil {
		for alias := range l.roots {
			if _, exists := projects[alias]; exists {
				return
			}
		}
		if _, exists := projects[""]; exists {
			return
		}
		projects[""] = l.project
	}
	dir, ok := s.strandInboxDir(root, views, projects)
	if !ok {
		slog.Warn("Strand inbox disabled: check the project configuration and the private log folder")
		return
	}
	if l := opts.library; l != nil {
		delete(projects, "")
		for alias := range l.roots {
			projects[alias] = l.project
		}
	}
	if opts.Ceremony == nil && os.Getenv("AMYTHEST_STRAND_PASSKEYS") == "" {
		opts.enrollment = s.strandEnrollment(dir, projects)
	}
	if raw := os.Getenv("AMYTHEST_STRAND_PASSKEYS"); opts.Ceremony == nil && raw != "" {
		var err error
		opts.passkeys, err = strandPasskeys(dir, raw, s.cfg.AuthAllowHTTP)
		if err != nil {
			slog.Warn("Strand inbox read-only: check the passkey registrations and private state")
		}
	}
	handler := func(w http.ResponseWriter, r *http.Request) { s.serveStrandInbox(w, r, dir, projects, opts) }
	s.mux.HandleFunc(strandInboxPath, handler)
	s.mux.HandleFunc(strandInboxConfirm, handler)
	s.mux.HandleFunc(strandRoutesPath, handler)
	s.mux.HandleFunc(strandRoutesPath+"/confirm", handler)
}

// The log holds notes and names. Keep it out of anything served, exported or
// checked out, and give each project ID one set of grants.
func (s *Server) strandInboxDir(root string, views map[string]string, projects map[string]strandEditProject) (string, bool) {
	dir, err := filepath.EvalSymlinks(root)
	if err != nil || !filepath.IsAbs(root) || !privatePairDir(root) || len(projects) == 0 {
		return "", false
	}
	avoid := append(slices.Collect(maps.Values(views)), s.cfg.Vault, os.Getenv("AMYTHEST_STRAND_SNAPSHOT"), os.Getenv("AMYTHEST_STRAND_PAIRING"))
	seen := map[string]bool{}
	for _, p := range projects {
		if seen[p.id] {
			return "", false
		}
		seen[p.id] = true
		avoid = append(avoid, p.repo)
	}
	for _, path := range avoid {
		if path == "" {
			continue
		}
		real, err := strandEditExportPath(path)
		if err != nil || pairContains(dir, real) || pairContains(real, dir) {
			return "", false
		}
	}
	return dir, true
}

func (s *Server) serveStrandInbox(w http.ResponseWriter, r *http.Request, dir string, projects map[string]strandEditProject, opts strandInboxOptions) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	session, ok := s.verifiedKanbanSession(w, r, "review Strand")
	if !ok {
		return
	}
	// Only a browser session can be a person. Never accept a bearer here, and
	// never choose between two cookies.
	cookies := r.CookiesNamed(kanbanSessionCookie)
	if len(cookies) != 1 || len(r.Header.Values("Authorization")) != 0 || len(r.Header.Values("Origin")) > 1 || !s.sameOrigin(r) {
		strandInboxError(w, access.ErrForbidden)
		return
	}
	routes := r.URL.Path == strandRoutesPath || r.URL.Path == strandRoutesPath+"/confirm"
	confirm := r.URL.Path == strandInboxConfirm || r.URL.Path == strandRoutesPath+"/confirm"
	write := r.Method == http.MethodPost
	if !write && (confirm || r.Method != http.MethodGet) {
		w.Header().Set("Allow", map[bool]string{true: "POST", false: "GET, POST"}[confirm])
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	proof := access.Proof{Cookie: cookies[0].Value}
	if write {
		if !s.requireKanbanSessionCSRF(w, r, "review Strand") {
			return
		}
		if len(r.Header.Values("X-CSRF-Token")) != 1 {
			strandInboxError(w, access.ErrForbidden)
			return
		}
		proof.CSRF = r.Header.Get("X-CSRF-Token")
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	alias := q.Get("project")
	if err != nil || len(q) != 1 || len(q["project"]) != 1 || alias == "" {
		http.Error(w, "Expected one project", http.StatusBadRequest)
		return
	}
	p, ok := projects[alias]
	if !ok {
		http.NotFound(w, r)
		return
	}
	// Refuse before opening a database. The store checks all of this again,
	// under its lock.
	grants := p.authority.Grants(p.id)
	caps := grants[access.User(session.User)]
	if !slices.Contains(caps, access.Read) || !slices.Contains(caps, access.Review) {
		strandInboxError(w, access.ErrForbidden)
		return
	}
	var req inbox.Request
	var change handoffRequest
	if write {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
			http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil || routes && !decodePair(data, &change) || !routes && !decodePair(data, &req) {
			strandInboxError(w, inbox.ErrInvalid)
			return
		}
	}
	ctx := r.Context()
	base, err := store.Open(ctx, p.repo)
	if err != nil {
		strandInboxError(w, err)
		return
	}
	service := inbox.Service{
		Project: p.id, User: session.User, Grants: grants, Dir: dir, Key: p.authority.Key, Ceremony: opts.Ceremony, Start: opts.Start,
		Open: func(confirm inbox.Confirm) inbox.Store {
			a := p.authority
			a.Confirm = confirm
			return base.ForRequest(a, proof)
		},
	}
	if l := opts.library; l != nil {
		service.Root = l.roots[alias]
	}
	if key := opts.enrollment.key(session.User); key != nil {
		service.Ceremony = key
	}
	if key := opts.passkeys[session.User]; key != nil {
		service.Ceremony = key
	}
	if routes {
		s.serveStrandRoutes(w, r, alias, p, service, base, proof, change, confirm)
		return
	}
	var out any
	switch {
	case confirm:
		var prompt string
		prompt, err = service.Begin(ctx, req)
		out = map[string]string{"prompt": prompt}
	case write:
		// One decision can take several journaled writes. Finish it once, even
		// if the person closes the page. Asking for a prompt records nothing,
		// so that still stops with its client.
		ctx, cancel := strandWriteContext(ctx)
		defer cancel()
		out, err = service.Decide(ctx, req)
	default:
		var queue inbox.Queue
		queue, err = service.Queue(ctx)
		if err == nil && s.strandOutputs != nil {
			published := make(map[string][]strandArtifactEntry)
			for _, item := range queue.Items {
				for i := range item.Evidence {
					e := &item.Evidence[i]
					if len(e.Selection) == 0 {
						continue
					}
					files, checked := published[e.Bead]
					if !checked {
						files = s.strandOutputs(r, p.id, e.Bead)
						published[e.Bead] = files
					}
					if len(files) > 0 && reflect.DeepEqual(files[0].selection, e.Selection) {
						e.Publication = files[0].publication
					}
				}
			}
		}
		out = strandInboxView{alias, queue}
	}
	if err != nil {
		strandInboxError(w, err)
		return
	}
	s.writeJSON(w, out)
}

func strandInboxError(w http.ResponseWriter, err error) {
	var no *inbox.UnavailableError
	var held *access.HeldError
	switch {
	case errors.As(err, &no) && no.Reason == inbox.NoConfirmation:
		http.Error(w, "This server can't confirm that a person is deciding", http.StatusForbidden)
	case errors.As(err, &no) && (no.Reason == inbox.Contributor || no.Reason == inbox.NoGrant), errors.Is(err, gates.ErrSelf):
		http.Error(w, "You can't do this to work you contributed to or have no grant for", http.StatusForbidden)
	case errors.As(err, &no) && no.Reason == inbox.OnlyReviewer:
		http.Error(w, "Nobody else could review this after you took it over", http.StatusConflict)
	case errors.Is(err, gates.ErrDecided), errors.As(err, &no) && no.Reason == inbox.Decided:
		http.Error(w, "This version already has a decision", http.StatusConflict)
	case errors.Is(err, access.ErrUnauthenticated):
		http.Error(w, "Sign in again", http.StatusUnauthorized)
	case errors.Is(err, access.ErrUnconfirmed):
		http.Error(w, "Confirm this decision again", http.StatusForbidden)
	case errors.Is(err, access.ErrForbidden), errors.Is(err, gates.ErrAuthority), errors.Is(err, store.ErrProject):
		http.Error(w, "Project access denied", http.StatusForbidden)
	case errors.Is(err, inbox.ErrInvalid):
		http.Error(w, "Invalid decision", http.StatusBadRequest)
	case errors.As(err, &no), errors.As(err, &held), errors.Is(err, store.ErrStale), errors.Is(err, access.ErrStale),
		errors.Is(err, access.ErrUnknown), errors.Is(err, store.ErrNotReady), errors.Is(err, store.ErrConflict):
		http.Error(w, "The project changed or is held. Refresh before deciding.", http.StatusConflict)
	default:
		// bd's output can contain private text. The decision may have been
		// recorded, and sending the same request again will tell.
		http.Error(w, "Could not verify the decision. Refresh before retrying.", http.StatusServiceUnavailable)
	}
}
