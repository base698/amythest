package access

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/review"
)

var _ Verifier = (*auth.Manager)(nil)

var now = time.Unix(1_000_000, 0)

// logins is an in-memory stand-in for auth.Manager with made-up secrets.
type logins struct {
	sessions map[string]auth.Session
	tokens   map[string]auth.Credential
}

func (l logins) Verify(token string, at time.Time) (auth.Session, error) {
	s, ok := l.sessions[token]
	if !ok || at.Unix() >= s.Exp {
		return auth.Session{}, auth.ErrInvalidSession
	}
	return s, nil
}

func (l logins) Credential(token string, at time.Time) (auth.Credential, error) {
	c, ok := l.tokens[token]
	if !ok || at.Unix() >= c.Expires {
		return auth.Credential{}, auth.ErrInvalidSession
	}
	return c, nil
}

var (
	everything = []Capability{Read, Edit, Run, Review}

	owner  = User("owner")
	worker = Client("worker")

	browser = Proof{Cookie: "cookie", CSRF: "csrf"}
	human   = Proof{Cookie: "cookie", CSRF: "csrf", Confirmed: true}
	cli     = Proof{Bearer: "worker-token"}
	mcp     = Proof{Bearer: "worker-token", MCP: true}

	task   = strand.BeadRef{Project: "alpha", Bead: "wg-task"}
	target = review.Rule{Scope: review.Subtree, Target: "wg-root"}
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, what string, got, target error) {
	t.Helper()
	if !errors.Is(got, target) {
		t.Errorf("%s: got %v, want %v", what, got, target)
	}
}

func held(t *testing.T, what string, err error) {
	t.Helper()
	var h *HeldError
	if !errors.As(err, &h) {
		t.Errorf("%s: got %v, want a held review", what, err)
	}
}

// project reuses the same bead IDs and paths in every project, so only the
// project ID can tell them apart.
func project(t *testing.T, id, status string, rules ...review.Rule) Project {
	t.Helper()
	g, err := strand.Project([]*strand.Node{
		{ID: "wg-root", Type: "epic", Status: "open"},
		{ID: "wg-task", Type: "task", Status: status, Parent: "wg-root"},
	})
	must(t, err)
	g.ProjectID = id
	p := Project{
		Graph: g, Rules: review.New(Parents(g)), Revisions: map[string]string{"wg-task": "r1"},
		Published: map[string]artifact.Manifest{"wg-task": {
			Version: artifact.Version, Bead: "wg-task", Inputs: []string{},
			Artifacts: []artifact.Pointer{{
				Path: "report.html", OID: "sha256:" + strings.Repeat(id[:1], 64), Size: 1, Author: "worker",
			}},
		}},
	}
	for _, r := range rules {
		must(t, p.Rules.SetRule(review.Actor{ID: "client:worker"}, r, true))
	}
	return p
}

// setup serves alpha to the owner and one agent, and beta to another agent.
func setup(t *testing.T, alpha Project) (*Policy, logins) {
	t.Helper()
	l := logins{
		sessions: map[string]auth.Session{"cookie": {User: "owner", CSRF: "csrf", Exp: now.Unix() + 60}},
		tokens: map[string]auth.Credential{
			"worker-token": {ID: "worker", ClientID: "worker", Kind: "agent", Expires: now.Unix() + 60},
			"other-token":  {ID: "other", ClientID: "other", Kind: "agent", Expires: now.Unix() + 60},
		},
	}
	p := New(l)
	must(t, p.SetProject(alpha))
	must(t, p.SetProject(project(t, "beta", "open")))
	must(t, p.SetGrant(owner, "alpha", everything...))
	must(t, p.SetGrant(worker, "alpha", everything...))
	must(t, p.SetGrant(Client("other"), "beta", everything...))
	return p, l
}

