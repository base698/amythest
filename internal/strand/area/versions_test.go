package area

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

func TestRemainingTasks(t *testing.T) {
	snap := store.Snapshot{Graph: strand.Graph{ProjectID: "private"}, Metadata: map[string]json.RawMessage{}}
	add := func(id, parent, level, status string) {
		kind := "epic"
		if level == "task" {
			kind = "task"
		}
		snap.Nodes = append(snap.Nodes, &strand.Node{ID: id, Parent: parent, Type: kind, Status: status})
		snap.Metadata[id] = []byte(`{"amythest_area":{"level":"` + level + `"}}`)
	}
	add("area", "", "area", "open")
	add("project", "area", "project", "open")
	add("direct", "project", "task", "backlog")
	add("strand", "project", "strand", "open")
	add("working", "strand", "task", "in_progress")
	add("review", "strand", "task", "review")
	add("blocked", "strand", "task", "blocked")
	add("done", "strand", "task", "closed")
	add("dropped", "strand", "task", "discarded")
	add("hidden", "project", "strand", "discarded")
	add("child", "hidden", "task", "open")
	add("empty", "project", "strand", "open")
	v, err := project(&manifest{Stores: []generation{{Snapshot: snap}}}, "r")
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"area": 4, "project": 4, "strand": 3, "empty": 0, "direct": 0} {
		if got := v.Find(id).Remaining; got != want {
			t.Errorf("%s: got %d remaining, want %d", id, got, want)
		}
	}
}

func TestScopedVersions(t *testing.T) {
	c := &Catalog{}
	build := func(path, title, status string) View {
		ready := status == "closed"
		m := &manifest{Stores: []generation{{Path: path, Snapshot: store.Snapshot{
			Graph: strand.Graph{ProjectID: "private", Nodes: []*strand.Node{
				{ID: "a", Type: "epic", Status: "open"}, {ID: "p", Parent: "a", Type: "epic", Status: "open"},
				{ID: "x", Parent: "p", Type: "task", Status: status, Title: title},
				{ID: "y", BDReady: &ready, Parent: "p", Type: "task", Status: "open", Dependencies: []strand.Dependency{{Type: "blocks", Target: "x"}}},
			}}, Metadata: map[string]json.RawMessage{
				"a": []byte(`{"amythest_area":{"level":"area"}}`),
				"p": []byte(`{"amythest_area":{"level":"project"}}`),
				"x": []byte(`{"amythest_area":{"level":"task","related":[{"bead":"y"}]}}`),
				"y": []byte(`{"amythest_area":{"level":"task","related":[{"bead":"x"}]}}`),
			},
		}}}}
		v, err := project(m, path)
		if err != nil {
			t.Fatal(err)
		}
		c.versionTree(m, &v)
		return v
	}
	a := build("a", "First", "open")
	b := build("b", "Edited", "open")
	d := build("d", "Edited", "closed")
	for _, id := range []string{"a", "p", "x"} {
		if a.Find(id).Versions.Tree == b.Find(id).Versions.Tree {
			t.Fatal("missing tree change", id)
		}
	}
	if b.Tree == a.Tree || b.Tree == d.Tree || a.Find("p").Versions.Content != b.Find("p").Versions.Content {
		t.Fatal("wrong ancestor scope")
	}
	if a.Find("y").Versions != b.Find("y").Versions || b.Find("y").Versions != d.Find("y").Versions || b.Find("y").Claimable || !d.Find("y").Claimable {
		t.Fatal("derived readiness must change independently", b.Find("y").Holds, d.Find("y").Holds, b.Find("y").Versions == d.Find("y").Versions)
	}
	if b.Find("x").Versions.Content != d.Find("x").Versions.Content || b.Find("x").Versions.Workflow == d.Find("x").Versions.Workflow {
		t.Fatal("workflow scope")
	}
	change := Change{Revision: b.Revision, Action: "edit", Bead: "x", Expected: b.Find("x").Versions.Content}
	if err := d.checkVersion(change); err != nil {
		t.Fatal(err)
	}
	change.Revision = a.Revision
	if a.checkVersion(change) == nil {
		t.Fatal("ignored expected token at matching global revision")
	}
	for _, act := range []string{"claim", "move", "ack", "delete", "decide", "select", "status", "column", "link"} {
		change.Action = act
		if d.checkVersion(change) == nil {
			t.Fatal("accepted scoped", act)
		}
	}
	d.changedRows(b)
	seen := map[string]bool{}
	for _, n := range d.Nodes {
		seen[n.ID] = true
	}
	if !seen["y"] || !seen["x"] || len(d.Order) != 4 || d.DeltaBase != "b" {
		t.Fatal("missing affected projection")
	}
}

