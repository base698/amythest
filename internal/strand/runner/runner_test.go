package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/routing"
	"github.com/base698/amythest/internal/strand/store"
)

// Each agent here is a real process that queues the next one through the same
// records, starting from either provider.
func TestDelegation(t *testing.T) {
	for _, chain := range [][]string{{"codex", "claude", "codex"}, {"claude", "codex", "claude"}} {
		t.Run(strings.Join(chain, "-"), func(t *testing.T) {
			t.Parallel()
			l := newLab(t, graph("top", "", nil), bead("lead", "wg-top"), graph("inner", "wg-top", nil),
				bead("child", "wg-inner"), bead("grandchild", "wg-inner"), bead("after", "wg-top", "child"))
			l.must(writeJSON(l.path("delegate.json"), map[string]map[string]string{
				"lead": {"child": chain[1]}, "child": {"grandchild": chain[2]}}))
			r := l.runner()
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			l.must(r.Enqueue(ctx, l.at("lead"), l.order("first", chain[0])))
			l.must(r.Enqueue(ctx, l.at("after"), l.order("after", "codex")))
			done := make(chan error)
			go func() { done <- r.Run(ctx, 10*time.Millisecond, func(Result, error) {}) }()
			runs := l.settled(r, 3)

			// Every turn has finished, and nothing is done.
			for i, id := range []string{"lead", "child", "grandchild"} {
				run, agent := runs[i], l.agents()[i]
				if run.Bead != l.at(id) || run.Phase != Ended || agent.Bead != id || agent.Provider != chain[i] || agent.Run != run.Key {
					t.Fatalf("%s: run %+v, agent %+v", id, run, agent)
				}
				if !strings.Contains(agent.Prompt, "Do ") || run.Revision == "" {
					t.Fatalf("%s: %+v", id, agent)
				}
				if n := l.node(id); n.Status != "in_progress" || !strings.HasPrefix(n.Assignee, "strand-run:") {
					t.Fatalf("%s is %s for %q", id, n.Status, n.Assignee)
				}
				var parent RunRef
				if i > 0 {
					parent = runs[i-1].Ref()
				}
				if run.Order.Parent != parent {
					t.Fatalf("%s came from %+v, not %+v", id, run.Order.Parent, parent)
				}
			}
			// Work that depends on the child starts only once it is closed.
			if len(l.agents()) != 3 || l.node("after").Status != "open" {
				t.Fatal("a finished turn released dependent work")
			}
			l.close("child")
			l.settled(r, 4)
			stop()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}

			h, err := r.History()
			l.must(err)
			for i, id := range []string{"lead", "child", "grandchild"} {
				by := "owner"
				if i > 0 {
					by = chain[i-1] + ":session-" + []string{"lead", "child"}[i-1]
				}
				a := h.On(l.at(id))
				if len(a.Runs) != 1 || a.Runs[0].Outcome != "success" || a.Bindings[0].By != by || a.Sessions[0].Agent != chain[i] {
					t.Fatalf("history of %s: %+v", id, a)
				}
			}
		})
	}
}

// hung is a launcher that gets stuck on one bead and ignores its context.
type hung struct {
	sandbox
	bead string
	free chan struct{}
	late chan Spec
}

func (h hung) Launch(ctx context.Context, s Spec) (Process, error) {
	if s.Bead.Bead != h.bead {
		return h.sandbox.Launch(ctx, s)
	}
	<-h.free
	p, err := h.sandbox.Launch(ctx, s)
	h.late <- s
	return p, err
}

