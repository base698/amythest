package runner

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/routing"
	"github.com/base698/amythest/internal/strand/store"
)

// By default only explicit orders launch, and only if there is a launcher.
func TestExplicitOrdersOnly(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l := newLab(t)
	l.must(l.project().write([]row{graph("top", "", nil), l.queued("herdr", "wg-top", nil), bead("mine", "wg-top"),
		bead("done", "").as("closed"), bead("later", "", "mine")}))
	r := l.runner(func(c *Config) { c.HerdrQueue, c.Launcher = false, nil })
	if _, err := r.Sweep(ctx); !errors.Is(err, ErrNoLauncher) {
		t.Fatal(err)
	}
	for _, id := range []string{"wg-top", "done"} {
		if err := r.Enqueue(ctx, l.at(id), l.order("x", "codex")); !errors.Is(err, history.ErrInvalid) {
			t.Fatalf("%s: %v", id, err)
		}
	}
	l.must(r.Enqueue(ctx, l.at("mine"), l.order("mine", "codex")))
	l.must(r.Enqueue(ctx, l.at("later"), l.order("later", "claude")))

	before := l.snapshot()
	items, err := r.Inspect(ctx)
	l.must(err)
	if len(items) != 2 || items[0].Bead.Bead != "later" || !strings.Contains(items[0].Waiting, "prerequisite mine") ||
		items[1].Order == nil || items[1].Waiting != "" || items[1].Status != "open" {
		t.Fatalf("%+v", items)
	}
	if l.snapshot() != before {
		t.Fatal("inspect changed something")
	}

	// An interrupted write is reported, not repaired.
	pending := true
	cut := l.runner(func(c *Config) { c.Store = cutOff{l.project(), &pending} })
	if _, err := cut.Inspect(ctx); !errors.Is(err, store.ErrPending) || !pending {
		t.Fatal(err, pending)
	}

	r = l.runner(func(c *Config) { c.HerdrQueue = false })
	if out := l.sweep(r); len(out.Launched) != 1 || out.Launched[0].Bead != l.at("mine") || len(out.Waiting) != 1 {
		t.Fatalf("%+v", out)
	}
	l.settled(r, 1)
	if n := l.node("herdr"); n.Status != "open" || n.Assignee != "" || len(l.starts()) != 1 {
		t.Fatal("touched a session queued in Herdr")
	}

	// Reporting must work without the project, so that nothing about the bead
	// can depend on it.
	bare, err := New(Config{Dir: r.Dir, Name: "hook"})
	l.must(err)
	run := l.settled(r, 1)[0]
	l.must(bare.Report(ctx, run.Ref(), "", "success"))
	for _, err := range []error{bare.Enqueue(ctx, l.at("later"), l.order("y", "codex")), func() error { _, err := bare.Inspect(ctx); return err }()} {
		if err == nil {
			t.Fatal("used a missing store")
		}
	}
}

// snapshot lists the project and every record with its contents.
func (l lab) snapshot() string {
	l.Helper()
	var b strings.Builder
	for _, root := range []string{"runs", "issues.jsonl"} {
		l.must(walk(l.path(root), func(path string, raw []byte) { b.WriteString(path + "\n" + string(raw) + "\n") }))
	}
	return b.String()
}

func walk(path string, fn func(string, []byte)) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		raw, err := os.ReadFile(path)
		fn(path, raw)
		return err
	}
	fn(path, nil)
	entries, err := os.ReadDir(path)
	for _, e := range entries {
		err = errors.Join(err, walk(path+"/"+e.Name(), fn))
	}
	return err
}

// The rule is checked on every revision the runner acts on, so a launch that
// was allowed before the claim can still be refused after it.
func TestAllow(t *testing.T) {
	t.Parallel()
	l := newLab(t, bead("job", ""), bead("other", ""))
	refused := errors.New("not on this project")
	r := l.runner(func(c *Config) {
		c.Allow = func(snap store.Snapshot, ref strand.BeadRef, o Order) error {
			i := slices.IndexFunc(snap.Nodes, func(n *strand.Node) bool { return n.ID == ref.Bead })
			if snap.Nodes[i].Status != "open" || o.Provider == "codex" {
				return refused
			}
			return nil
		}
	})
	if err := r.Enqueue(t.Context(), l.at("other"), l.order("other", "codex")); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	l.must(r.Enqueue(t.Context(), l.at("job"), l.order("job", "claude")))
	out := l.sweep(r)
	if len(out.Launched) != 0 || len(out.Waiting) != 1 || !errors.Is(out.Waiting[0].Err, refused) || len(l.starts()) != 0 {
		t.Fatalf("%+v", out)
	}
	if n := l.node("job"); n.Status != "in_progress" {
		t.Fatal("expected a claimed bead without an agent", n)
	}
}

