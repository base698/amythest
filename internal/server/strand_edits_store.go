package server

import (
	"context"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/store"
)

// Only request-scoped handles reach this interface. No enrollment, review
// action, controller, recovery, status change or arbitrary metadata input.
type strandEditStore interface {
	Reviews(context.Context) (store.Reviews, error)
	Read(context.Context) (store.Snapshot, error)
	Update(context.Context, string, strand.BeadRef, store.Edit) error
}

type strandEditPatch struct {
	ProjectID   string              `json:"project_id"`
	Revision    string              `json:"revision"`
	Bead        string              `json:"bead"`
	Title       *string             `json:"title,omitempty"`
	Description *string             `json:"description,omitempty"`
	Add         []strand.Dependency `json:"add,omitempty"`
}

type strandEditRead struct {
	graph    strand.Graph
	revision string
	reviews  store.Reviews
}

type strandEditResponse struct {
	strandView
	ProjectID string `json:"project_id"`
	Revision  string `json:"revision"`
	CanEdit   bool   `json:"canEdit"`
}

func (v strandEditRead) response(alias string, canEdit bool) strandEditResponse {
	// Verified holds must replace both the export's badge and its explanation.
	verified := make(map[string]strand.Readiness, len(v.reviews.Tasks))
	for id, task := range v.reviews.Tasks {
		if task != nil {
			r := task.Readiness
			r.Blocked = r.Blocked || task.Block()
			verified[id] = r
		}
	}
	view := projectViewWithReadiness(alias, v.graph, verified)
	return strandEditResponse{view, v.graph.ProjectID, v.revision, canEdit}
}

func readStrandEdit(ctx context.Context, client strandEditStore, id string) (strandEditRead, error) {
	// Read alone is privileged. Reviews verifies enrollment, the MAC, the
	// session and the project's Read grant. Join ONLY identical revisions.
	reviews, err := client.Reviews(ctx)
	if err != nil {
		return strandEditRead{}, err
	}
	snap, err := client.Read(ctx)
	if err != nil {
		return strandEditRead{}, err
	}
	if id == "" || snap.ProjectID != id {
		return strandEditRead{}, access.ErrForbidden
	}
	if reviews.Revision == "" || reviews.Revision != snap.Revision {
		return strandEditRead{}, store.ErrStale
	}
	return strandEditRead{snap.Graph, snap.Revision, reviews}, nil
}

func strandEditSync(ctx context.Context, client strandEditStore, id string, match []string, patch *strandEditPatch) (strandEditRead, error) {
	var zero strandEditRead
	v, err := readStrandEdit(ctx, client, id)
	if err != nil {
		return zero, err
	}
	if len(match) != 0 && (len(match) != 1 || match[0] != `"`+v.revision+`"`) {
		return zero, store.ErrStale
	}
	if patch == nil {
		return v, nil
	}
	if patch.ProjectID != id {
		return zero, access.ErrForbidden
	}
	if patch.Revision != v.revision {
		return zero, store.ErrStale
	}
	nodes := make(map[string]*strand.Node, len(v.graph.Nodes))
	for _, n := range v.graph.Nodes {
		nodes[n.ID] = n
	}
	subject := nodes[patch.Bead]
	if subject == nil {
		return zero, store.ErrStale
	}
	edit, err := patch.plan(subject, nodes)
	if err != nil {
		return zero, err
	}
	ref := strand.BeadRef{Project: id, Bead: subject.ID}
	// Never upgrade the submitted revision, even after an unrelated change.
	if err := client.Update(ctx, patch.Revision, ref, edit); err != nil {
		return zero, err
	}
	after, err := readStrandEdit(ctx, client, id)
	if err != nil {
		return zero, err
	}
	for _, n := range after.graph.Nodes {
		if n.ID == ref.Bead && patch.matches(n) {
			return after, nil
		}
	}
	return zero, store.ErrStale
}

func (p strandEditPatch) plan(subject *strand.Node, nodes map[string]*strand.Node) (store.Edit, error) {
	var zero store.Edit
	if subject.Status == "closed" || subject.Status == "archived" || subject.Workgraph != nil && subject.Workgraph.Archived {
		return zero, access.ErrForbidden
	}
	if p.Title == nil && p.Description == nil && len(p.Add) == 0 ||
		p.Title != nil && (strings.TrimSpace(*p.Title) == "" || strings.ContainsAny(*p.Title, "\x00\r\n")) ||
		p.Description != nil && strings.ContainsRune(*p.Description, 0) {
		return zero, errStrandEditInvalid
	}
	edit := store.Edit{Title: p.Title, Description: p.Description}
	// Additions only. Keep every existing edge (including unknown or external
	// kinds) and never translate an omitted target into a removal.
	used := map[string]bool{subject.Parent: true, subject.ID: true}
	for _, d := range subject.Dependencies {
		used[d.Target] = true
	}
	for _, d := range p.Add {
		if d.Type != "blocks" && d.Type != "discovered-from" || used[d.Target] || nodes[d.Target] == nil {
			return zero, errStrandEditUnsupported
		}
		if d.Type == "blocks" && strandEditCycle(nodes, d.Target, subject.ID) {
			return zero, errStrandEditUnsupported
		}
		used[d.Target] = true
		edit.Add = append(edit.Add, store.Link{Type: d.Type, Target: strand.BeadRef{Project: p.ProjectID, Bead: d.Target}})
	}
	return edit, nil
}

// Also account for legacy prerequisite kinds when previewing a new block.
// The store independently validates the complete batch under its writer lock.
func strandEditCycle(nodes map[string]*strand.Node, start, goal string) bool {
	seen := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, d := range nodes[id].Dependencies {
			switch d.Type {
			case "blocks", "conditional-blocks", "waits-for", "depends-on", "blocked-by":
				if d.Target == goal {
					return true
				}
				if !seen[d.Target] && nodes[d.Target] != nil {
					seen[d.Target] = true
					queue = append(queue, d.Target)
				}
			}
		}
	}
	return false
}

func (p strandEditPatch) matches(n *strand.Node) bool {
	if p.Title != nil && n.Title != *p.Title || p.Description != nil && n.Description != *p.Description {
		return false
	}
	for _, d := range p.Add {
		if !slices.Contains(n.Dependencies, d) {
			return false
		}
	}
	return true
}