func TestWaitingBranch(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.must(l.project().write([]row{
		graph("top", "", m{"flows": []m{{"from": "workgraph:source", "to": "queue:approval", "gate": "approval"}}}),
		l.queued("approval", "wg-top", nil),
		l.queued("hang", "wg-top", nil),
		l.queued("input", "wg-top", m{"imports": m{"done": []string{"/gone"}}}, "done"),
		l.queued("prerequisite", "wg-top", nil, "approval"),
		l.queued("remote", "wg-far", nil),
		graph("far", "wg-top", m{"machine": "server"}),
		member("done", "wg-top", nil).as("closed"),
		graph("source", "wg-top", nil),
		member("working", "wg-source", nil).as("in_progress"),
		graph("deep", "wg-source", nil),
		l.queued("sibling", "wg-deep", nil),
		l.queued("zz-last", "wg-top", nil),
	}))
	h := hung{sandbox{l.dir}, "hang", make(chan struct{}), make(chan Spec, 1)}
	r := l.runner(func(c *Config) { c.Launcher, c.Timeout = h, 2*time.Second })
	out := l.sweep(r)
	var started []string
	for _, run := range out.Launched {
		started = append(started, run.Bead.Bead)
	}
	slices.Sort(started)
	if !slices.Equal(started, []string{"sibling", "zz-last"}) {
		t.Fatalf("launched %v, waiting %v", started, out.Waiting)
	}
	want := map[string]string{"approval": "no approval verdict", "hang": "deadline exceeded", "input": `"/gone" matches 0`,
		"prerequisite": "prerequisite approval", "remote": "local Herdr space"}
	for _, w := range out.Waiting {
		if !strings.Contains(w.Err.Error(), want[w.Bead.Bead]) || want[w.Bead.Bead] == "" {
			t.Fatalf("%s: %v", w.Bead.Bead, w.Err)
		}
		delete(want, w.Bead.Bead)
	}
	if len(want) > 0 {
		t.Fatalf("not reported: %v", want)
	}
	// Nothing was claimed for a bead that couldn't be prepared.
	if n := l.node("input"); n.Status != "open" || n.Assignee != "" {
		t.Fatal(n)
	}

	// The stuck launch was cancelled. It must not add an agent when it wakes up
	// after its replacement has started.
	l.settled(r, 2)
	again := l.runner()
	if out := l.sweep(again); len(out.Launched) != 1 || out.Launched[0].Bead != l.at("hang") {
		t.Fatalf("%+v", out)
	}
	l.settled(again, 3)
	close(h.free)
	l.exits((<-h.late).Key)
	if got := l.starts(); len(got) != 3 {
		t.Fatalf("%d agents started: %v", len(got), got)
	}
}

