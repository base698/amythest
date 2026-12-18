package strandapi

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
)

// Only the private board projection supplies this data. A snapshot cannot
// assert a card association or inject a link into a live board.
type strandBoardCard struct {
	Board    string          `json:"board"`
	ID       string          `json:"id"`
	DoneAt   *time.Time      `json:"doneAt,omitempty"`
	Comments []board.Comment `json:"comments,omitempty"`
}

// Present the board in file order without importing it or changing its writer.
func (s *Handler) BoardView(project, id string) (View, error) {
	b, err := s.kanban().ReadWithArchive(id)
	if err != nil || b.Name != id {
		return View{}, errors.New("unavailable board")
	}
	root := "am-board-" + id
	progress := &strand.Progress{Total: len(b.Cards)}
	view := View{Project: project, Nodes: []ViewNode{{
		ID: root, Title: b.DisplayName, Type: "epic", Description: b.Description,
		Status: "open", Column: strand.ColumnReady, Priority: 2, Archived: b.Archived, ChildProgress: progress,
	}}}
	seen := map[string]bool{root: true}
	for _, c := range b.Cards {
		priority, err := strconv.Atoi(strings.TrimPrefix(string(c.Priority), "p"))
		key := "am-" + c.ID
		if err != nil || c.ID == "" || seen[key] {
			return View{}, errors.New("invalid board card")
		}
		seen[key] = true
		status := string(c.Status)
		switch c.Status {
		case board.Ready:
			status = "open"
		case board.Done:
			status = "closed"
			progress.Completed++
		}
		view.Nodes = append(view.Nodes, ViewNode{
			ID: key, Parent: root, Title: c.Title, Description: c.Description, Type: "task",
			Status: status, UpdatedAt: c.UpdatedAt.UTC().Format(time.RFC3339Nano), Column: strand.Column(c.Status), Blocked: c.Blocked, Priority: priority,
			Assignee: c.Assignee, Labels: c.Labels, Archived: b.Archived,
			Card: &strandBoardCard{Board: id, ID: c.ID, DoneAt: c.DoneAt, Comments: c.Comments},
		})
	}
	// All cards (including archived prerequisites) must be known before
	// resolving links. The containing epic is never a card.
	delete(seen, root)
	cfg := s.cfg()
	var bases []string
	for _, base := range []string{cfg.AuthPublicURL, cfg.PreviousPublicURL()} {
		if base != "" {
			bases = append(bases, strings.TrimRight(base, "/")+"/kanban")
		}
	}
	for i := range view.Nodes {
		n := &view.Nodes[i]
		n.Dependencies = strand.BoardRequirements(project, n.ID, n.Description, seen, bases...)
	}
	return view, nil
}

// A correspondence is a navigation aid, never a dependency, a status
// transition, or authority to move work between projects.
type strandRelated struct {
	Outputs []ArtifactEntry `json:"outputs,omitempty"`
	Project string          `json:"project"`
	Bead    string          `json:"bead"`
	Title   string          `json:"title"`
	State   string          `json:"state"`
	Note    string          `json:"note,omitempty"`
}

type Match struct {
	Board   string `json:"board"`
	Card    string `json:"card"`
	Project string `json:"project"`
	Bead    string `json:"bead"`
	Note    string `json:"note,omitempty"`
}

type strandBoardLinks struct {
	boards  map[string]string
	sources map[string]string
	matches []Match
	store   board.Backend
}

func (s *Handler) readStrandBoardLinks(boards, sources map[string]string) strandBoardLinks {
	var links strandBoardLinks
	path := os.Getenv("AMYTHEST_STRAND_LINKS")
	if path == "" {
		return links
	}
	if !filepath.IsAbs(path) {
		slog.Warn("Strand links disabled: expected an absolute path")
		return links
	}
	data, err := os.ReadFile(path)
	var matches []Match
	if err != nil || !DecodeEdit(data, &matches) {
		slog.Warn("Strand links disabled: unreadable mapping")
		return links
	}
	for _, m := range matches {
		if boards[m.Board] == "" || sources[m.Project] == "" || m.Card == "" || m.Bead == "" {
			slog.Warn("Strand links disabled: expected configured projects and exact IDs")
			return links
		}
	}
	return strandBoardLinks{boards, sources, matches, s.kanban()}
}

// Resolve both endpoints against current reads. Missing and moved cards
// drop out without rebinding by title or displaying stale state.
func (l strandBoardLinks) attach(v *View) {
	if len(l.matches) == 0 {
		return
	}
	targets := map[string]map[string]strandRelated{}
	byID := map[string]*ViewNode{}
	for i := range v.Nodes {
		byID[v.Nodes[i].ID] = &v.Nodes[i]
	}
	seen := map[[3]string]bool{}
	for _, m := range l.matches {
		id, project, target := "am-"+m.Card, m.Project, m.Bead
		if v.Project == m.Project {
			id, project, target = m.Bead, m.Board, "am-"+m.Card
		} else if v.Project != m.Board {
			continue
		}
		from := byID[id]
		key := [3]string{id, project, target}
		if from == nil || seen[key] {
			continue
		}
		if _, ok := targets[project]; !ok {
			refs := map[string]strandRelated{}
			targets[project] = refs
			if path := l.sources[project]; path != "" {
				if graph, err := strand.ReadSnapshot(path); err == nil {
					for _, n := range graph.Nodes {
						refs[n.ID] = strandRelated{Project: project, Bead: n.ID, Title: n.Title, State: n.Status}
					}
				}
			} else if b, err := l.store.ReadWithArchive(l.boards[project]); err == nil && b.Name == l.boards[project] {
				for _, c := range b.Cards {
					refs["am-"+c.ID] = strandRelated{Project: project, Bead: "am-" + c.ID, Title: c.Title, State: string(c.Status)}
				}
			}
		}
		if ref, ok := targets[project][target]; ok {
			ref.Note = m.Note
			from.Related = append(from.Related, ref)
			seen[key] = true
		}
	}
}