func TestRoutes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l := newLab(t, bead("lead", ""), bead("child", "lead"), bead("away", ""))
	desk, lab := routing.Space{Machine: "desk", ID: "studio"}, routing.Space{Machine: "lab", ID: "studio"}
	links := []routing.Link{{Space: desk, Bead: l.at("lead")}, {Space: lab, Bead: l.at("away")}}
	var spaces []routing.Space
	r := l.runner(func(c *Config) {
		c.Launcher = spying{c.Launcher, func(s Spec) { spaces = append(spaces, s.Space) }}
		c.Route = func(g strand.Graph, runs map[string]routing.Route, q routing.Request) (routing.Route, error) {
			router := routing.Router{Links: links, Runs: runs}
			return router.Plan(routing.World{Graphs: map[string]strand.Graph{"lab": g}, Spaces: map[routing.Space]bool{desk: true}}, q)
		}
	})
	l.must(r.Enqueue(ctx, l.at("lead"), l.order("lead", "codex")))
	l.must(r.Enqueue(ctx, l.at("away"), l.order("away", "codex")))
	if out := l.sweep(r); len(out.Launched) != 1 || len(out.Waiting) != 1 || !errors.Is(out.Waiting[0].Err, history.ErrUnknown) {
		t.Fatalf("%+v", out)
	}
	if n := l.node("away"); n.Status != "open" {
		t.Fatal("claimed a bead that belongs elsewhere")
	}
	first := l.settled(r, 1)[0]
	child := l.order("child", "claude")
	child.Parent = first.Ref()
	l.must(r.Enqueue(ctx, l.at("child"), child))

	// With nowhere to go, it waits. The pairing is read again on every sweep.
	paired := links
	links = nil
	var choice *routing.Choice
	if out := l.sweep(r); len(out.Launched) != 0 || !errors.As(out.Waiting[0].Err, &choice) {
		t.Fatalf("%+v", out)
	}
	links = paired
	l.sweep(r)
	second := l.settled(r, 2)[1]
	if second.Route.Parent != first.Key || second.Route.Strand != l.at("lead") || second.Route.Space != desk ||
		!slices.Equal(spaces, []routing.Space{desk, desk}) {
		t.Fatalf("%+v %v", second.Route, spaces)
	}
}

type spying struct {
	Launcher
	seen func(Spec)
}

func (s spying) Launch(ctx context.Context, spec Spec) (Process, error) {
	s.seen(spec)
	return s.Launcher.Launch(ctx, spec)
}

// The agent gets the bytes a file had when it was attached, and no other file.
func TestAttachedFiles(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l := newLab(t, bead("job", ""))
	plan := l.file("plan", "first version")
	l.file("draft", "unselected")
	r := l.runner()
	files, err := r.Attach(ctx, "job", plan)
	l.must(err)
	order := l.order("job", "claude")
	order.Files = files
	l.must(r.Enqueue(ctx, l.at("job"), order))
	l.must(r.Enqueue(ctx, l.at("job"), order))
	l.file("plan", "second version")
	changed := order
	changed.Files, err = r.Attach(ctx, "job", plan)
	l.must(err)
	if err := r.Enqueue(ctx, l.at("job"), changed); !errors.Is(err, history.ErrConflict) {
		t.Fatal(err)
	}
	l.sweep(r)
	l.settled(r, 1)
	if a := l.agents()[0]; len(a.Inputs) != 1 || a.Inputs[0].Target != plan || !slices.Equal(a.Contents, []string{"first version"}) {
		t.Fatalf("%+v", a)
	}
	for _, bad := range []string{"plan", l.path("work"), l.path("missing")} {
		if _, err := r.Attach(ctx, "job", bad); err == nil {
			t.Fatalf("attached %s", bad)
		}
	}
}

// Herdr finds its terminals and tasks by bead ID alone, and other projects can
// have the same IDs. Only a bead in a Herdr workgraph may use its names.
func TestHerdrNames(t *testing.T) {
	t.Parallel()
	l := newLab(t, graph("top", "", nil), bead("inside", "wg-top"), bead("outside", ""))
	l.must(os.WriteFile(l.path("bin", "codex"), []byte("#!/bin/sh\necho \"${WORKGRAPH_BEAD-none}\" > \"$LAB/$STRAND_BEAD\"\n"), 0700))
	graphs := map[string]string{}
	r := l.runner(func(c *Config) {
		c.Launcher = spying{stale{sandbox{l.dir}}, func(s Spec) { graphs[s.Bead.Bead] = s.Workgraph }}
	})
	for _, id := range []string{"inside", "outside"} {
		l.must(r.Enqueue(t.Context(), l.at(id), l.order(id, "codex")))
	}
	for _, run := range l.sweep(r).Launched {
		l.exits(run.Key)
	}
	for id, want := range map[string]string{"inside": "inside", "outside": "none"} {
		if got, _ := os.ReadFile(l.path(id)); string(got) != want+"\n" {
			t.Errorf("%s saw bead %q", id, got)
		}
	}
	if len(graphs) != 2 || graphs["inside"] != "top" || graphs["outside"] != "" {
		t.Error(graphs)
	}
}

// stale starts agents from a terminal that already has a Herdr task.
type stale struct{ sandbox }

func (s stale) Launch(ctx context.Context, spec Spec) (Process, error) {
	spec.Argv = append([]string{"/usr/bin/env", "WORKGRAPH_ID=old", "WORKGRAPH_BEAD=old"}, spec.Argv...)
	return s.sandbox.Launch(ctx, spec)
}
