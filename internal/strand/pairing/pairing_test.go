package pairing

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/routing"
)

var (
	alpha  = strand.BeadRef{Project: "alpha", Bead: "wg-1"}
	task   = strand.BeadRef{Project: "alpha", Bead: "wg-2"}
	parser = strand.BeadRef{Project: "alpha", Bead: "wg-3"}
	beta   = strand.BeadRef{Project: "beta", Bead: "wg-1"}
	other  = strand.BeadRef{Project: "beta", Bead: "wg-2"}
	desk   = routing.Space{Machine: "desk", ID: "studio"}
	build  = routing.Space{Machine: "desk", ID: "build"}
	clone  = routing.Space{Machine: "lab", ID: "studio"}
	human  = review.Actor{ID: "owner", VerifiedHuman: true}
)

func world() routing.World {
	return routing.World{
		Graphs: map[string]strand.Graph{
			"alpha": {ProjectID: "alpha", Nodes: []*strand.Node{
				{ID: "wg-1", Title: "Compiler", Type: "epic", Workgraph: &strand.Workgraph{ID: "alias"}},
				{ID: "wg-3", Title: "Parser", Type: "epic", Parent: "wg-1"},
				{ID: "wg-2", Title: "Precedence", Parent: "wg-3"},
			}},
			"beta": {ProjectID: "beta", Nodes: []*strand.Node{
				{ID: "wg-1", Title: "Compiler", Type: "epic"},
				{ID: "wg-2", Title: "Precedence", Parent: "wg-1"},
			}},
		},
		Spaces: map[routing.Space]bool{desk: true, build: true, clone: false},
	}
}

func store(t *testing.T) Store {
	return Store{Dir: filepath.Join(t.TempDir(), "owner")}
}

func load(t *testing.T, st Store) State {
	t.Helper()
	got, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func update(t *testing.T, st Store, w routing.World, c Change) State {
	t.Helper()
	c.Revision = load(t, st).Revision
	s, err := st.Update(w, c)
	if err != nil {
		t.Fatal(c.Op, err)
	}
	if got := load(t, st); !reflect.DeepEqual(s, got) {
		t.Fatal("different state on disk")
	}
	return s
}

func pick(t *testing.T, s State, w routing.World, space routing.Space) View {
	t.Helper()
	v, err := s.Pick(w, space)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSwitchAndRestore(t *testing.T) {
	st, w := store(t), world()
	update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha, Bead: &task})
	update(t, st, w, Change{Op: "pin", Space: desk, Graph: alpha})
	s := update(t, st, w, Change{Op: "select", Space: desk, Graph: beta, Bead: &other, Save: &Draft{alpha, task, "test a nested expression"}})
	if v := pick(t, s, w, desk); v.Current.Draft != "" || v.Current.Bead != other || v.Graphs[1].Recent != 1 || !v.Graphs[0].Pinned {
		t.Fatalf("crossed projects: %+v", v)
	}
	s = update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha, Save: &Draft{beta, other, "independent"}})
	view := pick(t, s, w, desk)
	view.Revision = "sample"
	raw, err := os.ReadFile("testdata/picker.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture View
	if err = json.Unmarshal(raw, &fixture); err != nil || !reflect.DeepEqual(fixture, view) {
		t.Fatalf("web contract: %+v %+v %v", view, view.Current, err)
	}

	w.Spaces[clone] = true
	s = update(t, st, w, Change{Op: "select", Space: clone, Graph: alpha, Bead: &task})
	if v := pick(t, s, w, clone); v.Current.Draft != "" || v.Graphs[0].Pinned || v.Graphs[1].Paired {
		t.Fatal("clone leaked state")
	}
	update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha, Bead: &alpha})
	s = update(t, st, w, Change{Op: "select", Space: desk, Graph: beta, Save: &Draft{alpha, alpha, "root"}})
	if p := pick(t, s, w, desk).Current; p.Bead != other || p.Draft != "independent" {
		t.Fatal(p)
	}
	s = update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha, Bead: &task})
	if p := pick(t, s, w, desk).Current; p.Draft != "test a nested expression" {
		t.Fatal(p)
	}
}

