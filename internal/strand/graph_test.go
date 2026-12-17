package strand

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProjectMixedHierarchy(t *testing.T) {
	parent := &Node{ID: "wg-root", Type: "epic", Workgraph: &Workgraph{ID: "root", Flows: []Flow{
		{From: "workgraph:sibling", To: "workgraph:sub", Gate: "approval", Entry: "task-a"},
		{From: "workgraph:sub", To: "local", Gate: "complete"},
	}}}
	sub := &Node{ID: "not-derived-from-id", Type: "epic", Workgraph: &Workgraph{ID: "sub", ParentID: "root"}}
	a := &Node{ID: "task-a", Dependencies: []Dependency{{"not-derived-from-id", "parent-child"}, {"z", "blocks"}, {"ancestor", "discovered-from"}}, Workgraph: &Workgraph{Member: &Session{ID: "local"}, Position: 2}}
	b := &Node{ID: "task-b", Parent: sub.ID, Workgraph: &Workgraph{Member: &Session{ID: "second"}, Position: 1}}
	z := &Node{ID: "z", Parent: parent.ID, Workgraph: &Workgraph{ParentID: "sub", Member: &Session{ID: "local"}}}
	g, err := Project([]*Node{a, b, z, parent, sub})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, n := range g.Nodes {
		ids = append(ids, n.ID)
	}
	if !slices.Equal(ids, []string{parent.ID, sub.ID, b.ID, a.ID, z.ID}) {
		t.Fatal(ids)
	}
	if sub.Parent != "" || a.Parent != "" || z.Depth != 0 {
		t.Fatal("mutated input")
	}
	if !g.Nodes[1].LegacyParent || g.Nodes[1].Parent != parent.ID || g.Nodes[4].LegacyParent {
		t.Fatalf("wrong hierarchy: %+v %+v", g.Nodes[1], g.Nodes[4])
	}
	if n := g.Nodes[4]; len(n.Handoffs) != 1 || n.Handoffs[0].Gate != "complete" {
		t.Errorf("missing local handoff: %+v", n)
	}
	for _, key := range []string{"sub", sub.ID} {
		tree, err := g.Subtree(key)
		if err != nil || len(tree.Nodes) != 3 {
			t.Fatalf("subtree %s: %+v %v", key, tree, err)
		}
		n := tree.Nodes[2]
		if n.ID != a.ID || n.Depth != 2 || len(n.Dependencies) != 3 || len(n.Handoffs) != 1 || n.Handoffs[0].Gate != "approval" {
			t.Fatalf("lost cross-tree links: %+v", n)
		}
	}
	if _, err = g.Subtree("absent"); err == nil {
		t.Fatal("unknown root accepted")
	}
}

