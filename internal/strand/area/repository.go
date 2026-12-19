package area

import (
	"context"
	"regexp"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

// One repository can be linked from any number of projects. Keep the
// selection after the last unlink so relinking cannot create a second home.
type Repository struct {
	Mode  string               `json:"mode"`
	Items map[string]Selection `json:"items,omitempty"`
}
type Selection struct {
	Title       string `json:"title"`
	Destination string `json:"destination,omitempty"`
}
type SourceTask struct {
	ID          string               `json:"id"`
	Title       string               `json:"title"`
	Description string               `json:"description,omitempty"`
	Acceptance  string               `json:"acceptance,omitempty"`
	Priority    int                  `json:"priority"`
	Status      string               `json:"status,omitempty"`
	Comments    []strand.AreaComment `json:"comments,omitempty"`
}

var sourceID = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,199}$")

func (c *Catalog) selectTask(ctx context.Context, m *manifest, v View, p *Bead, in Change) (View, error) {
	task := in.Source
	mode := v.modes[in.Target]
	if p == nil || p.Level != "project" || mode == "" || mode != in.Kind || p.Repositories[in.Target] != mode || task == nil || !v.accepts(p) {
		return View{}, invalid("select a linked repository and project")
	}
	if !sourceID.MatchString(task.ID) || strings.TrimSpace(task.Title) == "" || strings.ContainsAny(task.Title, "\x00\r\n") || len(task.Title) > 500 {
		return View{}, invalid("invalid source bead")
	}
	repo := m.Sources[in.Target]
	if repo.Items == nil {
		repo.Items = map[string]Selection{}
	}
	item := Selection{Title: task.Title}
	changed := p.ID
	if mode == "import" {
		if old := repo.Items[task.ID].Destination; old != "" {
			if n := v.Find(old); n != nil {
				v.Changed = n.ID
				return v, nil
			}
			return View{}, store.ErrConflict
		}
		if v.Find(task.ID) != nil {
			return View{}, invalid("old ID already belongs to another bead")
		}
		switch task.Status {
		case "triage", "backlog", "blocked", "open":
		default:
			return View{}, invalid("only inactive, unfinished repository tasks can be imported")
		}
		if task.Priority < 0 || task.Priority > 4 {
			return View{}, invalid("invalid source priority")
		}
		g, s, err := c.stage(ctx, m, p.Area)
		if err != nil {
			return View{}, err
		}
		ref, err := s.Create(ctx, g.Revision, store.NewIssue{
			Title: task.Title, Description: task.Description, Acceptance: task.Acceptance, Priority: &task.Priority, Type: "task", Status: task.Status,
			Parent: &strand.BeadRef{Project: p.Area, Bead: p.ID},
			Area:   &strand.AreaFields{Level: "task", Comments: task.Comments, Origin: in.Target, OriginalID: task.ID},
		})
		if err != nil {
			return View{}, err
		}
		g.Snapshot, err = s.Read(ctx)
		if err != nil {
			return View{}, err
		}
		item.Destination = ref.Bead
		changed = ref.Bead
	}
	repo.Mode = mode
	repo.Items[task.ID] = item
	if m.Sources == nil {
		m.Sources = map[string]Repository{}
	}
	m.Sources[in.Target] = repo
	return c.publish(m, changed)
}
