package history

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/base698/amythest/internal/strand"
)

// The two Beads projects use the same issue IDs on purpose.
var (
	lead   = strand.BeadRef{Project: "beads-design", Bead: "wg-1"}
	worker = strand.BeadRef{Project: "beads-publishing", Bead: "wg-1"}
	next   = strand.BeadRef{Project: "beads-publishing", Bead: "wg-2"}
)

func graph(project string) strand.Graph {
	return strand.Graph{ProjectID: project, Nodes: []*strand.Node{
		{ID: "wg-1", Type: "task", Status: "in_progress"},
		{ID: "wg-2", Type: "task", Status: "closed"},
	}}
}

type step func(*History) error

func session(s Session) step   { return func(h *History) error { return h.AddSession(s) } }
func run(r Run) step           { return func(h *History) error { return h.AddRun(r) } }
func assign(a Assignment) step { return func(h *History) error { return h.Assign(a) } }
func exact(e Evidence) step    { return func(h *History) error { return h.AddEvidence(e, true) } }
func suggest(e Evidence) step  { return func(h *History) error { return h.AddEvidence(e, false) } }
func bind(b Binding) step      { return bindIn(b.Bead.Project, b) }
func bindIn(p string, b Binding) step {
	return func(h *History) error { return h.Bind(graph(p), b) }
}
func file(f Filing) step {
	return func(h *History) error { return h.File(graph(f.Bead.Project), f) }
}

var (
	codex    = Session{ID: "s-codex", Collector: "laptop", Agent: "codex", ProviderRef: "lead", Project: "Design"}
	claude   = Session{ID: "s-claude", Collector: "server", Agent: "claude", ProviderRef: "helper", Project: "Publishing"}
	control  = Binding{ID: "b-codex", Session: codex.ID, Version: 1, Bead: lead, By: "owner"}
	delegate = Binding{ID: "b-claude", Session: claude.ID, Version: 1, Bead: worker, By: codex.StrandID()}
	shared   = "commit:git.example.com/lab/arm:abc123"
	demo     = Evidence{Kind: Milestone, ID: "m-demo"}
)

// delegation is a Codex controller in Design handing work to Claude in Publishing.
func delegation() []step {
	steps := []step{session(codex), session(claude), bind(control), bind(delegate)}
	for _, b := range []Binding{control, delegate} {
		id := "r-" + b.Session
		steps = append(steps, run(Run{ID: id, Session: b.Session, Binding: b.ID}))
		for i := range 20 {
			steps = append(steps, exact(Evidence{Message, fmt.Sprintf("%s:%d", id, i), id}))
		}
		steps = append(steps,
			exact(Evidence{Attachment, "input:" + id, id}),
			exact(Evidence{Commit, shared, id}),
			suggest(Evidence{Commit, shared + "-scan", id}),
			run(Run{ID: id, Session: b.Session, Binding: b.ID, Outcome: "success"}),
			exact(Evidence{Review, "22", id}))
	}
	return append(steps, exact(demo),
		file(Filing{Evidence: demo, Version: 1, Bead: lead, By: "owner"}),
		assign(Assignment{Session: claude.ID, Version: 1, Project: "Design"}))
}

