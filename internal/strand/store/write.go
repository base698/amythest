package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/base698/amythest/internal/strand"
)

// Controller promotes a task in place or updates an epic. A nil Session
// leaves a new graph uncontrolled or unassigns an existing controller.
type Controller struct {
	GraphID string
	Session *strand.Session
}

// Link goes from the edited issue to its target. For blocks the target
// is the prerequisite. Use Parent for containment.
type Link struct {
	Type   string
	Target strand.BeadRef
}

// NewIssue defaults to an open task at priority 2.
type NewIssue struct {
	Area                    *strand.AreaFields
	Title, Type, Status     string
	Description, Acceptance string
	Assignee, ExternalRef   string
	Priority                *int
	Parent                  *strand.BeadRef
	Dependencies            []Link
	Controller              *Controller
}

// Edit changes only supplied fields. A non-nil, zero Parent detaches.
// Use Claim to start an open task.
type Edit struct {
	forwarded                                        string
	Area                                             *strand.AreaFields
	Title, Description, Acceptance, Assignee, Status *string
	Priority                                         *int
	Controller                                       *Controller
	Parent                                           *strand.BeadRef
	Add, Remove                                      []Link
}

var token = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

func (s *Store) validate(ref strand.BeadRef) error {
	if ref.Project != s.project.ID || !token.MatchString(ref.Bead) {
		return fmt.Errorf("%w: expected an exact local bead reference", ErrProject)
	}
	return nil
}

