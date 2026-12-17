package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/routing"
	"github.com/base698/amythest/internal/strand/runner"
	"github.com/base698/amythest/internal/strand/store"
)

// A runnerLab is a temporary project with its policy, a fake terminal host and
// fake agents. The programs named codex and claude run TestRunnerAgent. No
// installed agent, hc or Herdr folder can be reached from it.
type runnerLab struct {
	*testing.T
	dir    string
	policy runnerPolicy
}

var desk = routing.Space{Machine: "desk", ID: "studio"}

func newRunnerLab(t *testing.T, repo, project string) runnerLab {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	l := runnerLab{T: t, dir: dir}
	l.must(err)
	for _, d := range []string{"bin", "home", "work", "launches", "private", "pairs"} {
		l.must(os.Mkdir(l.path(d), 0700))
	}
	for _, name := range []string{"STRAND_PROJECT", "STRAND_BEAD", "STRAND_RUN", "STRAND_INPUTS", "STRAND_RUNNER", "HERDR_APP_HOME"} {
		t.Setenv(name, "")
	}
	t.Setenv("HOME", l.path("home"))
	exe, err := os.Executable()
	l.must(err)
	for _, name := range []string{"codex", "claude"} {
		// Count the start first. An agent that shouldn't exist may fail early.
		script := fmt.Sprintf("#!/bin/sh\necho \"$STRAND_BEAD\" >> \"$LAB/starts\"\nAGENT=%s exec %q -test.run='^TestRunnerAgent$' -- \"$@\"\n", name, exe)
		l.must(os.WriteFile(l.path("bin", name), []byte(script), 0700))
	}
	if bd, err := exec.LookPath("bd"); err == nil {
		l.must(os.Symlink(bd, l.path("bin", "bd")))
	}
	l.policy = runnerPolicy{Version: 1, Repo: repo, Project: project, Launch: true, Launcher: "fake", Providers: []string{"codex", "claude"},
		Folders: []string{l.path("work")}, Pairing: l.path("pairs"), Space: desk}
	l.allow(l.policy)
	return l
}

func (l runnerLab) must(err error) {
	if err != nil {
		l.Helper()
		l.Fatal(err)
	}
}

func (l runnerLab) path(parts ...string) string {
	return filepath.Join(append([]string{l.dir}, parts...)...)
}

func (l runnerLab) allow(p runnerPolicy) {
	l.Helper()
	raw, err := json.Marshal(p)
	l.must(err)
	l.must(os.WriteFile(l.path("private", "policy.json"), raw, 0600))
}

func (l runnerLab) file(name, text string) string {
	l.Helper()
	l.must(os.WriteFile(l.path("work", name), []byte(text), 0600))
	return l.path("work", name)
}

func (l runnerLab) call(launcher runner.Launcher, args ...string) ([]byte, error) {
	var out bytes.Buffer
	err := runRunner(l.Context(), append([]string{"runner", "--dir", l.path("private")}, args...), &out, launcher)
	return out.Bytes(), err
}

// refuse expects an error that contains want, and no output.
func (l runnerLab) refuse(want string, launcher runner.Launcher, args ...string) {
	l.Helper()
	out, err := l.call(launcher, args...)
	if err == nil || !strings.Contains(err.Error(), want) || len(out) != 0 {
		l.Fatalf("%v: got %v %s, want %q", args, err, out, want)
	}
}

func (l runnerLab) enqueue(bead, id, provider string, extra ...string) {
	l.Helper()
	_, err := l.call(nil, append([]string{"enqueue", bead, "--id", id, "--provider", provider, "--folder", l.path("work"), "--prompt", "Do " + id}, extra...)...)
	l.must(err)
}

type swept struct {
	Launched []runner.Run
	Waiting  []struct {
		Bead   strand.BeadRef
		Reason string
	}
}

// sweep also checks what is waiting, as "bead: part of the reason".
func (l runnerLab) sweep(launched string, waiting ...string) swept {
	l.Helper()
	return l.sweepWith(terminal{l.dir}, launched, waiting...)
}

