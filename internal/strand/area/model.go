// Package area manages the native Beads stores owned by a private Amythest
// workspace. A board is a projection of the same nodes used by the graph.
package area

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

var ErrInvalid = errors.New("invalid area operation")

func invalid(reason string) error { return fmt.Errorf("%w: %s", ErrInvalid, reason) }

type Bead struct {
	Versions      Versions `json:"versions"`
	ManualReason  string   `json:"manual_reason,omitempty"`
	NoteBacklinks []string `json:"note_backlinks,omitempty"`
	strand.Node
	strand.AreaFields
	Area       string        `json:"area"`
	Column     string        `json:"column"`
	Schedule   string        `json:"schedule,omitempty"`
	Active     int           `json:"active"`
	Blocked    int           `json:"blocked_count"`
	Remaining  int           `json:"remaining_tasks"`
	Waiting    bool          `json:"waiting,omitempty"`
	Claimable  bool          `json:"claimable"`
	ReviewOnly bool          `json:"review_only,omitempty"`
	Holds      []strand.Hold `json:"holds,omitempty"`
	Backlinks  []string      `json:"backlinks,omitempty"`
	Card       *board.Card   `json:"card,omitempty"`
	Board      string        `json:"board,omitempty"`
}

func (b *Bead) date() string {
	if b.DueDate != nil {
		return *b.DueDate
	}
	if b.Card != nil {
		return b.Card.DueDate
	}
	return ""
}

type View struct {
	ColumnOrder     map[string][]string   `json:"column_order"`
	DeltaBase       string                `json:"delta_base,omitempty"`
	Order           []string              `json:"order,omitempty"`
	Tree            string                `json:"tree,omitempty"`
	HistoryHead     string                `json:"history_head,omitempty"`
	ColumnMoves     bool                  `json:"column_moves,omitempty"`
	ManualActions   bool                  `json:"manual_actions,omitempty"`
	Deletion        *Deletion             `json:"deletion,omitempty"`
	RepositoryBeads map[string][]string   `json:"repository_beads,omitempty"`
	Sources         map[string]Repository `json:"sources,omitempty"`
	Revision        string                `json:"revision"`
	Nodes           []*Bead               `json:"nodes"`
	Aliases         map[string]string     `json:"aliases"`
	Repositories    map[string][]string   `json:"repositories"`
	Changed         string                `json:"changed,omitempty"`
	byID            map[string]*Bead
	modes           map[string]string
	boards          map[string]board.Board
}

func (v View) Find(id string) *Bead {
	if alias := v.Aliases[id]; alias != "" {
		id = alias
	}
	return v.byID[id]
}

type metadata struct {
	Fields   strand.AreaFields `json:"amythest_area"`
	Legacy   *board.Card       `json:"legacy_card,omitempty"`
	Settings *board.Board      `json:"legacy_board,omitempty"`
	Board    string            `json:"board,omitempty"`
}

