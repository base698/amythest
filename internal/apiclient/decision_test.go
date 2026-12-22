package apiclient

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
)

func TestDecisionDelivery(t *testing.T) {
	q := strand.AreaRequest{ID: "one", Session: "demo", State: "approved", Options: []string{"blue"}, Choice: 1}
	b := &area.Bead{Node: strand.Node{ID: "new"}}
	v := area.View{Revision: "r", Nodes: []*area.Bead{b}, Aliases: map[string]string{"old": "new"}}
	calls := 0
	read := func(_ context.Context, _ Config, change *area.Change) (area.View, error) {
		if change != nil {
			if change.Action != "receive" || change.Bead != "new" || change.Revision != "r" || change.Request != "one" || change.Session != "demo" {
				t.Fatal(change)
			}
			calls++
			q.ReceivedAt = "now"
		}
		b.Requests = []strand.AreaRequest{q}
		return v, nil
	}
	var out bytes.Buffer
	run := func(session string) error {
		return waitForDecision(t.Context(), Config{}, read, area.Change{Bead: "old", Session: session, Request: "one"}, &out)
	}
	if run("wrong") == nil || calls != 0 {
		t.Fatal("unrelated session received a decision")
	}
	if run("demo") != nil || calls != 1 || !strings.Contains(out.String(), `"received_at":"now"`) {
		t.Fatal(out.String())
	}
	if run("demo") == nil || calls != 1 {
		t.Fatal("duplicate receipt")
	}
}

func TestWaitReconcilesLostReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		q := strand.AreaRequest{ID: "answer", Session: "A", State: "approved", Choice: 1, Options: []string{"Go"}}
		b := &area.Bead{Node: strand.Node{ID: "task"}}
		v := area.View{Revision: "before", Nodes: []*area.Bead{b}}
		reads, writes := 0, 0
		call := func(_ context.Context, _ Config, in *area.Change) (area.View, error) {
			if in == nil {
				reads++
				if reads == 1 {
					return area.View{}, ErrUnavailable
				}
				b.Requests = []strand.AreaRequest{q}
				return v, nil
			}
			writes++
			if writes == 1 {
				v.Revision = "after"
				return area.View{}, ErrConflict
			}
			if in.Revision != "after" || in.Receipt == "" || writes != 2 {
				t.Fatal(in)
			}
			q.ReceivedAt, q.Receipt = "now", in.Receipt
			return area.View{}, io.ErrUnexpectedEOF
		}
		var out bytes.Buffer
		run := func() error {
			return waitForDecision(t.Context(), Config{}, call, area.Change{Bead: b.ID, Session: q.Session, Request: q.ID}, &out)
		}
		if err := run(); err != nil || reads != 4 || writes != 2 || strings.Count(out.String(), "received_at") != 1 {
			t.Fatal(err, reads, writes, out.String())
		}
		out.Reset()
		if err := run(); err == nil || out.Len() != 0 || writes != 2 {
			t.Fatal("a new waiter replayed a delivered response")
		}
	})
}
