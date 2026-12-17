package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
)

// Exercise the actual pre-write plan, including cases where a native block
// has not landed yet. No bd process should run in these denial paths.
func TestManagedMutationMatrix(t *testing.T) {
	plain := &Store{dir: t.TempDir(), project: project{ID: "p"}}
	if err := os.MkdirAll(plain.path(gateDir), 0700); err != nil {
		t.Fatal(err)
	}
	a := testAuthority()
	tx := &transaction{Store: plain.ForRequest(a, access.Proof{Bearer: "agent", Confirmed: true}), ctx: t.Context(), home: t.TempDir()}
	parent := strand.BeadRef{Project: "p", Bead: "wg-root"}
	other := strand.BeadRef{Project: "p", Bead: "wg-other"}
	task := issue{Node: strand.Node{ID: "wg-work", Title: "Task", Status: "open", Type: "task", Parent: parent.Bead,
		Dependencies: []strand.Dependency{{Target: parent.Bead, Type: "parent-child"}, {Target: other.Bead, Type: "blocks"}}}}
	rows := table{parent.Bead: {Node: strand.Node{ID: parent.Bead, Type: "epic", Status: "open"}},
		other.Bead: {Node: strand.Node{ID: other.Bead, Type: "task", Status: "closed"}}, task.ID: task}
	g, err := tx.projectRows(rows)
	if err != nil {
		t.Fatal(err)
	}
	ready := true
	for _, n := range g.Nodes {
		n.BDReady = &ready
	}
	state := gates.New("p", []review.Rule{{Scope: review.Subtree, Target: parent.Bead, At: review.Start}})
	if err = tx.persist(state); err != nil {
		t.Fatal(err)
	}
	raw, err := tx.gateFile()
	if err != nil {
		t.Fatal(err)
	}
	v := view{Snapshot: Snapshot{Graph: g, Revision: "locked", Metadata: map[string]json.RawMessage{}}, rows: rows, gates: raw}
	deny := func(subject issue, e Edit, claim bool, want error) {
		t.Helper()
		err := tx.apply(v, subject, e, claim)
		var held *access.HeldError
		if want == nil && !errors.As(err, &held) || want != nil && !errors.Is(err, want) {
			t.Fatalf("plan %+v: got %v want %v or held", e, err, want)
		}
		if got, err := tx.gateFile(); err != nil || !bytes.Equal(got, raw) || tx.clean() != nil {
			t.Fatal("denied plan changed durable state")
		}
	}
	for _, status := range []string{"in_progress", "hooked", "verify", "closed"} {
		deny(task, Edit{Status: &status}, false, nil)
	}
	for _, status := range []string{"in_progress", "hooked", "verify", "closed", "pinned", "custom"} {
		deny(issue{Node: strand.Node{ID: "new", Type: "task"}}, Edit{Parent: &parent, Title: ptr("new"), Status: &status}, false, access.ErrForbidden)
	}
	for _, e := range []Edit{
		{Status: ptr("pinned")}, {Status: ptr("custom")}, {Parent: &strand.BeadRef{}},
		{Remove: []Link{{"blocks", other}}}, {Controller: &Controller{GraphID: "new"}},
		{Title: ptr("new"), Parent: &strand.BeadRef{}},
	} {
		deny(task, e, false, access.ErrForbidden)
	}
	deny(task, Edit{Status: ptr("in_progress"), Assignee: ptr("runner")}, true, nil)
	deny(task, Edit{Assignee: ptr("runner")}, false, nil)
	tx.Store = plain.ForRequest(a, access.Proof{Bearer: "reader"})
	deny(task, Edit{Title: ptr("rename")}, false, access.ErrForbidden)
	deny(issue{Node: strand.Node{ID: "new", Type: "task"}}, Edit{Parent: &parent, Title: ptr("new"), Status: ptr("open")}, false, access.ErrForbidden)
	tx.Store = plain
	deny(task, Edit{Parent: &strand.BeadRef{}}, false, gates.ErrAuthority)
	wrong := a
	wrong.Key[0]++
	tx.Store = plain.ForRequest(wrong, browserProof())
	deny(task, Edit{Status: ptr("closed")}, false, gates.ErrAuthority)
	var got gates.Challenge
	a.Confirm = func(_ context.Context, c gates.Challenge) error { got = c; return errors.New("unverified") }
	tx.Store = plain.ForRequest(a, browserProof())
	deny(task, Edit{Parent: &strand.BeadRef{}}, false, access.ErrUnconfirmed)
	if got.Who != "user:reviewer" || got.Operation != "structure" || got.Ref.Bead != task.ID || got.Snapshot != v.Revision || got.Digest == "" {
		t.Fatal(got)
	}
	first := got.Digest
	deny(task, Edit{Parent: &strand.BeadRef{}, Title: ptr("different")}, false, access.ErrUnconfirmed)
	if got.Digest == first {
		t.Fatal("confirmation not bound to exact edit")
	}
}