func (l runnerLab) sweepWith(launcher runner.Launcher, launched string, waiting ...string) swept {
	l.Helper()
	raw, err := l.call(launcher, "sweep")
	l.must(err)
	var s swept
	l.must(json.Unmarshal(raw, &s))
	var beads []string
	for _, run := range s.Launched {
		beads = append(beads, run.Bead.Bead)
	}
	ok := strings.Join(beads, " ") == launched && len(s.Waiting) == len(waiting)
	for _, w := range waiting {
		bead, reason, _ := strings.Cut(w, ": ")
		ok = ok && slices.ContainsFunc(s.Waiting, func(got struct {
			Bead   strand.BeadRef
			Reason string
		}) bool {
			return got.Bead.Bead == bead && strings.Contains(got.Reason, reason)
		})
	}
	if !ok {
		l.Fatalf("want %q launched and %q waiting, got %s", launched, waiting, raw)
	}
	return s
}

type inspection struct {
	Launches bool
	Reason   string
	Items    []runner.Item
}

func (l runnerLab) inspect(launcher runner.Launcher) inspection {
	l.Helper()
	raw, err := l.call(launcher, "inspect")
	l.must(err)
	var v inspection
	l.must(json.Unmarshal(raw, &v))
	return v
}

func (l runnerLab) item(bead string) runner.Item {
	l.Helper()
	items := l.inspect(nil).Items
	i := slices.IndexFunc(items, func(item runner.Item) bool { return item.Bead.Bead == bead })
	if i < 0 {
		l.Fatalf("no %s in %+v", bead, items)
	}
	return items[i]
}

// ended waits until the last of a bead's runs has reported.
func (l runnerLab) ended(bead string, count int) runner.Item {
	l.Helper()
	r, err := runner.New(runner.Config{Dir: l.path("private", "runs"), Name: "test"})
	l.must(err)
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		runs, err := r.Runs()
		l.must(err)
		runs = slices.DeleteFunc(runs, func(run runner.Run) bool { return run.Bead.Bead != bead })
		if len(runs) == count && runs[count-1].Phase == runner.Ended {
			return l.item(bead)
		}
	}
	failed, _ := os.ReadFile(l.path("failed-" + bead))
	l.Fatalf("%s didn't finish %d runs: %+v %s", bead, count, l.item(bead), failed)
	return runner.Item{}
}

func (l runnerLab) starts() string {
	raw, _ := os.ReadFile(l.path("starts"))
	return strings.Join(strings.Fields(string(raw)), " ")
}

func (l runnerLab) revision() string {
	l.Helper()
	s, err := store.Open(l.Context(), l.policy.Repo)
	l.must(err)
	v, err := s.Read(l.Context())
	l.must(err)
	return v.Revision
}

// pair links a workgraph to a workspace, as the picker does.
func (l runnerLab) pair(space routing.Space, graph string) {
	l.Helper()
	s, err := store.Open(l.Context(), l.policy.Repo)
	l.must(err)
	v, err := s.Read(l.Context())
	l.must(err)
	pairs := pairing.Store{Dir: l.path("pairs")}
	state, err := pairs.Load()
	l.must(err)
	_, err = pairs.Update(routing.World{Graphs: map[string]strand.Graph{v.ProjectID: v.Graph}, Spaces: map[routing.Space]bool{space: true}},
		pairing.Change{Revision: state.Revision, Space: space, Op: "select", Graph: strand.BeadRef{Project: v.ProjectID, Bead: graph}})
	l.must(err)
}

// terminal is a fake terminal host that starts local processes.
type terminal struct{ dir string }

func (terminal) Fingerprint() (string, error) { return "fake", nil }