func TestRevokedAndWrongProjectReads(t *testing.T) {
	beta := strand.BeadRef{Project: "beta", Bead: "wg-task"}
	missing := strand.BeadRef{Project: "gamma", Bead: "wg-task"}
	for name, proof := range map[string]Proof{"UI": browser, "CLI": cli, "MCP": mcp} {
		t.Run(name, func(t *testing.T) {
			p, l := setup(t, project(t, "alpha", "open"))
			reads := map[string]func(strand.BeadRef, time.Time) error{
				"bead": func(r strand.BeadRef, at time.Time) error {
					_, err := p.Authorize(proof, r, View, at)
					return err
				},
				"artifact": func(r strand.BeadRef, at time.Time) error {
					f, err := p.Artifact(proof, r, "report.html", at)
					if err == nil && f.OID != "sha256:"+strings.Repeat("a", 64) {
						t.Errorf("got another project's artifact %s", f.OID)
					}
					if err != nil && f.OID != "" {
						t.Errorf("a denied read returned %s", f.OID)
					}
					return err
				},
			}
			for what, read := range reads {
				must(t, read(task, now))
				want(t, what+" in another project", read(beta, now), ErrForbidden)
				want(t, what+" in an unknown project", read(missing, now), ErrForbidden)
				want(t, what+" after expiry", read(task, now.Add(time.Hour)), ErrUnauthenticated)
			}
			delete(l.sessions, "cookie")
			delete(l.tokens, "worker-token")
			for what, read := range reads {
				want(t, what+" after revocation", read(task, now), ErrUnauthenticated)
			}
			_, err := p.Authorize(Proof{Bearer: "other-token"}, beta, View, now)
			must(t, err) // revoking one client leaves others alone
		})
	}
}

func TestCredentialRules(t *testing.T) {
	p, l := setup(t, project(t, "alpha", "open"))
	view := func(proof Proof) error {
		_, err := p.Authorize(proof, task, View, now)
		return err
	}
	want(t, "nothing", view(Proof{}), ErrUnauthenticated)
	want(t, "cookie on MCP", view(Proof{Cookie: "cookie", CSRF: "csrf", MCP: true}), ErrUnauthenticated)
	want(t, "bad bearer with a good cookie", view(Proof{Bearer: "bad", Cookie: "cookie"}), ErrUnauthenticated)
	_, err := p.Authorize(Proof{Cookie: "cookie"}, task, Change, now)
	want(t, "edit without CSRF", err, ErrForbidden)
	l.sessions["blank"] = auth.Session{User: "owner", Exp: now.Unix() + 60}
	_, err = p.Authorize(Proof{Cookie: "blank"}, task, Change, now)
	want(t, "edit in a session with no CSRF token", err, ErrForbidden)

	// A replacement secret keeps the client's grants after the old one goes.
	delete(l.tokens, "worker-token")
	l.tokens["replacement"] = auth.Credential{ID: "new", ClientID: "worker", Kind: "agent", Expires: now.Unix() + 60}
	must(t, view(Proof{Bearer: "replacement"}))
	must(t, p.SetGrant(worker, "alpha"))
	want(t, "withdrawn grant", view(Proof{Bearer: "replacement"}), ErrForbidden)

	// The shared legacy token has no client ID, so it can't hold a grant.
	l.tokens["legacy"] = auth.Credential{Kind: "reader", Expires: now.Unix() + 60}
	want(t, "legacy token", view(Proof{Bearer: "legacy"}), ErrForbidden)
	l.tokens["namesake"] = auth.Credential{ClientID: "owner", Kind: "agent", Expires: now.Unix() + 60}
	want(t, "client named like the owner", view(Proof{Bearer: "namesake"}), ErrForbidden)
	if p.SetGrant(Client(" "), "alpha", Read) == nil || p.SetGrant(worker, "", Read) == nil ||
		p.SetGrant(worker, "alpha", "admin") == nil {
		t.Error("accepted an invalid grant")
	}
}