func TestPreviewUnpairAndHistory(t *testing.T) {
	st, w := store(t), world()
	for _, c := range []Change{
		{Op: "select", Space: build, Graph: alpha},
		{Op: "prefer", Space: build, Graph: alpha},
		{Op: "select", Space: desk, Graph: alpha, Bead: &task},
		{Op: "pin", Space: desk, Graph: alpha},
		{Op: "select", Space: desk, Graph: beta},
		{Op: "select", Space: desk, Graph: alpha},
	} {
		update(t, st, w, c)
	}
	s := load(t, st)
	intent := Intent{Selection: Selection{s.Revision, desk, alpha, task}}
	card, err := s.Preview(w, intent, false, review.Actor{})
	if err != nil || card.Placement != "preferred" || card.Route.Space != build || card.Route.Bead != task || card.Route.Strand != alpha {
		t.Fatal(card, err)
	}
	local, err := s.Preview(w, intent, true, human)
	if err != nil || local.Placement != "here" || local.Route.Space != desk {
		t.Fatal(local, err)
	}
	once := intent
	once.Override = &desk
	for _, a := range []review.Actor{{ID: "agent"}, {VerifiedHuman: true}} {
		if _, err := s.Preview(w, once, false, a); !errors.Is(err, review.ErrHumanRequired) {
			t.Fatal(err)
		}
	}
	p, err := s.Preview(w, once, false, human)
	if err != nil || p.Route.Space != desk || p.Placement != "once" {
		t.Fatal(p, err)
	}
	again, err := s.Preview(w, intent, false, human)
	if err != nil || !reflect.DeepEqual(card, again) || !reflect.DeepEqual(s, load(t, st)) {
		t.Fatal("override leaked")
	}
	w.Spaces[build] = false
	offline, err := s.Preview(w, intent, false, human)
	if !errors.Is(err, routing.ErrOffline) || offline.Route.Space != build || offline.Problem != "offline" {
		t.Fatal(offline, err)
	}
	w.Spaces[build] = true
	r := s.Router(nil)
	original, err := r.Plan(w, routing.Request{In: desk, Session: "provider-1"})
	if err != nil || original.Bead != alpha || original.Rule != routing.ByDefault {
		t.Fatal(original, err)
	}
	if err := r.Record("run1", original); err != nil {
		t.Fatal(err)
	}
	s = update(t, st, routing.World{}, Change{Op: "unpair", Space: desk, Graph: alpha, Save: &Draft{alpha, task, "keep me"}})
	v := pick(t, s, w, desk)
	if v.Current != nil || v.Graphs[0].Paired || v.Graphs[0].Pinned || v.Graphs[0].Recent != 0 || !v.Graphs[1].Paired || !pick(t, s, w, build).Graphs[0].Launch {
		t.Fatal(v)
	}
	if _, err := s.Preview(w, intent, false, human); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	r = s.Router(r.Runs)
	replay, err := r.Plan(w, routing.Request{Run: "run1", Session: "provider-1"})
	if err != nil || replay != original || !reflect.DeepEqual(w, world()) {
		t.Fatal("history or graph changed")
	}
	if _, err := r.Plan(w, routing.Request{Session: "provider-1", Bead: task, Override: routing.Override{Space: build, By: human}}); !errors.Is(err, history.ErrConflict) {
		t.Fatal(err)
	}
	s = update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha})
	if p := pick(t, s, w, desk).Current; p.Draft != "keep me" || p.Bead != task {
		t.Fatal(p)
	}
	s = update(t, st, w, Change{Op: "unprefer", Space: build, Graph: alpha})
	intent.Revision = s.Revision
	ambiguous, err := s.Preview(w, intent, false, human)
	var choice *routing.Choice
	if !errors.As(err, &choice) || ambiguous.Problem != "choose" || !slices.Equal(ambiguous.Choices, []routing.Space{build, desk}) {
		t.Fatal(ambiguous, err)
	}
}

