package sessionview

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/routing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

var task = strand.BeadRef{Project: "demo", Bead: "wg-7"}

func graph(t *testing.T, nodes ...*strand.Node) strand.Graph {
	t.Helper()
	g, err := strand.Project(nodes)
	must(t, err)
	g.ProjectID = task.Project
	return g
}

func view(t *testing.T, g strand.Graph, h *history.History, d Details) View {
	t.Helper()
	v, err := Build(g, task, h, d)
	must(t, err)
	return v
}

// The React tests render the very same JSON contract.
func TestPanelFixture(t *testing.T) {
	prior := strand.Session{ID: "codex:atlas", Provider: "Codex", TerminalKey: "private"}
	g := graph(t,
		&strand.Node{ID: "wg-1", Type: "epic", Workgraph: &strand.Workgraph{
			ID: "root", Controller: &strand.Session{ID: "claude:orbit", Provider: "Claude", Title: "Release checks"},
			PriorControllers: []strand.Session{prior, prior},
		}},
		&strand.Node{ID: task.Bead, Parent: "wg-1", Workgraph: &strand.Workgraph{Member: &prior}},
	)
	h := history.New()
	for _, id := range []string{"first", "resumed"} {
		must(t, h.AddSession(history.Session{ID: id, Agent: "codex", ProviderRef: "atlas", Collector: "lab", Project: "Tools"}))
		must(t, h.Bind(g, history.Binding{ID: "b-" + id, Session: id, By: "owner", Version: 1, Bead: task}))
	}
	must(t, h.Assign(history.Assignment{Session: "first", Project: "Publishing", Version: 1}))
	for _, r := range []history.Run{
		{ID: "run-1", Session: "first", Binding: "b-first", Outcome: "abandoned"},
		{ID: "run-2", Session: "resumed", Binding: "b-resumed", Outcome: "success"},
		{ID: "run-3", Session: "resumed", Binding: "b-resumed", Outcome: "interrupted"},
	} {
		must(t, h.AddRun(r))
		must(t, h.AddRun(r))
	}
	commit := history.Evidence{Kind: history.Commit, ID: "commit:example.test/tools:abc", Run: "run-2"}
	milestone := history.Evidence{Kind: history.Milestone, ID: "beta"}
	must(t, h.AddEvidence(commit, true))
	must(t, h.AddEvidence(history.Evidence{Kind: history.Review, ID: "4", Run: "run-2"}, true))
	must(t, h.AddEvidence(history.Evidence{Kind: history.Attachment, ID: "scan", Run: "run-1"}, false))
	must(t, h.AddEvidence(milestone, true))
	for _, e := range []history.Evidence{commit, milestone} {
		must(t, h.File(g, history.Filing{Evidence: e, By: "owner", Version: 1, Bead: task}))
	}
	var router routing.Router
	must(t, router.Record("run-1", routing.Route{
		Session: "first", Rule: routing.BySession, Bead: task,
		Strand: strand.BeadRef{Project: "demo", Bead: "wg-0"},
		Space:  routing.Space{Machine: "lab", ID: "build"},
	}))
	start := time.Date(2026, 4, 3, 12, 0, 0, 0, time.UTC)
	d := Details{Routes: router.Runs, Times: map[string]Timing{
		"run-1": {start, start.Add(91 * time.Second)},
		"run-2": {start.Add(time.Hour), start.Add(time.Hour + 3*time.Second)},
		"run-3": {Started: start.Add(2 * time.Hour)},
	}, Media: map[history.Evidence]string{commit: strings.Repeat("a", 64)}}

	got, err := json.Marshal(view(t, g, h, d))
	must(t, err)
	want, err := os.ReadFile("testdata/history.json")
	must(t, err)
	var actual, expected any
	must(t, json.Unmarshal(got, &actual))
	must(t, json.Unmarshal(want, &expected))
	if !reflect.DeepEqual(actual, expected) {
		t.Errorf("panel fixture differs from %s", got)
	}
}