func (t terminal) Launch(_ context.Context, s runner.Spec) (runner.Process, error) {
	cmd := exec.Command(s.Argv[0], s.Argv[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = []string{"PATH=" + filepath.Join(t.dir, "bin") + ":/usr/bin:/bin", "HOME=" + filepath.Join(t.dir, "home"),
		"LAB=" + t.dir, "TMPDIR=" + os.TempDir()}
	if err := cmd.Start(); err != nil {
		return runner.Process{}, err
	}
	go cmd.Wait()
	id := strconv.Itoa(cmd.Process.Pid)
	return runner.Process{ID: id}, os.WriteFile(filepath.Join(t.dir, "launches", s.Key), []byte(id), 0600)
}

func (t terminal) Find(_ context.Context, key string) ([]runner.Process, error) {
	id, err := os.ReadFile(filepath.Join(t.dir, "launches", key))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	pid, _ := strconv.Atoi(string(id))
	return []runner.Process{{ID: string(id), Exited: syscall.Kill(pid, 0) != nil}}, err
}

// seenByAgent is what a fake agent was given.
type seenByAgent struct {
	Provider, Bead, Prompt string
	Files                  map[string]string // original path to contents
	Refused                []string
}

// TestRunnerAgent is the fake agent. It uses the adapter only through its
// command line and environment, as a real agent would.
func TestRunnerAgent(t *testing.T) {
	if os.Getenv("AGENT") == "" {
		t.Skip("started by the fake terminal")
	}
	lab, bead := os.Getenv("LAB"), os.Getenv("STRAND_BEAD")
	must := func(err error) {
		if err != nil {
			os.WriteFile(filepath.Join(lab, "failed-"+bead), []byte(err.Error()), 0600)
			t.Fatal(err)
		}
	}
	saw := seenByAgent{Provider: os.Getenv("AGENT"), Bead: bead, Files: map[string]string{},
		Prompt: strings.Join(os.Args[slices.Index(os.Args, "--")+1:], " ")}
	raw, err := os.ReadFile(os.Getenv("STRAND_INPUTS"))
	must(err)
	var given struct{ Inputs []runner.Input }
	must(json.Unmarshal(raw, &given))
	for _, in := range given.Inputs {
		b, err := os.ReadFile(in.Path)
		must(err)
		saw.Files[in.Target] = string(b)
	}
	strandCLI := func(args ...string) error {
		return runRunner(t.Context(), append([]string{"runner"}, args...), &bytes.Buffer{}, terminal{lab})
	}
	// An agent can't launch anything itself or speak for another run.
	for _, args := range [][]string{{"sweep"}, {"report", "--bead", "wg-other", "--run", "abc", "--outcome", "lost"}} {
		if err := strandCLI(args...); err != nil {
			saw.Refused = append(saw.Refused, args[0])
		}
	}
	var work map[string][]string
	if raw, err := os.ReadFile(filepath.Join(lab, "delegate.json")); err == nil {
		must(json.Unmarshal(raw, &work))
	}
	if next := work[bead]; next != nil {
		result := filepath.Join(lab, "work", "result-"+bead)
		must(os.WriteFile(result, []byte("from "+bead), 0600))
		must(strandCLI("enqueue", next[0], "--id", "for-"+next[0], "--provider", next[1], "--folder", ".", "--prompt", "Continue", "--file", result))
	}
	line, err := json.Marshal(saw)
	must(err)
	must(os.WriteFile(filepath.Join(lab, "saw-"+os.Getenv("STRAND_RUN")), line, 0600))
	if os.Getenv("STRAND_BEAD") != "wg-silent" {
		must(strandCLI("report", "--session", "session-"+bead))
		must(strandCLI("report", "--outcome", "success"))
	}
}

func (l runnerLab) saw(run runner.Run) seenByAgent {
	l.Helper()
	raw, err := os.ReadFile(l.path("saw-" + run.Key))
	l.must(err)
	var s seenByAgent
	l.must(json.Unmarshal(raw, &s))
	return s
}

func realRunnerLab(t *testing.T) (runnerLab, func(...string) []byte) {
	repo, native := fixture(t)
	bd := func(args ...string) []byte {
		t.Helper()
		// bd takes either an ID or a parent when it creates a bead.
		if last := args[len(args)-1]; strings.HasPrefix(last, "--parent=") {
			native(args[:len(args)-1]...)
			return native("dep", "add", strings.TrimPrefix(args[1], "--id="), strings.TrimPrefix(last, "--parent="), "--type=parent-child")
		}
		return native(args...)
	}
	p, err := readProject(repo)
	if err != nil {
		t.Fatal(err)
	}
	return newRunnerLab(t, repo, p.ID), bd
}

func TestRunnerDelegation(t *testing.T) {
	for _, chain := range [][3]string{{"codex", "claude", "codex"}, {"claude", "codex", "claude"}} {
		t.Run(strings.Join(chain[:], "-"), func(t *testing.T) {
			l, bd := realRunnerLab(t)
			bd("create", "--id=wg-top", "--type=epic", "--title=Top")
			for _, id := range []string{"wg-lead", "wg-child", "wg-next", "wg-after", "wg-unasked"} {
				bd("create", "--id="+id, "--title="+id, "--parent=wg-top")
			}
			bd("dep", "add", "wg-after", "wg-child", "--type=blocks")
			l.pair(desk, "wg-top")
			raw, _ := json.Marshal(map[string][]string{"wg-lead": {"wg-child", chain[1]}, "wg-child": {"wg-next", chain[2]}})
			l.must(os.WriteFile(l.path("delegate.json"), raw, 0600))
			brief := l.file("brief", "the brief")
			l.file("unselected", "not for the agent")

			l.enqueue("wg-lead", "lead", chain[0], "--file", brief)
			l.enqueue("wg-after", "after", chain[0])
			l.sweep("wg-lead", "wg-after: prerequisite wg-child")
			lead := l.ended("wg-lead", 1)
			l.sweep("wg-child", "wg-after: prerequisite wg-child")
			child := l.ended("wg-child", 1)
			l.sweep("wg-next", "wg-after: prerequisite wg-child")
			next := l.ended("wg-next", 1)

			// Three finished turns, three open tasks, and work behind them waits.
			var parent runner.RunRef
			files := []map[string]string{{brief: "the brief"}, {l.path("work", "result-wg-lead"): "from wg-lead"},
				{l.path("work", "result-wg-child"): "from wg-child"}}
			for i, item := range []runner.Item{lead, child, next} {
				run, saw := item.Runs[0], l.saw(item.Runs[0])
				if item.Status != "in_progress" || run.Outcome != "success" || run.Session != "session-"+item.Bead.Bead {
					t.Fatalf("%+v", item)
				}
				if saw.Provider != chain[i] || run.Order.Provider != chain[i] || run.Order.Parent != parent || run.Route.Space != desk ||
					run.Route.Strand.Bead != "wg-top" || run.Route.Parent != parent.Key {
					t.Fatalf("%+v %+v", saw, run)
				}
				if len(saw.Files) != 1 || fmt.Sprint(saw.Files) != fmt.Sprint(files[i]) {
					t.Fatalf("%s was given %v, not %v", item.Bead.Bead, saw.Files, files[i])
				}
				if !slices.Equal(saw.Refused, []string{"sweep", "report"}) || !strings.Contains(saw.Prompt, "runner report --outcome success") {
					t.Fatalf("%+v", saw)
				}
				parent = run.Ref()
			}

			// Asking again for the same thing does nothing, and reporting can't
			// change the project.
			before := l.revision()
			first := child.Runs[0]
			_, err := l.call(nil, "report", "--bead", "wg-child", "--run", first.Key, "--outcome", "success")
			l.must(err)
			l.refuse("already reported", nil, "report", "--bead", "wg-child", "--run", first.Key, "--outcome", "failed")
			l.enqueue("wg-lead", "lead", chain[0], "--file", brief)
			l.sweep("", "wg-after: prerequisite wg-child")
			if l.revision() != before {
				t.Fatal("a report changed the project")
			}

			// A new request sends the same task to the other provider.
			l.must(os.Remove(l.path("delegate.json")))
			l.enqueue("wg-child", "second look", chain[0])
			l.sweep("wg-child", "wg-after: prerequisite wg-child")
			again := l.ended("wg-child", 2)
			if again.Runs[0].Order.Provider != chain[1] || again.Runs[1].Order.Provider != chain[0] || again.Status != "in_progress" ||
				again.Runs[1].Order.Parent != (runner.RunRef{}) {
				t.Fatalf("%+v", again)
			}

			// Only closing the task, which the runner never does, releases the rest.
			l.must(run(t.Context(), []string{"--repo", l.policy.Repo, "--project", l.policy.Project, "--if-revision", l.revision(), "close", "wg-child"}, &bytes.Buffer{}))
			l.sweep("wg-after")
			l.ended("wg-after", 1)
			if got := l.starts(); got != "wg-lead wg-child wg-next wg-child wg-after" {
				t.Fatal(got)
			}
		})
	}
}

// killer is a terminal host whose caller dies during a launch.
type killer struct {
	terminal
	at string
}

func (k killer) Launch(ctx context.Context, s runner.Spec) (runner.Process, error) {
	if k.at == "after" {
		if _, err := k.terminal.Launch(ctx, s); err != nil {
			return runner.Process{}, err
		}
		for !strings.Contains((runnerLab{dir: k.dir}).starts(), s.Bead.Bead) {
			time.Sleep(time.Millisecond)
		}
	}
	syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}

// TestRunnerKilled is the sweep that TestRunnerInterrupted kills.
func TestRunnerKilled(t *testing.T) {
	if os.Getenv("DIE") == "" {
		t.Skip("started by TestRunnerInterrupted")
	}
	lab := os.Getenv("LAB")
	err := runRunner(t.Context(), []string{"runner", "sweep", "--dir", filepath.Join(lab, "private")}, os.Stdout, killer{terminal{lab}, os.Getenv("DIE")})
	t.Fatal("survived", err)
}

// blind starts agents but can't find them again.
type blind struct{ terminal }

func (blind) Find(context.Context, string) ([]runner.Process, error) { return nil, nil }

func TestRunnerInterrupted(t *testing.T) {
	l, bd := realRunnerLab(t)
	bd("create", "--id=wg-top", "--type=epic", "--title=Top")
	for _, id := range []string{"wg-early", "wg-late", "wg-silent"} {
		bd("create", "--id="+id, "--title="+id, "--parent=wg-top")
	}
	l.pair(desk, "wg-top")
	die := func(at string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestRunnerKilled$")
		cmd.Env = append(os.Environ(), "LAB="+l.dir, "DIE="+at)
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(err.Error(), "killed") {
			t.Fatalf("%v: %s", err, out)
		}
	}

	// The sweep dies before the agent exists. Looking must not settle anything.
	l.enqueue("wg-early", "early", "codex")
	die("before")
	for range 2 {
		if item := l.item("wg-early"); item.Status != "in_progress" || !strings.Contains(item.Waiting, "unfinished launch") || l.starts() != "" {
			t.Fatalf("%+v, started %q", item, l.starts())
		}
	}
	lost := l.item("wg-early").Runs[0].Key
	l.sweep("wg-early")
	if run := l.ended("wg-early", 1).Runs[0]; run.Key == lost || l.starts() != "wg-early" {
		t.Fatalf("%+v, started %q", run, l.starts())
	}

	// The sweep dies after the agent started, before recording it.
	l.enqueue("wg-late", "late", "claude")
	die("after")
	kept := l.item("wg-late").Runs[0].Key
	l.sweepAny()
	if run := l.ended("wg-late", 1).Runs[0]; run.Key != kept || l.starts() != "wg-early wg-late" {
		t.Fatalf("%+v, started %q", run, l.starts())
	}

	// An agent that started can't be found. Only a person can settle that, and
	// only a new request starts another.
	l.enqueue("wg-silent", "first", "codex")
	die("after")
	for range 2 {
		l.sweepWith(blind{terminal{l.dir}}, "", "wg-silent: launched agent not found")
	}
	l.refuse("hasn't ended", nil, "enqueue", "wg-silent", "--id", "second", "--provider", "claude", "--folder", l.path("work"), "--prompt", "Again")
	_, err := l.call(nil, "report", "--bead", "wg-silent", "--run", l.item("wg-silent").Runs[0].Key, "--outcome", "lost")
	l.must(err)
	l.sweep("")
	l.enqueue("wg-silent", "second", "claude")
	l.sweep("wg-silent")
	if item := l.item("wg-silent"); len(item.Runs) != 2 || item.Runs[0].Outcome != "lost" || item.Status != "in_progress" {
		t.Fatalf("%+v", item)
	}
	for deadline := time.Now().Add(30 * time.Second); l.starts() != "wg-early wg-late wg-silent wg-silent"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(l.starts())
		}
	}
}

