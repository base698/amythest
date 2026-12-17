package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/store"
)

func epic(id, parent string, flows ...strand.Flow) *strand.Node {
	return &strand.Node{ID: id, Title: id, Type: "epic", Status: "open", Parent: parent, Workgraph: &strand.Workgraph{ID: "g-" + id, Flows: flows}}
}

func task(id, parent string, needs ...string) *strand.Node {
	n := &strand.Node{ID: id, Title: id, Type: "task", Status: "open", Parent: parent, Workgraph: &strand.Workgraph{Member: &strand.Session{ID: "s-" + id}}}
	for _, need := range needs {
		n.Dependencies = append(n.Dependencies, strand.Dependency{Target: need, Type: "blocks"})
	}
	return n
}

func flow(from, to, entry, gate string) strand.Flow {
	return strand.Flow{From: "workgraph:g-" + from, To: "workgraph:g-" + to, Entry: entry, Gate: gate}
}

// handoffs: build feeds use and other separately, and deep feeds build's mid.
func handoffs(t *testing.T) *lab {
	l := newLab(t, nil,
		epic("root", "", flow("deep", "build", "mid", "approval"), flow("build", "check", "use", "approval"), flow("build", "check", "other", "approval")),
		epic("build", "root"), task("mid", "build"), epic("deep", "build"), task("deep1", "deep"),
		epic("check", "root"), task("use", "check"), task("other", "check"), task("after", "check", "use"))
	l.publish("mid", "agent", map[string]string{"report.html": "a", "old.txt": "c"})
	l.publish("deep1", "agent", map[string]string{"notes.md": "b"})
	return l
}

func beads(effects []Effect) (out []string) {
	for _, e := range effects {
		out = append(out, e.Bead)
	}
	return out
}

func equal(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want))) {
		t.Fatalf("%s: got %v want %v", what, got, want)
	}
}

func TestApprovalReleasesOneReceiver(t *testing.T) {
	l := handoffs(t)
	ann := l.as("ann")
	// Approved first, use still waits for the review further up.
	it, _ := l.item(ann, "use", review.Handoff)
	if it.State != NeedsYou || it.Source != "build" || len(it.Evidence) == 0 || it.Evidence[0].Bead != "use" || it.Changes.Basis != First ||
		!slices.Equal(it.Actions, []Action{Approve, Reject, RequestChanges}) || it.Unavailable[TakeOver] != Held {
		t.Fatalf("%+v", it)
	}
	equal(t, "releases", beads(it.Impact.Releases))
	equal(t, "held", beads(it.Impact.Held), "use", "after")
	if it.Impact.Starts != "" {
		t.Fatal("predicted a start of a held bead")
	}
	_, out := l.decide(ann, "use", review.Handoff, Approve, "")
	if !out.Decision.Current || len(out.Released) != 0 || out.Started != nil || len(l.starts) != 0 {
		t.Fatalf("%+v", out)
	}
	// This releases both, and starts only the bead that was reviewed.
	it, _ = l.item(ann, "mid", review.Handoff)
	equal(t, "releases", beads(it.Impact.Releases), "mid", "use")
	if it.Impact.Starts != "mid" || !slices.Contains(it.Impact.LapsesWhenClosed, "deep1") {
		t.Fatalf("%+v", it.Impact)
	}
	req, out := l.decide(ann, "mid", review.Handoff, Approve, "Looks right")
	equal(t, "released", out.Released, "mid", "use")
	if out.Started == nil || out.Started.Bead != "mid" || out.Started.State != "started" || len(l.starts) != 1 || l.starts[0].Bead.Bead != "mid" {
		t.Fatalf("%+v %v", out, l.starts)
	}
	if l.node("other").Status != "blocked" || l.node("after").Status != "open" {
		t.Fatal("decision crossed to a sibling")
	}
	// A retry returns the same thing, though its revision is old by now.
	for range 2 {
		again, err := ann.Decide(t.Context(), req)
		if err != nil || !again.Replayed || !reflect.DeepEqual(again.Decision, out.Decision) || !reflect.DeepEqual(again.Started, out.Started) {
			t.Fatalf("%+v %v", again, err)
		}
	}
	if len(l.starts) != 1 || len(l.state.Records) != 2 {
		t.Fatal("retry repeated something")
	}
	for _, change := range []func(*Request){
		func(r *Request) { r.Action = Reject }, func(r *Request) { r.Action, r.Note = RequestChanges, "Redo" }, func(r *Request) { r.Note = "other" },
	} {
		next := req
		change(&next)
		_, err := ann.Decide(t.Context(), next)
		must(t, err, gates.ErrDecided)
	}
	_, err := l.as("bob").Decide(t.Context(), req)
	must(t, err, gates.ErrDecided)
	q := l.queue(ann)
	if len(q.History) != 2 || q.History[1].Note != "Looks right" || q.History[1].By != access.User("ann") || q.History[1].At.IsZero() || !q.History[1].Current {
		t.Fatalf("%+v", q.History)
	}
}

