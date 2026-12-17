package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
)

type fixtureLogin struct{}

func (fixtureLogin) Verify(token string, _ time.Time) (auth.Session, error) {
	if token != "reviewer" && token != "author" {
		return auth.Session{}, access.ErrUnauthenticated
	}
	return auth.Session{User: token, CSRF: "csrf"}, nil
}

func (fixtureLogin) Credential(token string, _ time.Time) (auth.Credential, error) {
	if token != "agent" && token != "reader" {
		return auth.Credential{}, access.ErrUnauthenticated
	}
	return auth.Credential{ClientID: token, Kind: token}, nil
}

func testAuthority() gates.Authority {
	return gates.Authority{Key: [32]byte{1}, Verifier: fixtureLogin{}, Grants: func(project string) map[access.Identity][]access.Capability {
		out := map[access.Identity][]access.Capability{}
		for _, who := range []access.Identity{access.Client("agent"), access.Client("reader"), access.User("reviewer"), access.User("author")} {
			out[who] = []access.Capability{access.Read, access.Edit, access.Run, access.Review}
		}
		return out
	}, Confirm: func(context.Context, gates.Challenge) error { return nil }}
}

func reviews(t *testing.T, s *Store) Reviews {
	t.Helper()
	v, err := s.Reviews(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func approve(v Reviews, id string) gates.Decision {
	task := v.Tasks[id]
	return gates.Decision{Gate: task.Pending[0], Seen: task.Version, Verdict: strand.VerdictApproved}
}

func result(id, hex string) artifact.Manifest {
	return artifact.Manifest{Version: artifact.Version, Bead: id, Inputs: []string{"result"}, Artifacts: []artifact.Pointer{{Path: "result", Size: 3, OID: "sha256:" + strings.Repeat(hex, 64), Author: "untrusted"}}}
}

func TestVersionedStore(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := generate(t, "wg")
	f.run("create", "--id=wg-root", "--type=epic", "--title=Root")
	f.run("create", "--id=wg-work", "--title=Work")
	f.run("dep", "add", "wg-work", "wg-root", "--type=parent-child")
	f.run("create", "--id=wg-manual", "--title=Manual", "--status=blocked", `--metadata={"foreign":{"integer":9007199254740993}}`)
	plain := f.open()
	initial := read(t, plain)
	work := ref(t, initial, "wg-work")
	a := testAuthority()
	human := access.Proof{Cookie: "reviewer", CSRF: "csrf", Confirmed: true}
	admin := plain.ForRequest(a, human)
	worker := plain.ForRequest(a, access.Proof{Bearer: "agent", Confirmed: true})
	rules := []review.Rule{{Scope: review.Subtree, Target: "wg-root", At: review.Start}, {Scope: review.Bead, Target: work.Bead, At: review.Complete}}
	if err := admin.EnableGates(ctx, initial.Revision, rules); err != nil {
		t.Fatal(err)
	}
	v := reviews(t, worker)
	if !v.Tasks[work.Bead].Block() || node(t, read(t, plain), work.Bead).Status != "blocked" {
		t.Fatal("no native hold")
	}
	d := approve(v, work.Bead)
	for _, s := range []*Store{plain, f.open()} {
		if err := s.Update(ctx, v.Revision, work, Edit{Status: ptr("closed")}); !errors.Is(err, gates.ErrAuthority) {
			t.Fatal("bare handle", err)
		}
	}
	if err := worker.Decide(ctx, v.Revision, d); !errors.Is(err, access.ErrForbidden) {
		t.Fatal("agent", err)
	}
	noPrompt := a
	noPrompt.Confirm = nil
	if err := plain.ForRequest(noPrompt, human).Decide(ctx, v.Revision, d); !errors.Is(err, access.ErrUnconfirmed) {
		t.Fatal("cookie", err)
	}
	if err := admin.Decide(ctx, v.Revision, d); err != nil {
		t.Fatal(err)
	}
	v = reviews(t, worker)
	if !v.Tasks[work.Bead].Readiness.Claimable {
		t.Fatal(v.Tasks[work.Bead])
	}
	if err := admin.Decide(ctx, v.Revision, d); err != nil {
		t.Fatal("duplicate", err)
	}
	if next := reviews(t, admin); len(next.Records) != 1 || next.Revision != v.Revision {
		t.Fatal("non-idempotent duplicate")
	}
	if err := worker.Claim(ctx, v.Revision, work, "worker", nil); err != nil {
		t.Fatal(err)
	}
	v = reviews(t, worker)
	if v.Tasks[work.Bead].Version != d.Seen {
		t.Fatal("claim changed reviewed content")
	}
	if err := worker.Update(ctx, v.Revision, work, Edit{Status: ptr("closed")}); err == nil {
		t.Fatal("start used for close")
	}
	finish := approve(v, work.Bead)
	if err := admin.Decide(ctx, v.Revision, finish); err != nil {
		t.Fatal(err)
	}
	v = reviews(t, worker)
	if err := worker.Update(ctx, v.Revision, work, Edit{Title: ptr("different"), Status: ptr("closed")}); err == nil {
		t.Fatal("mixed bypass")
	}
	if err := worker.Update(ctx, v.Revision, work, Edit{Status: ptr("closed")}); err != nil {
		t.Fatal(err)
	}
	if err := worker.Update(ctx, read(t, worker).Revision, work, Edit{Status: ptr("open")}); err != nil {
		t.Fatal(err)
	}
	v = reviews(t, f.open().ForRequest(a, human))
	if len(v.Tasks[work.Bead].Pending) != 2 || v.Tasks[work.Bead].Version == d.Seen {
		t.Fatal("reopen reused approvals")
	}
	if err := admin.Decide(ctx, v.Revision, finish); !errors.Is(err, access.ErrStale) {
		t.Fatal("stale decision", err)
	}
	if err := worker.Update(ctx, v.Revision, work, Edit{Parent: &strand.BeadRef{}}); !errors.Is(err, access.ErrForbidden) {
		t.Fatal("unlink", err)
	}
	if err := admin.SyncGates(ctx); err != nil {
		t.Fatal(err)
	}
	after := read(t, plain)
	if node(t, after, "wg-manual").Status != "blocked" || string(after.Metadata["wg-manual"]) != string(initial.Metadata["wg-manual"]) {
		t.Fatal("manual data changed")
	}
	if err := os.WriteFile(plain.path(gateDir+"/state.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := worker.Update(ctx, read(t, plain).Revision, work, Edit{Title: ptr("bad")}); !errors.Is(err, gates.ErrAuthority) {
		t.Fatal("unsigned state", err)
	}
}

// Generated shape from strand's six pending sample workflow handoffs. No imported
// IDs, reports, databases, credentials or live review actions.
func TestTRACEReady(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := generate(t, "wg")
	issue := func(id, parent string, w strand.Workgraph) {
		w.ParentID = parent
		b, err := json.Marshal(map[string]any{"workgraph": w})
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"create", "--id=wg-" + id, "--title=" + id, "--metadata=" + string(b)}
		if w.ID != "" {
			args = append(args, "--type=epic")
		}
		f.run(args...)
	}
	member := func(id, parent string) {
		issue(id, parent, strand.Workgraph{Member: &strand.Session{ID: "session:" + id, Provider: "fixture"}})
	}
	root := strand.Workgraph{ID: "root", Flows: []strand.Flow{{From: "workgraph:check", To: "session:accept", Gate: "complete"}}}
	for _, src := range []string{"a", "b", "c", "d"} {
		root.Flows = append(root.Flows, strand.Flow{From: "workgraph:" + src, To: "workgraph:check", Entry: "wg-check-" + src, Gate: "approval"})
	}
	issue("root", "", root)
	issue("check", "root", strand.Workgraph{ID: "check"})
	member("accept", "root")
	for _, src := range []string{"a", "b", "c", "d"} {
		w := strand.Workgraph{ID: src}
		if src == "c" {
			w.Flows = []strand.Flow{{From: "workgraph:nested", To: "session:c1", Gate: "approval"}}
		}
		issue(src, "root", w)
		member(src+"1", src)
		member("check-"+src, "check")
	}
	issue("nested", "c", strand.Workgraph{ID: "nested"})
	member("n1", "nested")
	s := f.open()
	v := read(t, s)
	dst, source := ref(t, v, "wg-check-a"), ref(t, v, "wg-a1")
	if err := s.Claim(ctx, v.Revision, dst, "runner", map[string]strand.Verdict{"a": strand.VerdictApproved}); !errors.Is(err, ErrNotReady) {
		t.Fatal("forged map", err)
	}
	a := testAuthority()
	worker := s.ForRequest(a, access.Proof{Bearer: "agent"})
	admin := s.ForRequest(a, access.Proof{Cookie: "reviewer", CSRF: "csrf"})
	if err := admin.EnableGates(ctx, v.Revision, nil); err != nil {
		t.Fatal(err)
	}
	assertReady := func(want ...string) {
		t.Helper()
		g, err := strand.Read(ctx, f.dir)
		if err != nil {
			t.Fatal(err)
		}
		// Snapshot readers (including the web view) cannot verify the
		// private decisions. Exercise their blocked signal on pending work.
		export := g
		export.Nodes = nil
		for _, n := range g.Nodes {
			row := *n
			row.BDReady = nil
			export.Nodes = append(export.Nodes, &row)
		}
		unverified := strand.Evaluate(export, nil)
		var native, verified []string
		all := reviews(t, worker)
		for _, n := range g.Nodes {
			if n.Type == "epic" {
				continue
			}
			if !slices.Contains(want, n.ID) && (!unverified[n.ID].Blocked || n.Status != "blocked") {
				t.Fatalf("missing native/snapshot hold on %s", n.ID)
			}
			if *n.BDReady {
				native = append(native, n.ID)
			}
			if all.Tasks[n.ID].Readiness.Claimable {
				verified = append(verified, n.ID)
			}
		}
		slices.Sort(native)
		slices.Sort(verified)
		if !slices.Equal(native, want) || !slices.Equal(verified, want) {
			t.Fatalf("bd/st %v checked %v want %v", native, verified, want)
		}
	}
	free := []string{"wg-a1", "wg-b1", "wg-d1", "wg-n1"}
	assertReady(free...)
	author := s.ForRequest(a, access.Proof{Cookie: "author", CSRF: "csrf"})
	if err := author.Publish(ctx, read(t, s).Revision, source, result(source.Bead, "a")); err != nil {
		t.Fatal(err)
	}
	r := reviews(t, worker)
	d := approve(r, dst.Bead)
	if err := author.Decide(ctx, r.Revision, d); !errors.Is(err, gates.ErrSelf) {
		t.Fatal("publisher approval", err)
	}
	if err := admin.Decide(ctx, r.Revision, d); err != nil {
		t.Fatal(err)
	}
	assertReady("wg-a1", "wg-b1", "wg-check-a", "wg-d1", "wg-n1")
	calls := 0
	dispatch := func() error {
		return worker.Dispatch(ctx, read(t, s).Revision, dst, review.Handoff, func(v gates.Task) error {
			calls++
			if v.Inputs[source.Bead].Artifacts[0].OID != result(source.Bead, "a").Artifacts[0].OID {
				t.Fatal("wrong pins")
			}
			return nil
		})
	}
	if err := dispatch(); err != nil || calls != 1 {
		t.Fatal("authorized handoff", err)
	}
	if err := author.Publish(ctx, read(t, s).Revision, source, result(source.Bead, "b")); err != nil {
		t.Fatal(err)
	}
	assertReady(free...)
	if err := dispatch(); err == nil || calls != 1 {
		t.Fatal("stale handoff", err)
	}
	if err := admin.Decide(ctx, read(t, s).Revision, d); !errors.Is(err, access.ErrStale) {
		t.Fatal("old pins", err)
	}
}