// sweepAny is for a run that may already have reported on its own.
func (l runnerLab) sweepAny() {
	l.Helper()
	_, err := l.call(terminal{l.dir}, "sweep")
	l.must(err)
}

func TestRunnerHolds(t *testing.T) {
	l, bd := realRunnerLab(t)
	bd("create", "--id=wg-first", "--title=First")
	for _, id := range []string{"wg-held", "wg-reviewed", "wg-away", "wg-loose", "wg-open"} {
		bd("create", "--id="+id, "--type=epic", "--title="+id)
		bd("create", "--id="+id+"-task", "--title=Task", "--parent="+id)
	}
	bd("dep", "add", "wg-held", "wg-first", "--type=blocks")
	bd("update", "wg-reviewed", `--metadata={"review":{"state":"approved"}}`)
	for _, id := range []string{"wg-held", "wg-reviewed", "wg-open"} {
		l.pair(desk, id)
	}
	l.pair(routing.Space{Machine: "lab", ID: "studio"}, "wg-away")

	// Orders that can never be right are refused at once.
	outside, link := l.path("home"), l.path("work", "link")
	l.must(os.Symlink(outside, link))
	l.must(os.WriteFile(l.path("home", "secret"), []byte("x"), 0600))
	order := func(bead, provider, folder string, extra ...string) []string {
		return append([]string{"enqueue", bead, "--id", "x", "--provider", provider, "--folder", folder, "--prompt", "Go"}, extra...)
	}
	work := l.path("work")
	for want, args := range map[string][]string{
		"cannot verify review":   order("wg-reviewed-task", "codex", work),
		"not open work":          order("wg-open", "codex", work),
		"outside its folders":    order("wg-open-task", "codex", link),
		"is outside":             order("wg-open-task", "codex", work, "--file", l.path("home", "secret")),
		"choose codex or claude": order("wg-open-task", "bash", work),
		"bead \"wg-none\"":       order("wg-none", "codex", work),
	} {
		l.refuse(want, nil, args...)
	}
	only := l.policy
	only.Providers = []string{"claude"}
	l.allow(only)
	l.refuse(`provider "codex"`, nil, order("wg-open-task", "codex", work)...)
	l.allow(l.policy)

	// The rest wait for a person, a prerequisite or the right workspace.
	for _, id := range []string{"wg-held-task", "wg-away-task", "wg-loose-task"} {
		l.enqueue(id, id, "codex")
	}
	waiting := []string{"wg-held-task: ancestor wg-held", `wg-away-task: workspace "studio" on "lab"`, "wg-loose-task: choose a destination"}
	l.sweep("", waiting...)
	for _, item := range l.inspect(terminal{l.dir}).Items {
		if item.Status != "open" || item.Waiting == "" || item.Order == nil {
			t.Fatalf("%+v", item)
		}
	}

	// A hold that arrives after the order counts too, as does one changed rule.
	l.enqueue("wg-open-task", "open", "codex")
	bd("update", "wg-open", `--metadata={"approval":"pending"}`)
	l.sweep("", append(waiting, "wg-open-task: cannot verify approval")...)
	bd("update", "wg-open", "--unset-metadata=approval")
	l.allow(only)
	l.sweep("", waiting[0], `wg-away-task: provider "codex"`, `wg-loose-task: provider "codex"`, `wg-open-task: provider "codex"`)
	l.allow(l.policy)

	// As soon as any bead belongs to a Herdr workgraph, nothing here launches.
	bd("create", "--id=wg-herdr", "--title=Herdr", `--metadata={"workgraph":{"member":{"id":"queue:1","provider":"Codex","queued":true,"cwd":"`+work+`","prompt":"Herdr's"}}}`)
	l.sweep("", "wg-held-task: ", "wg-away-task: Herdr", "wg-loose-task: Herdr", "wg-open-task: wg-herdr belongs to a Herdr workgraph")
	l.refuse("Herdr workgraph", nil, order("wg-loose-task", "claude", work)...)
	if l.starts() != "" {
		t.Fatal("started", l.starts())
	}
	var rows []strand.Node
	l.must(json.Unmarshal(bd("--readonly", "list", "--all", "--limit", "0"), &rows))
	for _, n := range rows {
		if n.Status != "open" {
			t.Fatalf("%s is %s", n.ID, n.Status)
		}
	}
}