func TestBadIdentityAndStaleBead(t *testing.T) {
	st, w := store(t), world()
	s := update(t, st, w, Change{Op: "select", Space: desk, Graph: parser, Bead: &task})
	s = update(t, st, w, Change{Op: "save", Space: desk, Graph: parser, Save: &Draft{parser, task, "mine"}})
	for _, c := range []Change{
		{Op: "select", Space: desk, Graph: strand.BeadRef{Project: "alpha", Bead: "alias"}},
		{Op: "select", Space: desk, Graph: task},
		{Op: "select", Space: desk, Graph: parser, Bead: &alpha},
		{Op: "select", Space: desk, Graph: alpha, Bead: &other},
		{Op: "select", Space: clone, Graph: beta},
		{Op: "select", Space: routing.Space{ID: "studio"}, Graph: alpha},
		{Op: "save", Space: desk, Graph: parser, Save: &Draft{parser, other, "clobber"}},
		{Op: "unpair", Space: desk, Graph: beta, Save: &Draft{parser, task, "clobber"}},
	} {
		c.Revision = s.Revision
		if _, err := st.Update(w, c); err == nil {
			t.Fatalf("accepted %+v", c)
		}
	}
	w.Graphs["alpha"] = w.Graphs["beta"]
	if _, err := s.Pick(w, desk); !errors.Is(err, history.ErrProject) {
		t.Fatal(err)
	}
	w = world()
	w.Graphs["alpha"].Nodes[2].Parent = alpha.Bead
	if v := pick(t, s, w, desk); !v.Graphs[2].Stale || v.Current.Draft != "" || len(v.Current.Beads) > 0 {
		t.Fatal(v)
	}
	if _, err := st.Update(w, Change{Revision: s.Revision, Space: desk, Graph: parser, Op: "select"}); !errors.Is(err, history.ErrUnknown) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s, load(t, st)) {
		t.Fatal("failed change persisted")
	}
	s = update(t, st, w, Change{Op: "select", Space: desk, Graph: parser, Bead: &parser})
	if v := pick(t, s, w, desk); v.Current.Bead != parser || v.Current.Draft != "" {
		t.Fatal(v)
	}
}

func TestFocusExistingPaneOnly(t *testing.T) {
	st, w := store(t), world()
	s := update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha, Bead: &task})
	sel := Selection{s.Revision, desk, alpha, task}
	pane := Pane{Space: build, ID: "pane-1", ProviderSession: "codex:same", Terminal: Terminal{"terminal", 123}}
	linked := LinkedPane{Bead: task, Machine: desk.Machine, ProviderSession: pane.ProviderSession}
	remote := pane
	remote.Space = clone
	for _, link := range []LinkedPane{linked, {Bead: task, Machine: "desk", Terminal: pane.Terminal}} {
		got, err := s.ResolveJump(w, sel, link, []Pane{remote, pane})
		if err != nil || got != pane {
			t.Fatal(got, err)
		}
	}
	reused := pane
	reused.Terminal.CreatedMS++
	conflict := pane
	conflict.ProviderSession = "claude:same"
	strong := linked
	strong.Terminal = pane.Terminal
	for _, tc := range []struct {
		link LinkedPane
		live []Pane
	}{
		{linked, nil}, {linked, []Pane{remote}}, {linked, []Pane{pane, reused}},
		{strong, []Pane{reused}}, {strong, []Pane{conflict}},
		{LinkedPane{Bead: task, Machine: "desk"}, []Pane{pane}},
		{LinkedPane{Bead: task, Machine: "desk", ProviderSession: "same"}, []Pane{pane}},
		{LinkedPane{Bead: task, Machine: "desk", Terminal: Terminal{ID: "terminal"}}, []Pane{pane}},
		{LinkedPane{Bead: other, Machine: "desk", Terminal: pane.Terminal}, []Pane{pane}},
	} {
		if _, err := s.ResolveJump(w, sel, tc.link, tc.live); !errors.Is(err, ErrCheckSession) {
			t.Fatal(tc, err)
		}
	}
	w.Spaces[build] = false
	if _, err := s.ResolveJump(w, sel, linked, []Pane{pane}); !errors.Is(err, ErrCheckSession) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s, load(t, st)) {
		t.Fatal("jump changed state")
	}
}