func TestInvalidHierarchy(t *testing.T) {
	for name, nodes := range map[string][]*Node{
		"empty ID":          {{}},
		"duplicate":         {{ID: "a"}, {ID: "a"}},
		"cycle":             {{ID: "a", Parent: "b"}, {ID: "b", Parent: "a"}},
		"different parents": {{ID: "a", Parent: "b", Dependencies: []Dependency{{"c", "parent-child"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Project(nodes); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
}

func writeFile(t *testing.T, dir, name, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestReadUsesOnlyNativeCandidates(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".beads"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, ".beads/metadata.json", "{}")
	t.Setenv("BEADS_DB", "unrelated")
	t.Setenv("GT_ROOT", "unrelated")
	t.Setenv("PATH", dir)
	writeFile(t, dir, "bd", `#!/bin/sh
set -eu
test -e .beads/metadata.json
test -z "${BEADS_DB-}${GT_ROOT-}"
case "$*" in
"--readonly --sandbox --json list --all --include-gates --limit 0")
 echo '[{"id":"parent","issue_type":"epic","metadata":{"workgraph":{"controller":{"id":"claude:c","provider":"Claude"}}}},{"id":"a","parent":"parent","status":"open","issue_type":"task","metadata":{"workgraph":{"member":{"id":"codex:m","provider":"Codex"}}}},{"id":"b","parent":"parent","status":"open","issue_type":"task"}]' ;;
"--readonly --sandbox --json ready --brief --limit 0")
 echo '[{"id":"b"}]' ;;
*) exit 1 ;;
esac
`)
	g, err := Read(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Nodes) != 3 || g.Nodes[0].Workgraph.Controller.ID != "claude:c" || g.Nodes[1].Workgraph.Member.ID != "codex:m" {
		t.Fatalf("session metadata missing: %+v", g)
	}
	if *g.Nodes[1].BDReady || !*g.Nodes[2].BDReady {
		t.Fatal("ignored bd ready")
	}
	writeFile(t, dir, "bd", "#!/bin/sh\necho 'store unavailable' >&2\nexit 1\n")
	if _, err = Read(context.Background(), dir); err == nil || !strings.Contains(err.Error(), "store unavailable") {
		t.Fatalf("lost bd error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = Read(ctx, dir); err != context.Canceled {
		t.Fatalf("want cancellation, got %v", err)
	}
}

func TestBackupAndExport(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "issues.jsonl", `{"id":"one","issue_type":"epic","metadata":"{\"workgraph\":{\"id\":\"w\"}}"}
{"id":"two","issue_type":"task","status":"open","bd_ready":true}`)
	writeFile(t, dir, "dependencies.jsonl", `{"issue_id":"two","depends_on_id":"one","type":"parent-child"}`)
	writeFile(t, dir, "labels.jsonl", `{"issue_id":"two","label":"design"}`)
	g, err := ReadSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Nodes) != 2 || g.Nodes[0].Workgraph.ID != "w" || g.Nodes[1].Parent != "one" || g.Nodes[1].BDReady != nil || !slices.Equal(g.Nodes[1].Labels, []string{"design"}) {
		t.Fatalf("backup: %+v", g)
	}
	writeFile(t, dir, "export.jsonl", `{"id":"two","dependencies":[{"depends_on_id":"external","type":"blocks"}]}`)
	g, err = ReadSnapshot(filepath.Join(dir, "export.jsonl"))
	if err != nil || len(g.Nodes) != 1 || g.Nodes[0].Dependencies[0].Target != "external" {
		t.Fatalf("export: %+v %v", g, err)
	}
	writeFile(t, dir, "dependencies.jsonl", `{"issue_id":"unknown"}`)
	if _, err = ReadSnapshot(dir); err == nil {
		t.Fatal("missing issue accepted")
	}
}

func TestLocalHandoffCrossesPlainEpicOnly(t *testing.T) {
	session := &Session{ID: "claude:shared"}
	g, err := Project([]*Node{
		{ID: "a", Type: "epic", Workgraph: &Workgraph{ID: "root", Flows: []Flow{{From: "workgraph:review", To: session.ID, Gate: "complete"}}}},
		{ID: "b", Type: "epic", Parent: "a"},
		{ID: "local", Type: "task", Parent: "b", Workgraph: &Workgraph{Member: session}},
		{ID: "c", Type: "epic", Parent: "b", Workgraph: &Workgraph{ID: "child"}},
		{ID: "elsewhere", Type: "task", Parent: "c", Workgraph: &Workgraph{Member: session}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range g.Nodes {
		if (len(n.Handoffs) > 0) != (n.ID == "local") || len(n.HandoffWarnings) > 0 {
			t.Fatalf("wrong recipient: %+v", n)
		}
	}
}

func TestAmbiguousEntryWarnings(t *testing.T) {
	for _, c := range []struct{ entry, scope, reason string }{
		{"", "b", "unresolved entry"},
		{"missing", "b", "unresolved entry"},
		{"outside", "b", "unresolved entry"},
		{"b", "b", "epic entry"},
		{"plain", "plain", "epic entry"},
	} {
		t.Run(c.entry, func(t *testing.T) {
			f := Flow{From: "workgraph:source", To: "workgraph:sub", Entry: c.entry, Gate: "approval"}
			ready := true
			g, err := Project([]*Node{
				{ID: "a", Type: "epic", Workgraph: &Workgraph{ID: "root", Flows: []Flow{f}}},
				{ID: "b", Type: "epic", Parent: "a", Workgraph: &Workgraph{ID: "sub"}},
				{ID: "plain", Type: "epic", Parent: "b"},
				{ID: "inside", Type: "task", Parent: "plain", BDReady: &ready},
				{ID: "sibling", Type: "task", Parent: "b"},
				{ID: "outside", Type: "task", Parent: "a"},
			})
			if err != nil {
				t.Fatal(err)
			}
			subtree, err := g.Subtree("inside")
			if err != nil {
				t.Fatal(err)
			}
			n := subtree.Nodes[0]
			if !*n.BDReady || len(n.HandoffWarnings) != 1 {
				t.Fatalf("lost warning or native status: %+v", n)
			}
			w := n.HandoffWarnings[0]
			if w.Scope != c.scope || w.Reason != c.reason || w.Flow.Entry != f.Entry {
				t.Fatalf("incorrect warning: %+v", w)
			}
			for _, n := range g.Nodes {
				if len(n.Handoffs) > 0 {
					t.Fatalf("ambiguous entry assigned a gate: %+v", n)
				}
				if n.ID == "outside" || n.ID == "sibling" && c.scope == "plain" {
					if len(n.HandoffWarnings) > 0 {
						t.Fatalf("warning leaked outside subtree: %+v", n)
					}
				}
			}
		})
	}
}