func browserProof() access.Proof {
	return access.Proof{Cookie: "reviewer", CSRF: "csrf", Confirmed: true}
}

func TestLocalProtectedBranches(t *testing.T) {
	g, err := strand.Project([]*strand.Node{
		{ID: "plain", Type: "task", Status: "open"},
		{ID: "p", Type: "epic", Status: "open", Workgraph: &strand.Workgraph{ID: "p", Flows: []strand.Flow{{From: "workgraph:origin", To: "workgraph:p", Entry: "consumer", Gate: "approval"}}}},
		{ID: "consumer", Type: "task", Status: "open", Parent: "p"},
		{ID: "policy", Type: "epic", Status: "open"}, {ID: "child", Type: "task", Status: "open", Parent: "policy"},
	})
	if err != nil {
		t.Fatal(err)
	}
	v := view{Snapshot: Snapshot{Graph: g, Metadata: map[string]json.RawMessage{"policy": json.RawMessage(`{"approval":"approved"}`)}}}
	for _, id := range []string{"child", "consumer", "plain"} {
		for _, edit := range []Edit{{Parent: &strand.BeadRef{}}, {Status: ptr("closed")}} {
			err := localCheck(v, g, issue{Node: strand.Node{ID: id, Status: "closed"}}, edit, false)
			if (id == "plain") != (err == nil) {
				t.Fatalf("local %s: %v", id, err)
			}
		}
	}
}

func TestManagedJournal(t *testing.T) {
	plain := &Store{dir: t.TempDir(), project: project{ID: "p"}}
	if err := os.MkdirAll(plain.path(gateDir), 0700); err != nil {
		t.Fatal(err)
	}
	tx := &transaction{Store: plain.ForRequest(testAuthority(), browserProof())}
	s := gates.New("p", nil)
	if err := tx.persist(s); err != nil {
		t.Fatal(err)
	}
	j := intent{Version: 1, Ref: strand.BeadRef{Project: "p", Bead: "task"}, Before: digest([]byte("before")), After: digest([]byte("after"))}
	if err := tx.save(j); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(tx.path(journal))
	if err != nil || json.Unmarshal(b, &j) != nil {
		t.Fatal("bad journal", err)
	}
	verify := func(j intent) bool {
		data, err := tx.gateFile()
		if err != nil {
			t.Fatal(err)
		}
		mac, err := tx.intentMAC(j, data)
		return err == nil && len(mac) > 0 && bytes.Equal(j.MAC, mac)
	}
	if !verify(j) {
		t.Fatal("intent authentication lost")
	}
	changed := j
	changed.Edges.Parent = &strand.BeadRef{Project: "p", Bead: "unreviewed"}
	if verify(changed) {
		t.Fatal("journal edit not detected")
	}
	s.Generation["task"]++
	if err := tx.persist(s); err != nil {
		t.Fatal(err)
	}
	if verify(j) {
		t.Fatal("old policy intent still valid")
	}
}
