package routing

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/review"
)

// Both Beads projects use the same issue IDs and titles on purpose.
var (
	amythest = strand.BeadRef{Project: "beads-a", Bead: "wg-1"} // Strand
	cards    = strand.BeadRef{Project: "beads-a", Bead: "wg-2"} // workgraph in amythest
	task     = strand.BeadRef{Project: "beads-a", Bead: "wg-3"} // task in cards
	arm      = strand.BeadRef{Project: "beads-b", Bead: "wg-1"} // another Strand
	armTask  = strand.BeadRef{Project: "beads-b", Bead: "wg-2"}

	design     = Space{"laptop", "sp-design"}
	publishing = Space{"laptop", "sp-publishing"}
	research   = Space{"laptop", "sp-research"}
	clone      = Space{"server", "sp-publishing"} // same ID on another machine

	owner = review.Actor{ID: "owner", VerifiedHuman: true}
	none  = strand.BeadRef{}
)

func project(t *testing.T, id string, nodes ...*strand.Node) strand.Graph {
	t.Helper()
	g, err := strand.Project(nodes)
	if err != nil {
		t.Fatal(err)
	}
	g.ProjectID = id
	return g
}

func world(t *testing.T) World {
	t.Helper()
	under := func(id string) []strand.Dependency { return []strand.Dependency{{Target: id, Type: "parent-child"}} }
	return World{
		Graphs: map[string]strand.Graph{
			"beads-a": project(t, "beads-a",
				&strand.Node{ID: "wg-1", Title: "Strand", Type: "epic"},
				&strand.Node{ID: "wg-2", Title: "Work", Type: "epic", Dependencies: under("wg-1")},
				&strand.Node{ID: "wg-3", Title: "Task", Type: "task", Dependencies: under("wg-2")}),
			"beads-b": project(t, "beads-b",
				&strand.Node{ID: "wg-1", Title: "Strand", Type: "epic"},
				&strand.Node{ID: "wg-2", Title: "Task", Type: "task", Dependencies: under("wg-1")}),
		},
		Spaces: map[Space]bool{design: true, publishing: true, research: true, clone: true},
	}
}

// paired has two Strands in Design, with Amythest as its default. Amythest
// launches in Publishing, whose own default is the other Strand.
func paired(t *testing.T) *Router {
	t.Helper()
	return pair(t, &Router{},
		Link{Space: design, Bead: amythest, Pinned: true},
		Link{Space: design, Bead: arm},
		Link{Space: publishing, Bead: amythest, Launch: true},
		Link{Space: publishing, Bead: arm, Pinned: true})
}