func TestCapabilitiesAreSeparate(t *testing.T) {
	needs := map[string]struct {
		do   Action
		need Capability
	}{
		"view": {View, Read}, "change": {Change, Edit}, "handoff": {Handoff, Edit}, "complete": {complete, Edit},
		"start": {start, Run}, "spawn": {Spawn, Run}, "decide": {Decide, Review}, "zero": {Action{}, "none"},
	}
	p, l := setup(t, project(t, "alpha", "open"))
	for kind, most := range map[string][]Capability{
		"browser": everything, "agent": {Read, Edit, Run}, "reader": {Read}, "collector": nil, "session": nil,
	} {
		proof, who := cli, worker
		if kind == "browser" {
			proof, who = human, owner
		} else {
			l.tokens["worker-token"] = auth.Credential{ClientID: "worker", Kind: kind, Expires: now.Unix() + 60}
		}
		for _, grant := range append([]Capability{""}, everything...) {
			caps := []Capability{grant}
			if grant == "" {
				caps = everything // the kind still limits a full grant
			}
			must(t, p.SetGrant(who, "alpha", caps...))
			for name, tc := range needs {
				allowed := false
				for _, c := range most {
					allowed = allowed || c == tc.need && (grant == "" || grant == c)
				}
				actor, err := p.Authorize(proof, task, tc.do, now)
				if (err == nil) != allowed {
					t.Errorf("%s granted %q, %s: got %v, want allowed=%t", kind, grant, name, err, allowed)
				}
				if actor.VerifiedHuman != (allowed && tc.need == Review) {
					t.Errorf("%s, %s: verified human = %t", kind, name, actor.VerifiedHuman)
				}
			}
		}
	}
}

func TestDirectRequestCannotBypassReview(t *testing.T) {
	first, last := target, target
	first.At, last.At = review.Start, review.Complete
	alpha := project(t, "alpha", "open", first, last)
	p, _ := setup(t, alpha)
	status := func(proof Proof, to string) error {
		_, err := p.AuthorizeStatus(proof, task, to, now)
		return err
	}
	approve := func(proof Proof, r review.Rule) error {
		return p.Approve(proof, "alpha", review.Gate{Task: "wg-task", Rule: r}, "r1", now)
	}
	// The script is like amy: it signed in with the password, so it has the
	// cookie and CSRF token but nobody confirmed anything.
	script := browser
	for name, proof := range map[string]Proof{"CLI": cli, "MCP": mcp, "script": script, "UI": human} {
		for _, to := range []string{"in_progress", "hooked", "verify", "closed"} {
			held(t, name+" to "+to, status(proof, to))
		}
		want(t, name+" to pinned", status(proof, "pinned"), ErrForbidden)
	}
	for name, proof := range map[string]Proof{"CLI": cli, "MCP": mcp} {
		forged := proof
		forged.Confirmed = true
		want(t, name+" approves itself", approve(forged, first), ErrForbidden)
		_, err := p.Authorize(forged, task, Decide, now)
		want(t, name+" moves the bead", err, ErrForbidden)
	}
	want(t, "script approves", approve(script, first), ErrUnconfirmed)
	want(t, "confirmed without CSRF", approve(Proof{Cookie: "cookie", Confirmed: true}, first), ErrForbidden)
	actor, err := p.Authorize(cli, task, Change, now)
	must(t, err)
	want(t, "agent drops the rule", alpha.Rules.SetRule(actor, first, false), review.ErrHumanRequired)
	held(t, "after every attempt", status(cli, "in_progress"))

	must(t, approve(human, first))
	must(t, status(cli, "in_progress"))
	held(t, "start approval used to finish", status(cli, "closed"))
	must(t, approve(human, last))
	must(t, status(cli, "closed"))

	must(t, p.SetGrant(owner, "alpha", Read, Edit, Run))
	held(t, "approver can no longer review", status(cli, "in_progress"))
	must(t, p.SetGrant(owner, "alpha", everything...))
	must(t, status(cli, "in_progress"))
	alpha.Revisions = map[string]string{"wg-task": "r2"}
	must(t, p.SetProject(alpha))
	held(t, "approval of an older revision", status(cli, "in_progress"))
	want(t, "approving what is no longer there", approve(human, first), ErrStale)
}

