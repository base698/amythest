package area

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/base698/amythest/internal/strand"
)

func TestColumnGuards(t *testing.T) {
	b := &Bead{Node: strand.Node{Status: "open"}, Column: "open", Claimable: true, Waiting: true}
	if op, err := columnAction(b, "owner", "working"); err != nil || op.Action != "restart" || op.Session != "owner" {
		t.Fatal(op, err)
	}
	for _, actor := range []string{"agent:demo", "runner", ""} {
		if _, err := columnAction(b, actor, "done"); !errors.Is(err, ErrInvalid) {
			t.Fatal(actor, err)
		}
	}
	b.Requests = []strand.AreaRequest{{State: "pending"}}
	if _, err := columnAction(b, "owner", "done"); !errors.Is(err, ErrInvalid) {
		t.Fatal("pending", err)
	}
	b.Requests = nil
	for _, pair := range [][3]string{
		{"open", "blocked", "open"}, {"open", "working", "blocked"}, {"open", "done", "open"},
		{"backlog", "open", "working"}, {"triage", "open", "review"}, {"blocked", "blocked", "done"},
		{"closed", "done", "review"}, {"deferred", "blocked", "open"}, {"open", "open", "discarded"},
	} {
		b.Status, b.Column = pair[0], pair[1]
		if _, err := columnAction(b, "owner", pair[2]); !errors.Is(err, ErrInvalid) {
			t.Error(pair, err)
		}
	}
}

func TestPreparedAreaAndColumnMoves(t *testing.T) {
	ctx, c, v, run := testCatalog(t)
	worker, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	c.StartPreparation(worker, &wg)
	t.Cleanup(func() { cancel(); wg.Wait() })
	newBead := func(level, title, parent string) string {
		t.Helper()
		start := time.Now()
		id := run(Change{Action: "new", Title: title, Level: level, Parent: parent})
		t.Log(level, title, time.Since(start))
		return id
	}
	a := newBead("area", "First", "")
	p := newBead("project", "General", a)
	b := newBead("task", "Example", p)
	for _, col := range []string{"working", "blocked", "open", "working", "review", "done", "open", "working", "open"} {
		start := time.Now()
		run(Change{Action: "column", Bead: b, Status: col})
		n := v.Find(b)
		t.Log(col, time.Since(start))
		if n.Column != col || n.Parent != p || n.Session != "" && col != "working" || col == "working" && n.Session != "user" || col != "working" && n.Assignee != "" {
			t.Fatalf("unexpected move to %s: %+v", col, n)
		}
	}
	if _, err := c.Apply(ctx, "user", Change{Action: "new", Revision: v.Revision, Level: "area", Title: " first "}); !errors.Is(err, ErrInvalid) {
		t.Fatal("duplicate", err)
	}
	a2 := newBead("area", "Preinitialized", "")
	if a == a2 || v.Find(a2).Area == v.Find(a).Area || len(v.Nodes) != 4 || v.Find(b).Parent != p {
		t.Fatal("stores not independent")
	}
	cancel()
	wg.Wait()
	items, err := os.ReadDir(c.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if strings.HasPrefix(item.Name(), ".prepare-area-") {
			t.Fatal("left idle database", item.Name())
		}
	}
}