func TestRecheckJumpRejectsReplacementAndUnpair(t *testing.T) {
	st, w := store(t), world()
	s := update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha, Bead: &task})
	sel := Selection{s.Revision, desk, alpha, task}
	linked := LinkedPane{Bead: task, Machine: desk.Machine, ProviderSession: "codex:one"}
	p := Pane{Space: build, ID: "p", ProviderSession: linked.ProviderSession, Terminal: Terminal{"terminal", 100}}
	if err := st.RecheckJump(w, sel, linked, []Pane{p}, p); err != nil {
		t.Fatal(err)
	}
	next := p
	next.Terminal.CreatedMS++
	if err := st.RecheckJump(w, sel, linked, []Pane{next}, p); !errors.Is(err, ErrCheckSession) {
		t.Fatal(err)
	}
	update(t, st, w, Change{Op: "unpair", Space: desk, Graph: alpha})
	if err := st.RecheckJump(w, sel, linked, []Pane{p}, p); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
}

func TestSameProjectAndDetachedPlace(t *testing.T) {
	st, w := store(t), world()
	g := w.Graphs["alpha"]
	g.Nodes = append(g.Nodes, &strand.Node{ID: "wg-4", Title: "Compiler", Type: "epic"}, &strand.Node{ID: "wg-5", Title: "Precedence", Parent: "wg-4"})
	w.Graphs["alpha"] = g
	another := strand.BeadRef{Project: "alpha", Bead: "wg-4"}
	child := strand.BeadRef{Project: "alpha", Bead: "wg-5"}
	update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha, Bead: &task})
	update(t, st, w, Change{Op: "pin", Space: desk, Graph: alpha})
	update(t, st, w, Change{Op: "select", Space: desk, Graph: another, Bead: &child, Save: &Draft{alpha, task, "root A"}})
	before := update(t, st, w, Change{Op: "pin", Space: desk, Graph: another})
	s := update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha, Save: &Draft{another, child, "root B"}})
	v := pick(t, s, w, desk)
	if v.Current.Bead != task || v.Current.Draft != "root A" || len(v.Current.Beads) != 3 ||
		v.Graphs[0].Pinned || !v.Graphs[1].Pinned || !slices.Equal(s.Links, before.Links) {
		t.Fatal(v)
	}
	s = update(t, st, w, Change{Op: "unpair", Space: desk, Graph: another})
	if pick(t, s, w, desk).Current.Draft != "root A" {
		t.Fatal("inactive unpair cleared current")
	}
	g.Nodes[4].Parent = alpha.Bead
	v = pick(t, s, w, desk)
	if !v.Graphs[1].Stale || v.Graphs[1].Recent != 0 || v.Graphs[1].Pinned {
		t.Fatal(v.Graphs)
	}
	s = update(t, st, w, Change{Op: "select", Space: desk, Graph: another, Bead: &another})
	if p := pick(t, s, w, desk).Current; p.Draft != "" || p.Bead != another {
		t.Fatal(p)
	}
	g.Nodes[4].Parent = another.Bead
	s = update(t, st, w, Change{Op: "select", Space: desk, Graph: another, Bead: &child})
	if p := pick(t, s, w, desk).Current; p.Draft != "root B" {
		t.Fatal(p)
	}
	s = update(t, st, w, Change{Op: "save", Space: desk, Graph: another, Save: &Draft{another, child, ""}})
	if p := pick(t, s, w, desk).Current; p.Draft != "" {
		t.Fatal(p)
	}
}
