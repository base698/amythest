package review

import (
	"errors"
	"slices"
	"testing"
)

var (
	human = Actor{ID: "pat", VerifiedHuman: true}
	agent = Actor{ID: "worker"}
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func policy(t *testing.T, rules ...Rule) *Policy {
	t.Helper()
	p := New(map[string]string{
		"root": "", "branch": "root", "other": "root",
		"task": "branch", "sibling": "branch", "child": "task",
		"source": "", "second": "",
	})
	for _, r := range rules {
		must(t, p.SetRule(human, r, true))
	}
	return p
}

func check(t *testing.T, p *Policy, task string, at Checkpoint, approvals []Approval, owner string, pending ...Rule) {
	t.Helper()
	got, err := p.Check(task, at, approvals...)
	must(t, err)
	var gates []Gate
	for _, r := range pending {
		gates = append(gates, Gate{Task: task, Rule: r})
	}
	allowed := owner == "" && len(pending) == 0
	if got.AgentAllowed != allowed || got.TakenOverBy != owner || !slices.Equal(got.Pending, gates) {
		t.Fatalf("Check(%q, %s) = %+v, want allowed=%t, owner=%q, pending=%+v", task, at, got, allowed, owner, gates)
	}
}

func TestScopesAtEveryCheckpoint(t *testing.T) {
	for _, at := range []Checkpoint{Start, Spawn, Handoff, Complete} {
		t.Run(string(at), func(t *testing.T) {
			p := policy(t)
			check(t, p, "task", at, nil, "")
			root := Rule{Scope: Subtree, Target: "root", At: at}
			branch := Rule{Scope: Subtree, Target: "branch", At: at}
			local := Rule{Scope: Bead, Target: "task", At: at}
			edge := Rule{Scope: Edge, From: "source", Target: "task", At: at}
			for _, r := range []Rule{root, branch, local, edge} {
				must(t, p.SetRule(human, r, true))
			}
			for _, tc := range []struct {
				task string
				want []Rule
			}{
				{"root", []Rule{root}},
				{"branch", []Rule{root, branch}},
				{"task", []Rule{root, branch, local, edge}},
				{"child", []Rule{root, branch}},
				{"sibling", []Rule{root, branch}},
				{"other", []Rule{root}},
				{"source", nil},
			} {
				check(t, p, tc.task, at, nil, "", tc.want...)
			}
		})
	}
}

func TestHumanExceptionIsLocalToOneGate(t *testing.T) {
	start := Rule{Scope: Subtree, Target: "branch", At: Start}
	spawn := Rule{Scope: Subtree, Target: "root", At: Spawn}
	edge := Rule{Scope: Edge, From: "source", Target: "task", At: Start}
	p := policy(t, start, spawn, edge)
	g := Gate{Task: "task", Rule: start}
	must(t, p.SetException(human, g, true))
	must(t, p.SetRule(agent, start, true)) // retry cannot change an exception
	for _, tc := range []struct {
		task string
		at   Checkpoint
		want []Rule
	}{
		{"task", Start, []Rule{edge}},
		{"task", Spawn, []Rule{spawn}},
		{"task", Complete, nil},
		{"child", Start, []Rule{start}},
		{"sibling", Start, []Rule{start}},
		{"other", Start, nil},
	} {
		check(t, p, tc.task, tc.at, nil, "", tc.want...)
	}
	approval := Approval{Gate: Gate{Task: "task", Rule: edge}, By: human}
	check(t, p, "task", Start, []Approval{approval}, "")
	must(t, p.SetException(human, g, false))
	check(t, p, "task", Start, []Approval{approval}, "", start)
	must(t, p.SetException(human, g, true))
	must(t, p.SetRule(human, start, false))
	check(t, p, "sibling", Start, nil, "")
	must(t, p.SetRule(human, start, true))
	check(t, p, "task", Start, nil, "", edge, start)
}

func TestApprovalsMatchTaskCheckpointAndPrerequisite(t *testing.T) {
	root := Rule{Scope: Subtree, Target: "root", At: Handoff}
	first := Rule{Scope: Edge, From: "source", Target: "task", At: Handoff}
	second := Rule{Scope: Edge, From: "second", Target: "task", At: Handoff}
	other := Rule{Scope: Subtree, Target: "source", At: Handoff}
	p := policy(t, root, first, second, other)
	approve := func(task string, r Rule) Approval {
		return Approval{Gate: Gate{Task: task, Rule: r}, By: human}
	}
	a, b, c := approve("task", root), approve("task", first), approve("task", second)
	for _, tc := range []struct {
		name string
		in   []Approval
		want []Rule
	}{
		{"other task", []Approval{approve("sibling", root)}, []Rule{root, first, second}},
		{"other checkpoint", []Approval{approve("task", Rule{Scope: Subtree, Target: "root", At: Start})}, []Rule{root, first, second}},
		{"first twice", []Approval{b, b}, []Rule{root, second}},
		{"missing second", []Approval{a, b}, []Rule{second}},
		{"all satisfied", []Approval{c, a, b}, nil},
		{"fresh check", nil, []Rule{root, first, second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check(t, p, "task", Handoff, tc.in, "", tc.want...)
		})
	}
	check(t, p, "sibling", Handoff, []Approval{a, b, c}, "", root)
}

func TestOnlyVerifiedHumansCanRelaxPolicy(t *testing.T) {
	r := Rule{Scope: Subtree, Target: "branch", At: Complete}
	local := Rule{Scope: Bead, Target: "task", At: Complete}
	g := Gate{Task: "task", Rule: r}
	for _, tc := range []struct {
		name string
		by   Actor
	}{
		{"agent", agent},
		{"unknown", Actor{}},
		{"unverified name", Actor{ID: human.ID}},
		{"missing identity", Actor{ID: " ", VerifiedHuman: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := policy(t, r)
			must(t, p.SetRule(tc.by, local, true))
			for name, err := range map[string]error{
				"remove":    p.SetRule(tc.by, r, false),
				"exception": p.SetException(tc.by, g, true),
				"takeover":  p.SetTakeover(tc.by, "task", true),
			} {
				if !errors.Is(err, ErrHumanRequired) {
					t.Errorf("%s: got %v, want ErrHumanRequired", name, err)
				}
			}
			check(t, p, "task", Complete, []Approval{{Gate: g, By: tc.by}}, "", r, local)
		})
	}
}

func TestTakeover(t *testing.T) {
	r := Rule{Scope: Bead, Target: "task", At: Complete}
	p := policy(t, r)
	must(t, p.SetTakeover(human, "task", true))
	if err := p.SetTakeover(agent, "task", false); !errors.Is(err, ErrHumanRequired) {
		t.Fatalf("agent release: %v", err)
	}
	approvals := []Approval{{Gate: Gate{Task: "task", Rule: r}, By: human}}
	for _, at := range []Checkpoint{Start, Spawn, Handoff, Complete} {
		check(t, p, "task", at, approvals, human.ID)
		check(t, p, "sibling", at, nil, "")
		check(t, p, "child", at, nil, "")
	}
	check(t, p, "task", Complete, nil, human.ID, r)
	must(t, p.SetTakeover(human, "task", false))
	check(t, p, "task", Start, nil, "")
	check(t, p, "task", Complete, nil, "", r)
}

func TestInvalidInputs(t *testing.T) {
	parents := map[string]string{"root": "", "ok": "root", "lost": "absent", "a": "b", "b": "a"}
	p := New(parents)
	parents["ok"] = "" // caller mutation cannot hide the ancestor
	r := Rule{Scope: Subtree, Target: "root", At: Start}
	must(t, p.SetRule(human, r, true))
	for _, tc := range []struct {
		task string
		at   Checkpoint
	}{
		{"", Start}, {"unknown", Start}, {"lost", Start}, {"a", Start}, {"ok", "typo"},
	} {
		if got, err := p.Check(tc.task, tc.at); err == nil || got.AgentAllowed {
			t.Errorf("Check(%q, %s) = %+v, %v, want error and no permission", tc.task, tc.at, got, err)
		}
	}
	for _, bad := range []Rule{
		{Scope: Bead, Target: "absent", At: Start},
		{Scope: Bead, Target: "ok", At: "typo"},
		{Scope: "typo", Target: "ok", At: Start},
		{Scope: Subtree, Target: "ok", From: "root", At: Start},
		{Scope: Edge, Target: "ok", From: "absent", At: Start},
		{Scope: Edge, Target: "ok", From: "ok", At: Start},
	} {
		if err := p.SetRule(human, bad, true); err == nil {
			t.Errorf("accepted invalid rule %+v", bad)
		}
	}
	local := Rule{Scope: Bead, Target: "ok", At: Spawn}
	must(t, p.SetRule(human, local, true))
	for _, g := range []Gate{
		{Task: "root", Rule: local}, // wrong task
		{Task: "lost", Rule: r},     // incomplete lineage
		{Task: "ok", Rule: Rule{Scope: Bead, Target: "ok", At: Complete}}, // absent rule
	} {
		if err := p.SetException(human, g, true); err == nil {
			t.Errorf("accepted invalid exception %+v", g)
		}
	}
	if err := p.SetTakeover(human, "absent", true); err == nil {
		t.Error("accepted takeover of an unknown task")
	}
	check(t, p, "ok", Start, nil, "", r)
	check(t, p, "ok", Spawn, nil, "", local)
}