func TestDoubleSubmitStartsOnce(t *testing.T) {
	rules := []review.Rule{{Scope: review.Bead, Target: "a", At: review.Start}, {Scope: review.Bead, Target: "a", At: review.Spawn}}
	l := newLab(t, rules, task("a", ""))
	ann, bob := l.as("ann"), l.as("bob")
	first, out := l.decide(ann, "a", review.Start, Approve, "")
	equal(t, "released", out.Released, "a")
	if out.Started != nil {
		t.Fatal("started with a spawn review open")
	}
	req := l.confirm(bob, l.request(bob, "a", review.Spawn, Approve, ""))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if out, err := bob.Decide(context.Background(), req); err != nil || out.Started == nil {
				t.Error(out, err)
			}
		})
		wg.Go(func() {
			if out, err := ann.Decide(context.Background(), first); err != nil || out.Started != nil {
				t.Error("an earlier approval claimed the start", out, err)
			}
		})
	}
	wg.Wait()
	if len(l.starts) > 1 || len(l.state.Records) != 2 {
		t.Fatal(l.starts, l.state.Records)
	}
}

func TestFailedStartIsNotRepeated(t *testing.T) {
	l := newLab(t, []review.Rule{{Scope: review.Bead, Target: "a", At: review.Start}}, task("a", ""))
	calls := 0
	l.start = func(context.Context, Release) error { calls++; return errors.New("timed out") }
	ann := l.as("ann")
	req, out := l.decide(ann, "a", review.Start, Approve, "")
	again, err := ann.Decide(t.Context(), req)
	if err != nil || calls != 1 || out.Started.State != "unknown" || again.Started.State != "unknown" {
		t.Fatal(calls, out.Started, again.Started, err)
	}
	// Without a starter, nothing claims to have been started.
	l = newLab(t, []review.Rule{{Scope: review.Bead, Target: "a", At: review.Start}}, task("a", ""))
	l.start = nil
	if it, _ := l.item(l.as("ann"), "a", review.Start); it.Impact.Starts != "" {
		t.Fatal("predicted a start")
	}
	if _, out := l.decide(l.as("ann"), "a", review.Start, Approve, ""); out.Started != nil {
		t.Fatal(out.Started)
	}
}

// The store can record a decision and still fail to reopen the bead.
func TestInterruptedDecision(t *testing.T) {
	l := newLab(t, []review.Rule{{Scope: review.Bead, Target: "a", At: review.Start}}, task("a", ""))
	ann := l.as("ann")
	req := l.confirm(ann, l.request(ann, "a", review.Start, Approve, "Go"))
	l.late = errors.New("bd failed")
	if _, err := ann.Decide(t.Context(), req); !errors.Is(err, l.late) || len(l.starts) != 0 {
		t.Fatal(err, l.starts)
	}
	l.late = nil
	// It counts, but the bead isn't open yet, so nothing starts.
	out, err := ann.Decide(t.Context(), req)
	if err != nil || !out.Replayed || !out.Decision.Current || out.Decision.Note != "Go" || out.Started != nil {
		t.Fatalf("%+v %v", out, err)
	}
	l.project() // store.SyncGates
	for range 2 {
		if out, err = ann.Decide(t.Context(), req); err != nil || out.Started == nil {
			t.Fatalf("%+v %v", out, err)
		}
	}
	if len(l.starts) != 1 || len(l.state.Records) != 1 {
		t.Fatal(l.starts, l.state.Records)
	}
}

