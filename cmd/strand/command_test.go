package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

func TestCommandGuards(t *testing.T) {
	// No bd executable and no initialized project. Every rejection here
	// must happen before attempting I/O.
	t.Setenv("PATH", t.TempDir())
	snapshot := filepath.Join(t.TempDir(), "issues.jsonl")
	for _, op := range []string{"revision", "create", "update", "nest", "link", "close", "reopen", "recover"} {
		err := run(t.Context(), []string{op, "--snapshot", snapshot}, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("%s: %v", op, err)
		}
	}
	cases := []struct{ args, want string }{
		{"create Test", "exactly one"},
		{"--repo a --repo b close x", "repeated --repo"},
		{"--repo a --snapshot= close x", "exactly one"},
		{"--repo a create New", "--project"},
		{"--repo a recover", "--project"},
		{"--repo a --project p update x --title A", "--if-revision"},
		{"--repo a --project p --if-revision r recover", "does not accept"},
		{"--repo a graph --if-revision r", "does not accept"},
		{"--repo a --project p close x --if-revision r --if-revision q", "repeated"},
	}
	const guards = "--repo a --project p --if-revision r "
	for _, c := range []struct{ args, want string }{
		{"create", "TITLE"},
		{"create A --title B", "TITLE"},
		{"create A --type gate", "issue type"},
		{"create A --status closed", "status"},
		{"create A --parent=", "parent"},
		{"update x", "at least one field"},
		{"update x --priority 5", "priority"},
		{"update x --title=", "title"},
		{"update x --status in_progress", "status"},
		{"close x --force", "force"},
		{"close x --approved", "approved"},
		{"reopen", "one bead ID"},
		{"nest x", "CHILD EPIC"},
		{"link x y", "--type"},
		{"link x y --type parent-child", "nest"},
	} {
		c.args = guards + c.args
		cases = append(cases, c)
	}
	for _, tc := range cases {
		var out bytes.Buffer
		err := run(t.Context(), append([]string{"--json"}, strings.Fields(tc.args)...), &out)
		var failure struct{ Code, Error string }
		if out.Len() != 0 || err == nil || json.Unmarshal([]byte(err.Error()), &failure) != nil || failure.Code == "" || !strings.Contains(failure.Error, tc.want) {
			t.Errorf("%s: expected JSON error containing %q, got %v, stdout %q", tc.args, tc.want, err, out.String())
		}
	}
}

func TestSnapshotHasNoGuard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "issues.jsonl")
	if err := os.WriteFile(path, []byte(`{"id":"a","issue_type":"task","status":"open","bd_ready":true,"revision":"fake","project_id":"fake"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"graph", "query", "status", "tasks", "show"} {
		var out bytes.Buffer
		if err := run(t.Context(), []string{op, "a", "--json", "--snapshot", path}, &out); err != nil {
			t.Fatal(err)
		}
		var v store.Snapshot
		if err := json.Unmarshal(out.Bytes(), &v); err != nil || len(v.Nodes) != 1 || v.ProjectID != "" || v.Revision != "" || v.Nodes[0].BDReady != nil {
			t.Fatalf("%s: %v: %s", op, err, out.String())
		}
	}
}

func TestPlainWriteChecks(t *testing.T) {
	yes, no := true, false
	g, err := strand.Project([]*strand.Node{
		{ID: "managed", Type: "epic", Status: "open", BDReady: &yes, Workgraph: &strand.Workgraph{ID: "alias"}},
		{ID: "child", Type: "task", Parent: "managed", Status: "closed"},
		{ID: "root", Type: "epic", Status: "open", BDReady: &yes},
		{ID: "gated", Type: "gate", Parent: "root", Status: "open", BDReady: &yes},
		{ID: "review", Type: "task", Status: "open", BDReady: &yes},
		{ID: "unready", Type: "task", Status: "open", BDReady: &no},
		{ID: "unverified", Type: "task", Status: "open"},
		{ID: "held", Type: "task", Status: "blocked"},
		{ID: "external", Type: "task", Status: "in_progress", Dependencies: []strand.Dependency{{Type: "blocks", Target: "missing"}}},
		{ID: "orphan", Type: "task", Status: "closed", Parent: "missing"},
		{ID: "plain", Type: "epic", Status: "open", BDReady: &yes},
		{ID: "task", Type: "task", Status: "open", BDReady: &yes, Parent: "plain"},
	})
	if err != nil {
		t.Fatal(err)
	}
	g.ProjectID = "p"
	check := newChecks(store.Snapshot{Graph: g, Metadata: map[string]json.RawMessage{
		"review": json.RawMessage(`{"strand":{"review":"approved"}}`),
	}})
	for _, id := range []string{"managed", "child", "gated", "review", "unready", "unverified", "held", "external", "orphan"} {
		if _, err := check.ref(id); !errors.Is(err, errHeld) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := check.ref("alias"); err == nil {
		t.Error("accepted workgraph alias for write")
	}
	if _, err := check.ref("task"); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"nest", "close"} {
		if err := check.descendants("root", op); !errors.Is(err, errHeld) {
			t.Errorf("%s: gated subtree accepted", op)
		}
	}
	if err := check.descendants("plain", "close"); !errors.Is(err, errHeld) {
		t.Error("closing over unfinished work")
	}
}
