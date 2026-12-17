package strand

import (
	"encoding/json"
	"testing"
)

func TestPromoteAndReplaceController(t *testing.T) {
	raw := json.RawMessage(`{"foreign":{"number":9007199254740993},"workgraph":{"member":{"id":"codex:start","provider":"Codex"},"files":[{"target":"design.svg"}],"outputs":[{"owner":"codex:start"}]}}`)
	meta, err := PlanController(raw, "nested", nil)
	if err != nil {
		t.Fatal(err)
	}
	first := &Session{ID: "codex:start", Provider: "Codex", Review: "first.html", TerminalKey: "hc:t5:12"}
	meta, err = PlanController(meta, "nested", first)
	if err != nil {
		t.Fatal(err)
	}
	second := &Session{ID: "claude:next", Provider: "Claude", TerminalKey: "hc:t5:27"}
	meta, err = PlanController(meta, "nested", second)
	if err != nil {
		t.Fatal(err)
	}
	meta, err = PlanController(meta, "nested", second)
	if err != nil {
		t.Fatal(err)
	}

	var after struct {
		Foreign   json.RawMessage `json:"foreign"`
		Workgraph struct{ Files, Outputs json.RawMessage }
	}
	if err = json.Unmarshal(meta, &after); err != nil {
		t.Fatal(err)
	}
	if string(after.Foreign) != `{"number":9007199254740993}` || string(after.Workgraph.Files) != `[{"target":"design.svg"}]` || string(after.Workgraph.Outputs) != `[{"owner":"codex:start"}]` {
		t.Fatalf("lost evidence or metadata: %s", meta)
	}
	rows := []issue{
		{Node: Node{ID: "parent", Type: "epic"}},
		{Node: Node{ID: "card", Type: "epic", Dependencies: []Dependency{{"parent", "parent-child"}, {"work", "blocks"}, {"prior", "discovered-from"}}}, Metadata: meta},
		{Node: Node{ID: "task", Type: "task", Parent: "card"}},
		{Node: Node{ID: "other-root", Type: "epic"}},
	}
	g, err := projectIssues(rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	g.ProjectID = "store-A"
	tree, err := g.Subtree("nested")
	if err != nil {
		t.Fatal(err)
	}
	if len(tree.Nodes) != 2 || tree.Nodes[0].ID != "card" || tree.Nodes[1].Parent != "card" || len(tree.Nodes[0].Dependencies) != 3 {
		t.Fatalf("wrong tree: %+v", tree)
	}
	w := tree.Nodes[0].Workgraph
	if w.Member.ID != first.ID || *w.Controller != *second || len(w.PriorControllers) != 1 || w.PriorControllers[0] != *first {
		t.Fatalf("lost sessions: %+v", w)
	}
	ref, err := tree.Ref("card")
	if err != nil || ref != (BeadRef{"store-A", "card"}) {
		t.Fatal(ref, err)
	}
	if _, err := tree.Ref("nested"); err == nil {
		t.Fatal("graph alias became a portable ID")
	}
	tree.ProjectID = "store-B"
	other, err := tree.Ref("card")
	if err != nil || other == ref {
		t.Fatal("project boundary lost")
	}
	rows[0].Parent = "task"
	if _, err := projectIssues(rows, nil); err == nil {
		t.Fatal("accepted containment cycle")
	}
}

func TestControllerPlanSafety(t *testing.T) {
	start := json.RawMessage(`{"workgraph":{"id":"g","controller":{"provider":"Claude","id":"claude:s","pinned":"drawing"},"approval":"old"}}`)
	if _, err := PlanController(start, "different", nil); err == nil {
		t.Fatal("changed workgraph ID")
	}
	for _, s := range []Session{{ID: "test:x", Provider: "Test"}, {ID: "helper", Provider: "Codex", Helper: true}, {ID: "q", Provider: "Claude", Queued: true}, {ID: "claude:s", Provider: "Codex"}, {}} {
		if _, err := PlanController(start, "g", &s); err == nil {
			t.Fatal("accepted invalid session", s)
		}
	}
	raw, err := PlanController(start, "g", nil)
	if err != nil {
		t.Fatal(err)
	}
	var meta struct{ Workgraph map[string]json.RawMessage }
	if err = json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Workgraph["approval"] != nil || meta.Workgraph["controller"] != nil || string(meta.Workgraph["priorControllers"]) != `[{"provider":"Claude","id":"claude:s","pinned":"drawing"}]` {
		t.Fatalf("unexpected unassignment: %s", raw)
	}
	if _, err := (Graph{Nodes: []*Node{{ID: "x"}}}).Ref("x"); err == nil {
		t.Fatal("unverified project produced a remote reference")
	}
}

func TestArchivedWorkgraphsAndMembers(t *testing.T) {
	rows := []issue{
		{Node: Node{ID: "old", Type: "epic", Status: "open"}, Metadata: json.RawMessage(`{"workgraph":{"id":"g","archived":true}}`)},
		{Node: Node{ID: "child", Parent: "old", Status: "open"}},
		{Node: Node{ID: "removed", Status: "open"}, Metadata: json.RawMessage(`{"workgraph":{"archived":{"id":"codex:s"}}}`)},
		{Node: Node{ID: "current", Status: "open"}, Metadata: json.RawMessage(`{"workgraph":{"member":{"id":"active"},"archived":false}}`)},
	}
	g, err := projectIssues(rows, map[string]bool{"old": true, "child": true, "removed": true, "current": true})
	if err != nil {
		t.Fatal(err)
	}
	r := Evaluate(g, nil)
	if r["old"].Claimable || r["child"].Claimable || !r["child"].Blocked || r["removed"].Claimable || !r["current"].Claimable {
		t.Fatalf("incorrect archive handling: %+v", r)
	}
}
