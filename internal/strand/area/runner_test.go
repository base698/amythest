package area

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/store"
)

// No launcher or real session is needed to exercise launch authorization.
func TestAreaCoordinatorLaunch(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	g := generation{Path: "store-0123456789abcdef"}
	g.ProjectID = "one"
	g.Nodes = []*strand.Node{{ID: "root", Status: "in_progress", Type: "epic", Assignee: "coordinator"}}
	g.Metadata = map[string]json.RawMessage{"root": json.RawMessage(`{"amythest_area":{"level":"area","session":"coordinator"}}`)}
	path := filepath.Join(dir, g.Path, ".beads")
	if err = os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	v, err := c.publish(&manifest{Stores: []generation{g}}, "root")
	if err != nil {
		t.Fatal(err)
	}
	s := RunnerStore{Catalog: c, Project: g.ProjectID}
	ref := strand.BeadRef{Project: g.ProjectID, Bead: "root"}
	launched := 0
	start := func() error { launched++; return nil }
	if err = s.LaunchArea(t.Context(), "stale", ref, "coordinator", start); !errors.Is(err, store.ErrStale) {
		t.Fatal(err)
	}
	if err = s.LaunchArea(t.Context(), v.Revision, ref, "another", start); !errors.Is(err, store.ErrNotReady) {
		t.Fatal(err)
	}
	if err = s.LaunchArea(t.Context(), v.Revision, ref, "coordinator", start); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(path, "strand-gates"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = s.LaunchArea(t.Context(), v.Revision, ref, "coordinator", start); !errors.Is(err, gates.ErrAuthority) {
		t.Fatal(err)
	}
	if launched != 1 {
		t.Fatalf("got %d launches", launched)
	}
}
