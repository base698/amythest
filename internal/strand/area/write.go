package area

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

type Change struct {
	Receipt     string       `json:"receipt,omitempty"`
	PreferDelta bool         `json:"-"`
	Expected    string       `json:"expected,omitempty"`
	Cascade     bool         `json:"cascade,omitempty"`
	Confirm     string       `json:"confirm,omitempty"`
	Sources     []SourceTask `json:"sources,omitempty"`
	Request     string       `json:"request,omitempty"`
	Options     []string     `json:"options,omitempty"`
	Choice      int          `json:"choice,omitempty"`
	Report      string       `json:"report,omitempty"`
	Source      *SourceTask  `json:"source,omitempty"`
	Revision    string       `json:"revision"`
	Action      string       `json:"action"`
	Bead        string       `json:"bead,omitempty"`
	Level       string       `json:"level,omitempty"`
	Parent      string       `json:"parent,omitempty"`
	Title       string       `json:"title,omitempty"`
	Description *string      `json:"description,omitempty"`
	DueDate     *string      `json:"dueDate,omitempty"`
	Priority    *int         `json:"priority,omitempty"`
	Status      string       `json:"status,omitempty"`
	Session     string       `json:"session,omitempty"`
	Text        string       `json:"text,omitempty"`
	Target      string       `json:"target,omitempty"`
	Kind        string       `json:"kind,omitempty"`
}

