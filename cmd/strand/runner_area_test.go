package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/apiclient"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/routing"
	"github.com/base698/amythest/internal/strand/runner"
	"github.com/base698/amythest/internal/strand/store"
)

// recordLauncher never interprets Argv or runs a subprocess.
type recordLauncher []runner.Spec

func (*recordLauncher) Fingerprint() (string, error) { return "fake", nil }
func (l *recordLauncher) Launch(_ context.Context, s runner.Spec) (runner.Process, error) {
	*l = append(*l, s)
	return runner.Process{ID: s.Key}, nil
}
func (l *recordLauncher) Find(_ context.Context, key string) ([]runner.Process, error) {
	for _, s := range *l {
		if s.Key == key {
			return []runner.Process{{ID: key}}, nil
		}
	}
	return nil, nil
}

func TestAreaRunnerHandoff(t *testing.T) {
	if testing.Short() {
		t.Skip("bd integration")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("requires bd")
	}
	ctx := t.Context()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var cfg apiclient.Config
	cfg.Strand.Viewer, cfg.Strand.LocalAreas = "local", dir
	read := func() area.View {
		t.Helper()
		v, err := apiclient.LocalAreas(ctx, cfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	apply := func(in area.Change) string {
		t.Helper()
		in.Revision = read().Revision
		v, err := apiclient.LocalAreas(ctx, cfg, &in)
		if err != nil {
			t.Fatalf("%s %s: %v", in.Action, in.Bead, err)
		}
		return v.Changed
	}
	create := func(level, parent, title string) string {
		t.Helper()
		return apply(area.Change{Action: "new", Level: level, Parent: parent, Title: title})
	}
	root := create("area", "", "Lab")
	project := create("project", root, "Demo")
	group := create("strand", project, "Delivery")
	direct := create("task", project, "Direct")
	next := create("task", group, "Next")
	manual := create("task", group, "Manual")
	approval := create("task", group, "Approval")
	for _, id := range []string{next, manual} {
		apply(area.Change{Action: "link", Bead: id, Target: direct, Kind: "blocks"})
	}
	apply(area.Change{Action: "ask", Bead: approval, Session: "reviewer", Text: "Deploy?", Options: []string{"Proceed", "Wait"}})

	catalog, err := area.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := area.RunnerStore{Catalog: catalog, Project: read().Find(root).Area}
	l := newRunnerLab(t, dir, s.Project)
	l.policy.AreaCatalog = true
	l.allow(l.policy)
	snap, err := s.Read(ctx)
	l.must(err)
	pairs := pairing.Store{Dir: l.path("pairs")}
	state, err := pairs.Load()
	l.must(err)
	_, err = pairs.Update(routing.World{
		Graphs: map[string]strand.Graph{s.Project: snap.Graph},
		Spaces: map[routing.Space]bool{desk: true},
	}, pairing.Change{Revision: state.Revision, Space: desk, Op: "select",
		Graph: strand.BeadRef{Project: s.Project, Bead: project}})
	l.must(err)
	var launches recordLauncher
	sweep := func(id string, wait ...string) runner.Run {
		t.Helper()
		result := l.sweepWith(&launches, id, wait...)
		if id == "" {
			return runner.Run{}
		}
		run := result.Launched[0]
		b := read().Find(id)
		panel, err := apiclient.ReadStrand(ctx, cfg, "Area · Lab", id)
		l.must(err)
		if b.Status != "in_progress" || !strings.HasPrefix(b.Session, "strand-run:") || panel.Bead.Session != b.Session || panel.Bead.Column != "in_progress" {
			t.Fatalf("bad claim: %+v", panel.Bead)
		}
		t.Log(b.Title, b.Session, b.Column)
		return run
	}
	as := func(run runner.Run) {
		t.Helper()
		t.Setenv("STRAND_PROJECT", run.Bead.Project)
		t.Setenv("STRAND_BEAD", run.Bead.Bead)
		t.Setenv("STRAND_RUN", run.Key)
	}
	owner := runner.Run{}
	l.enqueue(project, "project", "codex")
	lead := sweep(project)
	as(lead)
	l.refuse("direct children", nil, "enqueue", next, "--id", "skip", "--provider", "codex", "--folder", l.path("work"), "--prompt", "skip")
	l.enqueue(group, "coordinator", "claude")
	as(owner)
	coordinator := sweep(group)
	as(coordinator)
	l.enqueue(next, "next", "codex")
	l.enqueue(approval, "approval", "claude")
	as(lead)
	l.enqueue(direct, "direct", "codex")
	as(owner)
	gate := approval + ": Deploy?"
	prereq := next + ": " + direct
	first := sweep(direct, gate, prereq)
	_, err = l.call(nil, "report", "--bead", direct, "--run", first.Key, "--session", "lab-direct", "--outcome", "success")
	l.must(err)
	if item := l.item(direct); len(item.Runs) != 1 || item.Runs[0].Session != "lab-direct" || item.Runs[0].Outcome != "success" || item.Status != "in_progress" {
		t.Fatal(item)
	}
	status := func(id, to, col string) {
		t.Helper()
		apply(area.Change{Action: "status", Bead: id, Status: to})
		if got := read().Find(id).Column; got != col {
			t.Fatalf("want %s got %s", col, got)
		}
	}
	status(direct, "done", "review")
	sweep("", gate, prereq)
	status(direct, "close", "done")
	follow := sweep(next, gate)
	if first.Order.Parent != lead.Ref() || coordinator.Order.Parent != lead.Ref() || follow.Order.Parent != coordinator.Ref() {
		t.Fatal("wrong delegation chain")
	}
	as(coordinator)
	l.enqueue(next, "next", "codex")
	as(owner)
	sweep("", gate)
	status(next, "done", "review")
	status(next, "close", "done")
	checkWaiting := func() {
		t.Helper()
		panel, err := apiclient.ReadStrand(ctx, cfg, "Area · Lab", manual)
		l.must(err)
		if !panel.Bead.Restart || !panel.Bead.Claimable || panel.Bead.Session != "" {
			t.Fatal(panel.Bead)
		}
	}
	checkWaiting()
	apply(area.Change{Action: "restart", Bead: manual, Session: "herdr:lab"})
	// The still-queued request must not defeat a manual release.
	l.enqueue(manual, "old", "codex")
	before := read()
	apply(area.Change{Action: "release", Bead: manual})
	checkWaiting()
	sweep("", gate, manual+": released")
	ref := strand.BeadRef{Project: s.Project, Bead: manual}
	if err := s.Claim(ctx, read().Revision, ref, "runner", nil); !errors.Is(err, store.ErrNotReady) {
		t.Fatalf("automatic claim after release: %v", err)
	}
	apply(area.Change{Action: "restart", Bead: manual, Session: "other"})
	start := func() error { t.Fatal("launched stale claim"); return nil }
	if err := s.LaunchArea(ctx, before.Revision, ref, "herdr:lab", start); !errors.Is(err, store.ErrStale) {
		t.Fatal(err)
	}
	if err := s.LaunchArea(ctx, read().Revision, ref, "herdr:lab", start); !errors.Is(err, store.ErrNotReady) {
		t.Fatal(err)
	}
	sweep("", gate, manual+": in_progress")
	if len(launches) != 4 || read().Find(manual).Session != "other" || !strings.Contains(l.item(approval).Waiting, "Deploy?") {
		t.Fatal("unexpected handoff")
	}

	// An order left by a coordinator that subsequently released its
	// claim must not start when a pending decision clears.
	apply(area.Change{Action: "release", Bead: group})
	apply(area.Change{Action: "withdraw", Bead: approval, Request: read().Find(approval).LatestRequest().ID, Session: "reviewer"})
	as(coordinator)
	l.refuse("coordinator", nil, "enqueue", approval, "--id", "override", "--provider", "codex", "--folder", l.path("work"), "--prompt", "retry")
	as(owner)
	sweep("", approval+": coordinator", manual+": in_progress")
	if len(launches) != 4 {
		t.Fatal("launched after release")
	}
}
