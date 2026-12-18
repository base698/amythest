package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/store"
)

// newRealLab puts a temporary bd 1.4 project in the lab. The agents are the same
// fakes, and can reach bd but no installed codex or claude.
func newRealLab(t *testing.T, rows func(lab) []row) (lab, *store.Store) {
	if testing.Short() {
		t.Skip("requires real bd 1.4")
	}
	bd, err := exec.LookPath("bd")
	if err != nil {
		t.Skip("no bd on PATH")
	}
	l := newLab(t)
	l.must(os.Mkdir(l.path("repo"), 0700))
	l.must(os.Symlink(bd, l.path("bin", "bd")))
	home := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), bd, append([]string{"--sandbox", "--json"}, args...)...)
		cmd.Dir = l.path("repo")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + os.TempDir(), "HOME=" + home, "XDG_CONFIG_HOME=" + home, "DOLT_ROOT_PATH=" + home,
			"GIT_CEILING_DIRECTORIES=" + l.dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "BD_NON_INTERACTIVE=1",
			"BEADS_NO_AUTO_UPDATE=1", "BD_NO_METRICS=1", "BD_NO_REMOTE_ADOPT=1", "DO_NOT_TRACK=1", "DOLT_DISABLE_VERSION_CHECK=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("bd %v: %v %s", args, err, out)
		}
		return string(out)
	}
	if v := run("version"); !strings.Contains(v, `"version": "1.4.`) {
		t.Skipf("need bd 1.4: %s", v)
	}
	run("init", "--prefix", "wg", "--skip-hooks", "--skip-agents", "--non-interactive")
	for _, r := range rows(l) {
		args := []string{"create", "--id=" + r.ID, "--title=" + r.Title, "--type=" + r.Type}
		if len(r.Metadata) > 0 {
			args = append(args, "--metadata="+string(r.Metadata))
		}
		run(args...)
		for _, d := range r.Dependencies {
			run("dep", "add", r.ID, d.Target, "--type="+d.Type)
		}
		if r.Status != "open" {
			run("update", r.ID, "--status="+r.Status)
		}
	}
	s, err := store.Open(t.Context(), l.path("repo"))
	l.must(err)
	return l, s
}

func (l lab) ref(id string) strand.BeadRef {
	l.Helper()
	snap, err := l.store().Read(context.Background())
	l.must(err)
	ref, err := snap.Ref(id)
	l.must(err)
	return ref
}