func (c *Catalog) Apply(ctx context.Context, actor string, in Change) (View, error) {
	var zero View
	if actor == "" || in.Revision == "" {
		return zero, invalid("actor and revision required")
	}
	if strings.ContainsAny(in.Title, "\n\r\x00") || len(in.Title) > 500 || len(in.Text) > 32000 || in.Description != nil && len(*in.Description) > 64000 {
		return zero, invalid("invalid title or text length")
	}
	if in.Priority != nil && (*in.Priority < 0 || *in.Priority > 3) {
		return zero, invalid("priority must be 0 through 3")
	}
	if in.DueDate != nil {
		if in.Action != "edit" && (in.Action != "new" || in.Level != "task") {
			return zero, invalid("due dates are for tasks only")
		}
		if d := *in.DueDate; d != "" {
			if date, err := time.Parse(time.DateOnly, d); err != nil || date.Year() == 0 {
				return zero, invalid("use YYYY-MM-DD for the due date or clear it")
			}
		}
	}
	if in.Expected != "" {
		reserved, err := c.reserveArea(ctx, in)
		if err != nil {
			return zero, err
		}
		defer reserved.Close()
	}
	// Initialization can take seconds. Never hold up other writers while
	// waiting for it. Recheck the exact revision under the publication lock.
	var blank emptyArea
	if in.Action == "new" && in.Level == "area" && in.Parent == "" {
		if strings.TrimSpace(in.Title) == "" || in.Bead != "" || in.Source != nil || len(in.Sources) != 0 {
			return zero, invalid("new area requires a title and no existing bead")
		}
		if !slices.Contains([]string{"", "ready", "triage", "backlog"}, in.Status) {
			return zero, invalid("choose triage, backlog or ready")
		}
		view, err := c.Read()
		if err != nil {
			return zero, err
		}
		if view.Revision != in.Revision {
			return zero, store.ErrStale
		}
		for _, x := range view.Nodes {
			if x.Level == "area" && strings.EqualFold(x.Title, strings.TrimSpace(in.Title)) {
				return zero, invalid("area already exists")
			}
		}
		blank, err = c.takeEmpty(ctx)
		if err != nil {
			return zero, err
		}
		defer os.RemoveAll(blank.dir)
	}
	lock, err := c.lock(ctx)
	if err != nil {
		return zero, err
	}
	defer func() {
		if lock != nil {
			lock.Close()
		}
	}()
	m, v, err := c.read()
	if err != nil {
		return zero, err
	}
	var abandoned string
	defer func() {
		if lock != nil {
			c.retire(m)
		} else if abandoned != "" {
			_ = os.RemoveAll(filepath.Join(c.dir, abandoned))
		}
	}()
	if err := v.checkVersion(in); err != nil {
		return zero, err
	}
	m.pending = beginEvent(v, actor, in)
	b, p := v.Find(in.Bead), v.Find(in.Parent)
	if in.Action == "select" {
		return c.selectTask(ctx, m, v, b, in)
	}
	if in.Source != nil || len(in.Sources) != 0 {
		return zero, invalid("unexpected source")
	}
	if in.Action == "preview-delete" || in.Action == "delete" {
		return c.deleteBeads(ctx, m, v, b, actor, in)
	}
	var g *generation
	var s *store.Store
	var column string
	var create *store.NewIssue
	var planned store.Edit
	var claim bool
	id := in.Bead
	if in.Action == "new" {
		in.Title = strings.TrimSpace(in.Title)
		if in.Title == "" || in.Bead != "" {
			return zero, invalid("new requires a title and no existing bead")
		}
		issue := store.NewIssue{Title: in.Title, Type: "epic", Priority: in.Priority, Area: &strand.AreaFields{Level: in.Level, DueDate: in.DueDate}}
		if in.Description != nil {
			issue.Description = *in.Description
		}
		if in.Level == "task" {
			issue.Type = "task"
		}
		switch in.Status {
		case "", "ready":
			issue.Status = "open"
		case "triage", "backlog":
			issue.Status = in.Status
		default:
			return zero, invalid("choose triage, backlog or ready")
		}
		if in.Level == "area" && in.Parent == "" {
			g, s, err = c.create(ctx, m, blank)
		} else {
			if p == nil || !strand.CanNest(p.Level, in.Level) {
				return zero, invalid("invalid parent for this level")
			}
			if why := v.parentRestriction(p); why != "" {
				return zero, invalid(why)
			}
			issue.Parent = &strand.BeadRef{Project: p.Area, Bead: p.ID}
			g, s, err = c.stage(ctx, m, p.Area)
		}
		if err != nil {
			return zero, err
		}
		create = &issue

	} else {
		if b == nil {
			return zero, invalid("unknown bead")
		}
		id = b.ID
		if why := v.parentRestriction(v.Find(b.Parent)); why != "" {
			return zero, invalid(why)
		}
		if in.Action == "reorder" {
			return c.reorder(m, v, b, actor, in)
		}
		if in.Action == "column" {
			column = in.Status
			in, err = columnAction(b, actor, column)
			if err != nil {
				return zero, err
			}
		}
		edit, errPlan := v.plan(b, p, actor, in)
		if errPlan != nil {
			return zero, errPlan
		}
		if in.Action == "edit" && (edit.Title == nil || *edit.Title == b.Title) &&
			(edit.Description == nil || *edit.Description == b.Description) &&
			(edit.Priority == nil || *edit.Priority == b.Priority) &&
			(in.DueDate == nil || *in.DueDate == b.date()) {
			v.Changed = b.ID
			return v, nil
		}
		if column == "blocked" && in.Action == "release" {
			edit.Status = &column
		}
		if in.Action == "link" && (in.Kind == "reference" || in.Kind == "import") {
			if m.Sources == nil {
				m.Sources = map[string]Repository{}
			}
			key := strings.TrimSpace(in.Target)
			repo := m.Sources[key]
			repo.Mode = in.Kind
			m.Sources[key] = repo
		}
		if in.Action == "move" && b.Area != p.Area {
			return c.transfer(ctx, m, v, b, p)
		}
		g, s, err = c.stage(ctx, m, b.Area)
		if err != nil {
			return zero, err
		}
		planned = edit
		claim = in.Action == "claim" || in.Action == "restart"
	}
	if in.Expected != "" {
		abandoned = g.Path
		lock.Close()
		lock = nil
	}
	previous := blank.cache
	if value, ok := c.native.Load(g.ProjectID); ok {
		previous = value.(*store.AreaCache)
	}
	var cache *store.AreaCache
	g.Snapshot, id, cache, err = s.ApplyStagedArea(ctx, previous, g.Revision, id, create, planned, claim)
	// bd protects assignees of in-progress issues. End the claim first,
	// then clear the assignee inside the unpublished generation.
	if err == nil && b != nil && b.Status == "in_progress" && (in.Action == "release" || in.Action == "status" || in.Action == "close") {
		cache = nil
		err = s.Update(ctx, g.Revision, strand.BeadRef{Project: b.Area, Bead: id}, store.Edit{Assignee: new(string)})
		if err == nil {
			g.Snapshot, err = s.Read(ctx)
		}
	}
	if err != nil {
		return zero, err
	}
	if column != "" {
		// Never publish a partial transition if a roll-up or another hold
		// would leave the card in a different column.
		next, err := project(m, "")
		if err != nil {
			return zero, err
		}
		if n := next.Find(id); n == nil || n.Column != column {
			return zero, invalid("a remaining hold or child status prevents this move")
		}
	}
	if in.Expected != "" {
		lock, err = c.lock(ctx)
		if err != nil {
			return zero, err
		}
		merged, e := c.mergeStage(in, actor, g)
		if e != nil {
			return zero, e
		}
		m = merged
	}
	out, err := c.publish(m, id)
	if err == nil && (in.Action == "decide" || in.Action == "withdraw" || in.Action == "receive") {
		c.events.notify(in.Request)
	}
	if err == nil && cache != nil {
		c.native.Store(g.ProjectID, cache)
	}
	if err == nil && in.PreferDelta && in.Expected != "" && v.Revision == in.Revision {
		out.changedRows(v)
	}
	return out, err
}