// Four runners share launch records and four have their own, as on another
// machine. The first kind is stopped by the record, the second by the claim.
func TestClaimOnce(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	var rows []row
	for i := range 4 {
		rows = append(rows, l.queued(fmt.Sprint("job-", i), "", nil))
	}
	l.must(l.project().write(rows))
	var wg sync.WaitGroup
	var all []*Runner
	for i := range 8 {
		r := l.runner(func(c *Config) { c.Dir = l.path(fmt.Sprint("runs-", max(0, i-3))) })
		all = append(all, r)
		wg.Go(func() {
			for range 4 {
				if _, err := r.Sweep(t.Context()); err != nil && !errors.Is(err, store.ErrStale) {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	total := 0
	for _, r := range all[3:] {
		runs, err := r.Runs()
		l.must(err)
		for _, run := range runs {
			l.exits(run.Key)
		}
		total += len(runs)
	}
	ran := map[string]int{}
	for _, start := range l.starts() {
		ran[strings.Fields(start)[0]]++
	}
	if total != 4 || len(ran) != 4 || len(l.starts()) != 4 {
		t.Fatalf("%d runs, agents %v", total, ran)
	}
}

// dying wraps the store and launcher of a runner that is killed at one step.
type dying struct {
	Store
	sandbox
	at string
}

func (d dying) die(at string) {
	if d.at == at {
		syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
}

func (d dying) Claim(ctx context.Context, rev string, ref strand.BeadRef, who string, v map[string]strand.Verdict) error {
	d.die("before claim")
	err := d.Store.Claim(ctx, rev, ref, who, v)
	d.die("after claim")
	return err
}

func (d dying) Launch(ctx context.Context, s Spec) (Process, error) {
	d.die("before launch")
	if d.at == "slow launch" {
		// The process exists but takes a while to reach the start check.
		s.Argv = append([]string{"/bin/sh", "-c", `while ! test -e "$LAB/go"; do sleep 0.05; done; exec "$@"`, "slow"}, s.Argv...)
	}
	p, err := d.sandbox.Launch(ctx, s)
	if d.at == "after launch" {
		for !started(s.Argv[3]) {
			time.Sleep(time.Millisecond)
		}
	}
	d.die("after launch")
	d.die("slow launch")
	return p, err
}

// TestDyingRunner is the process that TestInterrupted kills.
func TestDyingRunner(t *testing.T) {
	if os.Getenv("DIE") == "" {
		t.Skip("started by TestInterrupted")
	}
	l := lab{t, os.Getenv("LAB")}
	d := dying{l.store(), sandbox{l.dir}, os.Getenv("DIE")}
	l.sweep(l.runner(func(c *Config) { c.Store, c.Launcher = d, d }))
	t.Fatal("survived")
}

func TestInterrupted(t *testing.T) {
	for at, want := range map[string]struct {
		status   string
		recorded int
		adopted  bool // the same process is kept, not replaced
	}{
		"before claim": {"open", 0, false},
		"after claim":  {"in_progress", 0, false},
		// From here the record alone can't tell whether an agent exists.
		"before launch": {"in_progress", 1, false},
		"slow launch":   {"in_progress", 1, false},
		"after launch":  {"in_progress", 1, true},
	} {
		t.Run(at, func(t *testing.T) {
			t.Parallel()
			l := newLab(t)
			l.must(l.project().write([]row{l.queued("job", "", nil)}))
			cmd := exec.Command(os.Args[0], "-test.run=^TestDyingRunner$")
			cmd.Env = append(os.Environ(), "LAB="+l.dir, "DIE="+at)
			if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(err.Error(), "killed") {
				t.Fatalf("%v: %s", err, out)
			}
			r := l.runner()
			before, err := r.Runs()
			l.must(err)
			if len(before) != want.recorded || l.node("job").Status != want.status {
				t.Fatalf("left %d runs, bead %s", len(before), l.node("job").Status)
			}

			// Several runners recover at once, then keep sweeping.
			var wg sync.WaitGroup
			for range 4 {
				wg.Go(func() {
					for range 3 {
						if _, err := l.runner().Sweep(t.Context()); err != nil {
							t.Error(err)
						}
					}
				})
			}
			wg.Wait()
			runs := l.settled(r, 1)
			if want.adopted != (len(before) == 1 && runs[0].Key == before[0].Key) {
				t.Fatalf("before %+v, after %+v", before, runs)
			}
			l.must(os.WriteFile(l.path("go"), nil, 0600)) // let a slow launch continue
			if at == "slow launch" {
				l.exits(before[0].Key)
			}
			l.sweep(r)
			if got := l.starts(); len(got) != 1 || got[0] != "job "+runs[0].Key {
				t.Fatalf("%d agents started: %v", len(got), got)
			}
			if n := l.node("job"); n.Status != "in_progress" {
				t.Fatal(n.Status)
			}
		})
	}
}

// forgetful starts processes but can't find them again.
type forgetful struct{ sandbox }

func (f forgetful) Launch(ctx context.Context, s Spec) (Process, error) {
	p, err := f.sandbox.Launch(ctx, s)
	for !started(s.Argv[3]) {
		time.Sleep(time.Millisecond)
	}
	return Process{}, errors.Join(err, errors.New("connection lost after starting "+p.ID))
}

func (f forgetful) Find(context.Context, string) ([]Process, error) { return nil, nil }

func TestLostAgent(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.must(l.project().write([]row{l.queued("job", "", nil)}))
	// Keep the agent from reporting, as if it had crashed.
	l.must(os.WriteFile(l.path("bin", "codex"), []byte("#!/bin/sh\necho lost >> \"$LAB/starts.log\"\n"), 0700))
	r := l.runner(func(c *Config) { c.Launcher = forgetful{sandbox{l.dir}} })
	for range 3 {
		if out := l.sweep(r); len(out.Launched) != 0 || len(out.Waiting) != 1 || !errors.Is(out.Waiting[0].Err, ErrLost) {
			t.Fatalf("%+v", out)
		}
	}
	runs, err := r.Runs()
	l.must(err)
	l.exits(runs[0].Key)
	if len(l.starts()) != 1 {
		t.Fatal("started another agent")
	}
	// A new order has to wait until someone has accounted for the first agent.
	if err := r.Enqueue(t.Context(), l.at("job"), l.order("retry", "claude")); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	l.must(r.Report(t.Context(), runs[0].Ref(), "", "lost"))
	if out := l.sweep(r); len(out.Launched)+len(out.Waiting) != 0 {
		t.Fatalf("relaunched by itself: %+v", out)
	}
	l.must(r.Enqueue(t.Context(), l.at("job"), l.order("retry", "claude")))
	r = l.runner()
	if out := l.sweep(r); len(out.Launched) != 1 {
		t.Fatalf("%+v", out)
	}
	if runs := l.settled(r, 2); runs[1].Order.Provider != "claude" || runs[0].Outcome != "lost" {
		t.Fatalf("%+v", runs)
	}
}

func TestOrders(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l := newLab(t, bead("a", ""), bead("b", ""), bead("c", ""), bead("taken", "").as("in_progress"))
	r := l.runner(func(c *Config) { c.MaxDepth = 1 })
	order := l.order("one", "codex")
	for _, bad := range []func(*Order){
		func(o *Order) { o.ID = " " }, func(o *Order) { o.Provider = "bash" },
		func(o *Order) { o.Dir = "work" }, func(o *Order) { o.Dir = l.path("missing") }, func(o *Order) { o.Prompt = "a\x00b" },
	} {
		o := order
		bad(&o)
		if err := r.Enqueue(ctx, l.at("a"), o); !errors.Is(err, history.ErrInvalid) {
			t.Fatalf("%+v: %v", o, err)
		}
	}
	for _, ref := range []strand.BeadRef{l.at("nope"), {Project: "other", Bead: "a"}} {
		if err := r.Enqueue(ctx, ref, order); !errors.Is(err, history.ErrUnknown) {
			t.Fatal(ref, err)
		}
	}
	orphan := order
	orphan.Parent = RunRef{l.at("b"), "nope"}
	if err := r.Enqueue(ctx, l.at("a"), orphan); !errors.Is(err, history.ErrUnknown) {
		t.Fatal(err)
	}
	// The last order before the launch wins, and a retry never launches again.
	l.must(r.Enqueue(ctx, l.at("a"), l.order("zero", "claude")))
	l.must(r.Enqueue(ctx, l.at("a"), order))
	l.must(r.Enqueue(ctx, l.at("a"), order))
	changed := order
	changed.Prompt = "something else"
	if err := r.Enqueue(ctx, l.at("a"), changed); !errors.Is(err, history.ErrConflict) {
		t.Fatal(err)
	}
	l.must(r.Enqueue(ctx, l.at("taken"), l.order("taken", "codex")))
	out := l.sweep(r)
	if len(out.Launched) != 1 || out.Launched[0].Order.ID != "one" || len(out.Waiting) != 1 || out.Waiting[0].Bead != l.at("taken") {
		t.Fatalf("%+v", out)
	}
	first := l.settled(r, 1)[0]
	l.must(r.Enqueue(ctx, l.at("a"), order))
	if out := l.sweep(r); len(out.Launched) != 0 {
		t.Fatal("a retried request launched again")
	}
	// Reports are kept once.
	l.must(r.Report(ctx, first.Ref(), "session-a", "success"))
	if err := r.Report(ctx, first.Ref(), "", "failed"); !errors.Is(err, history.ErrConflict) {
		t.Fatal(err)
	}

	child := l.order("child", "claude")
	child.Parent = first.Ref()
	l.must(r.Enqueue(ctx, l.at("b"), child))
	l.sweep(r)
	second := l.settled(r, 2)[1]
	grandchild := l.order("grandchild", "codex")
	grandchild.Parent = second.Ref()
	if err := r.Enqueue(ctx, l.at("c"), grandchild); !errors.Is(err, ErrDepth) {
		t.Fatal(err)
	}
}

// A claim that a person takes back must not launch.
func TestClaimTakenBack(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.must(l.project().write([]row{l.queued("job", "", nil)}))
	taken := stolen{l.project()}
	r := l.runner(func(c *Config) { c.Store = taken })
	out := l.sweep(r)
	if len(out.Launched) != 0 || len(out.Waiting) != 1 || len(l.starts()) != 0 || l.node("job").Assignee != "person" {
		t.Fatalf("%+v", out)
	}
}

type stolen struct{ project }

func (s stolen) Update(ctx context.Context, rev string, ref strand.BeadRef, e store.Edit) error {
	if err := s.edit("", ref.Bead, func(r *row) error { r.Assignee = "person"; return nil }); err != nil {
		return err
	}
	return s.project.Update(ctx, rev, ref, e)
}

// cutOff loses contact with the project after the store saved a claim. Every
// read then asks for recovery, as the real store does.
type cutOff struct {
	project
	pending *bool
}

func (c cutOff) Claim(ctx context.Context, rev string, ref strand.BeadRef, who string, v map[string]strand.Verdict) error {
	if err := c.project.Claim(ctx, rev, ref, who, v); err != nil {
		return err
	}
	*c.pending = true
	return errors.Join(store.ErrPending, errors.New("connection lost"))
}

func (c cutOff) Read(ctx context.Context) (store.Snapshot, error) {
	if *c.pending {
		return store.Snapshot{}, store.ErrPending
	}
	return c.project.Read(ctx)
}

func (c cutOff) Recover(context.Context) (store.Recovery, error) {
	*c.pending = false
	return store.Recovery{Applied: true}, nil
}

func TestInterruptedWrite(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.must(l.project().write([]row{l.queued("job", "", nil)}))
	r := l.runner(func(c *Config) { c.Store = cutOff{l.project(), new(bool)} })
	if out := l.sweep(r); len(out.Launched) != 1 {
		t.Fatalf("%+v", out)
	}
	l.settled(r, 1)
	if len(l.starts()) != 1 {
		t.Fatal(l.starts())
	}
}

func TestHerdr(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	hc := filepath.Join(dir, "hc")
	script := `#!/bin/sh
for a; do printf '%s\n' "$a"; done >> "` + dir + `/calls"
case "$1 $2" in
"run --json") echo '{"address":"t3"}';;
"get t3") echo '{"state":"live","created_ms":1794998546123}';;
"get t4") echo '{"state":"exited","created_ms":88}';;
"ls --all") echo '{"terminals":[{"address":"t3"},{"address":"t4"}]}';;
*) echo "unexpected $*" >&2; exit 2;;
esac
`
	if err := os.WriteFile(hc, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	h := Herdr{hc}
	first, err := h.Fingerprint()
	if _, ran := os.Stat(filepath.Join(dir, "calls")); err != nil || !strings.HasPrefix(first, "hc:sha256:") || ran == nil {
		t.Fatal("fingerprint:", first, err, ran)
	}
	spec := Spec{Key: "k1", Bead: strand.BeadRef{Project: "p", Bead: "wg-1"}, Space: routing.Space{ID: "local/space-1"},
		Workgraph: "plan", Dir: "/work", Argv: []string{"/bin/sh", "-c", "check", "a b; $(c)"}}
	p, err := h.Launch(t.Context(), spec)
	if err != nil || p != (Process{ID: "hc:t3:1794998546123"}) {
		t.Fatal(p, err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "calls"))
	want := "run --json --bg --no-parent --name wg-1-k1 --label strand.run=k1 --label workgraph.bead=wg-1 --label herdr.space=space-1 --cwd /work -- /bin/sh -c check"
	if got := strings.Split(string(raw), "\nget\n")[0]; got != strings.ReplaceAll(want, " ", "\n")+"\na b; $(c)" {
		t.Fatal(got)
	}
	// Herdr would take this bead for its own wg-1.
	l := os.Remove(filepath.Join(dir, "calls"))
	spec.Workgraph = ""
	_, err = h.Launch(t.Context(), spec)
	raw, _ = os.ReadFile(filepath.Join(dir, "calls"))
	if l != nil || err != nil || strings.Contains(string(raw), "workgraph.bead") || !strings.Contains(string(raw), "strand.run=k1") {
		t.Fatal(l, err, string(raw))
	}
	found, err := h.Find(t.Context(), "k1")
	if err != nil || len(found) != 2 || found[0] != p || !found[1].Exited {
		t.Fatal(found, err)
	}
	if _, err := h.get(t.Context(), "t9"); err == nil || !strings.Contains(err.Error(), "unexpected get t9") {
		t.Fatal(err)
	}
	var out json.RawMessage
	if err := (Herdr{filepath.Join(dir, "missing")}).call(t.Context(), &out, "ls"); err == nil {
		t.Fatal("no hc")
	}
}