func project(m *manifest, revision string) (View, error) {
	v := View{Revision: revision, Nodes: []*Bead{}, byID: map[string]*Bead{}, Aliases: map[string]string{}, Repositories: map[string][]string{}, modes: map[string]string{}, boards: map[string]board.Board{}}
	v.ManualActions = true
	v.ColumnMoves = true
	v.RepositoryBeads = map[string][]string{}
	v.Sources = m.Sources
	for id, repo := range m.Sources {
		v.modes[id] = repo.Mode
	}
	for _, a := range m.Stores {
		roots := 0
		for _, n := range a.Nodes {
			var data metadata
			if json.Unmarshal(a.Metadata[n.ID], &data) != nil || data.Fields.Level == "" || v.byID[n.ID] != nil || v.Aliases[n.ID] != "" {
				return View{}, store.ErrProject
			}
			if data.Fields.MovedTo != "" {
				v.Aliases[n.ID] = data.Fields.MovedTo
				continue
			}
			b := &Bead{Node: *n, AreaFields: data.Fields, Area: a.ProjectID, Card: data.Legacy, Board: data.Board}
			b.Dependencies = slices.Clone(n.Dependencies)
			parent := ""
			if n.Parent != "" {
				p := v.byID[n.Parent]
				if p == nil || p.Area != a.ProjectID {
					return View{}, store.ErrProject
				}
				parent = p.Level
			} else {
				roots++
			}
			if !strand.CanNest(parent, b.Level) || b.Coordinator() != (n.Type == "epic") {
				return View{}, store.ErrProject
			}
			if data.Settings != nil {
				v.boards[data.Settings.Name] = *data.Settings
				b.Board = data.Settings.Name
			}
			if b.OriginalID != "" {
				if v.byID[b.OriginalID] != nil || v.Aliases[b.OriginalID] != "" {
					return View{}, store.ErrProject
				}
				v.Aliases[b.OriginalID] = b.ID
			}
			if b.Card != nil {
				b.Card.DueDate = b.date()
				if v.Aliases[b.Card.ID] != "" || b.Card.ID == "" {
					return View{}, store.ErrProject
				}
				v.Aliases[b.Card.ID] = b.ID
				v.Aliases["am-"+b.Card.ID] = b.ID
			}
			if b.Origin != "" {
				if b.Repositories == nil {
					b.Repositories = map[string]string{}
				}
				b.Repositories[b.Origin] = "import"
			}
			for repo, mode := range b.Repositories {
				if prior := v.modes[repo]; prior != "" && prior != mode {
					return View{}, store.ErrProject
				}
				v.modes[repo] = mode
				if b.Level == "project" {
					v.Repositories[repo] = append(v.Repositories[repo], b.ID)
				} else {
					v.RepositoryBeads[repo] = append(v.RepositoryBeads[repo], b.ID)
				}
			}
			v.byID[n.ID] = b
			v.Nodes = append(v.Nodes, b)
		}
		if roots != 1 {
			return View{}, store.ErrProject
		}
	}
	for old, target := range v.Aliases {
		for i := 0; v.Aliases[target] != ""; i++ {
			if i >= len(v.Aliases) {
				return View{}, store.ErrProject
			}
			target = v.Aliases[target]
		}
		if v.byID[target] == nil {
			return View{}, store.ErrProject
		}
		v.Aliases[old] = target
	}
	graph := strand.Graph{}
	for _, b := range v.Nodes {
		for _, ref := range b.Related {
			if n := v.Find(ref.Bead); n != nil {
				b.Dependencies = append(b.Dependencies, strand.Dependency{Type: "related", Target: n.ID})
			}
		}
		for _, ref := range b.External {
			target := ref.Bead
			if n := v.Find(target); n != nil {
				target = n.ID
			}
			b.Dependencies = append(b.Dependencies, strand.Dependency{Type: "blocks", Target: target})
		}
		for _, d := range b.Dependencies {
			if d.Type == "parent-child" {
				continue
			}
			if other := v.Find(d.Target); other != nil {
				other.Backlinks = append(other.Backlinks, b.ID)
			}
		}
		graph.Nodes = append(graph.Nodes, &b.Node)
	}
	ready := strand.Evaluate(graph, nil)
	complete := map[string]int{}
	for i := len(v.Nodes) - 1; i >= 0; i-- {
		b := v.Nodes[i]
		r := ready[b.ID]
		b.Holds = r.Holds
		if b.Coordinator() {
			b.Holds = slices.DeleteFunc(slices.Clone(r.Holds), func(h strand.Hold) bool { return h.Kind == strand.HoldContainer })
		}
		if req := b.LatestRequest(); req != nil && req.State == "pending" {
			b.Holds = append(b.Holds, strand.Hold{Kind: "decision", Detail: req.Question})
			r.Blocked = true
		}
		b.Claimable = len(b.Holds) == 0
		b.ReviewOnly = v.reviewOnly(b, ready)
		switch b.Status {
		case "open":
			b.Schedule = "ready"
		case "triage", "backlog":
			b.Schedule = b.Status
		}
		switch {
		case b.Status == "discarded":
			b.Column = "discarded"
		case b.Status == "closed":
			b.Column = "done"
		case r.Blocked && !(b.Status == "review" && b.ReviewOnly):
			b.Column = "blocked"
		case b.Status == "review" || b.Status == "verify":
			b.Column = "review"
		case complete[b.ID] > 0 && b.Active == 0 && b.Blocked == 0 && b.Status != "in_progress":
			b.Column = "done"
			b.Claimable = false
		case b.Status == "in_progress" || b.Active > 0:
			b.Column = "working"
		default:
			b.Column = "open"
		}
		// An eligible handoff without a launch waits for an explicit session.
		b.Waiting = b.Claimable && (b.Released || slices.ContainsFunc(b.Dependencies, func(d strand.Dependency) bool { return d.Type == "blocks" }))
		if p := v.byID[b.Parent]; p != nil {
			if b.Column != "done" && b.Column != "discarded" {
				complete[p.ID] = -1
			} else if complete[p.ID] == 0 {
				complete[p.ID] = 1
			}
			if b.Column == "discarded" {
				continue
			}
			// Count unfinished leaves, not the number of immediate branches.
			// A task submitted for review stays in scope until it closes.
			if b.Level == "task" && b.Column != "done" {
				p.Remaining++
			}
			p.Remaining += b.Remaining
			if b.Column == "working" || b.Active > 0 || b.Status == "in_progress" {
				p.Active++
			}
			if b.hasBlockers() || b.Blocked > 0 {
				p.Blocked++
			}
		}
	}
	for _, b := range v.Nodes {
		action := "close"
		if b.Status == "closed" {
			action = "reopen"
		}
		b.ManualReason = v.manualReason(b, "user", action)
	}
	v.projectColumnOrder(m.ColumnOrder)
	return v, nil
}
