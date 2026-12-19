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
