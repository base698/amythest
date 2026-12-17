package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand"
)

func TestTypedPlan(t *testing.T) {
	tx := transaction{Store: &Store{project: project{ID: "project"}}, home: t.TempDir()}
	local := func(id string) strand.BeadRef { return strand.BeadRef{Project: "project", Bead: id} }
	a, b, c := local("wg-a"), local("wg-b"), local("wg-c")
	rows := table{
		a.Bead: {Node: strand.Node{ID: a.Bead, Title: "task", Status: "open", Type: "task", Dependencies: []strand.Dependency{
			{Target: "external:other:release", Type: "blocks"}, {Target: "wg-b", Type: "discovered-from"},
		}}},
		b.Bead: {Node: strand.Node{ID: b.Bead, Title: "b", Type: "epic"}},
		c.Bead: {Node: strand.Node{ID: c.Bead, Title: "c", Type: "epic", Dependencies: []strand.Dependency{{Target: a.Bead, Type: "blocks"}}}},
	}
	original := fingerprint(rows)
	for _, bad := range []edges{
		{Add: []Link{{"blocks", c}}},
		{Add: []Link{{"blocks", b}}},
		{Add: []Link{{"related", a}}},
		{Add: []Link{{"parent-child", c}}},
		{Remove: []Link{{"related", b}}},
		{Parent: &b},
		{Parent: ptr(local("absent"))},
		{Parent: ptr(local("wg-c\ndep remove wg-a wg-b"))},
		{Parent: &strand.BeadRef{Project: "elsewhere", Bead: c.Bead}},
	} {
		if _, _, err := tx.planEdges(rows, rows[a.Bead], bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	after, batch, err := tx.planEdges(rows, rows[a.Bead], edges{Parent: &c, Remove: []Link{{"discovered-from", b}}, Add: []Link{{"related", b}}})
	if err != nil || len(after.Dependencies) != 3 || after.Dependencies[0].Target != "external:other:release" ||
		!strings.Contains(batch, "dep remove wg-a wg-b\ndep add wg-a wg-b related\n") {
		t.Fatal(after, batch, err)
	}
	if fingerprint(rows) != original {
		t.Fatal("planning mutated the read")
	}
}

func TestMetadataOwnership(t *testing.T) {
	r := issue{Node: strand.Node{ID: "wg-1", Title: "one", Type: "epic", Status: "open", Priority: 2},
		Metadata: json.RawMessage(`{"other":{"future":9007199254740993},"workgraph":{"id":"graph","parentId":"old","files":["a"],"controller":{"id":"codex:old","provider":"Codex","opaque":true},"approval":true}}`)}
	title := ptr("two")
	updated, flags, err := fields(r, Edit{Title: title, Priority: ptr(2)}, false)
	if err != nil || !slices.Equal(flags, []string{"--title=two"}) || string(updated.Metadata) != string(r.Metadata) {
		t.Fatal(flags, err)
	}
	if _, _, err = fields(r, Edit{Controller: &Controller{GraphID: "different"}}, false); err == nil {
		t.Fatal("renamed workgraph")
	}
	updated, flags, err = fields(r, Edit{Parent: &strand.BeadRef{}, Controller: &Controller{GraphID: "graph"}}, false)
	if err != nil || len(flags) != 1 || !strings.HasPrefix(flags[0], "--metadata=") {
		t.Fatal(flags, err)
	}
	want := `{"other":{"future":9007199254740993},"workgraph":{"files":["a"],"id":"graph","priorControllers":[{"id":"codex:old","opaque":true,"provider":"Codex"}]}}`
	if string(updated.Metadata) != want {
		t.Fatal(string(updated.Metadata))
	}
}

func TestPinnedProjectAndJournal(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Store{dir: dir, project: project{ID: "one", Backend: "dolt", Mode: "embedded", Database: "wg"}}
	if err := os.MkdirAll(s.path("embeddeddolt/wg/.dolt"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, meta := range []string{
		`{}`, `{"backend":"http","project_id":"one"}`,
		`{"project_id":"two","dolt_mode":"embedded","backend":"dolt","dolt_database":"wg"}`,
		`{"project_id":"one","dolt_mode":"server","backend":"dolt","dolt_database":"wg"}`,
	} {
		if err := os.WriteFile(s.path("metadata.json"), []byte(meta), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Read(t.Context()); !errors.Is(err, ErrProject) {
			t.Fatal(meta, err)
		}
	}
	b, _ := json.Marshal(s.project)
	if err := os.WriteFile(s.path("metadata.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path(journal), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Recover(t.Context()); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	if _, err := s.Read(t.Context()); !errors.Is(err, ErrPending) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Read(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
