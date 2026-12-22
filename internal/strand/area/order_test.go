package area

import (
	"errors"
	"slices"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

func TestColumnOrderMembership(t *testing.T) {
	v := View{byID: map[string]*Bead{}}
	for _, n := range []struct{ id, parent, column string }{
		{"a", "", "open"}, {"b", "", "open"}, {"c", "", "open"},
		{"x", "a", "open"}, {"y", "a", "review"}, {"z", "b", "open"},
	} {
		b := &Bead{Node: strand.Node{ID: n.id, Parent: n.parent}, Column: n.column}
		v.Nodes = append(v.Nodes, b)
		v.byID[b.ID] = b
	}
	v.projectColumnOrder(map[string][]string{
		"open/": {"b", "a"}, "open/a": {"y", "x", "deleted", "z"}, "open/deleted": {"old"},
	})
	if len(v.ColumnOrder) != 2 || !slices.Equal(v.ColumnOrder["open/"], []string{"b", "a", "c"}) ||
		!slices.Equal(v.ColumnOrder["open/a"], []string{"x"}) {
		t.Fatal(v.ColumnOrder)
	}
}

func TestBoardOrder(t *testing.T) {
	ctx, c, v, run := testCatalog(t)
	a := run(Change{Action: "new", Level: "area", Title: "Lab"})
	p := run(Change{Action: "new", Level: "project", Title: "General", Parent: a})
	s := run(Change{Action: "new", Level: "strand", Title: "Sensors", Parent: p})
	nested := run(Change{Action: "new", Level: "task", Title: "Nested", Parent: s})
	run(Change{Action: "new", Level: "task", Title: "Backlog", Parent: p, Status: "backlog"})
	run(Change{Action: "new", Level: "task", Title: "Triage", Parent: p, Status: "triage"})
	other := run(Change{Action: "new", Level: "task", Title: "In progress", Parent: p})
	run(Change{Action: "column", Bead: other, Status: "working"})
	var ids []string
	for _, n := range v.Nodes {
		if n.Parent == p && n.Column == "open" {
			ids = append(ids, n.ID)
		}
	}
	if len(ids) != 3 || len(v.ColumnOrder) != 0 {
		t.Fatal(ids, v.ColumnOrder)
	}
	first, mid, last := ids[0], ids[1], ids[2]
	before := *v
	key := "open/" + p
	move := Change{Action: "reorder", Bead: last, Kind: "before", Target: first, PreferDelta: true}
	run(move)
	if !slices.Equal(v.ColumnOrder[key], []string{last, first, mid}) || v.DeltaBase != before.Revision ||
		v.Changed != last || len(v.Nodes) != 0 || len(v.Order) != len(before.Nodes) {
		t.Fatal("expected an order-only delta", v.ColumnOrder, v.Changed)
	}
	again, err := Open(c.dir)
	if err != nil {
		t.Fatal(err)
	}
	now, err := again.Read()
	if err != nil || !slices.Equal(now.ColumnOrder[key], v.ColumnOrder[key]) ||
		now.Tree != before.Tree || now.Revision == before.Revision {
		t.Fatal("order did not persist independently", err, now.ColumnOrder)
	}
	for i, n := range now.Nodes {
		if n.ID != before.Nodes[i].ID || n.Versions != before.Nodes[i].Versions {
			t.Fatal("changed graph order or bead fields", n.ID)
		}
	}
	history, err := c.RecentChanges(now)
	if err != nil || len(history) == 0 || history[0].Action != "reorder" ||
		!slices.Equal(history[0].Fields[last], []string{"position"}) {
		t.Fatal("missing history", err)
	}
	move.Revision = before.Revision
	if _, err := c.Apply(ctx, "user", move); !errors.Is(err, store.ErrStale) {
		t.Fatal("accepted stale position", err)
	}
	move.Revision = now.Revision
	if out, err := c.Apply(ctx, "user", move); err != nil || out.Revision != now.Revision {
		t.Fatal("published no-op", err)
	}
	if _, err := c.Apply(ctx, "agent:test", move); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted agent", err)
	}
	for _, target := range []string{last, nested, other, "unknown"} {
		move.Target = target
		if _, err := c.Apply(ctx, "user", move); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted invalid target", target, err)
		}
	}
	run(Change{Action: "reorder", Bead: last, Kind: "after", Target: mid})
	if !slices.Equal(v.ColumnOrder[key], ids) {
		t.Fatal("wrong downward order", v.ColumnOrder)
	}
	run(Change{Action: "reorder", Bead: mid, Kind: "before", Target: first})
	newID := run(Change{Action: "new", Level: "task", Title: "Newcomer", Parent: p, Expected: v.Find(p).Versions.Relationships})
	if !slices.Equal(v.ColumnOrder[key], []string{mid, first, last, newID}) {
		t.Fatal("lost order after create", v.ColumnOrder)
	}
	run(Change{Action: "move", Bead: newID, Parent: s})
	run(Change{Action: "column", Bead: other, Status: "open"})
	if !slices.Equal(v.ColumnOrder[key], []string{mid, first, last, other}) {
		t.Fatal("failed to reconcile membership", v.ColumnOrder)
	}
}
