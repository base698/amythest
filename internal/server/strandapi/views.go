package strandapi

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/strand"
)

// Only the administrator's explicit view allowlist grants whole-project reads.
// AMYTHEST_STRAND_SNAPSHOT is a separate, counts-only permission.
func (s *Handler) MountViews(raw string) {
	if s.cfg().AuthMode != "private" || s.kanbanAuth() == nil || raw == "" {
		return
	}
	var sources map[string]string
	if err := json.Unmarshal([]byte(raw), &sources); err != nil || len(sources) == 0 {
		slog.Warn("Strand views disabled: expected a project to snapshot map")
		return
	}
	projects := slices.Sorted(maps.Keys(sources))
	boards := make(map[string]string)
	for name, path := range sources {
		if name == "" || name != strings.TrimSpace(name) {
			slog.Warn("Strand views disabled: invalid project name")
			return
		}
		if id, ok := strings.CutPrefix(path, "board:"); ok {
			if !slices.Contains(s.kanban().BoardNames(), id) {
				slog.Warn("Strand views disabled: unknown board")
				return
			}
			// A live board is never an enrolled Beads project. Keep these
			// aliases out of the edit, identity and artifact adapters.
			boards[name] = id
			delete(sources, name)
		} else if !filepath.IsAbs(path) {
			slog.Warn("Strand views disabled: expected absolute paths or board IDs")
			return
		}
	}
	library, libErr := s.ResolveLibrary(sources)
	if libErr != nil {
		slog.Warn("Invalid Strand library binding. Snapshot reads disabled.")
	}
	s.mountStrandHistory(sources)
	s.MountEdits(sources)
	s.MountInbox(sources, InboxOptions{Library: library})
	s.MountSync(sources)
	s.mountStrandCanvas(sources, library, boards)
	s.mountStrandPairing(sources)
	s.mountStrandNotes(sources)
	s.viewSources = maps.Clone(sources)
	s.viewLive = map[string]bool{}
	if library != nil {
		for alias := range library.Roots {
			s.viewLive[alias] = true
		}
	}
	links := s.readStrandBoardLinks(boards, sources)
	s.mux().HandleFunc("/kanban/api/strand", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !s.requireKanbanSession(w, r, "view Strand") {
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "GET required", http.StatusMethodNotAllowed)
			return
		}
		q := r.URL.Query()
		op := "metadata"
		if alias := q.Get("project"); alias != "" && !q.Has("bindings") && !q.Has("canvases") {
			switch {
			case boards[alias] != "":
				op = "board"
			case library != nil && library.Roots[alias] != "":
				op = "library"
			default:
				op = "snapshot"
			}
		}
		reads[op].Add(1)
		switch {
		case q.Has("canvases"):
			// A board projection can read its own live drawings. The
			// separate enrolled route owns attachments and evidence.
			project, bead := q.Get("project"), q.Get("canvases")
			board, ok := boards[project]
			if !ok || s.canvases() == nil || len(q) != 2 || len(q["project"]) != 1 || len(q["canvases"]) != 1 || bead == "" {
				http.NotFound(w, r)
				return
			}
			s.serveBoardCanvases(w, r, project, board, bead)
		case q.Has("bindings"):
			s.writeJSON(w, boards)
		case q.Has("project"):
			project := q.Get("project")
			if id, ok := boards[project]; ok {
				view, err := s.BoardView(project, id)
				if err != nil {
					http.Error(w, "Strand board unavailable", http.StatusServiceUnavailable)
					return
				}
				links.attach(&view)
				// Keep the owning project and bead on every linked file. Only
				// the underlying publication can authorize its discovery.
				if s.Outputs != nil {
					for _, n := range view.Nodes {
						for j := range n.Related {
							ref := &n.Related[j]
							ref.Outputs = s.Outputs(r, ref.Project, ref.Bead)
						}
					}
				}
				s.writeJSON(w, view)
				return
			}
			path, ok := sources[project]
			if !ok {
				http.NotFound(w, r)
				return
			}
			if libErr != nil {
				http.Error(w, "Strand library unavailable", http.StatusServiceUnavailable)
				return
			}
			if library != nil && library.Roots[project] != "" {
				live, err := library.View(r, project)
				if err != nil {
					strandEditError(w, err)
					return
				}
				if s.Outputs != nil {
					for i, n := range live.Nodes {
						live.Nodes[i].Outputs = s.Outputs(r, project, n.ID)
					}
				}
				links.attach(&live.View)
				s.writeJSON(w, struct {
					View
					ReviewProject string `json:"review_project_id"`
					CanvasProject string `json:"canvas_project_id"`
					Revision      string `json:"revision"`
				}{live.View, live.ProjectID, live.ProjectID, live.Revision})
				return
			}
			g, err := strand.ReadSnapshot(path)
			if err != nil {
				// A parser error may include issue content or a private filename.
				http.Error(w, "Strand snapshot unavailable", http.StatusServiceUnavailable)
				return
			}
			view := projectView(project, g)
			if s.Outputs != nil {
				for i, n := range view.Nodes {
					view.Nodes[i].Outputs = s.Outputs(r, project, n.ID)
				}
			}
			links.attach(&view)
			s.writeJSON(w, view)
		case q.Has("card"):
			// Resolve only an unambiguous link, including across projects.
			card := q.Get("card")
			var match map[string]string
			if card != "" {
				for key, path := range sources {
					g, err := strand.ReadSnapshot(path)
					if err != nil {
						s.writeJSON(w, nil)
						return
					}
					for _, n := range g.Nodes {
						if linkedCardID(n.ExternalRef, s.cfg().AuthPublicURL, s.cfg().PreviousPublicURL()) == card {
							if match != nil {
								s.writeJSON(w, nil)
								return
							}
							match = map[string]string{"project": key, "bead": n.ID}
						}
					}
				}
				// Explicit workgraph links take precedence over the card's
				// own board. A card in two board projections is ambiguous.
				if match == nil {
					for key, id := range boards {
						b, err := s.kanban().ReadWithArchive(id)
						if err != nil || b.Name != id {
							s.writeJSON(w, nil)
							return
						}
						for _, c := range b.Cards {
							if c.ID == card {
								if match != nil {
									s.writeJSON(w, nil)
									return
								}
								match = map[string]string{"project": key, "bead": "am-" + c.ID}
							}
						}
					}
				}
			}
			s.writeJSON(w, match)
		default:
			s.writeJSON(w, projects)
		}
	})
}