func TestOriginalAttributionAfterMoveAndReassignment(t *testing.T) {
	other := strand.BeadRef{Project: task.Project, Bead: "wg-9"}
	g := graph(t, &strand.Node{ID: task.Bead}, &strand.Node{ID: other.Bead})
	h := history.New()
	must(t, h.AddSession(history.Session{ID: "s", Agent: "codex", Collector: "lab"}))
	original := history.Binding{ID: "original", Session: "s", Bead: task, By: "claude:lead", Version: 1}
	must(t, h.Bind(g, original))
	r := history.Run{ID: "old", Session: "s", Binding: original.ID}
	must(t, h.AddRun(r))
	must(t, h.Bind(g, history.Binding{ID: "new", Session: "s", Bead: other, By: "owner", Version: 2}))
	must(t, h.AddRun(history.Run{ID: "other", Session: "s", Binding: "new"}))
	must(t, h.AddRun(history.Run{ID: "unassigned", Session: "s"}))
	r.Outcome = "cancelled"
	must(t, h.AddRun(r))
	must(t, h.AddEvidence(history.Evidence{Kind: history.Message, ID: "late", Run: r.ID}, true))
	must(t, h.AddEvidence(history.Evidence{Kind: history.Message, ID: "private", Run: "other"}, true))

	space := routing.Space{Machine: "A", ID: "build"}
	world := routing.World{Graphs: map[string]strand.Graph{task.Project: g}, Spaces: map[routing.Space]bool{space: true}}
	var router routing.Router
	route, err := router.Plan(world, routing.Request{Session: "s", Binding: original, In: space})
	must(t, err)
	must(t, router.Record("old", route))
	moved := graph(t, &strand.Node{ID: task.Bead, Parent: other.Bead, Type: "epic"}, &strand.Node{ID: other.Bead, Type: "epic"})
	v := view(t, moved, h, Details{Routes: router.Runs})
	work := v.Sessions[0].Work[0]
	if len(work.Bindings) != 1 || work.Bindings[0] != original || len(work.Runs) != 1 {
		t.Fatal(work)
	}
	run := work.Runs[0]
	if run.Run != r || run.Route == nil || *run.Route != route || len(run.Evidence) != 1 || run.Evidence[0].ID != "late" {
		t.Fatal(run)
	}
	// A conflicting enrichment cannot replace or suppress the run.
	for _, bad := range []routing.Route{
		{Session: "someone-else", Bead: task, Strand: task},
		{Session: "s", Bead: other, Strand: task},
		{Session: "s", Bead: task, Strand: strand.BeadRef{Project: "external", Bead: task.Bead}},
	} {
		d := Details{Routes: map[string]routing.Route{"old": bad}}
		got := view(t, moved, h, d).Sessions[0].Work[0].Runs[0]
		if got.Route != nil || !got.RouteConflict || got.Run != r {
			t.Fatal(got)
		}
	}
}

func TestControllerScopeAndMemberRoster(t *testing.T) {
	s := &strand.Session{ID: "codex:lead", Provider: "Codex"}
	m := &strand.Session{ID: "queue:member", Queued: true}
	g := graph(t,
		&strand.Node{ID: task.Bead, Type: "epic", Workgraph: &strand.Workgraph{
			ID: "alpha", Controller: s, PriorControllers: []strand.Session{*s}, Member: s,
		}},
		&strand.Node{ID: "group", Type: "epic", Parent: task.Bead},
		&strand.Node{ID: "child", Parent: "group", Workgraph: &strand.Workgraph{Member: m}},
		&strand.Node{ID: "sibling", Parent: task.Bead, Workgraph: &strand.Workgraph{Member: m}},
		&strand.Node{ID: "inner", Type: "epic", Parent: task.Bead, Workgraph: &strand.Workgraph{ID: "beta"}},
		&strand.Node{ID: "nested", Parent: "inner", Workgraph: &strand.Workgraph{Member: m}},
	)
	h := history.New()
	root := view(t, g, h, Details{})
	lead := root.Sessions[0]
	if len(root.Sessions) != 2 || !lead.CurrentController || !lead.FormerController || len(lead.Members) != 1 ||
		len(root.Sessions[1].Members) != 2 || !root.Sessions[1].Members[0].Queued {
		t.Fatal(root)
	}
	child, err := Build(g, strand.BeadRef{Project: task.Project, Bead: "child"}, h, Details{})
	must(t, err)
	if child.ControllerScope != task.Bead || len(child.Sessions) != 2 || len(child.Sessions[1].Members) != 1 ||
		child.Sessions[1].Members[0].Bead != "child" || len(child.Sessions[0].Members) != 0 {
		t.Fatal(child)
	}
	inner, err := Build(g, strand.BeadRef{Project: task.Project, Bead: "nested"}, h, Details{})
	must(t, err)
	if inner.ControllerScope != "inner" || len(inner.Sessions) != 1 || inner.Sessions[0].CurrentController {
		t.Fatal(inner)
	}
}