func pair(t *testing.T, r *Router, links ...Link) *Router {
	t.Helper()
	for _, l := range links {
		if err := r.Pair(world(t), l); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func record(t *testing.T, r *Router, run string, route Route) {
	t.Helper()
	if err := r.Record(run, route); err != nil {
		t.Fatal(err)
	}
}

var (
	leadRoute     = Route{Session: "s-codex", Bead: amythest, Strand: amythest, Space: design, Rule: ByDefault}
	delegateRoute = Route{Session: "s-claude", Parent: "r-codex", Bead: amythest, Strand: amythest, Space: publishing, Rule: ByParent}
)

// delegated has a Codex controller running in Design and its Claude delegate
// in Publishing.
func delegated(t *testing.T) *Router {
	t.Helper()
	r := paired(t)
	record(t, r, "r-codex", leadRoute)
	record(t, r, "r-claude", delegateRoute)
	return r
}

func TestCodexInDesignDelegatesToClaudeInPublishing(t *testing.T) {
	w, r, h := world(t), paired(t), history.New()
	start := func(run string, s history.Session, q Request, by string) Route {
		t.Helper()
		route, err := r.Plan(w, q)
		if err != nil {
			t.Fatal(err)
		}
		route.Session = s.ID // the launch created it
		record(t, r, run, route)
		b := history.Binding{ID: "b-" + run, Session: s.ID, Version: 1, Bead: route.Bead, By: by}
		if err := errors.Join(h.AddSession(s), h.Bind(w.Graphs[route.Bead.Project], b),
			h.AddRun(history.Run{ID: run, Session: s.ID, Binding: b.ID})); err != nil {
			t.Fatal(err)
		}
		return route
	}
	codex := history.Session{ID: "s-codex", Collector: "laptop", Agent: "codex", ProviderRef: "lead", Project: "Design"}
	claude := history.Session{ID: "s-claude", Collector: "laptop", Agent: "claude", ProviderRef: "helper", Project: "Publishing"}
	helper := history.Session{ID: "s-helper", Collector: "laptop", Agent: "claude", ProviderRef: "cards", Project: "Publishing"}

	if got := start("r-codex", codex, Request{In: design}, "owner"); got != leadRoute {
		t.Fatalf("controller: %+v", got)
	}
	// Publishing's default is the other Strand. The delegate must not pick it up.
	if got := start("r-claude", claude, Request{Parent: "r-codex"}, codex.StrandID()); got != delegateRoute {
		t.Fatalf("delegate: %+v", got)
	}
	// A delegate with its own task stays in the same Strand.
	got := start("r-helper", helper, Request{Parent: "r-codex", Bead: task}, codex.StrandID())
	if want := (Route{"s-helper", "r-codex", task, amythest, publishing, ByBead}); got != want {
		t.Fatalf("delegate with a task: %+v", got)
	}

	a := h.On(amythest)
	if !slices.Equal(a.Sessions, []history.Session{claude, codex}) || len(a.Runs) != 2 || a.Bindings[0].By != "codex:lead" {
		t.Fatalf("controller and delegate aren't on one graph: %+v", a)
	}
	if len(h.On(task).Runs) != 1 || len(h.On(arm).Runs) != 0 {
		t.Fatal("a run reached the wrong bead")
	}
}

func TestExistingRunIsNeverRedirected(t *testing.T) {
	ask := Request{Run: "r-claude", Session: "s-claude", Parent: "r-codex"}
	for name, tc := range map[string]struct {
		change func(*Router, *World, *Request)
		want   error
	}{
		"nothing changed":     {func(*Router, *World, *Request) {}, nil},
		"folder changed":      {func(_ *Router, _ *World, q *Request) { q.In = design }, nil},
		"pane moved to clone": {func(_ *Router, _ *World, q *Request) { q.In = clone }, nil},
		"session rebound": {func(_ *Router, _ *World, q *Request) {
			q.Binding = history.Binding{ID: "b-2", Session: "s-claude", Version: 2, Bead: arm, By: "owner"}
		}, nil},
		"links changed": {func(r *Router, _ *World, _ *Request) {
			pair(t, r, Link{Space: research, Bead: amythest, Pinned: true, Launch: true})
			r.Unpair(publishing, amythest)
		}, nil},
		"bead deleted":        {func(_ *Router, w *World, _ *Request) { w.Graphs["beads-a"] = strand.Graph{ProjectID: "beads-a"} }, nil},
		"Beads offline":       {func(_ *Router, w *World, _ *Request) { clear(w.Graphs) }, nil},
		"destination offline": {func(_ *Router, w *World, _ *Request) { w.Spaces[publishing] = false }, ErrOffline},
		"destination removed": {func(_ *Router, w *World, _ *Request) { delete(w.Spaces, publishing) }, history.ErrUnknown},
		"restarted": {func(r *Router, _ *World, _ *Request) {
			b, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			*r = Router{}
			if err := json.Unmarshal(b, r); err != nil {
				t.Fatal(err)
			}
		}, nil},
		"pane reused by a new session": {func(r *Router, w *World, _ *Request) {
			// It opens where Claude ran, and gets that workspace's default.
			route, err := r.Plan(*w, Request{Run: "r-new", Session: "s-new", In: publishing})
			if err != nil || route.Bead != arm {
				t.Fatalf("new session inherited the old one: %+v %v", route, err)
			}
			record(t, r, "r-new", route)
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r, w, q := delegated(t), world(t), ask
			tc.change(r, &w, &q)
			got, err := r.Plan(w, q)
			if got != delegateRoute || !errors.Is(err, tc.want) {
				t.Fatalf("got %+v, %v, want error %v", got, err, tc.want)
			}
			record(t, r, "r-claude", got) // a replay is harmless
		})
	}

	// A request that contradicts the recorded run is refused, even from a person.
	for name, change := range map[string]func(*Request){
		"another session in the pane": func(q *Request) { q.Session = "s-new" },
		"unknown session":             func(q *Request) { q.Session = "" },
		"another bead":                func(q *Request) { q.Bead = arm },
		"another parent":              func(q *Request) { q.Parent = "r-other" },
		"override":                    func(q *Request) { q.Override = Override{research, owner} },
	} {
		t.Run(name, func(t *testing.T) {
			r, q := delegated(t), ask
			change(&q)
			if got, err := r.Plan(world(t), q); got != (Route{}) || !errors.Is(err, history.ErrConflict) {
				t.Fatalf("got %+v, %v", got, err)
			}
			if !reflect.DeepEqual(r, delegated(t)) {
				t.Fatal("refused request changed the router")
			}
		})
	}
}

func TestOpenSessionStaysPut(t *testing.T) {
	r, w := delegated(t), world(t)
	pair(t, r, Link{Space: research, Bead: amythest, Launch: true})
	// The controller sends Claude more work after the launch workspace moved.
	q := Request{Run: "r-2", Session: "s-claude", Parent: "r-codex", In: design, Bead: task}
	got, err := r.Plan(w, q)
	if want := (Route{"s-claude", "r-codex", task, amythest, publishing, ByBead}); got != want || err != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	w.Spaces[publishing] = false
	if got, err = r.Plan(w, q); got.Space != publishing || !errors.Is(err, ErrOffline) {
		t.Fatalf("offline session moved: %+v, %v", got, err)
	}
	q.Override = Override{research, owner}
	if _, err := r.Plan(w, q); !errors.Is(err, history.ErrConflict) {
		t.Fatalf("override moved an open session: %v", err)
	}
	// A new delegate does follow the new preference.
	if got, err := r.Plan(w, Request{Parent: "r-codex"}); got.Space != research || err != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestOrderOfRules(t *testing.T) {
	bound := func(ref strand.BeadRef) history.Binding {
		return history.Binding{ID: "b-1", Session: "s-1", Version: 1, Bead: ref, By: "owner"}
	}
	for name, tc := range map[string]struct {
		ask   Request
		bead  strand.BeadRef
		space Space
		rule  Rule
	}{
		"named bead beats everything":      {Request{Session: "s-1", In: design, Bead: armTask, Binding: bound(cards), Parent: "r-codex", Override: Override{research, owner}}, armTask, research, ByBead},
		"binding beats parent":             {Request{Session: "s-1", In: design, Binding: bound(arm), Parent: "r-codex", Override: Override{research, owner}}, arm, research, BySession},
		"binding beats default":            {Request{Session: "s-1", In: design, Binding: bound(arm)}, arm, design, BySession},
		"parent beats default":             {Request{In: publishing, Parent: "r-codex"}, amythest, publishing, ByParent},
		"delegate leaves the parent's":     {Request{In: design, Parent: "r-codex"}, amythest, publishing, ByParent},
		"parent beats an unassignment":     {Request{Session: "s-1", Binding: bound(none), Parent: "r-codex"}, amythest, publishing, ByParent},
		"pinned default of two links":      {Request{In: design}, amythest, design, ByDefault},
		"default depends on workspace":     {Request{In: publishing}, arm, publishing, ByDefault},
		"opened session stays":             {Request{In: design, Bead: task}, task, design, ByBead},
		"card launches in paired space":    {Request{Bead: task}, task, publishing, ByBead},
		"person overrides a delegation":    {Request{Parent: "r-codex", Override: Override{research, owner}}, amythest, research, ByParent},
		"person overrides where it opened": {Request{In: design, Override: Override{research, owner}}, amythest, research, ByDefault},
	} {
		t.Run(name, func(t *testing.T) {
			r := delegated(t)
			got, err := r.Plan(world(t), tc.ask)
			if err != nil || got.Bead != tc.bead || got.Space != tc.space || got.Rule != tc.rule ||
				got.Strand != (strand.BeadRef{Project: tc.bead.Project, Bead: "wg-1"}) ||
				got.Session != tc.ask.Session || got.Parent != tc.ask.Parent {
				t.Fatalf("got %+v, %v", got, err)
			}
			if !reflect.DeepEqual(r, delegated(t)) {
				t.Fatal("planning changed the router")
			}
		})
	}
}

func TestNestedLaunchPreference(t *testing.T) {
	r := paired(t)
	expect := func(ref strand.BeadRef, want Space) {
		t.Helper()
		if got, err := r.Plan(world(t), Request{Bead: ref}); got.Space != want || err != nil {
			t.Fatalf("%v: got %+v, %v", ref, got, err)
		}
	}
	// A plain link on the workgraph doesn't replace the inherited preference.
	pair(t, r, Link{Space: design, Bead: cards})
	expect(task, publishing)
	pair(t, r, Link{Space: design, Bead: cards, Launch: true})
	expect(task, design)
	expect(amythest, publishing)
	r.Unpair(design, cards)
	expect(task, publishing)
}

func TestAmbiguityOffersAChoice(t *testing.T) {
	// Pair puts the newest link first, so these are stored out of order.
	two := []Link{{Space: design, Bead: amythest}, {Space: design, Bead: arm}}
	unassigned := history.Binding{ID: "b-1", Session: "s-1", Version: 2, By: "owner"}
	for name, tc := range map[string]struct {
		links []Link
		ask   Request
		want  Choice
	}{
		"two graphs, none pinned":   {two, Request{In: design}, Choice{Beads: []strand.BeadRef{amythest, arm}}},
		"nothing paired here":       {two, Request{In: research}, Choice{}},
		"cloned workspace":          {[]Link{{Space: publishing, Bead: arm, Pinned: true}}, Request{In: clone}, Choice{}},
		"nothing to go on":          {two, Request{}, Choice{}},
		"unassigned session":        {[]Link{{Space: design, Bead: arm, Pinned: true}}, Request{Session: "s-1", In: design, Binding: unassigned}, Choice{Beads: []strand.BeadRef{arm}}},
		"two workspaces, no launch": {[]Link{{Space: publishing, Bead: amythest}, {Space: design, Bead: amythest}}, Request{Bead: task}, Choice{Spaces: []Space{design, publishing}}},
		"no workspace for the bead": {[]Link{{Space: design, Bead: amythest}}, Request{Bead: armTask}, Choice{}},
	} {
		t.Run(name, func(t *testing.T) {
			r := pair(t, &Router{}, tc.links...)
			_, err := r.Plan(world(t), tc.ask)
			var got *Choice
			if !errors.As(err, &got) || !reflect.DeepEqual(*got, tc.want) {
				t.Fatalf("got %v %+v, want %+v", err, got, tc.want)
			}
		})
	}

	// An offline candidate stays in the list, and choosing settles it.
	r, w := pair(t, &Router{}, Link{Space: design, Bead: amythest}, Link{Space: publishing, Bead: amythest}), world(t)
	w.Spaces[publishing] = false
	var c *Choice
	if _, err := r.Plan(w, Request{Bead: task}); !errors.As(err, &c) || len(c.Spaces) != 2 {
		t.Fatalf("offline candidate disappeared: %v", err)
	}
	if got, err := r.Plan(w, Request{Bead: task, Override: Override{design, owner}}); got.Space != design || err != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	// One link needs no pin or choice.
	r = pair(t, &Router{}, Link{Space: design, Bead: arm})
	if got, err := r.Plan(w, Request{In: design}); got.Bead != arm || err != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestUnreachableDestinationIsNotReplaced(t *testing.T) {
	missing := strand.BeadRef{Project: "beads-a", Bead: "wg-9"}
	for name, tc := range map[string]struct {
		change func(*World)
		ask    Request
		want   error
		bead   strand.BeadRef
		space  Space
	}{
		// Design is online and paired with the same Strand.
		"workspace offline":         {func(w *World) { w.Spaces[publishing] = false }, Request{Parent: "r-codex"}, ErrOffline, amythest, publishing},
		"workspace removed":         {func(w *World) { delete(w.Spaces, publishing) }, Request{Parent: "r-codex"}, history.ErrUnknown, amythest, publishing},
		"opened workspace offline":  {func(w *World) { w.Spaces[design] = false }, Request{In: design}, ErrOffline, amythest, design},
		"override offline":          {func(w *World) { w.Spaces[research] = false }, Request{Bead: task, Override: Override{research, owner}}, ErrOffline, task, research},
		"default's project offline": {func(w *World) { delete(w.Graphs, "beads-a") }, Request{In: design}, ErrOffline, amythest, Space{}},
		"default's bead deleted":    {func(w *World) { w.Graphs["beads-a"] = strand.Graph{ProjectID: "beads-a"} }, Request{In: design}, history.ErrUnknown, amythest, Space{}},
		"parent's bead deleted":     {func(w *World) { w.Graphs["beads-a"] = strand.Graph{ProjectID: "beads-a"} }, Request{Parent: "r-codex"}, history.ErrUnknown, amythest, Space{}},
		"named bead missing":        {nil, Request{In: design, Bead: missing}, history.ErrUnknown, missing, Space{}},
		"another project loaded":    {func(w *World) { w.Graphs["beads-a"] = w.Graphs["beads-b"] }, Request{In: design}, history.ErrProject, amythest, Space{}},
		"project not verified":      {func(w *World) { w.Graphs["beads-a"] = strand.Graph{Nodes: w.Graphs["beads-a"].Nodes} }, Request{In: design}, history.ErrUnknown, amythest, Space{}},
		"bead without a project":    {nil, Request{In: design, Bead: strand.BeadRef{Bead: "wg-1"}}, history.ErrInvalid, strand.BeadRef{Bead: "wg-1"}, Space{}},
		"subtree hides the Strand": {func(w *World) {
			g, err := w.Graphs["beads-a"].Subtree("wg-2")
			if err != nil {
				t.Fatal(err)
			}
			w.Graphs["beads-a"] = g
		}, Request{Bead: task}, history.ErrUnknown, task, Space{}},
		"parent not recorded":        {nil, Request{In: design, Parent: "r-9"}, history.ErrUnknown, none, Space{}},
		"binding of another session": {nil, Request{Session: "s-1", In: design, Binding: history.Binding{ID: "b-1", Session: "s-2", Version: 1, Bead: arm, By: "owner"}}, history.ErrInvalid, none, Space{}},
		"agent overrides":            {nil, Request{Parent: "r-codex", Override: Override{Space: research, By: review.Actor{ID: "codex:lead"}}}, review.ErrHumanRequired, none, Space{}},
		"nameless human overrides":   {nil, Request{Parent: "r-codex", Override: Override{Space: research, By: review.Actor{VerifiedHuman: true}}}, review.ErrHumanRequired, none, Space{}},
	} {
		t.Run(name, func(t *testing.T) {
			r, w := delegated(t), world(t)
			if tc.change != nil {
				tc.change(&w)
			}
			got, err := r.Plan(w, tc.ask)
			if !errors.Is(err, tc.want) || got.Bead != tc.bead || got.Space != tc.space {
				t.Fatalf("got %+v, %v, want %v", got, err, tc.want)
			}
		})
	}

	// A person can go around an offline workspace once. The preference stays.
	r, w := delegated(t), world(t)
	w.Spaces[publishing] = false
	got, err := r.Plan(w, Request{Session: "s-2", Parent: "r-codex", Override: Override{research, owner}})
	if got.Space != research || err != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	record(t, r, "r-2", got)
	w.Spaces[publishing] = true
	if got, err := r.Plan(w, Request{Parent: "r-codex"}); got.Space != publishing || err != nil {
		t.Fatalf("override stuck: %+v, %v", got, err)
	}
}

func TestPairing(t *testing.T) {
	r := paired(t)
	pair(t, r,
		Link{Space: design, Bead: arm, Pinned: true},
		Link{Space: publishing, Bead: arm, Pinned: true, Launch: true},
		Link{Space: research, Bead: amythest, Launch: true})
	want := []Link{
		{Space: design, Bead: amythest}, // pin moved to arm
		{Space: design, Bead: arm, Pinned: true},
		{Space: publishing, Bead: amythest}, // launch moved to Research
		{Space: publishing, Bead: arm, Pinned: true, Launch: true},
		{Space: research, Bead: amythest, Launch: true},
	}
	if len(r.Links) != len(want) {
		t.Fatalf("got %+v", r.Links)
	}
	for _, l := range want {
		if !slices.Contains(r.Links, l) {
			t.Fatalf("missing %+v in %+v", l, r.Links)
		}
	}

	before, w := slices.Clone(r.Links), world(t)
	w.Spaces[research] = false
	for _, tc := range []struct {
		link Link
		want error
	}{
		{Link{Space: research, Bead: arm}, ErrOffline},
		{Link{Space: Space{"laptop", "sp-9"}, Bead: arm}, history.ErrUnknown},
		{Link{Space: design, Bead: strand.BeadRef{Project: "beads-b", Bead: "wg-3"}}, history.ErrUnknown},
	} {
		if err := r.Pair(w, tc.link); !errors.Is(err, tc.want) || !slices.Equal(r.Links, before) {
			t.Fatalf("%+v: got %v, links %+v", tc.link, err, r.Links)
		}
	}

	r.Unpair(design, arm)
	if len(r.Links) != 4 || slices.Contains(r.Links, want[1]) || !slices.Contains(r.Links, want[3]) {
		t.Fatalf("got %+v", r.Links)
	}
}

func TestRecordRejects(t *testing.T) {
	with := func(change func(*Route)) Route {
		route := delegateRoute
		change(&route)
		return route
	}
	for name, tc := range map[string]struct {
		run   string
		route Route
		want  error
	}{
		"no run":         {"", delegateRoute, history.ErrInvalid},
		"no session":     {"r-2", with(func(r *Route) { r.Session = "" }), history.ErrInvalid},
		"no workspace":   {"r-2", with(func(r *Route) { r.Space = Space{} }), history.ErrInvalid},
		"no Strand":      {"r-2", with(func(r *Route) { r.Strand = none }), history.ErrInvalid},
		"run moved":      {"r-claude", with(func(r *Route) { r.Space = design }), history.ErrConflict},
		"run rebound":    {"r-claude", with(func(r *Route) { r.Bead = cards }), history.ErrConflict},
		"session moved":  {"r-2", with(func(r *Route) { r.Space = design }), history.ErrConflict},
		"unknown parent": {"r-2", with(func(r *Route) { r.Parent = "r-9" }), history.ErrUnknown},
		"its own parent": {"r-2", with(func(r *Route) { r.Parent = "r-2" }), history.ErrUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			r := delegated(t)
			if err := r.Record(tc.run, tc.route); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if !reflect.DeepEqual(r, delegated(t)) {
				t.Fatal("rejected record changed the router")
			}
		})
	}
}
