package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/storage"
	"github.com/base698/amythest/internal/strand/store"
)

// A lab is a temporary project with a sandboxed launcher. Everything lives in
// files, so runners and agents can be separate processes and can be killed.
// The agents named codex and claude are this test binary. See TestAgent.
type lab struct {
	testing.TB
	dir string
}

type row struct {
	strand.Node
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

func newLab(t testing.TB, rows ...row) lab {
	l := lab{t, t.TempDir()}
	for _, d := range []string{"bin", "work", "launches"} {
		l.must(os.Mkdir(l.path(d), 0700))
	}
	exe, err := os.Executable()
	l.must(err)
	for _, name := range []string{"codex", "claude"} {
		// Note the start before anything can fail. An agent that should never
		// have run may find that its folder is gone.
		script := fmt.Sprintf("#!/bin/sh\necho \"$STRAND_BEAD $STRAND_RUN\" >> \"$LAB/starts.log\"\nAGENT=%s exec %q -test.run='^TestAgent$' -- \"$@\"\n", name, exe)
		l.must(os.WriteFile(l.path("bin", name), []byte(script), 0700))
	}
	l.must(l.project().write(rows))
	return l
}

func (l lab) must(err error) {
	if err != nil {
		l.Helper()
		l.Fatal(err)
	}
}

func (l lab) path(parts ...string) string {
	return filepath.Join(append([]string{l.dir}, parts...)...)
}

func (l lab) project() project { return project{l.path("issues.jsonl")} }

// store is the real one if the lab has a Beads project. See TestRealStore.
func (l lab) store() Store {
	l.Helper()
	if _, err := os.Stat(l.path("repo")); err != nil {
		return l.project()
	}
	s, err := store.Open(context.Background(), l.path("repo"))
	l.must(err)
	return s
}

func (l lab) runner(change ...func(*Config)) *Runner {
	objects, err := storage.NewLocal(l.path("objects"))
	l.must(err)
	c := Config{Store: l.store(), Objects: objects, Launcher: sandbox{l.dir}, Dir: l.path("runs"), Name: "lab", Timeout: 10 * time.Second, HerdrQueue: true}
	for _, f := range change {
		f(&c)
	}
	r, err := New(c)
	l.must(err)
	return r
}

func (l lab) sweep(r *Runner) Result {
	l.Helper()
	out, err := r.Sweep(context.Background())
	l.must(err)
	return out
}

func (l lab) order(id, provider string) Order {
	return Order{ID: id, Provider: provider, Dir: l.path("work"), Prompt: "Do " + id}
}

func (l lab) node(id string) *strand.Node {
	l.Helper()
	snap, err := l.store().Read(context.Background())
	l.must(err)
	for _, n := range snap.Nodes {
		if n.ID == id {
			return n
		}
	}
	l.Fatalf("missing %s", id)
	return nil
}

func (l lab) close(id string) {
	l.Helper()
	l.must(l.project().edit("", id, func(n *row) error { n.Status = "closed"; return nil }))
}

// seen is what one agent found when it actually ran.
type seen struct {
	Provider, Bead, Run, Prompt string
	Inputs                      []Input
	Contents                    []string
}

func (l lab) agents() []seen {
	l.Helper()
	raw, err := os.ReadFile(l.path("agents.log"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	l.must(err)
	var out []seen
	for line := range bytes.Lines(raw) {
		var s seen
		l.must(json.Unmarshal(line, &s))
		out = append(out, s)
	}
	return out
}

// starts lists every agent process that got past the start check, as bead and
// run, even if it did nothing else.
func (l lab) starts() []string {
	l.Helper()
	raw, err := os.ReadFile(l.path("starts.log"))
	if !errors.Is(err, os.ErrNotExist) {
		l.must(err)
	}
	return strings.FieldsFunc(string(raw), func(c rune) bool { return c == '\n' })
}

// settled waits until every agent has reported its outcome.
func (l lab) settled(r *Runner, want int) []Run {
	l.Helper()
	var runs []Run
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var err error
		runs, err = r.Runs()
		l.must(err)
		if len(runs) == want && !slices.ContainsFunc(runs, func(run Run) bool { return run.Outcome == "" }) {
			return runs
		}
	}
	l.Fatalf("want %d finished runs, got %+v", want, runs)
	return nil
}

// exits waits for a launched process, whether or not it got to run an agent.
func (l lab) exits(key string) {
	l.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		found, err := sandbox{l.dir}.Find(context.Background(), key)
		l.must(err)
		if len(found) > 0 && found[0].Exited {
			return
		}
	}
	l.Fatalf("process %s didn't exit", key)
}

// TestAgent is the body of the fake agents. It notes what it was given, queues
// the work listed for it in delegate.json, and ends its turn.
func TestAgent(t *testing.T) {
	if os.Getenv("STRAND_RUN") == "" {
		t.Skip("started by the sandbox")
	}
	l := lab{t, os.Getenv("LAB")}
	me := RunRef{strand.BeadRef{Project: os.Getenv("STRAND_PROJECT"), Bead: os.Getenv("STRAND_BEAD")}, os.Getenv("STRAND_RUN")}
	s := seen{Provider: os.Getenv("AGENT"), Bead: me.Bead.Bead, Run: me.Key, Prompt: strings.Join(os.Args[slices.Index(os.Args, "--")+1:], " ")}
	raw, err := os.ReadFile(os.Getenv("STRAND_INPUTS"))
	l.must(err)
	l.must(json.Unmarshal(raw, &s))
	for _, in := range s.Inputs {
		b, _ := os.ReadFile(in.Path)
		s.Contents = append(s.Contents, string(b))
	}
	line, _ := json.Marshal(s)
	f, err := os.OpenFile(l.path("agents.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	l.must(err)
	_, err = f.Write(append(line, '\n'))
	l.must(err)

	r := l.runner()
	var delegate map[string]map[string]string // bead to child bead to provider
	if raw, err := os.ReadFile(l.path("delegate.json")); err == nil {
		l.must(json.Unmarshal(raw, &delegate))
	}
	for child, provider := range delegate[me.Bead.Bead] {
		order := l.order("order-"+child, provider)
		order.Parent = me
		l.must(r.Enqueue(t.Context(), strand.BeadRef{Project: me.Bead.Project, Bead: child}, order))
	}
	l.must(r.Report(t.Context(), me, "session-"+me.Bead.Bead, "success"))
}

// sandbox is a Launcher for local processes. They see only the fake agents.
type sandbox struct{ dir string }

func (s sandbox) command(spec Spec) *exec.Cmd {
	cmd := exec.Command(spec.Argv[0], spec.Argv[1:]...)
	cmd.Dir = spec.Dir
	cmd.Env = []string{"PATH=" + filepath.Join(s.dir, "bin") + ":/usr/bin:/bin", "LAB=" + s.dir, "TMPDIR=" + os.TempDir()}
	return cmd
}

func (s sandbox) Launch(_ context.Context, spec Spec) (Process, error) {
	cmd := s.command(spec)
	if err := cmd.Start(); err != nil {
		return Process{}, err
	}
	go cmd.Wait()
	id := strconv.Itoa(cmd.Process.Pid)
	return Process{ID: id}, os.WriteFile(filepath.Join(s.dir, "launches", spec.Key), []byte(id), 0600)
}

func (s sandbox) Find(_ context.Context, key string) ([]Process, error) {
	id, err := os.ReadFile(filepath.Join(s.dir, "launches", key))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	pid, err := strconv.Atoi(string(id))
	return []Process{{ID: string(id), Exited: syscall.Kill(pid, 0) != nil}}, err
}

// project is a Store in one file, with the same revision and claim rules as the
// real one. It enforces no reviews. TestRealStore covers those.
type project struct{ path string }

func (p project) write(rows []row) error {
	var b bytes.Buffer
	for _, r := range rows {
		line, err := json.Marshal(r)
		if err != nil {
			return err
		}
		b.Write(append(line, '\n'))
	}
	if err := os.WriteFile(p.path+".next", b.Bytes(), 0600); err != nil {
		return err
	}
	return os.Rename(p.path+".next", p.path)
}

func (p project) read() (store.Snapshot, []row, error) {
	raw, err := os.ReadFile(p.path)
	if err != nil {
		return store.Snapshot{}, nil, err
	}
	g, err := strand.ReadSnapshot(p.path)
	g.ProjectID = "lab"
	snap := store.Snapshot{Graph: g, Revision: fmt.Sprintf("%x", sha256.Sum256(raw)), Metadata: map[string]json.RawMessage{}}
	var rows []row
	status := map[string]string{}
	for line := range bytes.Lines(raw) {
		var r row
		if err := json.Unmarshal(line, &r); err != nil {
			return snap, nil, err
		}
		rows = append(rows, r)
		snap.Metadata[r.ID], status[r.ID] = r.Metadata, r.Status
	}
	for _, n := range g.Nodes {
		ready := n.Status == "open" && !slices.ContainsFunc(n.Dependencies, func(d strand.Dependency) bool {
			return d.Type == "blocks" && status[d.Target] != "closed"
		})
		n.BDReady = &ready
	}
	return snap, rows, err
}

func (p project) locked(fn func() error) error {
	f, err := os.OpenFile(p.path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	return fn()
}

func (p project) edit(revision, id string, fn func(*row) error) error {
	return p.locked(func() error {
		snap, rows, err := p.read()
		if err != nil {
			return err
		}
		if revision != "" && revision != snap.Revision {
			return store.ErrStale
		}
		i := slices.IndexFunc(rows, func(r row) bool { return r.ID == id })
		if err := fn(&rows[i]); err != nil {
			return err
		}
		return p.write(rows)
	})
}

func (p project) Read(context.Context) (snap store.Snapshot, err error) {
	err = p.locked(func() error { snap, _, err = p.read(); return err })
	return snap, err
}

func (p project) Claim(_ context.Context, revision string, ref strand.BeadRef, who string, _ map[string]strand.Verdict) error {
	snap, err := p.Read(context.Background())
	if err != nil {
		return err
	}
	return p.edit(revision, ref.Bead, func(r *row) error {
		if !strand.Evaluate(snap.Graph, nil)[ref.Bead].Claimable || r.Assignee != "" && r.Assignee != who {
			return store.ErrNotReady
		}
		r.Status, r.Assignee = "in_progress", who
		return nil
	})
}

// Update only confirms a claim here. The runner must not ask for more.
func (p project) Update(_ context.Context, revision string, ref strand.BeadRef, e store.Edit) error {
	return p.edit(revision, ref.Bead, func(r *row) error {
		if *e.Status != r.Status || *e.Assignee != r.Assignee {
			return errors.New("the runner changed a bead")
		}
		return nil
	})
}

func (p project) Reviews(context.Context) (store.Reviews, error) {
	return store.Reviews{}, gates.ErrAuthority
}

func (p project) Recover(context.Context) (store.Recovery, error) { return store.Recovery{}, nil }

func (p project) Dispatch(context.Context, string, strand.BeadRef, review.Checkpoint, func(gates.Task) error) error {
	return gates.ErrAuthority
}

// Fixture builders. Members and queued sessions have the metadata Herdr writes.

func bead(id, parent string, blockedBy ...string) row {
	r := row{Node: strand.Node{ID: id, Title: "Title of " + id, Type: "task", Status: "open", Priority: 2}}
	if parent != "" {
		r.Dependencies = append(r.Dependencies, strand.Dependency{Type: "parent-child", Target: parent})
	}
	for _, b := range blockedBy {
		r.Dependencies = append(r.Dependencies, strand.Dependency{Type: "blocks", Target: b})
	}
	return r
}

type m = map[string]any

func (r row) with(w m) row {
	r.Metadata, _ = json.Marshal(m{"workgraph": w})
	return r
}

func (r row) as(status string) row { r.Status = status; return r }

func graph(id, parent string, w m) row {
	if w == nil {
		w = m{}
	}
	w["id"], w["space"] = id, "local/space-1"
	r := bead("wg-"+id, parent).with(w)
	r.Type = "epic"
	return r
}

func member(id, parent string, w m, blockedBy ...string) row {
	if w == nil {
		w = m{}
	}
	if w["member"] == nil {
		w["member"] = m{"id": "codex:" + id, "provider": "Codex"}
	}
	return bead(id, parent, blockedBy...).with(w)
}

func (l lab) queued(id, parent string, w m, blockedBy ...string) row {
	if w == nil {
		w = m{}
	}
	w["member"] = m{"id": "queue:" + id, "provider": "Codex", "cwd": l.path("work"), "queued": true, "prompt": "Do " + id}
	return member(id, parent, w, blockedBy...)
}

func (l lab) at(id string) strand.BeadRef { return strand.BeadRef{Project: "lab", Bead: id} }

// file writes a work product and returns its path as Herdr would record it.
func (l lab) file(name, text string) string {
	l.Helper()
	dir, err := filepath.EvalSymlinks(l.path("work"))
	l.must(err)
	l.must(os.WriteFile(filepath.Join(dir, name), []byte(text), 0600))
	return filepath.Join(dir, name)
}
