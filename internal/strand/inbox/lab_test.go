package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/store"
)

// lab is a project in memory. Versions, approvals and readiness come from the
// real gates engine. Only bd's part, statuses and revisions, is imitated. The
// server's tests cover the same steps with a real store.
type lab struct {
	*testing.T
	mu     sync.Mutex
	nodes  []*strand.Node
	state  *gates.State
	grants map[access.Identity][]access.Capability
	logins map[string]string // cookie to user
	dir    string
	ask    *prompts
	starts []Release
	start  Start
	late   error // from Decide, after it recorded the decision
}

func (l *lab) Verify(cookie string, _ time.Time) (auth.Session, error) {
	if l.logins[cookie] == "" {
		return auth.Session{}, access.ErrUnauthenticated
	}
	return auth.Session{User: l.logins[cookie], CSRF: "csrf"}, nil
}

func (l *lab) Credential(token string, _ time.Time) (auth.Credential, error) {
	return auth.Credential{ClientID: token, Kind: "agent"}, nil
}

func all(caps ...access.Capability) []access.Capability {
	return append([]access.Capability{access.Read, access.Edit, access.Run, access.Review}, caps...)
}

func newLab(t *testing.T, rules []review.Rule, nodes ...*strand.Node) *lab {
	t.Helper()
	l := &lab{T: t, nodes: nodes, state: gates.New("p", rules), dir: t.TempDir(), ask: &prompts{},
		grants: map[access.Identity][]access.Capability{access.User("ann"): all(), access.User("bob"): all(), access.Client("agent"): all()},
		logins: map[string]string{"ann": "ann", "bob": "bob"}}
	l.start = func(_ context.Context, r Release) error { l.starts = append(l.starts, r); return nil }
	l.project()
	return l
}

func (l *lab) build(confirm Confirm) (*gates.Engine, strand.Graph) {
	l.Helper()
	status := map[string]string{}
	for _, n := range l.nodes {
		status[n.ID] = n.Status
	}
	meta := map[string]json.RawMessage{}
	for _, n := range l.nodes {
		ready := n.Status == "open" && !slices.ContainsFunc(n.Dependencies, func(d strand.Dependency) bool { return d.Type == "blocks" && status[d.Target] != "closed" })
		n.BDReady = &ready
		if n.Workgraph != nil {
			meta[n.ID], _ = json.Marshal(map[string]any{"workgraph": n.Workgraph})
		}
	}
	g, err := strand.Project(l.nodes)
	if err != nil {
		l.Fatal(err)
	}
	g.ProjectID = l.state.Project
	e, err := gates.Build(g, meta, l.state, gates.Authority{Key: [32]byte{1}, Verifier: l, Confirm: confirm,
		Grants: func(string) map[access.Identity][]access.Capability { return l.grants }})
	if err != nil {
		l.Fatal(err)
	}
	return e, g
}

// project blocks and reopens beads as store.projectBlocks does.
func (l *lab) project() {
	l.Helper()
	e, _ := l.build(nil)
	for _, n := range l.nodes {
		if n.Type == "epic" {
			continue
		}
		held := e.Tasks[n.ID].Block()
		if held && n.Status == "open" {
			n.Status, l.state.Blocked[n.ID] = "blocked", true
		} else if !held && l.state.Blocked[n.ID] && n.Status == "blocked" {
			n.Status = "open"
			delete(l.state.Blocked, n.ID)
		}
	}
}

func (l *lab) revision() string {
	l.build(nil) // refreshes bd's ready flags
	d, err := gates.Digest([]any{l.nodes, l.state})
	if err != nil {
		l.Fatal(err)
	}
	return d
}

func (l *lab) node(id string) *strand.Node {
	return l.nodes[slices.IndexFunc(l.nodes, func(n *strand.Node) bool { return n.ID == id })]
}

func (l *lab) publish(id, author string, files map[string]string) {
	l.Helper()
	m := artifact.Manifest{Version: artifact.Version, Bead: id, Inputs: []string{}, Artifacts: []artifact.Pointer{}}
	for _, path := range slices.Sorted(maps.Keys(files)) {
		m.Artifacts = append(m.Artifacts, artifact.Pointer{Path: path, OID: "sha256:" + strings.Repeat(files[path], 64), Size: 1, Author: author})
		m.Inputs = append(m.Inputs, path)
	}
	l.state.Published[id] = m
	l.state.Generation[id]++
	l.project()
}

// handle is one request's store.
type handle struct {
	*lab
	proof   access.Proof
	confirm Confirm
}