func TestOnlyAPersonDecides(t *testing.T) {
	rules := []review.Rule{{Scope: review.Bead, Target: "a", At: review.Start}, {Scope: review.Bead, Target: "b", At: review.Start}}
	l := newLab(t, rules, task("a", ""), task("b", ""))
	ann := l.as("ann")
	// Neither looking nor asking decides anything, and old approval and review
	// metadata is not a decision.
	l.node("a").Workgraph.Member.Review = "approved"
	before := l.revision()
	req := l.request(ann, "a", review.Start, Approve, "")
	asked := l.confirm(ann, req)
	l.queue(ann)
	if l.revision() != before || len(l.state.Records) != 0 {
		t.Fatal("a read or a prompt changed the project")
	}
	if files, _ := os.ReadDir(l.dir); len(files) != 0 {
		t.Fatal("a read or a prompt wrote to the log")
	}
	c := l.ask.asked[0]
	if c.Who != access.User("ann") || c.Ref != (strand.BeadRef{Project: "p", Bead: "a"}) || c.Snapshot != before || c.Operation != "decide" ||
		c.Digest == "" || c.Decision.Seen == "" || c.Decision.Verdict != strand.VerdictApproved {
		t.Fatalf("%+v", c)
	}
	_, err := ann.Decide(t.Context(), req)
	must(t, err, access.ErrUnconfirmed)
	for name, change := range map[string]func(*Request){
		"action": func(r *Request) { r.Action = Reject },
		"note":   func(r *Request) { r.Note = "changed" },
		"bead":   func(r *Request) { r.Review = l.request(ann, "b", review.Start, Approve, "").Review },
		"answer": func(r *Request) { r.Confirmation = "true" },
	} {
		next := asked
		change(&next)
		if _, err := ann.Decide(t.Context(), next); !errors.Is(err, access.ErrUnconfirmed) {
			t.Fatal(name, err)
		}
	}
	_, err = l.as("bob").Decide(t.Context(), asked)
	must(t, err, access.ErrUnconfirmed)

	readonly := l.as("ann", func(s *Service, _ *access.Proof) { s.Ceremony = nil })
	if it, _ := l.item(readonly, "a", review.Start); len(it.Actions) != 0 || it.Unavailable[Approve] != NoConfirmation || it.Unavailable[TakeOver] != NoConfirmation {
		t.Fatalf("%+v", it)
	}
	_, err = readonly.Decide(t.Context(), asked)
	refused(t, err, NoConfirmation)
	_, err = readonly.Begin(t.Context(), req)
	refused(t, err, NoConfirmation)

	// The store judges the transport itself.
	for _, tc := range []struct {
		proof access.Proof
		want  error
	}{
		{access.Proof{Bearer: "agent", Cookie: "ann", CSRF: "csrf", Confirmed: true}, access.ErrForbidden},
		{access.Proof{Cookie: "ann", Confirmed: true}, access.ErrForbidden},
		{access.Proof{Cookie: "ann", CSRF: "wrong"}, access.ErrForbidden},
		{access.Proof{Cookie: "gone", CSRF: "csrf"}, access.ErrUnauthenticated},
	} {
		s := l.as("ann", func(_ *Service, p *access.Proof) { *p = tc.proof })
		_, err := s.Decide(t.Context(), asked)
		must(t, err, tc.want)
		_, err = s.Begin(t.Context(), req)
		must(t, err, tc.want)
	}
	if len(l.state.Records) != 0 || len(l.starts) != 0 {
		t.Fatal("recorded an unconfirmed decision")
	}
	if _, err = ann.Decide(t.Context(), asked); err != nil {
		t.Fatal(err)
	}
}

func TestStaleEvidence(t *testing.T) {
	l := handoffs(t)
	ann := l.as("ann")
	asked := l.confirm(ann, l.request(ann, "use", review.Handoff, Approve, ""))
	// An unrelated edit moves the project but not the version.
	it, _ := l.item(ann, "use", review.Handoff)
	l.node("after").Title = "Renamed"
	if next, _ := l.item(ann, "use", review.Handoff); next.Review != it.Review {
		t.Fatal("unrelated edit changed the version")
	}
	_, err := ann.Decide(t.Context(), asked)
	must(t, err, store.ErrStale)
	l.publish("mid", "agent", map[string]string{"report.html": "d"})
	_, err = ann.Decide(t.Context(), asked)
	must(t, err, store.ErrStale)
	// Not even with a fresh revision.
	asked.Revision = l.revision()
	_, err = ann.Decide(t.Context(), asked)
	must(t, err, access.ErrStale)
	// The project can also move while the person answers.
	asked = l.confirm(ann, l.request(ann, "use", review.Handoff, Approve, ""))
	l.node("mid").Description = "Rewritten"
	_, err = ann.Decide(t.Context(), asked)
	must(t, err, store.ErrStale)
	if len(l.state.Records) != 0 || len(l.starts) != 0 {
		t.Fatal("stale decision recorded")
	}
}