// Start recovery at the outermost restricted ancestor. A migrated archived
// board has a deferred area even when its General project is open.
func (v View) parentRestriction(b *Bead) string {
	var held *Bead
	for ; b != nil; b = v.Find(b.Parent) {
		if b.Status == "closed" || b.Status == "discarded" || b.Status == "deferred" {
			held = b
		}
	}
	if held == nil {
		return ""
	}
	switch held.Status {
	case "closed":
		return fmt.Sprintf("%s %q is closed. Reopen it first.", held.Level, held.Title)
	case "discarded":
		return fmt.Sprintf("%s %q is discarded. Restore it first.", held.Level, held.Title)
	default:
		if held.Level == "area" {
			return fmt.Sprintf("area %q is archived. Set the area to Ready to resume work.", held.Title)
		}
		return fmt.Sprintf("%s %q is deferred. Set it to Ready to resume work.", held.Level, held.Title)
	}
}
func (v View) plan(b, p *Bead, actor string, in Change) (store.Edit, error) {
	f := b.AreaFields
	e := store.Edit{Area: &f}
	if b.Status == "discarded" && (in.Action != "status" || in.Status != "restore") {
		return e, invalid("restore the bead first")
	}
	if req := f.LatestRequest(); req != nil && req.State == "pending" {
		switch in.Action {
		case "comment", "ack", "decide", "withdraw", "receive":
		default:
			return e, invalid("resolve or withdraw the pending request first")
		}
	}
	switch in.Action {
	case "ask", "ack", "decide", "receive", "withdraw":
		return e, updateRequest(&f, b, actor, in)
	case "edit":
		if in.Title != "" {
			if b.Level == "area" {
				for _, other := range v.Nodes {
					if other != b && other.Level == "area" && strings.EqualFold(other.Title, strings.TrimSpace(in.Title)) {
						return e, invalid("area already exists")
					}
				}
			}
			if strings.TrimSpace(in.Title) == "" {
				return e, invalid("title cannot be blank")
			}
			e.Title = &in.Title
		}
		e.Description = in.Description
		e.Priority = in.Priority
		if in.DueDate != nil {
			if b.Level != "task" {
				return e, invalid("due dates are for tasks only")
			}
			f.DueDate = in.DueDate
		}
		if e.Title == nil && e.Description == nil && e.Priority == nil && in.DueDate == nil {
			return e, invalid("supply title, description, priority or due date")
		}
	case "move":
		if p == nil || !strand.CanNest(p.Level, b.Level) || b.Parent == p.ID {
			return e, invalid("choose another valid parent")
		}
		if why := v.parentRestriction(p); why != "" {
			return e, invalid(why)
		}
		e.Parent = &strand.BeadRef{Project: p.Area, Bead: p.ID}
	case "claim", "restart":
		if in.Action == "restart" && !b.Waiting {
			return e, invalid("bead is not waiting")
		}
		f.Released = false
		if b.ReviewOnly {
			return e, fmt.Errorf("%w. %s", store.ErrNotReady, v.blockerReason(b))
		}
		if !b.Claimable || strings.TrimSpace(in.Session) == "" || len(in.Session) > 256 {
			return e, store.ErrNotReady
		}
		f.Session = in.Session
	case "release":
		if b.Status != "in_progress" {
			return e, invalid("no current claim")
		}
		f.Session = ""
		f.Released = true
		open := "open"
		e.Status = &open
	case "comment":
		if strings.TrimSpace(in.Text) == "" {
			return e, invalid("empty comment")
		}
		f.Comments = append(f.Comments, strand.AreaComment{Text: in.Text, Author: actor, At: time.Now().UTC().Format(time.RFC3339Nano)})
	case "close", "reopen":
		if why := v.manualReason(b, actor, in.Action); why != "" {
			return e, invalid(why)
		}
		status := "closed"
		if in.Action == "close" {
			f.Previous = b.Status
			f.Session = ""
		} else {
			status = "open"
			if f.Previous == "triage" || f.Previous == "backlog" {
				status = f.Previous
			}
			f.Previous = ""
		}
		f.Released = false
		e.Status = &status
	case "status":
		status := in.Status
		switch status {
		case "archive":
			if b.Level != "area" || b.Status != "open" {
				return e, invalid("only an open area can be archived")
			}
			// Children become read-only until the area is revived. Do not
			// strand a running session or an outstanding decision inside it.
			for _, n := range v.Nodes {
				if n.Area == b.Area {
					if holds := workInFlightHolds(n); len(holds) > 0 {
						return e, invalid(holds[0])
					}
				}
			}
			status = "deferred"
		case "ready", "triage", "backlog", "blocked":
			if b.Status == "in_progress" {
				return e, invalid("release the claim first")
			}
			if status == "ready" {
				status = "open"
			}
		case "discard":
			if b.Status == "discarded" {
				return e, invalid("already discarded")
			}
			f.Previous = b.Status
			status = "discarded"
		case "restore":
			if b.Status != "discarded" || f.Previous == "" {
				return e, invalid("nothing to restore")
			}
			status = f.Previous
			f.Previous = ""
			if status == "in_progress" {
				status = "open"
			}
		case "done", "review", "close":
			if b.Status == "closed" {
				return e, invalid("already closed")
			}
			if b.Status == "backlog" || b.Status == "triage" {
				return e, invalid("set the bead to Ready before sending it to Review")
			}
			if b.hasBlockers() && (status == "close" || !b.ReviewOnly) {
				return e, invalid(v.blockerReason(b))
			}
			if status == "close" {
				if b.Status != "review" {
					return e, invalid("send work to Review before closing")
				}
				status = "closed"
			} else {
				status = "review"
			}
			for _, child := range v.Nodes {
				if child.Parent == b.ID && child.Column != "done" && child.Column != "discarded" {
					return e, invalid("finish the children first")
				}
			}
		default:
			return e, invalid("unknown status")
		}
		if b.Status == "in_progress" {
			f.Session = ""
		}
		e.Status = &status
	case "link", "unlink":
		target := strings.TrimSpace(in.Target)
		if target == "" || len(target) > 1024 || strings.ContainsAny(target, "\x00\n\r") {
			return e, invalid("invalid target")
		}
		remove := in.Action == "unlink"
		switch in.Kind {
		case "reference", "import", "repository":
			if b.Level == "area" {
				return e, invalid("choose a project, strand or task")
			}
			if target == b.Origin {
				return e, invalid("the source of an import stays linked for history")
			}
			if remove {
				delete(f.Repositories, target)
				break
			}
			if in.Kind == "repository" {
				if v.modes[target] == "" {
					return e, invalid("choose reference or import for the first association")
				}
				in.Kind = v.modes[target]
			}
			if mode := v.modes[target]; mode != "" && mode != in.Kind {
				return e, invalid("repository already has a different mode")
			}
			if f.Repositories == nil {
				f.Repositories = map[string]string{}
			}
			f.Repositories[target] = in.Kind
		case "note":
			if remove {
				f.Notes = slices.DeleteFunc(f.Notes, func(n string) bool { return n == target })
			} else if !slices.Contains(f.Notes, target) {
				f.Notes = append(f.Notes, target)
			}
		case "blocks", "related":
			t := v.Find(target)
			if t == nil || t.ID == b.ID {
				return e, invalid("invalid target bead")
			}
			if !remove && in.Kind == "blocks" && v.reaches(t, b.ID) {
				return e, invalid("prerequisite cycle")
			}
			link := store.Link{Type: in.Kind, Target: strand.BeadRef{Project: t.Area, Bead: t.ID}}
			refs := &f.External
			if in.Kind == "related" {
				refs = &f.Related
			}
			external := slices.IndexFunc(*refs, func(r strand.BeadRef) bool { return v.Find(r.Bead) == t })
			if t.Area != b.Area || external >= 0 {
				if remove && external >= 0 {
					*refs = slices.Delete(*refs, external, external+1)
				} else if !remove && external < 0 {
					*refs = append(*refs, link.Target)
				}
			} else if remove {
				e.Remove = []store.Link{link}
			} else {
				e.Add = []store.Link{link}
			}
		default:
			return e, invalid("unknown link kind")
		}
	default:
		return e, invalid("unknown action")
	}
	return e, nil
}
func (v View) reaches(b *Bead, id string) bool {
	todo := []*Bead{b}
	seen := map[string]bool{}
	for len(todo) > 0 {
		x := todo[0]
		todo = todo[1:]
		if x == nil || seen[x.ID] {
			continue
		}
		if x.ID == id {
			return true
		}
		seen[x.ID] = true
		for _, d := range x.Dependencies {
			if d.Type == "blocks" || d.Type == "parent-child" {
				todo = append(todo, v.Find(d.Target))
			}
		}
	}
	return false
}