func (h handle) Reviews(context.Context) (store.Reviews, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, g := h.build(nil)
	ref, _ := g.Ref(g.Nodes[0].ID)
	if _, err := e.Policy.Authorize(h.proof, ref, access.View, time.Now()); err != nil {
		return store.Reviews{}, err
	}
	return store.Reviews{Revision: h.revision(), Tasks: e.Tasks, Records: slices.Clone(h.state.Records)}, nil
}

func (h handle) Read(context.Context) (store.Snapshot, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, g := h.build(nil)
	meta := map[string]json.RawMessage{}
	for _, n := range g.Nodes {
		if n.Workgraph != nil {
			meta[n.ID], _ = json.Marshal(map[string]any{"workgraph": n.Workgraph})
		}
	}
	return store.Snapshot{Graph: g, Revision: h.revision(), Metadata: meta}, nil
}

func (h handle) Decide(ctx context.Context, revision string, d gates.Decision) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if revision != h.revision() {
		return store.ErrStale
	}
	e, _ := h.build(h.confirm)
	changed, err := e.Decide(ctx, h.proof, revision, d)
	if err == nil && changed {
		if h.late != nil {
			return h.late
		}
		h.project()
	}
	return err
}

func (h handle) Claim(context.Context, string, strand.BeadRef, string, map[string]strand.Verdict) error {
	return errors.New("not in this lab")
}

func (h handle) Update(_ context.Context, revision string, ref strand.BeadRef, e store.Edit) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if revision != h.revision() {
		return store.ErrStale
	}
	n := h.node(ref.Bead)
	if n.Status == "in_progress" && n.Assignee != "" && n.Assignee != *e.Assignee {
		return errors.New("bd: cannot reassign a live claim")
	}
	n.Assignee = *e.Assignee
	h.state.Contribute(ref.Bead, access.User(*e.Assignee))
	return nil
}

func (l *lab) as(user string, change ...func(*Service, *access.Proof)) Service {
	proof := access.Proof{Cookie: user, CSRF: "csrf"}
	s := Service{Project: "p", User: user, Grants: l.grants, Dir: l.dir, Key: [32]byte{2}, Ceremony: l.ask, Start: l.start}
	for _, f := range change {
		f(&s, &proof)
	}
	s.Open = func(c Confirm) Store { return handle{l, proof, c} }
	return s
}

func (l *lab) queue(s Service) Queue {
	l.Helper()
	q, err := s.Queue(l.Context())
	if err != nil {
		l.Fatal(err)
	}
	return q
}

func (l *lab) item(s Service, bead string, at review.Checkpoint) (Item, Queue) {
	l.Helper()
	q := l.queue(s)
	i := slices.IndexFunc(q.Items, func(it Item) bool { return it.Bead == bead && it.Request == at })
	if i < 0 {
		l.Fatalf("no %s review on %s", at, bead)
	}
	return q.Items[i], q
}

func (l *lab) request(s Service, bead string, at review.Checkpoint, a Action, note string) Request {
	l.Helper()
	it, q := l.item(s, bead, at)
	return Request{ProjectID: "p", Revision: q.Revision, Review: it.Review, Action: a, Note: note}
}

// confirm asks the person and returns the request with their answer.
func (l *lab) confirm(s Service, req Request) Request {
	l.Helper()
	prompt, err := s.Begin(l.Context(), req)
	if err != nil {
		l.Fatal(err)
	}
	req.Confirmation = "yes " + prompt
	return req
}

func (l *lab) decide(s Service, bead string, at review.Checkpoint, a Action, note string) (Request, Result) {
	l.Helper()
	req := l.confirm(s, l.request(s, bead, at, a, note))
	out, err := s.Decide(l.Context(), req)
	if err != nil {
		l.Fatal(err)
	}
	return req, out
}

// prompts is a fixture. It stands in for a person, so it belongs only in tests.
type prompts struct {
	mu     sync.Mutex
	asked  []*gates.Challenge
	before func()
}

func (p *prompts) Begin(_ context.Context, c gates.Challenge) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = append(p.asked, &c)
	return fmt.Sprint(len(p.asked) - 1), nil
}

func (p *prompts) Finish(_ context.Context, c gates.Challenge, response string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, asked := range p.asked {
		if response == fmt.Sprint("yes ", i) && asked != nil && *asked == c {
			p.asked[i] = nil
			if p.before != nil {
				p.before()
			}
			return nil
		}
	}
	return errors.New("no such prompt")
}

func must(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) || err == nil {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func refused(t *testing.T, err error, why string) {
	t.Helper()
	var e *UnavailableError
	if !errors.As(err, &e) || e.Reason != why {
		t.Fatalf("got %v, want %s", err, why)
	}
}