func TestChangedEvidence(t *testing.T) {
	l := handoffs(t)
	ann := l.as("ann")
	if _, err := ann.Begin(t.Context(), l.request(ann, "use", review.Handoff, RequestChanges, " ")); !errors.Is(err, ErrInvalid) {
		t.Fatal("no note", err)
	}
	_, out := l.decide(ann, "use", review.Handoff, RequestChanges, "Add the numbers")
	if out.Decision.Action != RequestChanges || !out.Decision.Current || len(out.Released) != 0 || out.Started != nil {
		t.Fatalf("%+v", out)
	}
	it, _ := l.item(ann, "use", review.Handoff)
	if it.State != ChangesRequested || len(it.Actions) != 0 || it.Unavailable[Approve] != Decided || it.Decision.Note != "Add the numbers" {
		t.Fatalf("%+v", it)
	}
	_, err := ann.Begin(t.Context(), l.request(ann, "use", review.Handoff, Approve, ""))
	refused(t, err, Decided)

	l.node("mid").Acceptance = "With numbers"
	l.publish("mid", "agent", map[string]string{"report.html": "d", "data.csv": "e"})
	l.node("deep1").Status = "closed"
	it, _ = l.item(ann, "use", review.Handoff)
	want := []Change{
		{Bead: "deep1", Title: "deep1", What: []string{"closed"}},
		{Bead: "mid", Title: "mid", What: []string{"acceptance", "files"}, Files: []FileChange{{"data.csv", "added"}, {"old.txt", "removed"}, {"report.html", "changed"}}},
	}
	if it.State != NeedsYou || it.Changes.Basis != LastReview || it.Changes.Since.Note != "Add the numbers" || it.Changes.Since.Current ||
		it.Changes.Unexplained || !reflect.DeepEqual(it.Changes.Beads, want) {
		t.Fatalf("%+v", it.Changes)
	}
	// Reopening restores the same content, but it is new work.
	l.decide(ann, "use", review.Handoff, Reject, "")
	l.state.Generation["mid"]++
	if it, _ = l.item(ann, "use", review.Handoff); !it.Changes.Unexplained || it.Changes.Beads != nil || it.State != NeedsYou {
		t.Fatalf("%+v", it.Changes)
	}
	// A decision made without this log can't be compared.
	e, _ := l.build(func(context.Context, gates.Challenge) error { return nil })
	if _, err := e.Decide(t.Context(), access.Proof{Cookie: "bob", CSRF: "csrf"}, "x", it.decision(Reject)); err != nil {
		t.Fatal(err)
	}
	if it, _ = l.item(ann, "use", review.Handoff); it.State != Rejected || !it.Decision.At.IsZero() {
		t.Fatalf("%+v", it)
	}
	l.state.Generation["mid"]++
	if it, _ = l.item(ann, "use", review.Handoff); it.Changes.Basis != Unavailable || it.Changes.Since.By != access.User("bob") {
		t.Fatalf("%+v", it.Changes)
	}
}

func TestRevocation(t *testing.T) {
	rules := []review.Rule{{Scope: review.Bead, Target: "a", At: review.Start}}
	// The session ends while the person answers, after the ceremony passed.
	l := newLab(t, rules, task("a", ""))
	ann := l.as("ann")
	asked := l.confirm(ann, l.request(ann, "a", review.Start, Approve, ""))
	l.ask.before = func() { delete(l.logins, "ann") }
	_, err := ann.Decide(t.Context(), asked)
	must(t, err, access.ErrUnauthenticated)
	l.ask.before, l.logins["ann"] = nil, "ann"
	it, q := l.item(ann, "a", review.Start)
	if len(l.state.Records) != 0 || len(l.starts) != 0 || it.State != NeedsYou || len(q.History) != 0 {
		t.Fatal("revoked session decided")
	}
	// Losing Review cancels an approval that already counted.
	req, _ := l.decide(ann, "a", review.Start, Approve, "")
	l.grants[access.User("ann")] = []access.Capability{access.Read, access.Edit, access.Run}
	if _, err = l.as("ann").Queue(t.Context()); !errors.Is(err, access.ErrForbidden) {
		t.Fatal(err)
	}
	_, err = ann.Decide(t.Context(), req)
	must(t, err, access.ErrForbidden)
	it, _ = l.item(l.as("bob"), "a", review.Start)
	if it.State != Void || it.Decision.Current || it.Unavailable[Approve] != Decided {
		t.Fatalf("%+v", it)
	}
}

