package strand

import (
	"slices"
	"strings"
	"testing"
)

func known(v bool) *bool { return &v }

func task(id, parent, status string) *Node {
	return &Node{ID: id, Type: "task", Status: status, Parent: parent, BDReady: known(status == "open"),
		Workgraph: &Workgraph{Member: &Session{ID: "session:" + id}}}
}

func epic(id, parentGraph string, flows ...Flow) *Node {
	return &Node{ID: "wg-" + id, Type: "epic", Status: "open", BDReady: known(true),
		Workgraph: &Workgraph{ID: id, ParentID: parentGraph, Flows: flows}}
}

func evaluate(t *testing.T, verdicts map[string]Verdict, nodes ...*Node) map[string]Readiness {
	t.Helper()
	g, err := Project(nodes)
	if err != nil {
		t.Fatal(err)
	}
	return Evaluate(g, verdicts)
}

func claimable(all map[string]Readiness) []string {
	var ids []string
	for id, r := range all {
		if r.Claimable {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func hasHold(r Readiness, kind HoldKind, source string) bool {
	return slices.ContainsFunc(r.Holds, func(h Hold) bool { return h.Kind == kind && h.Source == source })
}

// Six tasks that bd lists as ready while a handoff is pending: four approvals
// into the entry tasks of a sibling graph, a completion gate on a root task
// and an approval inside a nested graph. Same shape as a real project, with
// invented contents.
func handoffProject() []*Node {
	return []*Node{
		epic("root", "",
			Flow{From: "workgraph:a", To: "workgraph:check", Entry: "check-a", Gate: "approval"},
			Flow{From: "workgraph:b", To: "workgraph:check", Entry: "check-b", Gate: "approval"},
			Flow{From: "workgraph:c", To: "workgraph:check", Entry: "check-c", Gate: "approval"},
			Flow{From: "workgraph:d", To: "workgraph:check", Entry: "check-d", Gate: "approval"},
			Flow{From: "workgraph:check", To: "session:accept", Gate: "complete"}),
		task("accept", "wg-root", "open"),
		epic("check", "root"),
		task("check-a", "wg-check", "open"), task("check-b", "wg-check", "open"),
		task("check-c", "wg-check", "open"), task("check-d", "wg-check", "open"),
		epic("a", "root"), task("a1", "wg-a", "open"),
		epic("b", "root"), task("b1", "wg-b", "open"),
		epic("d", "root"), task("d1", "wg-d", "open"),
		epic("c", "root", Flow{From: "workgraph:nested", To: "session:c1", Gate: "approval"}),
		task("c1", "wg-c", "open"),
		epic("nested", "c"), task("n1", "wg-nested", "open"),
	}
}

func TestPendingHandoffsAreNotClaimable(t *testing.T) {
	free := []string{"a1", "b1", "d1", "n1"}
	held := []string{"accept", "c1", "check-a", "check-b", "check-c", "check-d"}
	approved := func(ids ...string) map[string]Verdict {
		m := map[string]Verdict{}
		for _, id := range ids {
			m[id] = VerdictApproved
		}
		return m
	}
	for name, c := range map[string]struct {
		verdicts map[string]Verdict
		released []string
	}{
		"nil verdicts":  {nil, nil},
		"empty verdict": {map[string]Verdict{"a": VerdictNone, "nested": VerdictNone}, nil},
		"rejected":      {map[string]Verdict{"a": VerdictRejected}, nil},
		"stale":         {map[string]Verdict{"a": VerdictStale}, nil},
		"unrecognized":  {map[string]Verdict{"a": "Approved", "b": "true"}, nil},
		"wrong key":     {approved("wg-a", "workgraph:a", "check"), nil},
		"one approval":  {approved("a"), []string{"check-a"}},
		// c1 is still waiting for the nested graph, which voids c's approval.
		"upstream pending":  {approved("c"), nil},
		"upstream resolved": {approved("c", "nested"), []string{"c1", "check-c"}},
		// The completion gate needs closed tasks, whatever was approved.
		"all approvals": {approved("a", "b", "c", "d", "nested", "check"),
			[]string{"c1", "check-a", "check-b", "check-c", "check-d"}},
	} {
		t.Run(name, func(t *testing.T) {
			all := evaluate(t, c.verdicts, handoffProject()...)
			want := slices.Sorted(slices.Values(append(slices.Clone(free), c.released...)))
			if got := claimable(all); !slices.Equal(got, want) {
				t.Fatalf("claimable %v, want %v", got, want)
			}
			for _, id := range held {
				r := all[id]
				if r.Column != ColumnReady || r.Blocked == slices.Contains(c.released, id) {
					t.Errorf("%s should keep its column and only be flagged while pending: %+v", id, r)
				}
			}
		})
	}
}

func TestStatusColumns(t *testing.T) {
	for _, c := range []struct {
		status    string
		column    Column
		blocked   bool
		claimable bool
	}{
		{"open", ColumnReady, false, true},
		{"triage", ColumnTriage, false, false},
		{"backlog", ColumnBacklog, false, false},
		{"in_progress", ColumnInProgress, false, false},
		{"hooked", ColumnInProgress, false, false},
		{"verify", ColumnVerify, false, false},
		{"closed", ColumnDone, false, false},
		{"blocked", ColumnBacklog, true, false},
		{"deferred", ColumnBacklog, true, false},
		{"pinned", ColumnBacklog, true, false},
		{"ready", ColumnTriage, false, false},
		{"Open", ColumnTriage, false, false},
		{"", ColumnTriage, false, false},
	} {
		t.Run(c.status, func(t *testing.T) {
			n := task("n", "", c.status)
			// What bd reports if a custom status has the "active" category.
			n.BDReady = known(true)
			r := evaluate(t, nil, n)["n"]
			if r.Column != c.column || r.Blocked != c.blocked || r.Claimable != c.claimable {
				t.Fatalf("%+v", r)
			}
		})
	}
}

// Every combination of the inputs that can hold a bead. Exactly one is free.
func TestOnlyUnheldOpenWorkIsClaimable(t *testing.T) {
	statuses := []string{"open", "triage", "backlog", "in_progress", "hooked", "verify", "closed", "blocked", "deferred", "pinned", "custom"}
	free := 0
	for _, status := range statuses {
		for _, ready := range []*bool{nil, known(false), known(true)} {
			for _, parent := range statuses {
				for _, prerequisite := range statuses {
					for _, verdict := range []Verdict{VerdictNone, VerdictRejected, VerdictStale, VerdictApproved} {
						top := epic("top", "", Flow{From: "workgraph:source", To: "session:n", Gate: "approval"})
						top.Status = parent
						n := task("n", "wg-top", status)
						n.BDReady = ready
						n.Dependencies = []Dependency{{"p", "blocks"}}
						all := evaluate(t, map[string]Verdict{"source": verdict}, top, n,
							task("p", "", prerequisite), epic("source", "top"))
						r := all["n"]
						want := status == "open" && ready != nil && *ready && (parent == "open" || parent == "in_progress" || parent == "hooked") &&
							prerequisite == "closed" && verdict == VerdictApproved
						if r.Claimable != want || r.Claimable && (r.Blocked || r.Column != ColumnReady) || !r.Claimable && len(r.Holds) == 0 {
							t.Fatalf("status %q, bd %v, parent %q, prerequisite %q, verdict %q: %+v", status, ready, parent, prerequisite, verdict, r)
						}
						if prerequisite != "closed" && !r.Blocked {
							t.Fatalf("lost the blocked flag in %q: %+v", status, r)
						}
						if want {
							free++
						}
					}
				}
			}
		}
	}
	// open, in_progress and hooked parents
	if free != 3 {
		t.Fatalf("%d claimable combinations", free)
	}
}

func TestHolds(t *testing.T) {
	edge := func(target, kind string) *Node {
		n := task("n", "", "open")
		n.Dependencies = []Dependency{{target, kind}}
		return n
	}
	typed := func(kind string) *Node {
		n := task("n", "", "open")
		n.Type = kind
		return n
	}
	bd := func(v *bool) *Node {
		n := task("n", "", "open")
		n.BDReady = v
		return n
	}
	for name, c := range map[string]struct {
		nodes   []*Node
		kind    HoldKind
		source  string
		blocked bool
	}{
		"free":                  {[]*Node{bd(known(true))}, "", "", false},
		"plain human task":      {[]*Node{{ID: "n", Type: "task", Status: "open", BDReady: known(true)}}, "", "", false},
		"loose link":            {[]*Node{edge("p", "discovered-from"), task("p", "", "open")}, "", "", false},
		"bd withheld it":        {[]*Node{bd(known(false))}, HoldNative, "", true},
		"export":                {[]*Node{bd(nil)}, HoldUnverified, "", false},
		"epic":                  {[]*Node{typed("epic")}, HoldContainer, "", false},
		"gate":                  {[]*Node{typed("gate")}, HoldContainer, "", false},
		"removed member":        {[]*Node{{ID: "n", Type: "task", Status: "open", BDReady: known(true), Workgraph: &Workgraph{}}}, HoldDetached, "", false},
		"pinned prerequisite":   {[]*Node{edge("p", "blocks"), task("p", "", "pinned")}, HoldPrerequisite, "p", true},
		"custom done":           {[]*Node{edge("p", "blocks"), task("p", "", "verified")}, HoldPrerequisite, "p", true},
		"waits-for":             {[]*Node{edge("p", "waits-for"), task("p", "", "open")}, HoldPrerequisite, "p", true},
		"literal blocked-by":    {[]*Node{edge("p", "blocked-by"), task("p", "", "open")}, HoldPrerequisite, "p", true},
		"external prerequisite": {[]*Node{edge("external:other:api", "blocks")}, HoldPrerequisite, "external:other:api", true},
		"missing parent":        {[]*Node{task("n", "gone", "open")}, HoldAncestor, "gone", true},
	} {
		t.Run(name, func(t *testing.T) {
			r := evaluate(t, nil, c.nodes...)["n"]
			if r.Claimable != (c.kind == "") || r.Blocked != c.blocked || len(r.Holds) > 1 {
				t.Fatalf("%+v", r)
			}
			if c.kind != "" && !hasHold(r, c.kind, c.source) {
				t.Fatalf("want %s from %q: %+v", c.kind, c.source, r)
			}
		})
	}
	if r := evaluate(t, nil)["unknown"]; r.Claimable {
		t.Fatal("unknown bead is claimable")
	}
}

// bd never sees the legacy parent, so it still lists the task as ready.
func TestHoldsReachThroughLegacyParents(t *testing.T) {
	for status, held := range map[string]bool{"open": false, "in_progress": false, "triage": true, "backlog": true, "deferred": true, "verify": true, "closed": true} {
		top := epic("top", "")
		top.Status = status
		all := evaluate(t, nil, top, epic("mid", "top"), task("n", "wg-mid", "open"), task("old", "wg-mid", "closed"))
		if r := all["n"]; r.Claimable == held || hasHold(r, HoldAncestor, "wg-top") != held {
			t.Errorf("%s ancestor: %+v", status, r)
		}
		if r := all["old"]; r.Blocked || r.Column != ColumnDone {
			t.Errorf("%s ancestor blocked finished work: %+v", status, r)
		}
	}
	// An ancestor's own prerequisite holds its subtree too.
	top := epic("top", "")
	top.Dependencies = []Dependency{{"p", "blocks"}}
	if r := evaluate(t, nil, top, task("p", "", "open"), epic("mid", "top"), task("n", "wg-mid", "open"))["n"]; !hasHold(r, HoldAncestor, "wg-top") {
		t.Errorf("%+v", r)
	}
}

func TestGates(t *testing.T) {
	to := func(from, gate string, beads ...string) Flow {
		return Flow{From: from, To: "session:n", Gate: gate, Beads: beads}
	}
	ok := map[string]Verdict{"src": VerdictApproved}
	for name, c := range map[string]struct {
		flow     Flow
		s1, s2   string
		verdicts map[string]Verdict
		detail   string
	}{
		"default gate is approval":       {to("workgraph:src", ""), "closed", "closed", nil, "no approval verdict"},
		"approval":                       {to("workgraph:src", "approval"), "open", "open", ok, ""},
		"closed work isn't an approval":  {to("workgraph:src", "approval"), "closed", "closed", nil, "no approval verdict"},
		"complete":                       {to("workgraph:src", "complete"), "closed", "closed", nil, ""},
		"incomplete despite an approval": {to("workgraph:src", "complete"), "closed", "verify", ok, "s2 is not closed"},
		"milestone":                      {to("workgraph:src", "milestone", "s1"), "closed", "open", nil, ""},
		"open milestone":                 {to("workgraph:src", "milestone", "s1", "s2"), "closed", "open", nil, "s2 is not closed"},
		"empty milestone":                {to("workgraph:src", "milestone"), "closed", "closed", nil, "no milestone selected"},
		"milestone elsewhere":            {to("workgraph:src", "milestone", "other"), "closed", "closed", nil, "unknown milestone other"},
		"unknown gate":                   {to("workgraph:src", "vibes"), "closed", "closed", ok, `unknown gate "vibes"`},
		"unknown graph":                  {to("workgraph:gone", "complete"), "closed", "closed", ok, "unknown source workgraph"},
		"session":                        {to("session:other", "approval"), "open", "open", nil, ""},
		"open session":                   {to("session:later", "approval"), "closed", "closed", ok, "later is not closed"},
		"session in another graph":       {to("session:s1", "approval"), "closed", "closed", ok, "unknown source session"},
	} {
		t.Run(name, func(t *testing.T) {
			r := evaluate(t, c.verdicts, epic("top", "", c.flow), task("n", "wg-top", "open"), task("other", "wg-top", "closed"),
				task("later", "wg-top", "in_progress"), epic("src", "top"), task("s1", "wg-src", c.s1), task("s2", "wg-src", c.s2))["n"]
			if r.Claimable != (c.detail == "") {
				t.Fatalf("%+v", r)
			}
			if c.detail != "" && (len(r.Holds) != 1 || r.Holds[0] != Hold{HoldHandoff, c.flow.From, c.detail}) {
				t.Fatalf("%+v", r)
			}
		})
	}
}

// Herdr re-checks closed milestones when something upstream reopens.
func TestReopenedSourceHoldsClosedMilestone(t *testing.T) {
	for status, free := range map[string]bool{"closed": true, "open": false} {
		all := evaluate(t, nil,
			epic("top", "",
				Flow{From: "workgraph:one", To: "workgraph:two", Entry: "t2", Gate: "milestone", Beads: []string{"t1"}},
				Flow{From: "workgraph:two", To: "session:n", Gate: "milestone", Beads: []string{"t2"}}),
			epic("one", "top"), task("t1", "wg-one", status),
			epic("two", "top"), task("t2", "wg-two", "closed"),
			task("n", "wg-top", "open"))
		if all["n"].Claimable != free || all["t2"].Blocked == free {
			t.Errorf("%s source: %+v, milestone %+v", status, all["n"], all["t2"])
		}
	}
}

func TestUnresolvableHandoffsAreHeld(t *testing.T) {
	cycle := evaluate(t, nil,
		epic("top", "",
			Flow{From: "workgraph:one", To: "workgraph:two", Entry: "t2", Gate: "complete"},
			Flow{From: "workgraph:two", To: "workgraph:one", Entry: "t1", Gate: "complete"},
			Flow{From: "workgraph:two", To: "session:n", Gate: "complete"}),
		epic("one", "top"), task("t1", "wg-one", "closed"),
		epic("two", "top"), task("t2", "wg-two", "closed"),
		task("n", "wg-top", "open"))
	if cycle["n"].Claimable || !cycle["t1"].Blocked || !cycle["t2"].Blocked {
		t.Errorf("cycle released work: %+v", cycle)
	}

	// The projection has nowhere to attach this one. Hold the whole graph.
	lost := evaluate(t, map[string]Verdict{"src": VerdictApproved},
		epic("top", "", Flow{From: "workgraph:src", To: "session:gone", Gate: "approval"}),
		epic("src", "top"), task("n", "wg-top", "open"), task("elsewhere", "", "open"))
	if got := claimable(lost); !slices.Equal(got, []string{"elsewhere"}) {
		t.Errorf("claimable %v", got)
	}

	ambiguous := evaluate(t, map[string]Verdict{"src": VerdictApproved},
		epic("top", "", Flow{From: "workgraph:src", To: "workgraph:dest", Gate: "approval"}),
		epic("src", "top"), epic("dest", "top"), task("n", "wg-dest", "open"))
	if r := ambiguous["n"]; r.Claimable || !hasHold(r, HoldHandoff, "workgraph:src") {
		t.Errorf("%+v", r)
	}
}

// Filtering first can hide a source, but must never release its recipient.
func TestSubtreeNeverReleasesWork(t *testing.T) {
	g, err := Project(handoffProject())
	if err != nil {
		t.Fatal(err)
	}
	verdicts := map[string]Verdict{"a": VerdictApproved, "nested": VerdictApproved}
	full := Evaluate(g, verdicts)
	for _, n := range g.Nodes {
		sub, err := g.Subtree(n.ID)
		if err != nil {
			t.Fatal(err)
		}
		for id, r := range Evaluate(sub, verdicts) {
			if r.Claimable && !full[id].Claimable {
				t.Errorf("%s released %s", n.ID, id)
			}
		}
	}
}

func TestEvaluateLeavesNodesAlone(t *testing.T) {
	g, err := Project(handoffProject())
	if err != nil {
		t.Fatal(err)
	}
	r := Evaluate(g, nil)["check-a"]
	for _, n := range g.Nodes {
		if n.ID == "check-a" && (!*n.BDReady || n.Status != "open" || len(n.Handoffs) != 1) {
			t.Fatalf("changed the node: %+v", n)
		}
	}
	if len(r.Holds) != 1 || !strings.Contains(r.Holds[0].Detail, "verdict") {
		t.Fatalf("%+v", r)
	}
}
