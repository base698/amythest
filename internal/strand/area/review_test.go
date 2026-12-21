package area

import (
	"errors"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

func TestReviewOnlyHolds(t *testing.T) {
	p := &Bead{Node: strand.Node{ID: "p", Status: "review"}}
	v := View{byID: map[string]*Bead{"p": p}}
	ready := map[string]strand.Readiness{"p": {}}
	b := &Bead{Node: strand.Node{Status: "open"}, AreaFields: strand.AreaFields{Level: "task"}}
	req := strand.Hold{Kind: strand.HoldPrerequisite, Source: "p", Detail: "review"}
	b.Holds = []strand.Hold{{Kind: strand.HoldNative}}
	if v.reviewOnly(b, ready) {
		t.Fatal("native hold alone")
	}
	b.Holds = append(b.Holds, req)
	if !v.reviewOnly(b, ready) {
		t.Fatal("missing submission path")
	}
	b.External = []strand.BeadRef{{Bead: p.ID}}
	if v.reviewOnly(b, ready) {
		t.Fatal("an external prerequisite cannot clear an unrelated native hold")
	}
	b.Holds = []strand.Hold{req}
	if !v.reviewOnly(b, ready) {
		t.Fatal("a cross-area review is valid without other holds")
	}
	b.External = nil
	for _, kind := range []strand.HoldKind{strand.HoldAncestor, strand.HoldHandoff, strand.HoldStatus, strand.HoldContainer, strand.HoldUnverified, strand.HoldDetached, "decision", "unknown"} {
		b.Holds = []strand.Hold{req, {Kind: kind}}
		if v.reviewOnly(b, ready) {
			t.Fatal("ignored hold", kind)
		}
	}
	b.Holds = []strand.Hold{req}
	for _, status := range []string{"backlog", "triage", "blocked", "deferred", "discarded", "closed"} {
		b.Status = status
		if v.reviewOnly(b, ready) {
			t.Fatal("ignored status", status)
		}
	}
	b.Status = "open"
	for _, status := range []string{"open", "in_progress", "discarded", "deferred", "blocked", "backlog"} {
		p.Status = status
		if v.reviewOnly(b, ready) {
			t.Fatal("ignored prerequisite status", status)
		}
	}
	p.Status = "review"
	p.Requests = []strand.AreaRequest{{State: "pending"}}
	if v.reviewOnly(b, ready) {
		t.Fatal("unresolved decision")
	}
	p.Requests = nil
	ready["p"] = strand.Readiness{Blocked: true}
	if v.reviewOnly(b, ready) {
		t.Fatal("blocked prerequisite")
	}
	delete(v.byID, "p")
	if v.reviewOnly(b, ready) {
		t.Fatal("missing prerequisite")
	}
}

func TestSubmitAlongsideReviewingPrerequisites(t *testing.T) {
	ctx, c, v, run := testCatalog(t)
	a := run(Change{Action: "new", Level: "area", Title: "Demo"})
	p := run(Change{Action: "new", Level: "project", Title: "Logs", Parent: a})
	task := func(title string) string { return run(Change{Action: "new", Level: "task", Title: title, Parent: p}) }
	proxy, ingest, logs, downstream := task("Proxy"), task("Ingest"), task("Logs"), task("Dashboard")
	for _, target := range []string{proxy, ingest} {
		run(Change{Action: "link", Kind: "blocks", Bead: logs, Target: target})
	}
	run(Change{Action: "link", Kind: "blocks", Bead: downstream, Target: logs})
	run(Change{Action: "comment", Bead: logs, Text: "First rows arrived"})
	run(Change{Action: "status", Bead: proxy, Status: "done"})
	agent := func(status string) error {
		next, err := c.Apply(ctx, "agent:demo", Change{Revision: v.Revision, Action: "status", Bead: logs, Status: status})
		if err == nil {
			*v = next
		}
		return err
	}
	if err := agent("done"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Ingest") {
		t.Fatal("open prerequisite did not block with a reason", err)
	}
	run(Change{Action: "status", Bead: ingest, Status: "review"})
	before := v.Find(logs)
	if before.Column != "blocked" || !before.ReviewOnly || before.Claimable {
		t.Fatal(before.Column, before.Holds)
	}
	if _, err := columnAction(before, "user", "review"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Apply(ctx, "agent:demo", Change{Revision: v.Revision, Action: "claim", Bead: logs, Session: "test"}); !errors.Is(err, store.ErrNotReady) {
		t.Fatal("allowed premature claim", err)
	}
	if err := agent("done"); err != nil {
		t.Fatal(err)
	}
	saved := v.Find(logs)
	if saved.Column != "review" || saved.Status != "review" || !saved.ReviewOnly || saved.Claimable || saved.ManualReason == "" ||
		saved.Versions.Discussion != before.Versions.Discussion || saved.Versions.Relationships != before.Versions.Relationships ||
		v.Find(p).Blocked != 2 || v.Find(downstream).Claimable {
		t.Fatal("unexpected review projection", saved, v.Find(p).Blocked)
	}
	runner := RunnerStore{Catalog: c, Project: saved.Area}
	if _, r, err := runner.AreaSnapshot(ctx); err != nil || !r[logs].Blocked || r[logs].Claimable {
		t.Fatal("runner lost holds", err)
	}
	if !v.ProjectedCard(saved).Blocked {
		t.Fatal("board lost holds")
	}
	for _, change := range []Change{{Action: "column", Status: "done"}, {Action: "close"}, {Action: "status", Status: "close"}} {
		change.Revision, change.Bead = v.Revision, logs
		if _, err := c.Apply(ctx, "user", change); !errors.Is(err, ErrInvalid) {
			t.Fatal("early close", change, err)
		}
	}
	run(Change{Action: "status", Bead: proxy, Status: "close"})
	if err := agent("close"); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Ingest") {
		t.Fatal("ignored remaining prerequisite", err)
	}
	run(Change{Action: "status", Bead: ingest, Status: "ready"})
	if b := v.Find(logs); b.Column != "blocked" || b.ReviewOnly || b.Status != "review" {
		t.Fatal("reopened prerequisite", b)
	}
	run(Change{Action: "status", Bead: ingest, Status: "done"})
	if v.Find(logs).Column != "review" {
		t.Fatal("lost review")
	}
	run(Change{Action: "status", Bead: ingest, Status: "close"})
	if b := v.Find(logs); b.ReviewOnly || b.ManualReason != "" || b.Column != "review" || v.Find(downstream).Claimable {
		t.Fatal("last prerequisite", b)
	}
	if err := agent("close"); err != nil || !v.Find(downstream).Claimable {
		t.Fatal("dependent should be released only after explicit close", err)
	}
}
