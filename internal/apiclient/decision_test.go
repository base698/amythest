package apiclient

import (
	"bytes"
	"context"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
	"strings"
	"testing"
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