func TestExactProjectAndNoProviderReference(t *testing.T) {
	g := graph(t, &strand.Node{ID: task.Bead})
	h := history.New()
	foreign := g
	foreign.ProjectID = "foreign"
	ref, err := foreign.Ref(task.Bead)
	must(t, err)
	must(t, h.AddSession(history.Session{ID: "outside", Collector: "lab", Agent: "codex"}))
	must(t, h.Bind(foreign, history.Binding{ID: "outside", Session: "outside", Bead: ref, Version: 1, By: "owner"}))
	must(t, h.AddRun(history.Run{ID: "private", Session: "outside", Binding: "outside"}))
	if got := view(t, g, h, Details{}); got.Sessions == nil || len(got.Sessions) != 0 {
		t.Fatal(got)
	}
	for ref, want := range map[strand.BeadRef]error{
		{Bead: task.Bead}:                        history.ErrInvalid,
		{Project: "foreign", Bead: task.Bead}:    history.ErrProject,
		{Project: task.Project, Bead: "missing"}: history.ErrUnknown,
	} {
		if _, err := Build(g, ref, h, Details{}); !errors.Is(err, want) {
			t.Fatalf("%v: got %v, want %v", ref, err, want)
		}
	}
	for _, id := range []string{"s1", "s2"} {
		must(t, h.AddSession(history.Session{ID: id, Collector: "lab", Agent: "codex"}))
		must(t, h.Bind(g, history.Binding{ID: id, Session: id, Version: 1, By: "owner", Bead: task}))
	}
	got := view(t, g, h, Details{}).Sessions
	if len(got) != 2 || got[0].Work[0].ID != "s1" || got[1].Work[0].ID != "s2" ||
		got[0].Work[0].Runs == nil || len(got[0].Work[0].Bindings) != 1 {
		t.Fatal(got)
	}
}

func TestEvidenceIdentityAndIncompleteTiming(t *testing.T) {
	g := graph(t, &strand.Node{ID: task.Bead})
	h := history.New()
	must(t, h.AddSession(history.Session{ID: "s", Collector: "lab", Agent: "codex"}))
	must(t, h.Bind(g, history.Binding{ID: "b", Session: "s", Version: 1, By: "owner", Bead: task}))
	media := map[history.Evidence]string{}
	for _, id := range []string{"a", "b", "outside"} {
		r := history.Run{ID: id, Session: "s", Binding: "b"}
		if id == "outside" {
			r.Binding = ""
		}
		must(t, h.AddRun(r))
		e := history.Evidence{Kind: history.Commit, ID: "same", Run: id}
		must(t, h.AddEvidence(e, id == "a"))
		must(t, h.AddEvidence(e, false))
		must(t, h.File(g, history.Filing{Evidence: e, By: "new", Version: 2, Bead: task}))
		must(t, h.File(g, history.Filing{Evidence: e, By: "old", Version: 1, Bead: task}))
		media[e] = "../untrusted"
	}
	start := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	v := view(t, g, h, Details{Media: media, Times: map[string]Timing{
		"a": {start, start}, "b": {start, start.Add(-time.Minute)},
	}})
	runs := v.Sessions[0].Work[0].Runs
	if len(runs) != 2 || runs[0].ID != "a" || runs[0].DurationMS == nil ||
		*runs[0].DurationMS != 0 || runs[1].DurationMS != nil {
		t.Fatal(runs)
	}
	if len(v.Filed) != 1 || v.Filed[0].Run != "outside" || v.Filed[0].Source != "filed" {
		t.Fatal(v.Filed)
	}
	for i, source := range []string{"exact", "suggested"} {
		items := runs[i].Evidence
		if len(items) != 1 || items[0].Source != source || items[0].FiledBy != "new" ||
			items[0].MediaHash != "" || items[0].Run != runs[i].ID {
			t.Fatal(items)
		}
	}
}