func TestEarlyReviews(t *testing.T) {
	rules := []review.Rule{{Scope: review.Subtree, Target: "root", At: review.Complete}, {Scope: review.Bead, Target: "b", At: review.Start}}
	l := newLab(t, rules, epic("root", ""), task("a", "root"), task("b", "root", "a"), &strand.Node{ID: "old", Type: "task", Status: "closed", Parent: "root"})
	ann := l.as("ann")
	for _, tc := range []struct {
		bead string
		at   review.Checkpoint
		want []string
	}{{"a", review.Complete, []string{"a"}}, {"b", review.Start, []string{"a"}}, {"b", review.Complete, []string{"a", "b"}}, {"root", review.Complete, []string{"a", "b"}}} {
		it, q := l.item(ann, tc.bead, tc.at)
		equal(t, tc.bead, it.WaitingOn, tc.want...)
		if it.State != Early || it.Unavailable[Approve] != TooEarly || slices.ContainsFunc(q.Items, func(it Item) bool { return it.Bead == "old" }) {
			t.Fatalf("%+v", it)
		}
		_, err := ann.Begin(t.Context(), l.request(ann, tc.bead, tc.at, Approve, ""))
		refused(t, err, TooEarly)
	}
	l.node("a").Status = "in_progress"
	if it, _ := l.item(ann, "a", review.Complete); it.State != NeedsYou || it.RequiredBy != "root" {
		t.Fatalf("%+v", it)
	}
	_, out := l.decide(ann, "a", review.Complete, Approve, "")
	if out.Started != nil || len(out.Released) != 0 || l.node("a").Status != "in_progress" {
		t.Fatal("approving a result closed or started something")
	}
}

func TestTakeOver(t *testing.T) {
	rules := []review.Rule{{Scope: review.Bead, Target: "a", At: review.Complete}, {Scope: review.Bead, Target: "b", At: review.Start}}
	l := newLab(t, rules, task("a", ""), task("b", "", "a"))
	l.node("a").Status, l.node("a").Assignee = "in_progress", "strand-run:1"
	if it, _ := l.item(l.as("ann"), "a", review.Complete); it.Unavailable[TakeOver] != Claimed {
		t.Fatal(it.Unavailable)
	}
	l.node("a").Status = "verify"
	// bob can review everything that ann no longer could.
	it, _ := l.item(l.as("ann"), "a", review.Complete)
	equal(t, "lost", it.Impact.CannotReview, "a", "b")
	if !slices.Contains(it.Actions, TakeOver) {
		t.Fatal(it.Unavailable)
	}
	l.grants[access.User("bob")] = []access.Capability{access.Read}
	ann := l.as("ann")
	req := l.request(ann, "a", review.Complete, TakeOver, "")
	_, err := ann.Begin(t.Context(), req)
	refused(t, err, OnlyReviewer)
	l.grants[access.User("bob")] = all()
	ann = l.as("ann")
	_, err = ann.Decide(t.Context(), req)
	must(t, err, access.ErrUnconfirmed)
	asked := l.confirm(ann, req)
	if c := l.ask.asked[0]; c.Operation != "take_over" || c.Digest == "" || c.Snapshot != req.Revision || c.Who != access.User("ann") {
		t.Fatalf("%+v", c)
	}
	out, err := ann.Decide(t.Context(), asked)
	if err != nil || l.node("a").Assignee != "ann" || out.Started != nil || len(l.state.Records) != 0 {
		t.Fatal(out, err)
	}
	if out, err = ann.Decide(t.Context(), asked); err != nil || !out.Replayed {
		t.Fatal(out, err)
	}
	it, q := l.item(ann, "a", review.Complete)
	if it.State != NeedsYou || it.Unavailable[Approve] != Contributor || it.Unavailable[TakeOver] != AlreadyYours ||
		len(q.History) != 1 || q.History[0].Action != TakeOver || !q.History[0].Current {
		t.Fatalf("%+v %+v", it, q.History)
	}
	if it, _ := l.item(l.as("bob"), "a", review.Complete); !slices.Contains(it.Actions, Approve) {
		t.Fatal(it.Unavailable)
	}
}

