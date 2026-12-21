package area

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/migration"
)

// One repository can be linked from any number of projects. Keep the
// selection after the last unlink so relinking cannot create a second home.
type Repository struct {
	Mode  string               `json:"mode"`
	Items map[string]Selection `json:"items,omitempty"`
}
type Selection struct {
	Deleted     bool   `json:"deleted,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Title       string `json:"title"`
	Destination string `json:"destination,omitempty"`
}
type SourceTask struct {
	Forwarded    string               `json:"forwarded,omitempty"`
	Labels       []string             `json:"labels,omitempty"`
	Dependencies []strand.Dependency  `json:"dependencies,omitempty"`
	ID           string               `json:"id"`
	Title        string               `json:"title"`
	Description  string               `json:"description,omitempty"`
	Acceptance   string               `json:"acceptance,omitempty"`
	Priority     int                  `json:"priority"`
	Status       string               `json:"status,omitempty"`
	Comments     []strand.AreaComment `json:"comments,omitempty"`
}

// Fingerprint covers the source before IDs are remapped. It remains
// stable when the destination is edited or moved after publication.
func (task SourceTask) Fingerprint() string {
	task.Forwarded = ""
	raw, _ := json.Marshal(task)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

var sourceID = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._-]{0,199}$")

func (c *Catalog) selectTask(ctx context.Context, m *manifest, v View, p *Bead, in Change) (View, error) {
	tasks := in.Sources
	if in.Source != nil {
		if len(tasks) > 0 {
			return View{}, invalid("choose source or sources")
		}
		tasks = []SourceTask{*in.Source}
	}
	mode := v.modes[in.Target]
	if p == nil || p.Level != "project" || (mode != "reference" && mode != "import") || mode != in.Kind || p.Repositories[in.Target] != mode || len(tasks) == 0 {
		return View{}, invalid("select a linked repository and project")
	}
	if why := v.parentRestriction(p); why != "" {
		return View{}, invalid(why)
	}
	repo := m.Sources[in.Target]
	if repo.Items == nil {
		repo.Items = map[string]Selection{}
	}
	repo.Mode = mode
	if m.Sources == nil {
		m.Sources = map[string]Repository{}
	}
	m.Sources[in.Target] = repo
	ids := map[string]string{}
	existing := 0
	for _, task := range tasks {
		if !sourceID.MatchString(task.ID) || strings.TrimSpace(task.Title) == "" || strings.ContainsAny(task.Title, "\x00\r\n") || len(task.Title) > 500 || ids[task.ID] != "" {
			return View{}, invalid("invalid or duplicate source bead")
		}
		if mode == "reference" {
			if len(tasks) != 1 {
				return View{}, invalid("select one reference at a time")
			}
			repo.Items[task.ID] = Selection{Title: task.Title}
			return c.publish(m, p.ID)
		}
		switch task.Status {
		case "triage", "backlog", "blocked", "open":
		default:
			return View{}, invalid("only inactive, unfinished repository tasks can be imported")
		}
		if task.Priority < 0 || task.Priority > 4 {
			return View{}, invalid("invalid source priority")
		}
		fingerprint := task.Fingerprint()
		old := repo.Items[task.ID]
		if task.Forwarded != "" && old.Destination != task.Forwarded {
			return View{}, invalid("source already transferred to another destination. Inspect the original mapping")
		}
		if old.Deleted {
			return View{}, invalid("this imported bead was deleted. Inspect its repository history")
		}
		if old.Destination != "" {
			n := v.Find(old.Destination)
			if n == nil || n.Origin != in.Target || n.OriginalID != task.ID || old.Fingerprint == "" || old.Fingerprint != fingerprint {
				return View{}, invalid("the source differs from the recorded import. Compare the original ID and destination before forwarding")
			}
			existing++
			ids[task.ID] = n.ID
		} else {
			if v.Find(task.ID) != nil {
				return View{}, invalid("old ID already belongs to another bead")
			}
			ids[task.ID] = "new"
			repo.Items[task.ID] = Selection{Title: task.Title, Fingerprint: fingerprint}
		}
	}
	if existing > 0 {
		if existing != len(tasks) {
			return View{}, invalid("retry exactly the saved transfer before importing new tasks")
		}
		v.Changed = ids[tasks[0].ID]
		return v, nil
	}
	graph := map[string][]string{}
	for _, task := range tasks {
		seen := map[string]bool{}
		for _, e := range task.Dependencies {
			if ids[e.Target] == "" || e.Target == task.ID || seen[e.Target] || (e.Type != "blocks" && e.Type != "related") {
				return View{}, invalid("select both endpoints of each blocks or related link")
			}
			seen[e.Target] = true
			if e.Type == "blocks" {
				graph[task.ID] = append(graph[task.ID], e.Target)
			}
		}
	}
	visiting := map[string]bool{}
	var cycle func(string) bool
	cycle = func(id string) bool {
		if visiting[id] {
			return true
		}
		visiting[id] = true
		for _, target := range graph[id] {
			if cycle(target) {
				return true
			}
		}
		delete(graph, id)
		delete(visiting, id)
		return false
	}
	for id := range ids {
		if cycle(id) {
			return View{}, invalid("resolve prerequisite cycles in the repository first")
		}
	}
	g, _, err := c.stage(ctx, m, p.Area)
	if err != nil {
		return View{}, err
	}
	dest, err := migration.OpenProject(ctx, filepath.Join(c.dir, g.Path))
	if err != nil {
		return View{}, err
	}
	for id := range ids {
		ids[id] = dest.Prefix() + "-" + randomID()
	}
	var rows []migration.AreaRow
	for _, task := range tasks {
		n := strand.Node{ID: ids[task.ID], Type: "task", Title: task.Title, Description: task.Description, Acceptance: task.Acceptance, Priority: task.Priority, Status: task.Status, Parent: p.ID, Labels: task.Labels}
		for _, e := range task.Dependencies {
			n.Dependencies = append(n.Dependencies, strand.Dependency{Target: ids[e.Target], Type: e.Type})
		}
		fields := strand.AreaFields{Level: "task", Comments: task.Comments, Origin: in.Target, OriginalID: task.ID}
		raw, _ := json.Marshal(metadata{Fields: fields})
		rows = append(rows, migration.AreaRow{Node: n, Metadata: raw})
		item := repo.Items[task.ID]
		item.Destination = n.ID
		repo.Items[task.ID] = item
	}
	g.Snapshot, err = dest.ImportAreaRows(ctx, rows, g.Revision)
	if err != nil {
		return View{}, err
	}
	return c.publish(m, ids[tasks[0].ID])
}
