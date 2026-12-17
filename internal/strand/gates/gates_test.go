package gates

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/review"
)

type verifier struct{}

func (verifier) Verify(token string, _ time.Time) (auth.Session, error) {
	if token != "one" && token != "two" {
		return auth.Session{}, access.ErrUnauthenticated
	}
	return auth.Session{User: token, CSRF: "csrf"}, nil
}
func (verifier) Credential(token string, _ time.Time) (auth.Credential, error) {
	if token != "worker" {
		return auth.Credential{}, access.ErrUnauthenticated
	}
	return auth.Credential{Kind: "agent", ClientID: token}, nil
}

var browser = access.Proof{Cookie: "one", CSRF: "csrf", Confirmed: true}

func authority() Authority {
	return Authority{Verifier: verifier{}, Grants: func(project string) map[access.Identity][]access.Capability {
		return map[access.Identity][]access.Capability{access.User("one"): {access.Review}, access.User("two"): {access.Review}, access.Client("worker"): {access.Review, access.Run, access.Edit}}
	}, Confirm: func(context.Context, Challenge) error { return nil }}
}

func build(t *testing.T, s *State, a Authority, nodes ...*strand.Node) *Engine {
	t.Helper()
	ready := true
	metadata := map[string]json.RawMessage{}
	for _, n := range nodes {
		n.BDReady = &ready
		if n.Workgraph != nil {
			metadata[n.ID], _ = json.Marshal(n.Workgraph)
		}
	}
	g, err := strand.Project(nodes)
	if err != nil {
		t.Fatal(err)
	}
	g.ProjectID = s.Project
	e, err := Build(g, metadata, s, a)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestDecisionProofAndReplay(t *testing.T) {
	rule := review.Rule{Scope: review.Bead, Target: "dst", At: review.Complete}
	s := New("project", []review.Rule{rule})
	n := &strand.Node{ID: "dst", Status: "open"}
	a := authority()
	calls := 0
	a.Confirm = func(ctx context.Context, c Challenge) error {
		if c.Who != access.User("one") || c.Ref.Project != "project" || c.Ref.Bead != "dst" || c.Snapshot != "snapshot" ||
			c.Operation != "decide" || c.Decision.Gate.Rule != rule || c.Decision.Seen == "" {
			t.Fatalf("wrong binding: %+v", c)
		}
		calls++
		return nil
	}
	e := build(t, s, a, n)
	d := Decision{review.Gate{Task: "dst", Rule: rule}, e.Tasks["dst"].Version, strand.VerdictApproved}
	for _, p := range []access.Proof{
		{}, {Cookie: "one", Confirmed: true}, {Cookie: "one", CSRF: "csrf", MCP: true, Confirmed: true},
		{Bearer: "bad", Cookie: "one", CSRF: "csrf", Confirmed: true}, {Bearer: "worker", Confirmed: true},
	} {
		if _, err := e.Decide(t.Context(), p, "snapshot", d); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
	if calls != 0 || len(s.Records) != 0 {
		t.Fatal("invalid identity reached confirmer")
	}
	deny := a
	deny.Confirm = func(context.Context, Challenge) error { return errors.New("wrong challenge") }
	if _, err := build(t, s, deny, n).Decide(t.Context(), browser, "snapshot", d); !errors.Is(err, access.ErrUnconfirmed) {
		t.Fatal(err)
	}
	if added, err := e.Decide(t.Context(), browser, "snapshot", d); err != nil || !added || calls != 1 {
		t.Fatal(added, err, calls)
	}
	e = build(t, s, a, n)
	if len(e.Tasks["dst"].Pending) != 0 {
		t.Fatal("approval lost")
	}
	if added, err := e.Decide(t.Context(), browser, "snapshot", d); err != nil || added {
		t.Fatal("duplicate", added, err)
	}
	denyD := d
	denyD.Verdict = strand.VerdictRejected
	if _, err := e.Decide(t.Context(), browser, "snapshot", denyD); !errors.Is(err, ErrDecided) || len(s.Records) != 1 {
		t.Fatal("conflict", err)
	}
	revoked := a
	revoked.Grants = func(string) map[access.Identity][]access.Capability { return nil }
	if len(build(t, s, revoked, n).Tasks["dst"].Pending) != 1 {
		t.Fatal("revoked reviewer still counted")
	}
	s.Generation[n.ID]++
	e = build(t, s, a, n)
	if _, err := e.Decide(t.Context(), browser, "snapshot", d); !errors.Is(err, access.ErrStale) {
		t.Fatal("stale", err)
	}
	denyD.Seen = e.Tasks[n.ID].Version
	if _, err := e.Decide(t.Context(), browser, "snapshot", denyD); err != nil {
		t.Fatal(err)
	}
	if len(build(t, s, a, n).Tasks[n.ID].Pending) != 1 {
		t.Fatal("rejection opened gate")
	}
}

func TestRevisionAndScope(t *testing.T) {
	root := &strand.Node{ID: "root", Type: "epic", Status: "open"}
	src := &strand.Node{ID: "src", Type: "task", Status: "closed"}
	dst := &strand.Node{ID: "dst", Parent: "root", Type: "task", Status: "open", Dependencies: []strand.Dependency{{Target: "src", Type: "blocks"}}}
	other := &strand.Node{ID: "other", Parent: "root", Type: "task", Status: "open"}
	rules := []review.Rule{{Scope: review.Subtree, Target: "root", At: review.Start}, {Scope: review.Edge, From: "src", Target: "dst", At: review.Handoff}, {Scope: review.Bead, Target: "dst", At: review.Spawn}}
	s := New("project", rules)
	s.Published["src"] = artifact.Manifest{Version: 1, Bead: "src", Inputs: []string{"report"}, Artifacts: []artifact.Pointer{
		{Path: "report", OID: "sha256:" + strings.Repeat("a", 64), Author: "agent", Assets: []string{"asset"}},
		{Path: "asset", OID: "sha256:" + strings.Repeat("b", 64), Author: "agent"},
	}}
	check := func() *Task { return build(t, s, authority(), root, src, dst, other).Tasks["dst"] }
	first := check()
	if len(first.Pending) != 3 || !first.Block() {
		t.Fatal(first)
	}
	other.Title = "unrelated"
	dst.Assignee = "worker"
	dst.Status = "in_progress"
	if check().Version != first.Version {
		t.Fatal("unrelated change or claim invalidated approval")
	}
	for _, mutate := range []func(){
		func() { dst.Acceptance = "different" },
		func() { src.Title = "changed prerequisite" },
		func() { s.Published["src"].Artifacts[1].OID = "sha256:" + strings.Repeat("c", 64) },
		func() { root.Title = "edited scope" },
		func() { dst.Parent = "" },
		func() { s.Project = "another" },
	} {
		v := check().Version
		mutate()
		if check().Version == v {
			t.Fatal("reviewed input did not affect version")
		}
	}
	if len(check().Pending) != 2 {
		t.Fatal("old parent still applied")
	}
}

func TestIndependentReceiversAndUpstream(t *testing.T) {
	flow := func(from, to string) strand.Flow {
		return strand.Flow{From: "workgraph:" + from, To: "workgraph:dest", Entry: to, Gate: "approval"}
	}
	root := &strand.Node{ID: "r", Type: "epic", Status: "open", Workgraph: &strand.Workgraph{ID: "r", Flows: []strand.Flow{flow("src", "a"), flow("src", "b")}}}
	nodes := []*strand.Node{root,
		{ID: "s", Type: "epic", Status: "open", Parent: "r", Workgraph: &strand.Workgraph{ID: "src"}},
		{ID: "d", Type: "epic", Status: "open", Parent: "r", Workgraph: &strand.Workgraph{ID: "dest"}},
		{ID: "a", Parent: "d", Status: "open"}, {ID: "b", Parent: "d", Status: "open"},
		{ID: "free", Parent: "r", Status: "open"},
	}
	s := New("p", nil)
	a := authority()
	e := build(t, s, a, nodes...)
	if !e.Tasks["free"].Readiness.Claimable || !e.Tasks["a"].Block() || !e.Tasks["b"].Block() {
		t.Fatal("bad initial projection")
	}
	task := e.Tasks["a"]
	d := Decision{task.Pending[0], task.Version, strand.VerdictApproved}
	if _, err := e.Decide(t.Context(), browser, "snapshot", d); err != nil {
		t.Fatal(err)
	}
	e = build(t, s, a, nodes...)
	if !e.Tasks["a"].Readiness.Claimable || e.Tasks["b"].Readiness.Claimable || !slices.Contains(e.Tasks["b"].Pending, review.Gate{Task: "b", Rule: review.Rule{Scope: review.Edge, Target: "b", From: "s", At: review.Handoff}}) {
		t.Fatal("approval crossed receivers")
	}
	s.Contribute("s", access.User("one"))
	e = build(t, s, a, nodes...)
	if !e.Tasks["a"].Block() {
		t.Fatal("self-approval still counted")
	}
	if _, err := e.Decide(t.Context(), browser, "snapshot", d); !errors.Is(err, ErrSelf) {
		t.Fatal(err)
	}
}

func TestUpstreamAndCompletion(t *testing.T) {
	// A review of the outer result cannot satisfy an upstream review.
	// An independent completion flow still waits for every child.
	flow := func(from, to, gate string) strand.Flow {
		return strand.Flow{From: "workgraph:" + from, To: "workgraph:dest", Entry: to, Gate: gate}
	}
	root := &strand.Node{ID: "root", Type: "epic", Status: "open", Workgraph: &strand.Workgraph{ID: "root", Flows: []strand.Flow{
		{From: "workgraph:inner", To: "workgraph:src", Entry: "mid", Gate: "approval"},
		flow("src", "use", "approval"), flow("src", "accept", "complete"),
	}}}
	mid := &strand.Node{ID: "mid", Parent: "source", Status: "open"}
	nodes := []*strand.Node{root,
		{ID: "source", Type: "epic", Status: "open", Workgraph: &strand.Workgraph{ID: "src"}}, mid,
		{ID: "inner", Type: "epic", Parent: "source", Status: "open", Workgraph: &strand.Workgraph{ID: "inner"}},
		{ID: "inner-result", Parent: "inner", Status: "closed"},
		{ID: "dest", Type: "epic", Status: "open", Workgraph: &strand.Workgraph{ID: "dest"}},
		{ID: "use", Parent: "dest", Status: "open"}, {ID: "accept", Parent: "dest", Status: "open"},
	}
	s := New("project", nil)
	buildNow := func() *Engine { return build(t, s, authority(), nodes...) }
	approve := func(id string) *Engine {
		e := buildNow()
		task := e.Tasks[id]
		if _, err := e.Decide(t.Context(), browser, "snapshot", Decision{task.Pending[0], task.Version, strand.VerdictApproved}); err != nil {
			t.Fatal(err)
		}
		return buildNow()
	}
	if e := approve("use"); !e.Tasks["use"].Block() || !e.Tasks["accept"].Block() {
		t.Fatal("upstream review bypassed")
	}
	e := approve("mid")
	if e.Tasks["use"].Block() || !e.Tasks["accept"].Block() {
		t.Fatal("wrong release after upstream review")
	}
	if !errors.Is(e.Tasks["use"].Independent("user:one", ""), ErrSelf) || !errors.Is(e.Tasks["use"].Independent("client:other", "one"), ErrSelf) {
		t.Fatal("reviewer could take work")
	}
	mid.Status = "closed"
	e = buildNow()
	if e.Tasks["accept"].Block() || !e.Tasks["use"].Block() {
		t.Fatal("closure counts for completion and changes the reviewed source result")
	}
}
