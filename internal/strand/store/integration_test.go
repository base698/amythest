package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/strand"
)

type fixture struct {
	*testing.T
	dir, home, bd string
}

func generate(t *testing.T, prefix string) fixture {
	t.Helper()
	if testing.Short() {
		t.Skip("requires real bd 1.4")
	}
	path, err := exec.LookPath("bd")
	if err != nil {
		t.Skip("no bd on PATH")
	}
	f := fixture{t, t.TempDir(), t.TempDir(), path}
	if out := f.run("version"); !strings.Contains(out, `"version": "1.4.`) {
		t.Skipf("need bd 1.4: %s", out)
	}
	f.run("init", "--prefix", prefix, "--skip-hooks", "--skip-agents", "--non-interactive")
	return f
}

func (f fixture) run(args ...string) string {
	f.Helper()
	ctx, cancel := context.WithTimeout(f.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.bd, append([]string{"--sandbox", "--json"}, args...)...)
	cmd.Dir, cmd.Env = f.dir, environment(f.dir, f.home)
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.Fatalf("bd %v: %v %s", args, err, out)
	}
	return string(out)
}

func (f fixture) copy() fixture {
	f.Helper()
	dir := f.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".beads"), 0700); err != nil {
		f.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(dir, ".beads"), os.DirFS(filepath.Join(f.dir, ".beads"))); err != nil {
		f.Fatal(err)
	}
	return fixture{f.T, dir, f.TempDir(), f.bd}
}

func (f fixture) open() *Store {
	f.Helper()
	s, err := Open(f.Context(), f.dir)
	if err != nil {
		f.Fatal(err)
	}
	return s
}

