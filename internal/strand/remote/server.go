package remote

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/preview"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/storage"
	"github.com/base698/amythest/internal/strand/store"
)

// Server binds one trusted, enrolled database. Never select a filesystem path,
// authority, object store or cookie name from a request. Mount privately.
type Server struct {
	ProjectID     string
	Store         *store.Store
	Authority     gates.Authority
	SessionCookie string
	Objects       storage.Store
}

func (s Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(SyncPath, s.serve)
	mux.HandleFunc(ArtifactPath, s.serve)
	return mux
}

func bearer(h http.Header) string {
	values := h.Values("Authorization")
	if len(values) == 1 {
		scheme, token, _ := strings.Cut(values[0], " ")
		if strings.EqualFold(scheme, "Bearer") && !strings.ContainsAny(token, " \t\r\n,") {
			return token
		}
	}
	return ""
}

func (s Server) proof(r *http.Request) access.Proof {
	if len(r.Header.Values("Authorization")) != 0 {
		return access.Proof{Bearer: bearer(r.Header)}
	}
	var p access.Proof
	if cookies := r.CookiesNamed(s.SessionCookie); s.SessionCookie != "" && len(cookies) == 1 {
		p.Cookie = cookies[0].Value
		if csrf := r.Header.Values("X-CSRF-Token"); len(csrf) == 1 {
			p.CSRF = csrf[0]
		}
	}
	return p
}

// Reject invalid transports and missing grants before taking a database
// lock (also covers MCP discovery). This can only deny access. Reviews,
// Update and the per-request access policy still verify the actual proof.
func (s Server) preflight(proof access.Proof, project string) error {
	a := s.Authority
	if s.ProjectID == "" || s.Store == nil || a.Grants == nil || a.Verifier == nil {
		return gates.ErrAuthority
	}
	var who access.Identity
	switch {
	case proof.Bearer != "":
		c, err := a.Verifier.Credential(proof.Bearer, time.Now())
		if err != nil {
			return access.ErrUnauthenticated
		}
		if c.Kind != "reader" && c.Kind != "agent" {
			return access.ErrForbidden
		}
		who = access.Client(c.ClientID)
	case !proof.MCP && proof.Cookie != "":
		session, err := a.Verifier.Verify(proof.Cookie, time.Now())
		if err != nil {
			return access.ErrUnauthenticated
		}
		who = access.User(session.User)
	default:
		return access.ErrUnauthenticated
	}
	if project != s.ProjectID || who == "" || !slices.Contains(a.Grants(project)[who], access.Read) {
		return access.ErrForbidden
	}
	return nil
}