// Everything here must be refused before bd or a launcher runs. Neither exists.
func TestRunnerGuards(t *testing.T) {
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := newRunnerLab(t, repo, "p1")
	t.Setenv("PATH", l.path("home"))
	write := func(text string, parts ...string) {
		t.Helper()
		path := filepath.Join(append([]string{repo, ".beads"}, parts...)...)
		l.must(os.MkdirAll(filepath.Dir(path), 0700))
		l.must(os.WriteFile(path, []byte(text), 0600))
	}
	const embedded = `{"project_id":"p1","backend":"dolt","dolt_mode":"embedded","dolt_database":"wg"}`
	state := []string{"embeddeddolt", "wg", ".dolt", "repo_state.json"}
	write(embedded, "metadata.json")
	write(`{"remotes":{}}`, state...)
	host := forbidden{t}

	// With nothing wrong, the first obstacle is the missing bd.
	l.refuse("executable file not found", host, "sweep")
	l.refuse("no verified launcher", nil, "sweep")

	policy := func(want string, change func(*runnerPolicy)) {
		t.Helper()
		p := l.policy
		change(&p)
		l.allow(p)
		l.refuse(want, host, "sweep")
		l.allow(l.policy)
	}
	policy("hasn't been tried", func(p *runnerPolicy) { p.Launcher = "" })
	policy("launch is off", func(p *runnerPolicy) { p.Launch = false })
	policy("wrong or unsupported", func(p *runnerPolicy) { p.Project = "p2" })
	policy("needs version 1", func(p *runnerPolicy) { p.Version = 2 })
	policy("needs version 1", func(p *runnerPolicy) { p.Folders = nil })
	policy("needs version 1", func(p *runnerPolicy) { p.Pairing = "pairs" })
	policy("needs version 1", func(p *runnerPolicy) { p.Space.ID = "" })

	project := func(want, text string, parts ...string) {
		t.Helper()
		path := filepath.Join(append([]string{repo, ".beads"}, parts...)...)
		old, err := os.ReadFile(path)
		write(text, parts...)
		l.refuse(want, host, "sweep")
		if err != nil {
			l.must(os.RemoveAll(filepath.Join(repo, ".beads", parts[0])))
		} else {
			write(string(old), parts...)
		}
	}
	project("server", strings.Replace(embedded, `"embedded"`, `"server"`, 1), "metadata.json")
	project("has a remote", `{"remotes":{"origin":{"url":"file:///elsewhere"}}}`, state...)
	project("unexpected end", "", state...)
	project("can't tell", `{"remotes":{}}`, "embeddeddolt", "other", ".dolt", "repo_state.json")
	write(`{"remotes":{}}`, state...)
	project("enforces reviews", "{}", "strand-gates", "state.json")
	project("strand", "{}", "strand-remotes", "origin.json")
	l.refuse("executable file not found", host, "sweep")

	// The launcher in main.go stays off until the owner names the hc they tried.
	// Replacing hc turns it off again. Finding that out never runs it.
	hc := l.path("hc")
	l.must(os.WriteFile(hc, []byte("#!/bin/sh\ntouch "+l.path("hc-ran")+"\n"), 0700))
	herdr := runner.Herdr{Command: hc}
	l.refuse("hasn't been tried", herdr, "sweep")
	tried := l.policy
	tried.Launcher, err = herdr.Fingerprint()
	l.must(err)
	l.allow(tried)
	l.refuse("executable file not found", herdr, "sweep") // bd
	l.must(os.WriteFile(hc, []byte("#!/bin/sh\ntouch "+l.path("hc-ran")+" # 2\n"), 0700))
	l.refuse("hasn't been tried", herdr, "sweep")
	l.refuse("executable file not found", runner.Herdr{}, "sweep")
	l.refuse("no verified launcher", anonymous{host}, "sweep")
	l.allow(l.policy)
	if _, err := os.Stat(l.path("hc-ran")); err == nil {
		t.Fatal("ran hc")
	}

	// Every action stays away from Herdr's own folder, however it is spelled.
	actions := [][]string{{"sweep"}, {"inspect"}, {"report", "--bead", "b", "--run", "r", "--outcome", "success"},
		{"enqueue", "b", "--id", "x", "--provider", "codex", "--folder", l.path("work"), "--prompt", "Go"}}
	for _, args := range actions {
		t.Setenv("HERDR_APP_HOME", filepath.Dir(repo))
		l.refuse("belongs to Herdr", host, args...)
		t.Setenv("HERDR_APP_HOME", "")
		l.must(os.MkdirAll(l.path("home", ".config"), 0700))
		l.must(os.Symlink(repo, l.path("home", ".config", "herdr-app")))
		l.refuse("belongs to Herdr", host, args...)
		l.must(os.Remove(l.path("home", ".config", "herdr-app")))
	}

	// The policy must be the owner's private file, outside the project.
	file := l.path("private", "policy.json")
	raw, err := os.ReadFile(file)
	l.must(err)
	for _, path := range []string{file, l.path("private")} {
		info, err := os.Stat(path)
		l.must(err)
		l.must(os.Chmod(path, info.Mode().Perm()|0040))
		l.refuse("must be private", host, "sweep")
		l.must(os.Chmod(path, info.Mode().Perm()))
	}
	for _, text := range []string{`{"version":1,"approve":true}`, string(raw) + "{}", "[]"} {
		l.must(os.WriteFile(file, []byte(text), 0600))
		l.refuse("policy.json", host, "sweep")
	}
	l.must(os.Remove(file))
	l.refuse("until its owner writes a policy", host, "inspect")
	l.must(os.WriteFile(l.path("real.json"), raw, 0600))
	l.must(os.Symlink(l.path("real.json"), file))
	l.refuse("until its owner writes a policy", host, "sweep")
	inner := filepath.Join(repo, "runner")
	l.must(os.Mkdir(inner, 0700))
	l.must(os.WriteFile(filepath.Join(inner, "policy.json"), raw, 0600))
	if err := runRunner(t.Context(), []string{"runner", "sweep", "--dir", inner}, &bytes.Buffer{}, host); err == nil || !strings.Contains(err.Error(), "outside the project") {
		t.Fatal(err)
	}

	// An agent of another project, or with half an identity, isn't a person.
	l.must(os.Remove(file))
	l.allow(l.policy)
	t.Setenv("STRAND_RUN", "r")
	l.refuse("another project", host, "inspect")
	t.Setenv("STRAND_BEAD", "b")
	t.Setenv("STRAND_PROJECT", "p2")
	l.refuse("another project", host, actions[3]...)
	t.Setenv("STRAND_PROJECT", "p1")
	l.refuse("only the owner can sweep", host, "sweep")
}

