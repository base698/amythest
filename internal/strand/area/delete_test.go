package area

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

func testCatalog(t *testing.T) (context.Context, *Catalog, *View, func(Change) string) {
	t.Helper()
	if testing.Short() {
		t.Skip("real bd")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("requires bd")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.Read()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	return ctx, c, &v, func(in Change) string {
		t.Helper()
		in.Revision = v.Revision
		next, err := c.Apply(ctx, "user", in)
		if err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		v = next
		return v.Changed
	}
}

func TestManualLifecycle(t *testing.T) {
	ctx, c, v, run := testCatalog(t)
	a := run(Change{Action: "new", Level: "area", Title: "Fixtures"})
	p := run(Change{Action: "new", Level: "project", Title: "App", Parent: a})
	s := run(Change{Action: "new", Level: "strand", Title: "Sign in", Parent: p})
	task := run(Change{Action: "new", Level: "task", Title: "Add tests", Parent: s, Status: "backlog"})
	other := run(Change{Action: "new", Level: "task", Title: "Publish", Parent: p})
	run(Change{Action: "comment", Bead: task, Text: "history"})
	run(Change{Action: "link", Kind: "blocks", Bead: other, Target: task})
	run(Change{Action: "close", Bead: task})
	if v.Find(task).Column != "done" || !v.Find(other).Claimable {
		t.Fatal("manual close")
	}
	run(Change{Action: "reopen", Bead: task})
	if n := v.Find(task); n.Schedule != "backlog" || len(n.Comments) != 1 || v.Find(other).Claimable {
		t.Fatal("lost schedule or links")
	}
	rev := v.Revision
	run(Change{Action: "preview-delete", Bead: s})
	preview := v.Deletion
	if v.Revision != rev || len(preview.Moves) != 1 || len(preview.Items) != 1 || preview.Destination.ID != p {
		t.Fatal(preview)
	}
	if _, err := c.Apply(ctx, "user", Change{Action: "delete", Revision: rev, Bead: s, Cascade: true, Confirm: preview.Confirm}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	run(Change{Action: "delete", Bead: s, Confirm: preview.Confirm})
	if v.Find(s) != nil || v.Find(task).Parent != p || v.Find(other).Claimable {
		t.Fatal("non-cascade lost work")
	}
	if _, err := c.Apply(ctx, "user", Change{Action: "delete", Revision: rev, Bead: s, Confirm: preview.Confirm}); !errors.Is(err, store.ErrStale) {
		t.Fatal(err)
	}
	q := run(Change{Action: "new", Level: "project", Title: "Keep", Parent: a})
	run(Change{Action: "move", Bead: other, Parent: q})
	run(Change{Action: "preview-delete", Bead: p, Cascade: true})
	if d := v.Deletion; len(d.Items) != 2 || len(d.Links) < 3 || d.Confirm == "" {
		t.Fatal(d)
	}
	run(Change{Action: "delete", Bead: p, Cascade: true, Confirm: v.Deletion.Confirm})
	if v.Find(task) != nil || v.Find(p) != nil || !v.Find(other).Claimable || len(v.Find(other).Dependencies) != 1 {
		t.Fatal("outside dependent lost or blocked")
	}
}

func TestManualGuards(t *testing.T) {
	p := &Bead{Node: strand.Node{ID: "p", Status: "open"}, AreaFields: strand.AreaFields{Level: "project"}}
	b := &Bead{Node: strand.Node{ID: "b", Status: "open", Parent: "p"}, AreaFields: strand.AreaFields{Level: "task"}}
	v := View{Nodes: []*Bead{p, b}, byID: map[string]*Bead{"p": p, "b": b}}
	if _, err := v.plan(b, nil, "agent:demo", Change{Action: "close"}); err == nil {
		t.Fatal("agent bypass")
	}
	if v.manualReason(p, "user", "close") == "" {
		t.Fatal("closed unfinished project")
	}
	b.Requests = []strand.AreaRequest{{ID: "x", State: "pending"}}
	if _, err := v.plan(b, nil, "user", Change{Action: "close"}); err == nil || b.Requests[0].State != "pending" {
		t.Fatal("pending")
	}
	if v.preview(p, Change{Cascade: true}).Confirm != "" {
		t.Fatal("cascade through pending request")
	}
	b.Requests = nil
	b.Status = "in_progress"
	if v.preview(b, Change{}).Confirm != "" {
		t.Fatal("deleted active claim")
	}
	b.Status = "open"
	b.Column = "blocked"
	if v.manualReason(b, "user", "close") == "" {
		t.Fatal("closed blocked bead")
	}
}

func TestDeletePreviewExplainsAllHoldsAfterClosingPrerequisite(t *testing.T) {
	pre := &Bead{Node: strand.Node{ID: "pre", Title: "Another prereq", Status: "closed"}, Column: "done",
		AreaFields: strand.AreaFields{Level: "task", Requests: []strand.AreaRequest{{ID: "q", State: "approved", Session: "manual-test"}}}}
	work := &Bead{Node: strand.Node{ID: "work", Title: "Test bead", Status: "in_progress",
		Dependencies: []strand.Dependency{{Target: "pre", Type: "blocks"}}}, AreaFields: strand.AreaFields{Level: "task"}}
	v := View{Nodes: []*Bead{pre, work}, byID: map[string]*Bead{"pre": pre, "work": work}}
	preview := func() *Deletion { return v.preview(pre, Change{}) }
	if d := preview(); d.Confirm != "" || !strings.Contains(d.Reason, "manual-test") || !strings.Contains(d.Reason, "Test bead") || len(d.Links) != 1 {
		t.Fatal(d)
	}
	pre.Requests[0].ReceivedAt = "now"
	if d := preview(); d.Confirm != "" || strings.Contains(d.Reason, "manual-test") || !strings.Contains(d.Reason, "Test bead") {
		t.Fatal(d)
	}
	work.Status = "open"
	if d := preview(); d.Confirm == "" || d.Reason != "" || len(d.Items) != 1 {
		t.Fatal(d)
	}
}

func TestDeleteAcrossAreas(t *testing.T) {
	ctx, c, v, run := testCatalog(t)
	a := run(Change{Action: "new", Level: "area", Title: "App"})
	b := run(Change{Action: "new", Level: "area", Title: "Infra"})
	p := run(Change{Action: "new", Level: "project", Parent: a, Title: "Alpha"})
	q := run(Change{Action: "new", Level: "project", Parent: b, Title: "Beta"})
	r := run(Change{Action: "new", Level: "project", Parent: b, Title: "Gamma"})
	old := run(Change{Action: "new", Level: "task", Parent: p, Title: "To remove"})
	survivor := run(Change{Action: "new", Level: "task", Parent: p, Title: "Waiting outside"})
	run(Change{Action: "link", Bead: survivor, Kind: "blocks", Target: old})
	moved := run(Change{Action: "move", Bead: old, Parent: q})
	run(Change{Action: "link", Bead: survivor, Kind: "related", Target: moved})
	run(Change{Action: "preview-delete", Bead: q})
	if v.Deletion.Confirm != "" || v.Deletion.Reason == "" {
		t.Fatal("ambiguous project destination")
	}
	run(Change{Action: "preview-delete", Bead: q, Parent: r})
	run(Change{Action: "delete", Bead: q, Parent: r, Confirm: v.Deletion.Confirm})
	if v.Find(old).Parent != r || v.Find(survivor).Claimable {
		t.Fatal("lost cross-area prerequisite")
	}
	run(Change{Action: "preview-delete", Bead: old})
	if len(v.Deletion.Links) != 3 {
		t.Fatal(v.Deletion.Links)
	}
	confirmed := Change{Action: "delete", Bead: moved, Confirm: v.Deletion.Confirm, Revision: v.Revision}
	if _, err := c.Apply(ctx, "agent:tester", confirmed); !errors.Is(err, ErrInvalid) {
		t.Fatal("agent deleted a bead")
	}
	run(confirmed)
	if v.Find(old) != nil || v.Find(moved) != nil || !v.Find(survivor).Claimable || len(v.Find(survivor).Dependencies) != 1 || len(v.Find(survivor).External)+len(v.Find(survivor).Related) != 0 {
		t.Fatal("deleted aliases or links survived")
	}
	run(Change{Action: "claim", Bead: survivor, Session: "worker"})
	run(Change{Action: "close", Bead: survivor})
	if n := v.Find(survivor); n.Session != "" || n.Assignee != "" || n.Column != "done" {
		t.Fatal("active close left a claim")
	}
}