func (s Server) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["project"]) != 1 {
		fail(w, ErrProtocol)
		return
	}
	project, proof := q.Get("project"), s.proof(r)
	if r.URL.Path == ArtifactPath {
		_, policy, err := s.read(r.Context(), project, proof, true, nil)
		if err != nil {
			fail(w, err)
			return
		}
		// The preview handler reauthorizes the exact path (and declared
		// asset, if any) and opens only the signed manifest's pointer.
		preview.Handler{Policy: policy, SessionCookie: s.SessionCookie,
			Stores: map[string]storage.Store{project: s.Objects}}.ServeHTTP(w, r)
		return
	}
	if len(q) != 1 {
		fail(w, ErrProtocol)
		return
	}
	var patch *Patch
	switch r.Method {
	case http.MethodGet:
	case http.MethodPatch:
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		patch = new(Patch)
		if err != nil || media != "application/json" || decode(r.Body, maxPatch, patch) != nil || !patch.valid() {
			fail(w, ErrProtocol)
			return
		}
	default:
		w.Header().Set("Allow", "GET, PATCH")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	v, err := s.sync(r.Context(), project, proof, patch)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func status(err error) int {
	var held *access.HeldError
	switch {
	case errors.Is(err, access.ErrUnauthenticated):
		return http.StatusUnauthorized
	case errors.Is(err, access.ErrForbidden), errors.Is(err, access.ErrUnconfirmed), errors.Is(err, gates.ErrSelf), errors.Is(err, gates.ErrAuthority), errors.Is(err, store.ErrProject):
		return http.StatusForbidden
	case errors.Is(err, access.ErrUnknown):
		return http.StatusNotFound
	case errors.Is(err, store.ErrStale), errors.Is(err, access.ErrStale), errors.As(err, &held), errors.Is(err, store.ErrNotReady):
		return http.StatusConflict
	case errors.Is(err, ErrProtocol):
		return http.StatusBadRequest
	default:
		return http.StatusServiceUnavailable
	}
}

func fail(w http.ResponseWriter, err error) {
	code := status(err)
	if code == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="amythest"`)
	}
	http.Error(w, http.StatusText(code), code)
}

// Only read/change checks use this request-local policy. All write checks,
// including reauthentication and review invalidation, run again in Update
// under the store lock. No caller gets a raw Snapshot or a long-lived policy.
func (s Server) read(ctx context.Context, project string, proof access.Proof, files bool, patch *Patch) (View, *access.Policy, error) {
	var zero View
	if err := s.preflight(proof, project); err != nil {
		return zero, nil, err
	}
	// Read is privileged. First verify enrollment, MAC and Read under
	// the store lock, then join only the same whole-project revision.
	client := s.Store.ForRequest(s.Authority, proof)
	reviews, err := client.Reviews(ctx)
	if err != nil {
		return zero, nil, err
	}
	snap, err := client.Read(ctx)
	if err != nil {
		return zero, nil, err
	}
	if snap.ProjectID != project {
		return zero, nil, access.ErrForbidden
	}
	if reviews.Revision == "" || reviews.Revision != snap.Revision {
		return zero, nil, store.ErrStale
	}
	p := access.New(s.Authority.Verifier)
	for id, caps := range s.Authority.Grants(project) {
		if err := p.SetGrant(id, project, caps...); err != nil {
			return zero, nil, err
		}
	}
	scope := access.Project{Graph: snap.Graph, Rules: review.New(access.Parents(snap.Graph))}
	if files {
		scope.Published = make(map[string]artifact.Manifest)
		for id, task := range reviews.Tasks {
			if task.Manifest != nil {
				scope.Published[id] = *task.Manifest
			}
		}
	}
	if err := p.SetProject(scope); err != nil {
		return zero, nil, err
	}
	ref := strand.BeadRef{Project: project}
	if len(snap.Nodes) > 0 {
		ref.Bead = snap.Nodes[0].ID
	}
	actor, err := p.Authorize(proof, ref, access.View, time.Now())
	if err != nil {
		return zero, nil, err
	}
	if patch != nil {
		ref.Bead = patch.ID
		if _, err := p.Authorize(proof, ref, access.Change, time.Now()); err != nil {
			return zero, nil, err
		}
		for _, n := range snap.Nodes {
			if n.ID == patch.ID && (n.Status == "closed" || n.Status == "archived" || n.Workgraph != nil && n.Workgraph.Archived) {
				return zero, nil, access.ErrForbidden
			}
		}
	}
	return View{ProjectID: project, Revision: snap.Revision, Actor: access.Identity(actor.ID), Beads: content(snap)}, p, nil
}

func content(snap store.Snapshot) map[string]Fields {
	rows := make(map[string]Fields, len(snap.Nodes))
	for _, n := range snap.Nodes {
		rows[n.ID] = Fields{n.Title, n.Description, n.Acceptance, n.Priority}
	}
	return rows
}

func (s Server) sync(ctx context.Context, project string, proof access.Proof, patch *Patch) (View, error) {
	v, _, err := s.read(ctx, project, proof, false, patch)
	if err != nil || patch == nil {
		return v, err
	}
	if !patch.valid() {
		return View{}, ErrProtocol
	}
	ref := strand.BeadRef{Project: project, Bead: patch.ID}
	if patch.Revision != v.Revision {
		return View{}, store.ErrStale
	}
	if err := s.Store.ForRequest(s.Authority, proof).Update(ctx, patch.Revision, ref, patch.edit()); err != nil {
		return View{}, err
	}
	// A failed read-back is ambiguous. The client retains its base and
	// compares against a fresh read before sending anything on retry.
	next, _, err := s.read(ctx, project, proof, false, nil)
	if err != nil {
		return View{}, err
	}
	if row, ok := next.Beads[patch.ID]; !ok || !patch.matches(row) {
		return View{}, store.ErrStale
	}
	return next, nil
}