// Keep references, raw metadata, session identities, handoff details and
// credentials out of the wire format. Use resolved containment exactly once.
type ViewNode struct {
	UpdatedAt      string              `json:"updatedAt,omitempty"`
	ID             string              `json:"id"`
	Title          string              `json:"title"`
	Type           string              `json:"type"`
	Status         string              `json:"status"`
	Column         strand.Column       `json:"column"`
	Blocked        bool                `json:"blocked,omitempty"`
	Waiting        []Wait              `json:"waiting,omitempty"`
	Inputs         []string            `json:"inputs,omitempty"`
	Outputs        []ArtifactEntry     `json:"outputs,omitempty"`
	Provider       string              `json:"provider,omitempty"`
	Role           string              `json:"role,omitempty"`
	ControllerBead string              `json:"controller_bead,omitempty"`
	Workgraph      bool                `json:"workgraph,omitempty"`
	Archived       bool                `json:"archived,omitempty"`
	Priority       int                 `json:"priority"`
	Description    string              `json:"description,omitempty"`
	Acceptance     string              `json:"acceptance,omitempty"`
	Assignee       string              `json:"assignee,omitempty"`
	Labels         []string            `json:"labels,omitempty"`
	Parent         string              `json:"parent,omitempty"`
	ChildProgress  *strand.Progress    `json:"childProgress,omitempty"`
	Dependencies   []strand.Dependency `json:"dependencies,omitempty"`
	Card           *strandBoardCard    `json:"card,omitempty"`
	Related        []strandRelated     `json:"related,omitempty"`
}

type View struct {
	Project string     `json:"project"`
	Nodes   []ViewNode `json:"nodes"`
}

type Wait struct {
	Kind string `json:"kind"`
	Bead string `json:"bead,omitempty"`
}

