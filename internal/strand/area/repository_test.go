package area

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/migration"
	"github.com/base698/amythest/internal/strand/store"
)

func TestRepositoryHome(t *testing.T) {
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
	ctx := t.Context()
	src, err := migration.CreateProject(ctx, filepath.Join(t.TempDir(), "repo"), "local")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := src.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := src.Store.Create(ctx, snap.Revision, store.NewIssue{Title: "Local task", Description: "original"})
	if err != nil {
		t.Fatal(err)
	}
	snap, err = src.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	v, err := cat.Read()
	if err != nil {
		t.Fatal(err)
	}
	run := func(in Change) string {
		t.Helper()
		in.Revision = v.Revision
		v, err = cat.Apply(ctx, "user", in)
		if err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		return v.Changed
	}
	root := run(Change{Action: "new", Level: "area", Title: "Robotics"})
	a := run(Change{Action: "new", Level: "project", Title: "A", Parent: root})
	b := run(Change{Action: "new", Level: "project", Title: "B", Parent: root})
	for _, id := range []string{a, b} {
		run(Change{Action: "link", Kind: "import", Target: ref.Project, Bead: id})
	}
	if len(v.Repositories[ref.Project]) != 2 {
		t.Fatal("lost project link")
	}
	if _, err = cat.Apply(ctx, "user", Change{Revision: v.Revision, Action: "link", Kind: "reference", Target: ref.Project, Bead: b}); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted conflicting mode", err)
	}
	var in Change
	err = src.Store.SelectTask(ctx, snap.Revision, ref, true, func(n strand.Node, c []strand.AreaComment) (string, error) {
		in = Change{Action: "select", Kind: "import", Target: ref.Project, Bead: a, Source: &SourceTask{ID: n.ID, Title: n.Title, Description: n.Description, Status: n.Status, Priority: n.Priority, Comments: c}}
		return run(in), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	next := v.Find(ref.Bead)
	if next == nil || next.Parent != a || next.Description != "original" {
		t.Fatal("missing imported alias")
	}
	in.Bead = b
	if run(in) != next.ID || len(v.Nodes) != 4 {
		t.Fatal("duplicate import")
	}
	snap, err = src.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Nodes[0].Status != "deferred" {
		t.Fatal("original still active")
	}
	title := "wrong home"
	if err = src.Store.Update(ctx, snap.Revision, ref, store.Edit{Title: &title}); !errors.Is(err, store.ErrConflict) {
		t.Fatal("source writable", err)
	}
	run(Change{Action: "unlink", Kind: "repository", Target: ref.Project, Bead: a})
	if v.Find(ref.Bead).ID != next.ID || len(v.Repositories[ref.Project]) != 1 {
		t.Fatal("unlink lost work")
	}
}

func TestImportLinkedRetry(t *testing.T) {
	ctx, c, v, run := testCatalog(t)
	src, err := migration.CreateProject(ctx, filepath.Join(t.TempDir(), "source"), "repo")
	if err != nil {
		t.Fatal(err)
	}
	first, second := "repo-1", "repo-2"
	snap, err := src.ImportAreaRows(ctx, []migration.AreaRow{
		{Node: strand.Node{ID: first, Title: "Design", Type: "task", Status: "open", Labels: []string{"api", "app"}, Acceptance: "Reviewed"}, Metadata: []byte("{}")},
		{Node: strand.Node{ID: second, Title: "Ship", Type: "task", Status: "open", Dependencies: []strand.Dependency{{Target: first, Type: "blocks"}}}, Metadata: []byte("{}")},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	a := run(Change{Action: "new", Level: "area", Title: "Build"})
	p := run(Change{Action: "new", Level: "project", Parent: a, Title: "Desktop"})
	q := run(Change{Action: "new", Level: "project", Parent: a, Title: "Mobile"})
	for _, project := range []string{p, q} {
		run(Change{Action: "link", Bead: project, Target: snap.ProjectID, Kind: "import"})
	}
	lost := errors.New("lost reply")
	attempt := 0
	publish := func(tasks []store.SelectedTask) (map[string]string, error) {
		attempt++
		in := Change{Action: "select", Kind: "import", Target: snap.ProjectID, Bead: p, Revision: v.Revision}
		if attempt > 1 {
			in.Bead = q
		}
		for _, task := range tasks {
			n := task.Node
			in.Sources = append(in.Sources, SourceTask{ID: n.ID, Title: n.Title, Forwarded: task.Destination, Status: n.Status, Priority: n.Priority, Acceptance: n.Acceptance, Labels: n.Labels, Dependencies: n.Dependencies, Comments: task.Comments})
		}
		next, err := c.Apply(ctx, "user", in)
		if err != nil {
			return nil, err
		}
		*v = next
		if attempt == 1 {
			in.Revision = v.Revision
			in.Sources[0].Title = "Changed while disconnected"
			if _, err = c.Apply(ctx, "user", in); !errors.Is(err, ErrInvalid) {
				t.Fatal("accepted changed retry", err)
			}
			return nil, lost
		}
		return v.Aliases, nil
	}
	ids := []string{first, second}
	for _, one := range ids {
		if err = src.SelectTasks(ctx, snap.Revision, snap.ProjectID, []string{one}, true, publish); err == nil || attempt != 0 {
			t.Fatal("split link", err)
		}
	}
	if err = src.SelectTasks(ctx, snap.Revision, snap.ProjectID, ids, true, publish); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	rev := v.Revision
	for range 2 {
		snap, err = src.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = src.SelectTasks(ctx, snap.Revision, snap.ProjectID, ids, true, publish); err != nil {
			t.Fatal(err)
		}
		if len(v.Nodes) != 5 || v.Revision != rev || v.Find(second).Column != "blocked" || v.Find(first).Acceptance != "Reviewed" || len(v.Find(first).Labels) != 2 {
			t.Fatal("duplicate or lost task history")
		}
	}
	snap, err = src.Read(ctx)
	if err != nil || snap.Nodes[0].Status != "deferred" || snap.Nodes[1].Status != "deferred" {
		t.Fatal("incomplete forwarding", err)
	}
	run(Change{Action: "link", Bead: first, Target: "another", Kind: "reference"})
	run(Change{Action: "link", Bead: second, Target: "another", Kind: "repository"})
	run(Change{Action: "unlink", Bead: p, Target: snap.ProjectID, Kind: "repository"})
	if len(v.RepositoryBeads["another"]) != 2 || len(v.Find(first).Repositories) != 2 || len(v.Repositories[snap.ProjectID]) != 1 {
		t.Fatal("many-to-many links lost")
	}
	run(Change{Action: "close", Bead: first})
	if !v.Find(second).Claimable {
		t.Fatal("dependent still waiting")
	}
}