// A runner dies after the store recorded its claim. Two others recover it, and
// the agent then delegates to the other provider and back.
func TestRealStore(t *testing.T) {
	t.Parallel()
	l, s := newRealLab(t, func(l lab) []row {
		return []row{graph("top", "", nil), l.queued("wg-lead", "wg-top", nil), bead("wg-child", "wg-top"), bead("wg-next", "wg-top", "wg-child")}
	})
	l.must(writeJSON(l.path("delegate.json"), map[string]map[string]string{"wg-lead": {"wg-child": "claude"}, "wg-child": {"wg-next": "codex"}}))
	cmd := exec.Command(os.Args[0], "-test.run=^TestDyingRunner$")
	cmd.Env = append(os.Environ(), "LAB="+l.dir, "DIE=after claim")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("%v: %s", err, out)
	}
	if n := l.node("wg-lead"); n.Status != "in_progress" || len(l.agents()) != 0 {
		t.Fatal(n)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if _, err := l.runner().Sweep(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	r := l.runner()
	// The second recovery sweep can see the lead's delegation before
	// it reaches the child. Only sweep again if the child hasn't started.
	recovered, err := r.Runs()
	l.must(err)
	if len(recovered) == 1 {
		l.settled(r, 1)
		l.sweep(r)
	}
	runs := l.settled(r, 2)
	if runs[0].Bead.Bead != "wg-lead" || runs[1].Bead.Bead != "wg-child" || runs[1].Order.Parent != runs[0].Ref() {
		t.Fatalf("unexpected delegation after recovery: %+v", runs)
	}
	if out := l.sweep(r); len(out.Launched) != 0 || len(out.Waiting) != 1 {
		t.Fatalf("the open child released its dependent: %+v", out)
	}
	// Completion is a separate, explicit edit.
	snap, err := s.Read(t.Context())
	l.must(err)
	closed := "closed"
	l.must(s.Update(t.Context(), snap.Revision, runs[1].Bead, store.Edit{Status: &closed}))
	l.sweep(r)
	runs = l.settled(r, 3)
	var ran []string
	for _, a := range l.agents() {
		ran = append(ran, a.Provider+" "+a.Bead)
	}
	if !slices.Equal(ran, []string{"codex wg-lead", "claude wg-child", "codex wg-next"}) || runs[2].Order.Parent != runs[1].Ref() {
		t.Fatal(ran, runs)
	}
}

type login struct{}

func (login) Verify(token string, _ time.Time) (auth.Session, error) {
	return auth.Session{User: token, CSRF: "csrf"}, nil
}

func (login) Credential(token string, _ time.Time) (auth.Credential, error) {
	return auth.Credential{ClientID: token, Kind: "agent"}, nil
}

// broken never starts anything.
type broken struct{ sandbox }

func (broken) Launch(context.Context, Spec) (Process, error) {
	return Process{}, errors.New("no terminal")
}

func TestRealReviews(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	l, s := newRealLab(t, func(l lab) []row {
		return []row{
			graph("top", "", m{"flows": []m{{"from": "workgraph:source", "to": "queue:wg-gated", "gate": "approval"}}}),
			graph("source", "wg-top", nil), member("wg-work", "wg-source", nil),
			l.queued("wg-gated", "wg-top", nil), l.queued("wg-spawn", "wg-top", nil), l.queued("wg-free", "wg-top", nil),
		}
	})
	authority := gates.Authority{Key: [32]byte{1}, Verifier: login{}, Confirm: func(context.Context, gates.Challenge) error { return nil },
		Grants: func(string) map[access.Identity][]access.Capability {
			all := []access.Capability{access.Read, access.Edit, access.Run, access.Review}
			return map[access.Identity][]access.Capability{access.Client("runner"): all, access.Client("author"): all, access.User("person"): all}
		}}
	person := s.ForRequest(authority, access.Proof{Cookie: "person", CSRF: "csrf"})
	author := s.ForRequest(authority, access.Proof{Bearer: "author"})
	revision := func() string {
		snap, err := s.Read(ctx)
		l.must(err)
		return snap.Revision
	}
	l.must(person.EnableGates(ctx, revision(), []review.Rule{{Scope: review.Bead, Target: "wg-spawn", At: review.Spawn}}))
	r := l.runner(func(c *Config) { c.Store = s.ForRequest(authority, access.Proof{Bearer: "runner"}) })

	m := artifact.Manifest{Version: artifact.Version, Bead: "wg-work", Inputs: []string{"result"}}
	for name, text := range map[string]string{"result": "reviewed", "notes": "unselected"} {
		path := l.file(name, text)
		p, err := artifact.Capture(l.path("work"), name, "author")
		l.must(err)
		f, err := os.Open(path)
		l.must(err)
		l.must(r.Objects.Put(ctx, p, f))
		f.Close()
		m.Artifacts = append(m.Artifacts, p)
	}
	l.must(author.Publish(ctx, revision(), l.ref("wg-work"), m))

	// Two branches wait for a person. The third goes ahead.
	out := l.sweep(r)
	if len(out.Launched) != 1 || out.Launched[0].Bead.Bead != "wg-free" || len(out.Waiting) != 2 {
		t.Fatalf("%+v", out)
	}
	var held *access.HeldError
	for _, w := range out.Waiting {
		if n := l.node(w.Bead.Bead); n.Assignee != "" || w.Bead.Bead == "wg-spawn" && !errors.As(w.Err, &held) {
			t.Fatalf("%+v: %v", n, w.Err)
		}
	}
	for _, id := range []string{"wg-gated", "wg-spawn"} {
		reviews, err := person.Reviews(ctx)
		l.must(err)
		task := reviews.Tasks[id]
		l.must(person.Decide(ctx, reviews.Revision, gates.Decision{Gate: task.Pending[0], Seen: task.Version, Verdict: strand.VerdictApproved}))
	}

	// The launcher fails after the claim. A handle without the review authority
	// must not be able to finish the job.
	failing := *r
	failing.Launcher = broken{sandbox{l.dir}}
	if out := l.sweep(&failing); len(out.Launched) != 0 || len(out.Waiting) != 2 || !strings.Contains(out.Waiting[0].Err.Error(), "no terminal") {
		t.Fatalf("%+v", out)
	}
	if n := l.node("wg-gated"); n.Status != "in_progress" {
		t.Fatal(n)
	}
	if out := l.sweep(l.runner()); len(out.Launched) != 0 || len(out.Waiting) != 2 {
		t.Fatalf("launched without authority: %+v", out)
	} else if i := slices.IndexFunc(out.Waiting, func(w Wait) bool { return w.Bead.Bead == "wg-spawn" }); !errors.Is(out.Waiting[i].Err, gates.ErrAuthority) {
		t.Fatalf("%+v", out.Waiting[i])
	}
	if out := l.sweep(r); len(out.Launched) != 2 {
		t.Fatalf("%+v", out)
	}
	runs := l.settled(r, 3)
	reviews, err := person.Reviews(ctx)
	l.must(err)
	for _, a := range l.agents() {
		if a.Bead == "wg-gated" && (list(a.Inputs) != "wg-work:result" || !slices.Equal(a.Contents, []string{"reviewed"})) ||
			a.Bead != "wg-gated" && len(a.Inputs) != 0 {
			t.Fatalf("%+v", a)
		}
	}
	for _, run := range runs {
		if run.Version == "" || run.Version != reviews.Tasks[run.Bead.Bead].Version {
			raw, _ := json.Marshal(run)
			t.Fatalf("launched from another version: %s", raw)
		}
	}
}