func read(t *testing.T, s *Store) Snapshot {
	t.Helper()
	snap, err := s.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func node(t *testing.T, snap Snapshot, id string) *strand.Node {
	t.Helper()
	for _, n := range snap.Nodes {
		if n.ID == id {
			return n
		}
	}
	t.Fatalf("missing %s", id)
	return nil
}

func ref(t *testing.T, snap Snapshot, id string) strand.BeadRef {
	t.Helper()
	r, err := snap.Ref(id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func ptr[T any](v T) *T { return &v }

func TestNativeRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	src := generate(t, "wg")
	src.run("create", "--id=wg-root", "--type=epic", "--title=Root", `--metadata={"workgraph":{"id":"old"}}`)
	src.run("create", "--id=wg-task", "--title=Task", "--labels=z,a", "--external-ref=gh-456", "--notes=Private",
		`--metadata={"foreign":{"big":9007199254740993,"nullable":null},"workgraph":{"parentId":"old","member":{"id":"codex:x","provider":"Codex"},"files":[{"target":"a"}],"approval":"obsolete","x":[1,"z"]}}`)
	src.run("create", "--id=wg-before", "--title=Prerequisite")
	src.run("create", "--id=wg-destination", "--title=Destination", "--type=epic")
	f := src.copy()
	s := f.open()
	v := read(t, s)
	if len(v.Nodes) != 4 || !node(t, v, "wg-task").LegacyParent {
		t.Fatal(v.Nodes)
	}
	if !reflect.DeepEqual(v, read(t, f.open())) {
		t.Fatal("cold read changed")
	}
	root, task, prior := ref(t, v, "wg-root"), ref(t, v, "wg-task"), ref(t, v, "wg-before")
	controller := &Controller{GraphID: "nested", Session: &strand.Session{ID: "codex:c", Provider: "Codex"}}
	if err := s.Update(ctx, v.Revision, task, Edit{Controller: controller, Parent: &root,
		Add: []Link{{"discovered-from", prior}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, v.Revision, task, Edit{Title: ptr("stale")}); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	v = read(t, f.open())
	n := node(t, v, task.Bead)
	if n.Type != "epic" || n.Parent != root.Bead || n.LegacyParent || len(n.Dependencies) != 2 ||
		n.Workgraph.Controller.ID != "codex:c" || n.Workgraph.Member.ID != "codex:x" || n.ExternalRef != "gh-456" ||
		n.Workgraph.ParentID != "" || len(n.Labels) != 2 {
		t.Fatalf("promotion: %+v", n)
	}
	meta := string(v.Metadata[task.Bead])
	for _, part := range []string{`"big":9007199254740993`, `"files":[{"target":"a"}]`, `"x":[1,"z"]`, `"nullable":null`} {
		if !strings.Contains(meta, part) {
			t.Fatalf("lost %s: %s", part, meta)
		}
	}
	if strings.Contains(meta, "approval") || !strings.Contains(f.run("--readonly", "show", "wg-task"), "Private") {
		t.Fatal(meta)
	}
	if err := s.Update(ctx, v.Revision, root, Edit{Parent: &task}); err == nil {
		t.Fatal("accepted cycle")
	}
	child, err := s.Create(ctx, v.Revision, NewIssue{Title: "Child", Description: "line\nline", Priority: ptr(0),
		Acceptance: "works", Parent: &task, Dependencies: []Link{{"blocks", prior}, {"discovered-from", root}}})
	if err != nil {
		t.Fatal(err)
	}
	v = read(t, s)
	n = node(t, v, child.Bead)
	if !strings.HasPrefix(child.Bead, "wg-") || n.Parent != task.Bead || n.Depth != 2 || n.Priority != 0 ||
		len(n.Dependencies) != 3 || strand.Evaluate(v.Graph, nil)[child.Bead].Claimable {
		t.Fatalf("%+v", n)
	}
	if err = s.Claim(ctx, v.Revision, child, "tester", nil); !errors.Is(err, ErrNotReady) {
		t.Fatal(err)
	}
	if err = s.Update(ctx, v.Revision, child, Edit{Remove: []Link{{"related", prior}}}); err == nil {
		t.Fatal("removed wrong edge type")
	}
	destination := ref(t, v, "wg-destination")
	if err = s.Update(ctx, v.Revision, child, Edit{Parent: &destination, Priority: ptr(0)}); err != nil {
		t.Fatal(err)
	}
	v = read(t, s)
	if moved := node(t, v, child.Bead); moved.Parent != destination.Bead || len(moved.Dependencies) != 3 {
		t.Fatalf("reparent: %+v", moved)
	}
	if err = s.Update(ctx, v.Revision, child, Edit{Remove: []Link{{"blocks", prior}}, Parent: &strand.BeadRef{}}); err != nil {
		t.Fatal(err)
	}
	v = read(t, s)
	n = node(t, v, child.Bead)
	if n.Parent != "" || len(n.Dependencies) != 1 || n.Dependencies[0].Type != "discovered-from" {
		t.Fatal(n)
	}
	if err = s.Claim(ctx, v.Revision, child, "tester", nil); err != nil {
		t.Fatal(err)
	}
	v = read(t, s)
	n = node(t, v, child.Bead)
	if n.Status != "in_progress" || n.Assignee != "tester" {
		t.Fatal(n)
	}
	controller.Session = &strand.Session{ID: "claude:n", Provider: "Claude"}
	if err = s.Update(ctx, v.Revision, task, Edit{Controller: controller}); err != nil {
		t.Fatal(err)
	}
	v = read(t, s)
	w := node(t, v, task.Bead).Workgraph
	if len(w.PriorControllers) != 1 || w.PriorControllers[0].ID != "codex:c" || w.Controller.ID != "claude:n" {
		t.Fatal(w)
	}
	if err = s.Update(ctx, v.Revision, task, Edit{Controller: controller}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, s); got.Revision != v.Revision {
		t.Fatal("controller retry changed state")
	}
	if got := read(t, src.open()); len(got.Nodes) != 4 || node(t, got, task.Bead).Type != "task" {
		t.Fatal("source changed")
	}
}

func TestForeignIssues(t *testing.T) {
	for _, prefix := range []string{"hq", "gt"} {
		t.Run(prefix, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			src := generate(t, prefix)
			id, other := prefix+"-foreign", prefix+"-other"
			src.run("create", "--id="+other, "--title=Other", "--type=bug", "--labels=unrelated")
			src.run("create", "--id="+id, "--title=Foreign", "--type=feature", "--labels=team,backend",
				"--external-ref=gh-1", "--design=untouched", "--notes=Keep",
				`--metadata={"gas_town":{"rig":"dev","future":[true,{"n":9007199254740993}]},"strand":{"unknown":true}}`)
			src.run("dep", "add", id, other, "--type=related")
			f := src.copy()
			path := filepath.Join(f.dir, ".beads", "metadata.json")
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			projectMeta := bytes.Replace(original, []byte("{"), []byte(`{"unknown_project_setting":{"n":9007199254740993},`), 1)
			if err := os.WriteFile(path, projectMeta, 0600); err != nil {
				t.Fatal(err)
			}
			s := f.open()
			v := read(t, s)
			r := ref(t, v, id)
			before := node(t, v, other)
			raw := v.Metadata[id]
			if err := s.Update(ctx, v.Revision, r, Edit{Title: ptr("Edited"), Description: ptr("new"), Acceptance: ptr("tests"), Priority: ptr(1)}); err != nil {
				t.Fatal(err)
			}
			v = read(t, f.open())
			n := node(t, v, id)
			if n.Title != "Edited" || n.Priority != 1 || n.Acceptance != "tests" || n.Type != "feature" ||
				n.Description != "new" || n.ExternalRef != "gh-1" || n.Workgraph != nil || len(n.Labels) != 2 ||
				len(n.Dependencies) != 1 || n.Dependencies[0].Type != "related" || !bytes.Equal(raw, v.Metadata[id]) ||
				!reflect.DeepEqual(before, node(t, v, other)) {
				t.Fatalf("%+v %s", n, v.Metadata[id])
			}
			show := f.run("--readonly", "show", id)
			if !strings.Contains(show, "untouched") || !strings.Contains(show, "Keep") {
				t.Fatal(show)
			}
			if actual, err := os.ReadFile(path); err != nil || !bytes.Equal(actual, projectMeta) {
				t.Fatalf("project metadata changed: %s %v", actual, err)
			}
			foreign := strand.BeadRef{Project: "other-project", Bead: id}
			if err := s.Update(ctx, v.Revision, foreign, Edit{Title: ptr("bad")}); !errors.Is(err, ErrProject) {
				t.Fatal(err)
			}
			if err := s.Update(ctx, v.Revision, r, Edit{Add: []Link{{"blocks", foreign}}}); !errors.Is(err, ErrProject) {
				t.Fatal(err)
			}
			f.run("dep", "remove", id, other)
			if err := s.Update(ctx, v.Revision, r, Edit{Title: ptr("too late")}); !errors.Is(err, ErrStale) {
				t.Fatal(err)
			}
			if got := node(t, read(t, s), id); got.Title != "Edited" || len(got.Dependencies) != 0 {
				t.Fatal(got)
			}
		})
	}
}
