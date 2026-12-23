package strandapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/inbox"
	"github.com/base698/amythest/internal/strand/store"
)

const RoutesPath = "/kanban/api/strand/routes"

// An existing Herdr library can hold multiple independent project roots.
// An operator binds each alias to one full root ID. It shares one writer,
// one set of private grants and one review ledger across all those roots.
// This never activates general edits, replication or runner credentials.
type Library struct {
	Project EditProject
	Roots   map[string]string
	reader  *store.LibraryReader
}

func (s *Handler) ResolveLibrary(views map[string]string) (*Library, error) {
	raw := os.Getenv("AMYTHEST_STRAND_LIBRARY")
	if raw == "" {
		return nil, nil
	}
	var c struct {
		Source EditSource `json:"source"`
		Roots  []struct {
			Alias string `json:"alias"`
			Root  string `json:"root"`
		} `json:"roots"`
	}
	if !decodePair([]byte(raw), &c) || len(c.Roots) == 0 {
		return nil, store.ErrProject
	}
	p, ok := s.ResolveEditProject(c.Source, views)
	if !ok {
		return nil, store.ErrProject
	}
	seen := map[string]bool{}
	roots := map[string]string{}
	for _, binding := range c.Roots {
		alias, id := binding.Alias, binding.Root
		if views[alias] == "" || id == "" || seen[id] || roots[alias] != "" {
			return nil, store.ErrProject
		}
		roots[alias] = id
		seen[id] = true
	}
	return &Library{p, roots, store.NewLibraryReader(p.Repo)}, nil
}

func liveStrand(ctx context.Context, db *store.Store, projectID, root string) (strandEditRead, error) {
	var empty strandEditRead
	snap, reviews, err := db.ReviewedSnapshot(ctx)
	if err != nil {
		return empty, err
	}
	return projectRead(snap, reviews, projectID, root)
}
func projectRead(snap store.Snapshot, reviews store.Reviews, projectID, root string) (strandEditRead, error) {
	var empty strandEditRead
	if snap.ProjectID != projectID {
		return empty, access.ErrForbidden
	}
	graph := snap.Graph
	if root != "" {
		var err error
		graph, err = graph.Subtree(root)
		if err != nil || len(graph.Nodes) == 0 || graph.Nodes[0].ID != root || graph.Nodes[0].Parent != "" || graph.Nodes[0].Type != "epic" {
			return empty, store.ErrProject
		}
	}
	return strandEditRead{graph, snap.Revision, reviews}, nil
}

func (l *Library) View(r *http.Request, alias string) (EditResponse, error) {
	var empty EditResponse
	cookies := r.CookiesNamed(kanbanSessionCookie)
	if len(cookies) != 1 || len(r.Header.Values("Authorization")) != 0 {
		return empty, access.ErrForbidden
	}
	p := l.Project
	if l.reader == nil || l.Roots[alias] == "" {
		return empty, store.ErrProject
	}
	snap, reviews, err := l.reader.Read(r.Context(), p.Authority, access.Proof{Cookie: cookies[0].Value})
	if err != nil {
		return empty, err
	}
	defer observeProjection(time.Now())
	v, err := projectRead(snap, reviews, p.ID, l.Roots[alias])
	if err != nil {
		return empty, err
	}
	out := v.response(alias, false)
	// Local chat prompts, owners and raw artifact paths were never published
	// by the library's public projection. Keep those private after cutover.
	for i := range out.Nodes {
		n := &out.Nodes[i]
		n.Description = ""
		n.Acceptance = ""
		n.Assignee = ""
		n.Labels = nil
	}
	return out, nil
}

type HandoffRequest struct {
	Revision string   `json:"revision"`
	ID       string   `json:"id"`
	Gate     string   `json:"gate"`
	Beads    []string `json:"beads"`
	Response string   `json:"response,omitempty"`
}
type HandoffPanel struct {
	Project      string          `json:"project"`
	Revision     string          `json:"revision"`
	Routes       []store.Handoff `json:"routes"`
	CanConfirm   bool            `json:"canConfirm"`
	CanConfigure bool            `json:"canConfigure"`
}

// Shares the inbox's verified session, origin, CSRF, project grants and
// passkey verifier. An agent token can't change the review policy.
func (s *Handler) serveStrandRoutes(w http.ResponseWriter, r *http.Request, alias string, p EditProject, service inbox.Service, db *store.Store, proof access.Proof, req HandoffRequest, confirm bool) {
	ctx := r.Context()
	canEdit := slices.Contains(service.Grants[access.User(service.User)], access.Edit)
	read := func() (HandoffPanel, error) {
		v, err := liveStrand(ctx, db.ForRequest(p.Authority, proof), p.ID, service.Root)
		if err != nil {
			return HandoffPanel{}, err
		}
		return HandoffPanel{alias, v.revision, store.Handoffs(v.graph), service.Ceremony != nil, canEdit}, nil
	}
	panel, err := read()
	if err != nil {
		strandInboxError(w, err)
		return
	}
	if r.Method == http.MethodGet {
		s.writeJSON(w, panel)
		return
	}
	if !canEdit || service.Ceremony == nil {
		strandInboxError(w, access.ErrForbidden)
		return
	}
	if panel.Revision != req.Revision {
		strandInboxError(w, store.ErrStale)
		return
	}
	idx := slices.IndexFunc(panel.Routes, func(h store.Handoff) bool { return h.ID == req.ID })
	if idx < 0 || req.Beads == nil || confirm != (req.Response == "") {
		strandInboxError(w, inbox.ErrInvalid)
		return
	}
	var prompt string
	asking := errors.New("prompt requested")
	a := p.Authority
	a.Confirm = func(ctx context.Context, c gates.Challenge) error {
		if !confirm {
			return service.Ceremony.Finish(ctx, c, req.Response)
		}
		value, err := service.Ceremony.Begin(ctx, c)
		if err != nil {
			return err
		}
		prompt = value
		return asking // Stop the write before any persistence.
	}
	if !confirm {
		var cancel context.CancelFunc
		ctx, cancel = WriteContext(ctx)
		defer cancel()
	}
	err = db.ForRequest(a, proof).ConfigureHandoff(ctx, req.Revision, panel.Routes[idx].Scope, req.ID, req.Gate, req.Beads)
	if confirm && errors.Is(err, asking) && prompt != "" {
		s.writeJSON(w, map[string]string{"prompt": prompt})
		return
	}
	if errors.Is(err, store.ErrHandoff) {
		err = inbox.ErrInvalid
	}
	if err == nil {
		panel, err = read()
	}
	if err != nil {
		strandInboxError(w, err)
		return
	}
	s.writeJSON(w, panel)
}