// The store knows contributors that no field shows any more.
func TestHiddenContributor(t *testing.T) {
	l := newLab(t, []review.Rule{{Scope: review.Bead, Target: "a", At: review.Start}}, task("a", ""))
	l.state.Contribute("a", access.User("ann"))
	ann := l.as("ann")
	_, err := ann.Begin(t.Context(), l.request(ann, "a", review.Start, Approve, ""))
	must(t, err, gates.ErrSelf)
}

func TestDamagedLog(t *testing.T) {
	l := newLab(t, []review.Rule{{Scope: review.Bead, Target: "a", At: review.Start}, {Scope: review.Bead, Target: "b", At: review.Start}}, task("a", ""), task("b", ""))
	ann := l.as("ann")
	req, _ := l.decide(ann, "a", review.Start, Reject, "No")
	other, _ := l.decide(ann, "b", review.Start, Reject, "Not this either")
	dir := ann.ledger().dir
	path := filepath.Join(dir, req.Review+".json")
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	swapped, _ := os.ReadFile(filepath.Join(dir, other.Review+".json"))
	var e envelope
	if err := json.Unmarshal(good, &e); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Replace(string(good), `"No"`, `"Yes"`, 1), string(swapped), "{}", ""} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := ann.Queue(t.Context())
		must(t, err, errLog)
		_, err = ann.Decide(t.Context(), req)
		must(t, err, errLog)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0700 {
		t.Fatal(st.Mode())
	}
}

func TestInvalidRequests(t *testing.T) {
	l := newLab(t, []review.Rule{{Scope: review.Bead, Target: "a", At: review.Start}}, task("a", ""))
	ann := l.as("ann")
	good := l.request(ann, "a", review.Start, Approve, "")
	for _, change := range []func(*Request){
		func(r *Request) { r.Action = "reviewed" }, func(r *Request) { r.Action = "" }, func(r *Request) { r.Revision = "" },
		func(r *Request) { r.Review = "" }, func(r *Request) { r.Note = strings.Repeat("x", MaxNote+1) }, func(r *Request) { r.Note = "\x1b[2J" },
	} {
		req := good
		change(&req)
		_, err := ann.Decide(t.Context(), req)
		must(t, err, ErrInvalid)
		_, err = ann.Begin(t.Context(), req)
		must(t, err, ErrInvalid)
	}
	good.ProjectID = "elsewhere"
	_, err := ann.Decide(t.Context(), good)
	must(t, err, access.ErrForbidden)
}

// Impact and coverage repeat private rules of the gates package. Compare both
// with the real engine on generated projects.
func TestMatchesGates(t *testing.T) {
	released := 0
	for seed := range uint64(300) {
		l := random(t, rand.New(rand.NewPCG(seed, 7)))
		p, err := l.as("ann").load(t.Context()) // compares readiness itself
		if err != nil {
			t.Fatal(seed, err)
		}
		for _, n := range l.nodes {
			title := n.Title
			n.Title += "!"
			e, _ := l.build(nil)
			n.Title = title
			for id, old := range p.tasks {
				covered := slices.ContainsFunc(p.covers(id), func(c cover) bool { return c.id == n.ID })
				if covered != (e.Tasks[id].Version != old.Version) {
					t.Fatalf("seed %d: %s covers %s = %v", seed, id, n.ID, covered)
				}
			}
			if n.Status == "closed" {
				continue
			}
			status := n.Status
			n.Status = "closed"
			e, _ = l.build(nil)
			n.Status = status
			for id, old := range p.tasks {
				covered := slices.ContainsFunc(p.covers(id), func(c cover) bool { return c.id == n.ID && c.closure })
				if covered != (e.Tasks[id].Version != old.Version) {
					t.Fatalf("seed %d: closing %s changes %s = %v", seed, n.ID, id, !covered)
				}
			}
		}
		for id, task := range p.tasks {
			for _, g := range task.Pending {
				want := p.impact(g)
				next := l.copy()
				next.state.Records = append(next.state.Records, gates.Record{By: access.User("bob"),
					Decision: gates.Decision{Gate: g, Seen: task.Version, Verdict: strand.VerdictApproved}})
				next.project()
				e, _ := next.build(nil)
				var got []string
				for other, was := range p.tasks {
					if was.Block() && !e.Tasks[other].Block() {
						got = append(got, other)
					}
				}
				equal(t, fmt.Sprintf("seed %d: approving %v on %s", seed, g.Rule, id), beads(want.Releases), got...)
				released += len(got)
				// Only the store knows which beads someone blocked by hand.
				byHand := func(id string) bool { return l.node(id).Status == "blocked" && !l.state.Blocked[id] }
				for _, r := range want.Releases {
					if r.MayStayBlocked != (l.node(r.Bead).Status == "blocked") || !byHand(r.Bead) && r.Ready != e.Tasks[r.Bead].Readiness.Claimable {
						t.Fatalf("seed %d: %s ready = %v, got %+v", seed, r.Bead, r.Ready, e.Tasks[r.Bead].Readiness)
					}
				}
				if s := want.Starts; s != "" && !byHand(s) && (s != id || !startable(next.node(s), e.Tasks[s].Readiness, e.Tasks[s].Pending)) {
					t.Fatalf("seed %d: wrong start %s", seed, s)
				}
			}
		}
	}
	if released < 100 {
		t.Fatal("too few releases to mean anything", released)
	}
}