func apply(t *testing.T, h *History, steps ...step) *History {
	t.Helper()
	for i, s := range steps {
		if err := s(h); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	return h
}

func TestDelegationAcrossProjects(t *testing.T) {
	h := apply(t, New(), delegation()...)
	for _, want := range []struct {
		ref     strand.BeadRef
		session Session
		binding Binding
	}{{lead, codex, control}, {worker, claude, delegate}} {
		a := h.On(want.ref)
		id := "r-" + want.session.ID
		if !slices.Equal(a.Sessions, []Session{want.session}) || !slices.Equal(a.Bindings, []Binding{want.binding}) ||
			!slices.Equal(a.Runs, []Run{{id, want.session.ID, want.binding.ID, "success"}}) {
			t.Fatalf("wrong owner for %v: %+v", want.ref, a)
		}
		if len(a.Evidence) != 23 || !slices.Equal(a.Suggested, []Evidence{{Commit, shared + "-scan", id}}) {
			t.Fatalf("wrong evidence for %v: %+v", want.ref, a)
		}
		for _, e := range a.Evidence {
			if e.Run != id {
				t.Fatalf("%v has evidence from another run: %+v", want.ref, e)
			}
		}
	}
	// Only the owner's filing connects the milestone, and only to one bead.
	if f := h.On(lead).Filed; len(f) != 1 || f[0].Evidence != demo || len(h.On(worker).Filed) != 0 {
		t.Fatal("milestone filing lost or copied", f)
	}
	if h.On(worker).Bindings[0].By != "codex:lead" || h.Project(codex.ID) != "Design" {
		t.Fatal("lost who delegated")
	}
}

func TestReplayAppearsOnce(t *testing.T) {
	steps := delegation()
	want := apply(t, New(), steps...)
	// An import can stop anywhere and start over, and deliver each record twice.
	for stop := range steps {
		h := apply(t, New(), steps[:stop]...)
		for _, s := range steps {
			apply(t, h, s, s)
		}
		if !reflect.DeepEqual(h, want) {
			t.Fatalf("retry after %d steps changed history", stop)
		}
	}
	if n := len(want.On(worker).Runs); n != 1 {
		t.Fatalf("replayed run appears %d times", n)
	}
}

func TestRejectedRecordsChangeNothing(t *testing.T) {
	workerRun := Run{ID: "r-" + claude.ID, Session: claude.ID, Binding: delegate.ID}
	filing := Filing{Evidence: demo, Version: 1, Bead: lead, By: "owner"}
	for name, tc := range map[string]struct {
		want error
		step step
	}{
		// wg-1 exists in both projects, so only the project ID tells them apart.
		"binding in another project":   {ErrProject, bindIn("beads-design", Binding{"b-x", claude.ID, 2, worker, "codex:lead"})},
		"filing in another project":    {ErrProject, func(h *History) error { return h.File(graph("beads-publishing"), Filing{demo, 2, lead, "owner"}) }},
		"binding without a project":    {ErrProject, bindIn("beads-publishing", Binding{"b-x", claude.ID, 2, strand.BeadRef{Bead: "wg-1"}, "owner"})},
		"unverified project":           {ErrUnknown, bindIn("", Binding{"b-x", claude.ID, 2, strand.BeadRef{Bead: "wg-1"}, "owner"})},
		"missing bead":                 {ErrUnknown, bind(Binding{"b-x", claude.ID, 2, strand.BeadRef{Project: "beads-publishing", Bead: "wg-9"}, "owner"})},
		"binding moved to a project":   {ErrConflict, bind(Binding{delegate.ID, claude.ID, 1, lead, "codex:lead"})},
		"binding by someone else":      {ErrConflict, bind(Binding{delegate.ID, claude.ID, 1, worker, "owner"})},
		"binding version reused":       {ErrConflict, bind(Binding{"b-x", claude.ID, 1, next, "owner"})},
		"binding without an author":    {ErrInvalid, bind(Binding{"b-x", claude.ID, 2, next, ""})},
		"session from another machine": {ErrConflict, session(Session{claude.ID, "laptop", "claude", "helper", "Publishing"})},
		"run under another session":    {ErrUnknown, run(Run{ID: "r-x", Session: claude.ID, Binding: control.ID})},
		"run ID reused":                {ErrConflict, run(Run{ID: workerRun.ID, Session: codex.ID, Binding: control.ID})},
		"run outcome changed":          {ErrConflict, run(Run{workerRun.ID, claude.ID, delegate.ID, "failure"})},
		"message in a second run":      {ErrConflict, exact(Evidence{Message, "r-s-codex:0", workerRun.ID})},
		"evidence without its run":     {ErrUnknown, exact(Evidence{Commit, shared, "r-x"})},
		"milestone in a run":           {ErrInvalid, exact(Evidence{Milestone, demo.ID, workerRun.ID})},
		"unknown kind":                 {ErrInvalid, exact(Evidence{"status", "closed", workerRun.ID})},
		"filing unknown evidence":      {ErrUnknown, file(Filing{Evidence{Milestone, "m-x", ""}, 1, lead, "owner"})},
		"filing version reused":        {ErrConflict, file(Filing{filing.Evidence, 1, worker, "owner"})},
		"label version reused":         {ErrConflict, assign(Assignment{claude.ID, 1, "Research"})},
	} {
		t.Run(name, func(t *testing.T) {
			h := apply(t, New(), delegation()...)
			if err := tc.step(h); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if !reflect.DeepEqual(h, apply(t, New(), delegation()...)) {
				t.Fatal("rejected record changed history")
			}
		})
	}
}

func TestControllerReplacementKeepsEvidence(t *testing.T) {
	h := apply(t, New(), delegation()...)
	before, delegated := h.On(lead), h.On(worker)

	// Strand's metadata decides who controls the graph now.
	meta, err := strand.PlanController(nil, "arm", &strand.Session{ID: codex.StrandID(), Provider: "Codex"})
	if err != nil {
		t.Fatal(err)
	}
	if meta, err = strand.PlanController(meta, "arm", &strand.Session{ID: "claude:second", Provider: "Claude"}); err != nil {
		t.Fatal(err)
	}
	second := Session{ID: "s-second", Collector: "laptop", Agent: "claude", ProviderRef: "second", Project: "Design"}
	late := Evidence{Message, "late", "r-" + codex.ID}
	apply(t, h, session(second),
		bind(Binding{ID: "b-second", Session: second.ID, Version: 1, Bead: lead, By: "owner"}),
		run(Run{ID: "r-second", Session: second.ID, Binding: "b-second"}),
		exact(late)) // the first controller's collector was offline

	a := h.On(lead)
	for _, e := range append(before.Evidence, late) {
		if !slices.Contains(a.Evidence, e) {
			t.Fatalf("replacement lost %+v", e)
		}
	}
	if len(a.Runs) != 2 || !slices.Contains(a.Runs, before.Runs[0]) || !slices.Contains(a.Bindings, control) || len(a.Filed) != 1 {
		t.Fatalf("replacement rewrote history: %+v", a)
	}
	if !reflect.DeepEqual(h.On(worker), delegated) {
		t.Fatal("replacing the controller changed delegated work")
	}
	// Every controller in the metadata leads to its own sessions here.
	var bead struct{ Workgraph strand.Workgraph }
	if err := json.Unmarshal(meta, &bead); err != nil {
		t.Fatal(err)
	}
	for _, c := range append(bead.Workgraph.PriorControllers, *bead.Workgraph.Controller) {
		if !slices.ContainsFunc(a.Sessions, func(s Session) bool { return s.StrandID() == c.ID }) {
			t.Fatalf("controller %s has no session", c.ID)
		}
	}
}

func TestMovesKeepProvenance(t *testing.T) {
	h := apply(t, New(), delegation()...)
	before := h.On(worker)
	id := "r-" + claude.ID

	// Moving the session to other labels changes neither its bead nor its origin.
	apply(t, h, assign(Assignment{claude.ID, 2, "Research"}), assign(Assignment{claude.ID, 1, "Design"}))
	relabelled := claude
	relabelled.Project = "Elsewhere"
	apply(t, h, session(relabelled))
	if h.Project(claude.ID) != "Research" || !reflect.DeepEqual(h.On(worker), before) || before.Sessions[0].Project != "Publishing" {
		t.Fatal("label changed provenance", h.Project(claude.ID), h.On(worker))
	}
	apply(t, h, assign(Assignment{claude.ID, 3, ""}))
	if h.Project(claude.ID) != "Publishing" {
		t.Fatal("original label lost")
	}

	// A new binding covers future runs. Unassigned runs stay unfiled.
	apply(t, h,
		bind(Binding{"b-next", claude.ID, 2, next, "codex:lead"}),
		run(Run{ID: "r-next", Session: claude.ID, Binding: "b-next"}),
		bindIn("", Binding{"b-none", claude.ID, 3, strand.BeadRef{}, "owner"}),
		run(Run{ID: "r-none", Session: claude.ID, Binding: "b-none"}),
		run(Run{ID: "r-unbound", Session: claude.ID}))
	if err := h.AddRun(Run{ID: id, Session: claude.ID, Binding: "b-next"}); !errors.Is(err, ErrConflict) {
		t.Fatal("finished run moved to the new bead", err)
	}
	if !reflect.DeepEqual(h.On(worker), before) || len(h.On(next).Runs) != 1 || h.On(strand.BeadRef{}).Runs != nil {
		t.Fatal("rebinding rewrote runs")
	}

	// Filing a suggestion elsewhere leaves the run's own record alone.
	scan := before.Suggested[0]
	apply(t, h, file(Filing{scan, 1, worker, "owner"}), file(Filing{scan, 2, next, "owner"}), file(Filing{scan, 1, worker, "owner"}))
	if a := h.On(worker); len(a.Filed) != 0 || !slices.Equal(a.Suggested, before.Suggested) || len(h.On(next).Filed) != 1 {
		t.Fatal("filing lost the source", a)
	}

	// A bead can move, become an epic or disappear without losing its history.
	moved := graph(worker.Project)
	moved.Nodes[0].Parent, moved.Nodes[0].Type = "wg-2", "epic"
	if err := h.Bind(moved, Binding{"b-moved", claude.ID, 4, worker, "owner"}); err != nil {
		t.Fatal(err)
	}
	if err := h.Bind(strand.Graph{ProjectID: worker.Project}, delegate); err != nil {
		t.Fatal("replay needs a bead that was removed", err)
	}
	if len(h.On(worker).Bindings) != 2 || len(h.On(worker).Runs) != 1 {
		t.Fatal("move split the history")
	}
}

func TestActivityNeverChangesStatus(t *testing.T) {
	g := graph("beads-publishing")
	state := func() string {
		b, err := json.Marshal([]any{g, strand.Evaluate(g, nil)})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before := state()
	h := apply(t, New(), session(claude))
	// wg-1 is in progress and wg-2 is closed. Neither may move.
	for i, ref := range []strand.BeadRef{worker, next} {
		b := Binding{ref.Bead, claude.ID, int64(i + 1), ref, "codex:lead"}
		id := "r-" + ref.Bead
		if err := h.Bind(g, b); err != nil {
			t.Fatal(err)
		}
		apply(t, h, run(Run{id, claude.ID, b.ID, "success"}), exact(Evidence{Commit, shared, id}),
			exact(Evidence{Review, "1", id}), exact(demo))
		if err := h.File(g, Filing{demo, int64(i + 1), ref, "owner"}); err != nil {
			t.Fatal(err)
		}
		if a := h.On(ref); len(a.Runs) != 1 || len(a.Evidence) != 2 || len(a.Filed) != 1 {
			t.Fatalf("activity not recorded: %+v", a)
		}
	}
	if after := state(); after != before {
		t.Fatalf("activity changed a bead\nbefore %s\nafter  %s", before, after)
	}
}
