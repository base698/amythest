package area

import (
	"github.com/base698/amythest/internal/strand"
	"os"
	"os/exec"
	"testing"
)

func TestRequestScope(t *testing.T) {
	b := &Bead{Node: strand.Node{ID: "one", Status: "open"}, AreaFields: strand.AreaFields{Level: "task"}}
	v := View{}
	apply := func(actor string, in Change, want bool) {
		t.Helper()
		edit, err := v.plan(b, nil, actor, in)
		if (err == nil) != want {
			t.Fatalf("%+v got %v", in, err)
		}
		if err == nil {
			b.AreaFields = *edit.Area
		}
	}
	ask := Change{Action: "ask", Text: "Which?", Session: "a", Options: []string{"Blue", "Green"}}
	apply("agent:a", ask, true)
	q := b.LatestRequest()
	apply("agent:a", ask, false)
	apply("agent:a", Change{Action: "status", Status: "done"}, false)
	apply("human", Change{Action: "edit", Title: "changed"}, false)
	ack := Change{Action: "ack", Request: q.ID}
	apply("agent:a", ack, false)
	apply("human", ack, true)
	apply("human", ack, false)
	if b.LatestRequest().State != "pending" || b.LatestRequest().SeenBy != "human" {
		t.Fatal("ack")
	}
	d := Change{Action: "decide", Request: q.ID, Choice: 2, Kind: "approve"}
	apply("agent:a", d, false)
	apply("human", Change{Action: "decide", Request: q.ID, Choice: 3, Kind: "approve"}, false)
	apply("human", d, true)
	apply("human", d, false)
	apply("agent:a", ask, true)
	apply("human", d, false)
	receipt := Change{Action: "receive", Session: "a", Request: q.ID}
	apply("agent:b", receipt, false)
	apply("agent:a", receipt, true)
	apply("agent:a", receipt, false)
	apply("human", Change{Action: "decide", Request: b.LatestRequest().ID, Kind: "changes", Text: "Add prices"}, true)
	if b.Requests[0].Choice != 2 || b.Requests[1].Choice != 0 || b.Requests[1].State != "changes" {
		t.Fatal(b.Requests)
	}
}

func TestNativeDecision(t *testing.T) {
	if testing.Short() {
		t.Skip("bd integration")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("requires bd")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	v, err := c.Read()
	if err != nil {
		t.Fatal(err)
	}
	run := func(in Change) string {
		t.Helper()
		in.Revision = v.Revision
		v, err = c.Apply(t.Context(), "user", in)
		if err != nil {
			t.Fatal(in, err)
		}
		return v.Changed
	}
	root := run(Change{Action: "new", Level: "area", Title: "Demo"})
	p := run(Change{Action: "new", Level: "project", Parent: root, Title: "Experiment"})
	b := run(Change{Action: "new", Level: "task", Parent: p, Title: "Choose"})
	run(Change{Action: "claim", Bead: b, Session: "example"})
	run(Change{Action: "ask", Bead: b, Text: "Where?", Options: []string{"Lab", "Staging"}, Session: "example"})
	q := v.Find(b).LatestRequest()
	if q == nil || v.Find(b).Claimable || v.Find(b).Column != "blocked" {
		t.Fatal(v.Find(b))
	}
	run(Change{Action: "ack", Bead: b, Request: q.ID})
	run(Change{Action: "decide", Kind: "approve", Bead: b, Request: q.ID, Choice: 2})
	run(Change{Action: "receive", Bead: b, Request: q.ID, Session: "example"})
	got := v.Find(b)
	if got.Status != "in_progress" || got.LatestRequest().ReceivedAt == "" || got.LatestRequest().Choice != 2 || got.LatestRequest().SeenBy != "user" {
		t.Fatal(got)
	}
}

func TestRequestSubscriptions(t *testing.T) {
	var e requestEvents
	a, stop := e.subscribe("first")
	b, cancel := e.subscribe("second")
	e.notify("first")
	select {
	case <-a:
	default:
		t.Fatal("missed notification")
	}
	select {
	case <-b:
		t.Fatal("unrelated request woke")
	default:
	}
	late, finish := e.subscribe("first")
	stop()
	e.notify("first")
	select {
	case <-late:
	default:
		t.Fatal("earlier unsubscribe lost new listener")
	}
	cancel()
	finish()
	if len(e.waiting) != 0 {
		t.Fatal("leaked subscriptions")
	}
}