func TestApproveNeedsARealGateAndRevision(t *testing.T) {
	spawn := target
	spawn.At = review.Spawn
	alpha := project(t, "alpha", "open", spawn)
	p, _ := setup(t, alpha)
	gate := review.Gate{Task: "wg-task", Rule: spawn}
	absent := gate
	absent.Rule.At = review.Start
	want(t, "gate nobody asked for", p.Approve(human, "alpha", absent, "r1", now), ErrUnknown)
	want(t, "other project", p.Approve(human, "beta", gate, "r1", now), ErrForbidden)
	want(t, "unknown bead", p.Approve(human, "alpha", review.Gate{Task: "wg-x", Rule: spawn}, "r1", now), ErrUnknown)
	alpha.Revisions = nil
	must(t, p.SetProject(alpha))
	want(t, "bead with no revision", p.Approve(human, "alpha", gate, "", now), ErrStale)
	_, err := p.Authorize(cli, task, Spawn, now)
	held(t, "spawn", err)
}

func TestTakeoverKeepsOthersOut(t *testing.T) {
	alpha := project(t, "alpha", "in_progress")
	p, l := setup(t, alpha)
	l.tokens["impostor"] = auth.Credential{ClientID: "owner", Kind: "agent", Expires: now.Unix() + 60}
	must(t, p.SetGrant(Client("owner"), "alpha", everything...))
	actor, err := p.Authorize(human, task, Decide, now)
	must(t, err)
	must(t, alpha.Rules.SetTakeover(actor, "wg-task", true))
	for name, proof := range map[string]Proof{"agent": cli, "impostor": {Bearer: "impostor"}, "script": browser} {
		_, err := p.AuthorizeStatus(proof, task, "closed", now)
		held(t, name, err)
	}
	_, err = p.AuthorizeStatus(human, task, "closed", now)
	must(t, err)
}

func TestStatusCrossings(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		want     []Action
	}{
		{"open", "in_progress", []Action{start}},
		{"open", "verify", []Action{start}},
		{"open", "closed", []Action{start, complete}},
		{"", "closed", []Action{start, complete}},
		{"pinned", "closed", []Action{start, complete}},
		{"blocked", "in_progress", []Action{start}},
		{"hooked", "in_progress", []Action{Change}},
		{"in_progress", "verify", []Action{Change}},
		{"in_progress", "closed", []Action{complete}},
		{"verify", "in_progress", []Action{start}},
		{"verify", "closed", []Action{complete}},
		{"closed", "in_progress", []Action{start}},
		{"closed", "open", []Action{Change}},
		{"triage", "open", []Action{Change}},
	} {
		got, err := crossings(tc.from, tc.to)
		must(t, err)
		if len(got) != len(tc.want) || got[0] != tc.want[0] || got[len(got)-1] != tc.want[len(tc.want)-1] {
			t.Errorf("%q to %q = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}

func TestProjectsFailClosed(t *testing.T) {
	p, _ := setup(t, project(t, "alpha", "open"))
	_, err := p.Artifact(cli, task, "other.html", now)
	want(t, "unpublished path", err, ErrUnknown)
	bad := project(t, "alpha", "open")
	bad.Published = map[string]artifact.Manifest{"wg-root": bad.Published["wg-task"]}
	if p.SetProject(bad) == nil {
		t.Error("accepted another bead's manifest")
	}
	if p.SetProject(Project{Rules: review.New(nil)}) == nil || p.SetProject(Project{Graph: strand.Graph{ProjectID: "x"}}) == nil {
		t.Error("accepted a project with no ID or no rules")
	}

	// A bead whose parent isn't loaded might have lost an inherited review.
	g, err := strand.Project([]*strand.Node{{ID: "wg-task", Status: "open", Parent: "wg-gone"}})
	must(t, err)
	g.ProjectID = "alpha"
	must(t, p.SetProject(Project{Graph: g, Rules: review.New(Parents(g))}))
	if _, err := p.AuthorizeStatus(cli, task, "in_progress", now); err == nil {
		t.Error("started a bead with a missing parent")
	}
	if _, err := p.Authorize(cli, task, View, now); err != nil {
		t.Errorf("a missing parent blocked reading: %v", err)
	}
}