// Create allocates an ID before recording intent, so an interrupted create
// can be recognized without matching titles or replaying bd create.
func (s *Store) Create(ctx context.Context, revision string, in NewIssue) (strand.BeadRef, error) {
	var ref strand.BeadRef
	err := s.locked(ctx, func(t *transaction) error { return t.create(revision, in, &ref) })
	return ref, err
}
func (t *transaction) create(revision string, in NewIssue, ref *strand.BeadRef) error {
	if err := t.clean(); err != nil {
		return err
	}
	var prefix struct{ Value string }
	if err := t.query(&prefix, "config", "get", "issue_prefix"); err != nil {
		return err
	}
	if !token.MatchString(prefix.Value) {
		return errors.New("missing or invalid issue prefix")
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	*ref = strand.BeadRef{Project: t.project.ID, Bead: prefix.Value + "-" + hex.EncodeToString(id[:])}
	before, err := t.read("")
	if err != nil {
		return err
	}
	if before.Revision != revision || before.rows[ref.Bead].ID != "" {
		return ErrStale
	}
	// Use the canonical types that bd returns in list.
	switch in.Type {
	case "":
		in.Type = "task"
	case "enhancement", "feat":
		in.Type = "feature"
	case "dec", "adr":
		in.Type = "decision"
	case "mr":
		in.Type = "merge-request"
	}
	if in.Status == "" {
		in.Status = "open"
	}
	r := issue{Node: strand.Node{ID: ref.Bead, Type: in.Type, Priority: 2, ExternalRef: in.ExternalRef}}
	edit := Edit{Area: in.Area, Title: &in.Title, Description: &in.Description, Acceptance: &in.Acceptance,
		Status: &in.Status, Assignee: &in.Assignee, Priority: in.Priority, Controller: in.Controller,
		Parent: in.Parent, Add: in.Dependencies}
	return t.apply(before, r, edit, false)
}

func (s *Store) Update(ctx context.Context, revision string, ref strand.BeadRef, edit Edit) error {
	return s.update(ctx, revision, ref, edit, false)
}

// Claim checks the whole graph under the writer lock. The legacy verdict
// parameter is ignored. Only store-verified decisions count.
func (s *Store) Claim(ctx context.Context, revision string, ref strand.BeadRef, assignee string, _ map[string]strand.Verdict) error {
	if strings.TrimSpace(assignee) == "" {
		return errors.New("missing assignee")
	}
	status := "in_progress"
	return s.update(ctx, revision, ref, Edit{Assignee: &assignee, Status: &status}, true)
}

// ClaimArea records the session and the status in the same guarded update.
func (s *Store) ClaimArea(ctx context.Context, revision string, ref strand.BeadRef, fields strand.AreaFields) error {
	if strings.TrimSpace(fields.Session) == "" {
		return ErrNotReady
	}
	status := "in_progress"
	return s.update(ctx, revision, ref, Edit{Status: &status, Assignee: &fields.Session, Area: &fields}, true)
}

func (s *Store) update(ctx context.Context, revision string, ref strand.BeadRef, edit Edit, claim bool) error {
	if err := s.validate(ref); err != nil {
		return err
	}
	return s.locked(ctx, func(t *transaction) error { return t.update(revision, ref, edit, claim) })
}
func (t *transaction) update(revision string, ref strand.BeadRef, edit Edit, claim bool) error {
	if err := t.clean(); err != nil {
		return err
	}
	before, err := t.read(ref.Bead)
	if err != nil {
		return err
	}
	if before.Revision != revision {
		return ErrStale
	}
	r := before.rows[ref.Bead]
	if claim {
		if r.Status != "open" ||
			(r.Assignee != "" && r.Assignee != *edit.Assignee) {
			return ErrNotReady
		}
	} else if edit.Status != nil && *edit.Status == "in_progress" && r.Status == "open" {
		return errors.New("use Claim to start open work")
	}
	return t.apply(before, r, edit, claim)
}

// Strip only the legacy containment hint on explicit native moves. Otherwise
// a subsequent detach would silently resurrect the old parent.
func clearHint(raw json.RawMessage) (json.RawMessage, error) {
	var meta, w map[string]json.RawMessage
	if len(raw) == 0 {
		return raw, nil
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, err
	}
	if meta["workgraph"] == nil {
		return raw, nil
	}
	if err := json.Unmarshal(meta["workgraph"], &w); err != nil {
		return nil, err
	}
	if w["parentId"] == nil {
		return raw, nil
	}
	delete(w, "parentId")
	meta["workgraph"], _ = json.Marshal(w)
	return json.Marshal(meta)
}

func fields(r issue, e Edit, create bool) (issue, []string, error) {
	originalStatus := r.Status
	var args []string
	set := func(flag string, dst *string, v *string) {
		if v != nil && *v != *dst {
			*dst = *v
			args = append(args, "--"+flag+"="+*v)
		}
	}
	set("title", &r.Title, e.Title)
	set("description", &r.Description, e.Description)
	set("acceptance", &r.Acceptance, e.Acceptance)
	set("assignee", &r.Assignee, e.Assignee)
	set("status", &r.Status, e.Status)
	priority := r.Priority
	if e.Priority != nil {
		r.Priority = *e.Priority
	}
	if create || priority != r.Priority {
		args = append(args, "--priority="+strconv.Itoa(r.Priority))
	}
	if strings.TrimSpace(r.Title) == "" || r.Priority < 0 || r.Priority > 4 || r.Status == "" {
		return r, nil, errors.New("invalid title, priority or status")
	}
	if create && r.ExternalRef != "" {
		args = append(args, "--external-ref="+r.ExternalRef)
	}
	typ, raw := r.Type, r.Metadata
	var owner struct {
		Destination string `json:"amythest_imported_to"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &owner) == nil && owner.Destination != "" {
		return r, nil, fmt.Errorf("%w: moved to Amythest bead %s", ErrConflict, owner.Destination)
	}
	if e.forwarded != "" {
		var fields map[string]json.RawMessage
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &fields); err != nil {
				return r, nil, err
			}
		}
		if fields == nil {
			fields = map[string]json.RawMessage{}
		}
		fields["amythest_imported_to"], _ = json.Marshal(e.forwarded)
		fields["amythest_original_status"], _ = json.Marshal(originalStatus)
		var err error
		if r.Metadata, err = json.Marshal(fields); err != nil {
			return r, nil, err
		}
	}
	var err error
	if e.Area != nil {
		var meta map[string]json.RawMessage
		if len(raw) > 0 {
			if err = json.Unmarshal(raw, &meta); err != nil {
				return r, nil, err
			}
		}
		if meta == nil {
			meta = make(map[string]json.RawMessage)
		}
		if !create && meta["amythest_area"] == nil {
			return r, nil, ErrProject
		}
		// Keep the native Beads deadline in the same guarded write as the
		// calendar date. Plain --due=YYYY-MM-DD depends on the host timezone.
		if d := e.Area.DueDate; d != nil {
			stamp := *d
			if stamp != "" {
				stamp += "T00:00:00Z"
			}
			set("due", &r.DueAt, &stamp)
		}
		meta["amythest_area"], err = json.Marshal(e.Area)
		if err != nil {
			return r, nil, err
		}
		r.Metadata, err = json.Marshal(meta)
		if err != nil {
			return r, nil, err
		}
	}
	if c := e.Controller; c != nil {
		if typ != "task" && typ != "epic" {
			return r, nil, errors.New("only tasks and epics support controllers")
		}
		r.Metadata, err = strand.PlanController(raw, c.GraphID, c.Session)
		if err != nil {
			return r, nil, err
		}
		r.Type = "epic"
	}
	if create || r.Type != typ {
		args = append(args, "--type="+r.Type)
	}
	if e.Parent != nil {
		r.Metadata, err = clearHint(r.Metadata)
		if err != nil {
			return r, nil, err
		}
	}
	if len(r.Metadata) > 0 && string(raw) != string(r.Metadata) {
		r.Metadata, err = canonical(r.Metadata)
		if err != nil {
			return r, nil, err
		}
		if string(r.Metadata) != string(raw) {
			args = append(args, "--metadata="+string(r.Metadata))
		}
	}
	return r, args, nil
}

func (t *transaction) apply(v view, r issue, e Edit, claim bool) error {
	create := v.rows[r.ID].ID == ""
	middle, args, err := fields(r, e, create)
	if err != nil {
		return err
	}
	if create {
		args = append([]string{"create", "--repo=.", "--id=" + r.ID}, args...)
	} else if len(args) != 0 {
		args = append([]string{"update", r.ID, "--if-revision=" + v.guard}, args...)
		if claim {
			args = append(args, "--if-status=open", "--if-assignee="+r.Assignee)
		}
	}
	change := edges{Parent: e.Parent, Add: e.Add, Remove: e.Remove}
	after, batch, err := t.planEdges(v.rows, middle, change)
	if err != nil {
		return err
	}
	planned := maps.Clone(v.rows)
	planned[r.ID] = after
	next, err := t.projectRows(planned)
	if err != nil {
		return err
	}
	state, err := t.authorize(v, next, after, e, claim)
	if err != nil {
		return err
	}
	// bd rejects --parent with an explicit ID. The typed dependency is
	// equivalent, and lets bd create a new area child in a single command.
	// Keep the original plan for verification and partial-write recovery.
	if create && e.Area != nil && e.Parent != nil && e.Parent.Bead != "" && len(e.Add) == 0 {
		args = append(args, "--deps=parent-child:"+e.Parent.Bead, "--no-inherit-labels")
	}
	if err = t.execute(v.rows, middle, after, args, change, batch); err != nil || state == nil {
		return err
	}
	return t.refreshBlocks()
}

type edges struct {
	Parent      *strand.BeadRef
	Add, Remove []Link
}

func (t *transaction) planEdges(rows table, r issue, e edges) (issue, string, error) {
	var batch strings.Builder
	deps := slices.Clone(r.Dependencies)
	change := func(add bool, ref strand.BeadRef, kind string) error {
		if err := t.validate(ref); err != nil {
			return err
		}
		id := ref.Bead
		if rows[id].ID == "" || id == r.ID {
			return fmt.Errorf("invalid dependency target %q", id)
		}
		i := slices.IndexFunc(deps, func(d strand.Dependency) bool { return d.Target == id })
		if i >= 0 && deps[i].Type != kind {
			return fmt.Errorf("%s already has a %s edge to %s", r.ID, deps[i].Type, id)
		}
		if !add {
			if i < 0 {
				return fmt.Errorf("missing %s edge to %s", kind, id)
			}
			deps = slices.Delete(deps, i, i+1)
			fmt.Fprintf(&batch, "dep remove %s %s\n", r.ID, id)
			return nil
		}
		if i >= 0 {
			return nil
		}
		if kind == "parent-child" && rows[id].Type != "epic" {
			return errors.New("parent must be an epic")
		}
		if kind == "blocks" && reaches(rows, id, r.ID) {
			return errors.New("blocking cycle")
		}
		deps = append(deps, strand.Dependency{Type: kind, Target: id})
		fmt.Fprintf(&batch, "dep add %s %s %s\n", r.ID, id, kind)
		return nil
	}
	if p := e.Parent; p != nil {
		if *p != (strand.BeadRef{}) {
			if err := t.validate(*p); err != nil {
				return r, "", err
			}
		}
		if r.Parent != p.Bead {
			if r.Parent != "" {
				if err := change(false, strand.BeadRef{Project: t.project.ID, Bead: r.Parent}, "parent-child"); err != nil {
					return r, "", err
				}
			}
			if p.Bead != "" {
				if err := change(true, *p, "parent-child"); err != nil {
					return r, "", err
				}
			}
			r.Parent = p.Bead
		}
	}
	for _, op := range []struct {
		add   bool
		links []Link
	}{{false, e.Remove}, {true, e.Add}} {
		for _, link := range op.links {
			switch link.Type {
			case "blocks", "discovered-from", "related", "tracks", "until", "caused-by", "validates", "relates-to", "supersedes":
			default:
				return r, "", fmt.Errorf("unsupported dependency %q", link.Type)
			}
			if err := change(op.add, link.Target, link.Type); err != nil {
				return r, "", err
			}
		}
	}
	slices.SortFunc(deps, order)
	r.Dependencies = deps
	return r, batch.String(), nil
}

func reaches(rows table, from, to string) bool {
	seen := map[string]bool{}
	queue := []string{from}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if id == to {
			return true
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, d := range rows[id].Dependencies {
			if d.Type == "blocks" {
				queue = append(queue, d.Target)
			}
		}
	}
	return false
}