type forbidden struct{ *testing.T }

// anonymous hides the fingerprint of a launcher.
type anonymous struct{ runner.Launcher }

func (forbidden) Fingerprint() (string, error) { return "fake", nil }

func (f forbidden) Launch(context.Context, runner.Spec) (runner.Process, error) {
	f.Error("launched")
	return runner.Process{}, errors.New("forbidden")
}

func (f forbidden) Find(context.Context, string) ([]runner.Process, error) {
	f.Error("searched")
	return nil, errors.New("forbidden")
}

func TestRunnerArguments(t *testing.T) {
	l := newRunnerLab(t, t.TempDir(), "p1")
	const order = "enqueue b --id x --provider codex --folder . --prompt Go"
	for _, c := range []struct{ args, want string }{
		{"", "Usage"},
		{"launch", "strand runner ACTION"},
		{"sweep b", "strand runner ACTION"},
		{"sweep --file x", "strand runner ACTION"},
		{"sweep --force", "not defined"},
		{"sweep --provider codex", "does not take --provider"},
		{"inspect --dir /elsewhere", "repeated --dir"},
		{"enqueue", "strand runner ACTION"},
		{"enqueue b", "requires --id"},
		{order + " --id y", "repeated --id"},
		{order + " --outcome success", "does not take --outcome"},
		{"report", "requires --outcome or --session"},
		{"report --outcome approved", "must be success"},
		{"report --outcome closed", "must be success"},
		{"report --outcome success --bead b", "together"},
		{"report --outcome success", "outside an agent"},
		{"report --outcome success --bead b --run r", "unknown"},
	} {
		want := c.want
		if want == "Usage" {
			want = "Local agents"
		}
		l.refuse(want, forbidden{t}, strings.Fields(c.args)...)
	}
	_, err := l.call(nil, "sweep", "--json")
	if err == nil || !json.Valid([]byte(err.Error())) {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runRunner(t.Context(), []string{"runner", "--help"}, &out, nil); err != nil || out.String() != runnerUsage {
		t.Fatal(err, out.String())
	}
}

func TestReportFromCleanShell(t *testing.T) {
	dir := t.TempDir() + "/runner ' $top"
	exe := filepath.Join(t.TempDir(), "strand's binary")
	err := os.WriteFile(exe, []byte(`#!/bin/sh
printf '%s\n' "$STRAND_RUNNER" "$STRAND_PROJECT" "$STRAND_BEAD" "$STRAND_RUN" "$@"
`), 0700)
	if err != nil {
		t.Fatal(err)
	}
	ref := runner.RunRef{Bead: strand.BeadRef{Project: "project", Bead: "task-1"}, Key: "run-key"}
	cmd := exec.Command("/bin/sh", "-c", strings.Split(runInstructions(exe, dir, ref), "\n")[1])
	cmd.Env = []string{}
	got, err := cmd.CombinedOutput()
	if err != nil || string(got) != dir+"\nproject\ntask-1\nrun-key\nrunner\nreport\n--outcome\nsuccess\n" {
		t.Fatalf("report lost the run identity: %q, %v", got, err)
	}
}