// Only expose a finite set of reasons and references to visible beads. Raw
// evaluator details can contain session identities or untrusted metadata.
func (n *ViewNode) setReadiness(r strand.Readiness, refs map[string]string) {
	n.Blocked = r.Blocked
	n.Waiting = nil
	if !r.Blocked || n.Column == strand.ColumnDone {
		return
	}
	for _, h := range r.Holds {
		var wait Wait
		wait.Kind = string(h.Kind)
		switch h.Kind {
		case strand.HoldPrerequisite, strand.HoldAncestor:
			wait.Bead = h.Source
		case strand.HoldHandoff:
			wait.Bead = refs[h.Source]
			switch h.Detail {
			case "pending review", "review pending":
				wait.Kind = "review"
			case "no approval verdict":
				wait.Kind = "approval"
			case "unknown source session", "unknown source workgraph", "unresolved entry", "epic entry":
				wait.Kind = "unresolved"
			case "handoff cycle":
				wait.Kind = "cycle"
			}
		case strand.HoldNative, strand.HoldStatus:
		default:
			continue
		}
		if !slices.Contains(n.Waiting, wait) {
			n.Waiting = append(n.Waiting, wait)
		}
	}
}

func projectView(project string, g strand.Graph) View {
	return projectViewWithReadiness(project, g, nil)
}

func projectViewWithReadiness(project string, g strand.Graph, verified map[string]strand.Readiness) View {
	status := strand.Evaluate(g, nil)
	inputs := strand.HandoffSources(g)
	refs := map[string]string{}
	controllers := map[string]string{}
	parents := map[string]string{}
	type membership struct{ parent, session string }
	members := map[membership]string{}
	for _, n := range g.Nodes {
		parents[n.ID] = n.Parent
		if w := n.Workgraph; w != nil && w.Member != nil && w.Member.ID != "" && n.Type != "epic" {
			key := membership{n.Parent, w.Member.ID}
			if _, seen := members[key]; seen {
				members[key] = "" // ambiguous even if a third record follows
			} else {
				members[key] = n.ID
			}
		}
		if n.Type == "epic" && n.Workgraph != nil && n.Workgraph.ID != "" {
			refs["workgraph:"+n.Workgraph.ID] = n.ID
			if c := n.Workgraph.Controller; c != nil {
				controllers[n.ID] = c.ID
			}
		}
	}
	view := View{Project: project, Nodes: make([]ViewNode, 0, len(g.Nodes))}
	for _, n := range g.Nodes {
		place := status[n.ID]
		node := ViewNode{
			ID: n.ID, Title: n.Title, Type: n.Type, Status: n.Status, Column: place.Column, UpdatedAt: n.UpdatedAt,
			Inputs: inputs[n.ID], Workgraph: n.Type == "epic" && n.Workgraph != nil, Archived: n.Status == "archived" || n.Workgraph != nil && n.Workgraph.Archived,
			Priority: n.Priority, Description: n.Description, Acceptance: n.Acceptance, Assignee: n.Assignee,
			Labels: n.Labels, Parent: n.Parent, ChildProgress: n.ChildProgress,
		}
		// A child Strand can share a controller with an ancestor. Only
		// expose a bead already in this projection, never a session ID.
		if id := controllers[n.ID]; id != "" {
			scope := n.ID
			for i := 0; scope != "" && i < len(parents); i++ {
				if bead, ok := members[membership{scope, id}]; ok {
					node.ControllerBead = bead
					break
				}
				scope = parents[scope]
			}
		}
		if wg := n.Workgraph; wg != nil && wg.Member != nil {
			member := wg.Member
			switch strings.ToLower(member.Provider) {
			case "claude":
				node.Provider = "Claude"
			case "codex":
				node.Provider = "Codex"
			}
			if member.ID != "" && controllers[n.Parent] == member.ID && members[membership{n.Parent, member.ID}] == n.ID {
				node.Role = "Controller"
			} else if member.Helper {
				node.Role = "Helper"
			}
		}
		if v, ok := verified[n.ID]; ok {
			place = v
		}
		node.setReadiness(place, refs)
		for _, d := range n.Dependencies {
			if d.Type != "parent-child" {
				node.Dependencies = append(node.Dependencies, d)
			}
		}
		view.Nodes = append(view.Nodes, node)
	}
	return view
}
