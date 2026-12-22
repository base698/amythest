package area

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/migration"
	"github.com/base698/amythest/internal/strand/store"
)

func TestParentRestriction(t *testing.T) {
	a := &Bead{Node: strand.Node{ID: "a", Title: "Proof", Status: "deferred"}, AreaFields: strand.AreaFields{Level: "area"}}
	p := &Bead{Node: strand.Node{ID: "p", Title: "General", Parent: "a", Status: "closed"}, AreaFields: strand.AreaFields{Level: "project"}}
	s := &Bead{Node: strand.Node{ID: "s", Parent: "p", Status: "open"}, AreaFields: strand.AreaFields{Level: "strand"}}
	v := View{byID: map[string]*Bead{"a": a, "p": p, "s": s}}
	if why := v.parentRestriction(s); !strings.Contains(why, "Proof") || !strings.Contains(why, "archived") {
		t.Fatalf("must name the outermost restriction first: %q", why)
	}
	a.Status = "open"
	for status, action := range map[string]string{"closed": "Reopen", "discarded": "Restore", "deferred": "Ready"} {
		p.Status = status
		if why := v.parentRestriction(s); !strings.Contains(why, "General") || !strings.Contains(why, action) {
			t.Errorf("%s parent: %q", status, why)
		}
	}
	p.Status, p.Column = "open", "done"
	if why := v.parentRestriction(s); why != "" {
		t.Fatal(why)
	}
}

func TestCreateInArchivedArea(t *testing.T) {
	ctx, c, _, _ := testCatalog(t)
	path := "store-" + randomID()
	db, err := migration.CreateArea(ctx, filepath.Join(c.dir, path), "a"+randomID()[:10])
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	rows, err := seed(db.Prefix(), HomeArea{Name: "Proof"}, board.Board{
		Name: "proof", Archived: true, Cards: []board.Card{{
			ID: "k_demo", Title: "Existing task", Status: board.Ready, Priority: "p2", CreatedAt: now, UpdatedAt: now,
		}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := db.ImportAreaRows(ctx, rows, "")
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.publish(&manifest{Stores: []generation{{Path: path, Snapshot: snap}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	project := v.Find(v.Find("k_demo").Parent)
	root := v.Find(project.Parent)
	add := Change{Revision: v.Revision, Action: "new", Level: "task", Parent: project.ID, Title: "Test Bead", Status: "ready"}
	wrong := add
	wrong.Parent = root.ID
	if _, err := c.Apply(ctx, "user", wrong); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "invalid parent") {
		t.Fatalf("a task directly under the area is a hierarchy error: %v", err)
	}
	_, err = c.Apply(ctx, "user", add)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Proof") || !strings.Contains(err.Error(), "archived") {
		t.Fatalf("missing archive explanation for open project: %v", err)
	}
	if after, err := c.Read(); err != nil || after.Revision != v.Revision || after.Find(root.ID).Status != "deferred" {
		t.Fatal("creation changed the archived area", err)
	}
	v, err = c.Apply(ctx, "user", Change{Action: "status", Revision: v.Revision, Bead: root.ID, Status: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	add.Revision = v.Revision
	v, err = c.Apply(ctx, "user", add)
	if err != nil {
		t.Fatal(err)
	}
	if created := v.Find(v.Changed); created.Parent != project.ID || !created.Claimable || v.Find("k_demo").Status != "deferred" {
		t.Fatal("resume must allow a direct task and preserve previously deferred tasks")
	}
	taskID := v.Changed
	apply := func(action, id, status, session string) {
		t.Helper()
		next, err := c.Apply(ctx, "user", Change{Revision: v.Revision, Action: action, Bead: id, Status: status, Session: session})
		if err != nil {
			t.Fatal(err)
		}
		v = next
	}
	archive := func(id string) error {
		_, err := c.Apply(ctx, "user", Change{Revision: v.Revision, Action: "status", Bead: id, Status: "archive"})
		return err
	}
	if err := archive(project.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("archived a non-area: %v", err)
	}
	apply("claim", taskID, "", "staff")
	if err := archive(root.ID); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "claim") {
		t.Fatalf("hid a live claim: %v", err)
	}
	apply("release", taskID, "", "")
	apply("status", root.ID, "archive", "")
	if v.Find(root.ID).Status != "deferred" || v.Find(taskID).Status != "open" || v.Find(taskID).Claimable {
		t.Fatal("archive must hold the area without rewriting its tasks")
	}
	apply("status", root.ID, "ready", "")
	if !v.Find(taskID).Claimable || v.Find("k_demo").Status != "deferred" {
		t.Fatal("reviving an area must preserve independent task deferrals")
	}
}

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
	p := run(Change{Action: "new", Title: "Lab-Rover", Level: "project", Parent: a})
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