func TestConcurrentAreaWrites(t *testing.T) {
	ctx, c, v, run := testCatalog(t)
	a := run(Change{Action: "new", Level: "area", Title: "One"})
	p := run(Change{Action: "new", Level: "project", Parent: a, Title: "P"})
	x := run(Change{Action: "new", Level: "task", Parent: p, Title: "X"})
	b := run(Change{Action: "new", Level: "area", Title: "Two"})
	other, err := Open(c.dir)
	if err != nil {
		t.Fatal(err)
	}
	read := func() View {
		out, e := other.Read()
		if e != nil {
			t.Fatal(e)
		}
		return out
	}
	pair := func(left, right Change) []error {
		t.Helper()
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, cat := range []*Catalog{c, other} {
			wg.Go(func() {
				<-start
				_, errs[i] = cat.Apply(ctx, "user", []Change{left, right}[i])
			})
		}
		close(start)
		wg.Wait()
		return errs
	}
	edit := func(base View, id, title string) Change {
		return Change{Revision: base.Revision, Bead: id, Action: "edit", Expected: base.Find(id).Versions.Content, Title: title}
	}
	base := *v
	same := edit(base, x, "X")
	if out, e := c.Apply(ctx, "user", same); e != nil || out.Revision != base.Revision || out.HistoryHead != base.HistoryHead {
		t.Fatal("no-op published", e)
	}
	if errs := pair(edit(base, x, "New X"), edit(base, b, "New Two")); errors.Join(errs...) != nil {
		t.Fatal(errs)
	}
	now := read()
	if now.Find(x).Title != "New X" || now.Find(b).Title != "New Two" {
		t.Fatal("lost update")
	}
	msg := Change{Action: "comment", Bead: x, Revision: now.Revision, Expected: now.Find(x).Versions.Discussion, Text: "review"}
	if errs := pair(edit(now, x, "Another"), msg); errors.Join(errs...) != nil {
		t.Fatal(errs)
	}
	now = read()
	if now.Find(x).Title != "Another" || len(now.Find(x).Comments) != 1 {
		t.Fatal("merged comment")
	}
	if _, err := c.Apply(ctx, "user", msg); !errors.Is(err, store.ErrStale) {
		t.Fatal("comment replay", err)
	}
	errs := pair(edit(now, x, "left"), edit(now, x, "right"))
	if (errs[0] == nil) == (errs[1] == nil) || !errors.Is(errors.Join(errs...), store.ErrStale) {
		t.Fatal("same-content race", errs)
	}
	now = read()
	history, err := other.RecentChanges(now)
	if err != nil || len(history) != 9 || history[0].After != now.Tree {
		t.Fatal(len(history), err)
	}
	for i := 1; i < len(history); i++ {
		if history[i].After != history[i-1].Before {
			t.Fatal("broken history", i)
		}
	}
	ctx2, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Apply(ctx2, "user", edit(now, x, "never")); err == nil {
		t.Fatal("cancelled write")
	}
	if read().Revision != now.Revision {
		t.Fatal("cancelled write published")
	}
	// Even a warm cache must detect a native edit made outside the catalog.
	warm, err := c.Apply(ctx, "user", edit(now, x, "warm"))
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := c.read()
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range m.Stores {
		if g.ProjectID != warm.Find(x).Area {
			continue
		}
		db, err := store.Open(ctx, filepath.Join(c.dir, g.Path))
		if err != nil {
			t.Fatal(err)
		}
		outside := "outside"
		ref := strand.BeadRef{Project: g.ProjectID, Bead: x}
		if err = db.Update(ctx, g.Revision, ref, store.Edit{Title: &outside}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Apply(ctx, "user", edit(warm, x, "overwrite")); !errors.Is(err, store.ErrStale) {
			t.Fatal("cached data masked a native change", err)
		}
		if read().HistoryHead != warm.HistoryHead {
			t.Fatal("failed write entered history")
		}
		return
	}
	t.Fatal("missing area")
}
