package area

import (
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/base698/amythest/internal/strand/store"
)

func TestNativeArea(t *testing.T) {
	if testing.Short() {
		t.Skip("bd integration")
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
	run := func(in Change) string {
		t.Helper()
		in.Revision = v.Revision
		v, err = c.Apply(t.Context(), "test", in)
		if err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		t.Log(in.Action, v.Changed, v.Find(v.Changed).Column)
		return v.Changed
	}
	stale := v.Revision
	a := run(Change{Action: "new", Title: "Robotics", Level: "area"})
	if _, err = c.Apply(t.Context(), "test", Change{Action: "new", Revision: stale, Title: "Other", Level: "area"}); !errors.Is(err, store.ErrStale) {
		t.Fatal(err)
	}
	run(Change{Action: "claim", Bead: a, Session: "manager"})
	p := run(Change{Action: "new", Title: "TRAC-E", Level: "project", Parent: a})
	s := run(Change{Action: "new", Title: "Gait", Level: "strand", Parent: p})
	task := run(Change{Action: "new", Title: "Calibrate", Level: "task", Parent: p})
	other := run(Change{Action: "new", Title: "Deferred", Level: "task", Parent: p, Status: "backlog"})
	if v.Find(other).Claimable {
		t.Fatal("backlog is claimable")
	}
	run(Change{Action: "move", Bead: task, Parent: s})
	run(Change{Action: "move", Bead: task, Parent: p})
	run(Change{Action: "claim", Bead: task, Session: "robot"})
	run(Change{Action: "release", Bead: task})
	if !v.Find(task).Waiting {
		t.Fatal("release did not indicate waiting")
	}
	run(Change{Action: "restart", Bead: task, Session: "robot"})
	run(Change{Action: "status", Bead: s, Status: "blocked"})
	if b := v.Find(p); b.Column != "working" || b.Active != 1 || b.Blocked != 1 {
		t.Fatalf("%+v", b)
	}
	run(Change{Action: "status", Bead: task, Status: "done"})
	if v.Find(task).Column != "review" {
		t.Fatal("skipped review")
	}
	run(Change{Action: "status", Bead: task, Status: "close"})
	run(Change{Action: "status", Bead: other, Status: "discard"})
	run(Change{Action: "status", Bead: other, Status: "restore"})
	if v.Find(other).Claimable {
		t.Fatal("restored backlog is claimable")
	}
	dirs, _ := os.ReadDir(dir)
	count := 0
	for _, d := range dirs {
		if d.IsDir() && storeDir.MatchString(d.Name()) {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("kept %d generations", count)
	}
}

func TestMoveBothDirections(t *testing.T) {
	if testing.Short() {
		t.Skip("bd integration")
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
	run := func(in Change) string {
		t.Helper()
		in.Revision = v.Revision
		v, err = c.Apply(t.Context(), "test", in)
		if err != nil {
			t.Fatalf("%+v: %v", in, err)
		}
		return v.Changed
	}
	a := run(Change{Action: "new", Level: "area", Title: "A"})
	dest := run(Change{Action: "new", Level: "area", Title: "B"})
	p := run(Change{Action: "new", Level: "project", Title: "P", Parent: a})
	q := run(Change{Action: "new", Level: "project", Title: "Q", Parent: dest})
	from := run(Change{Action: "new", Level: "task", Title: "First", Parent: p})
	branch := run(Change{Action: "new", Level: "strand", Title: "Branch", Parent: p})
	middle := run(Change{Action: "new", Level: "task", Title: "Middle", Parent: branch})
	end := run(Change{Action: "new", Level: "task", Title: "Last", Parent: p})
	run(Change{Action: "link", Bead: middle, Kind: "blocks", Target: from})
	run(Change{Action: "link", Bead: end, Kind: "blocks", Target: middle})
	run(Change{Action: "comment", Bead: middle, Text: "keep me"})
	run(Change{Action: "move", Bead: branch, Parent: q})
	if x := v.Find(middle); x.ID == middle || x.Claimable || x.Parent != v.Find(branch).ID || len(x.Comments) != 1 || v.Find(end).Claimable {
		t.Fatal("lost subtree, history or holds")
	}
	run(Change{Action: "status", Bead: from, Status: "discard"})
	if v.Find(middle).Claimable || v.Find(middle).Column != "blocked" {
		t.Fatal("discarded input unblocked work")
	}
	run(Change{Action: "unlink", Bead: middle, Kind: "blocks", Target: from})
	if !v.Find(middle).Claimable {
		t.Fatal(v.Find(middle).Holds)
	}
	run(Change{Action: "status", Bead: middle, Status: "done"})
	if v.Find(end).Claimable {
		t.Fatal("review unblocked work")
	}
	run(Change{Action: "status", Bead: middle, Status: "close"})
	if !v.Find(end).Claimable {
		t.Fatal(v.Find(end).Holds)
	}
}