func (l *lab) copy() *lab {
	next := &lab{T: l.T, grants: l.grants, logins: l.logins, dir: l.dir, ask: l.ask}
	raw, _ := json.Marshal(l.state)
	next.state = gates.New("p", nil)
	if err := json.Unmarshal(raw, next.state); err != nil {
		l.Fatal(err)
	}
	for _, n := range l.nodes {
		row := *n
		next.nodes = append(next.nodes, &row)
	}
	return next
}

func random(t *testing.T, r *rand.Rand) *lab {
	pick := func(s []string) string { return s[r.IntN(len(s))] }
	var epics, tasks []string
	var nodes []*strand.Node
	byID := map[string]*strand.Node{}
	add := func(n *strand.Node) {
		nodes = append(nodes, n)
		byID[n.ID] = n
	}
	for i := range 2 + r.IntN(4) {
		parent := ""
		if i > 0 && r.IntN(4) > 0 {
			parent = pick(epics)
		}
		id := fmt.Sprintf("e%d", i)
		n := epic(id, parent)
		if i > 0 && r.IntN(5) == 0 {
			n.Workgraph = nil // a plain epic
		}
		epics = append(epics, id)
		add(n)
	}
	for i := range 3 + r.IntN(6) {
		id := fmt.Sprintf("t%d", i)
		n := task(id, pick(epics))
		n.Status = pick([]string{"open", "open", "open", "blocked", "in_progress", "verify", "closed"})
		if len(tasks) > 0 && r.IntN(3) == 0 {
			n.Dependencies = []strand.Dependency{{Target: pick(tasks), Type: "blocks"}}
		}
		if r.IntN(4) == 0 {
			n.Assignee = "someone"
		}
		tasks = append(tasks, id)
		add(n)
	}
	for range r.IntN(6) {
		from, to := byID[pick(epics)], byID[pick(tasks)]
		rule := byID[pick(epics)]
		if from.Workgraph == nil || rule.Workgraph == nil {
			continue
		}
		f := strand.Flow{From: "workgraph:g-" + from.ID, To: "s-" + to.ID, Gate: pick([]string{"approval", "approval", "", "complete"})}
		if owner := byID[to.Parent]; owner.Workgraph != nil && r.IntN(3) > 0 {
			f.To, f.Entry = "workgraph:g-"+owner.ID, to.ID
		} else if r.IntN(3) == 0 {
			f.From = "s-" + pick(tasks)
		}
		rule.Workgraph.Flows = append(rule.Workgraph.Flows, f)
	}
	var rules []review.Rule
	at := []review.Checkpoint{review.Start, review.Start, review.Handoff, review.Spawn, review.Complete}
	for range r.IntN(5) {
		rule := review.Rule{Scope: review.Subtree, Target: pick(epics), At: at[r.IntN(len(at))]}
		if r.IntN(2) == 0 {
			rule.Scope, rule.Target = review.Bead, pick(tasks)
			if deps := byID[rule.Target].Dependencies; len(deps) > 0 && r.IntN(2) == 0 {
				rule.Scope, rule.From = review.Edge, deps[0].Target
			}
		}
		if !slices.Contains(rules, rule) {
			rules = append(rules, rule)
		}
	}
	return newLab(t, rules, nodes...)
}
