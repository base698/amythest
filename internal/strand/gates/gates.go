// Package gates reconstructs the review policy of a locked Strand project.
// State is owned by the store. No decision or identity comes from issue JSON.
package gates

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/review"
)

var (
	ErrAuthority = errors.New("strand: missing or invalid review authority")
	ErrSelf      = errors.New("strand: a contributor cannot decide their own work")
	ErrDecided   = errors.New("strand: conflicting decision for this revision")
)

// Authority is trusted service configuration, never request data. Key is
// private to the authority and must survive restarts. Grants returns a fresh
// snapshot. Confirm must verify and consume a human challenge for this exact
// action. Omit it where no such mechanism exists.
type Authority struct {
	Key      [32]byte
	Verifier access.Verifier
	Grants   func(project string) map[access.Identity][]access.Capability
	Confirm  func(context.Context, Challenge) error
}

type Challenge struct {
	Who       access.Identity
	Ref       strand.BeadRef
	Snapshot  string
	Operation string
	Digest    string
	Decision  Decision
}

// Decision is a proposal, without any caller-supplied authority.
type Decision struct {
	Gate    review.Gate
	Seen    string
	Verdict strand.Verdict
}

type Record struct {
	Decision
	By access.Identity
}

// State is the durable, authenticated part of the project. Generations
// distinguish even byte-identical retries of work after a reopen.
type State struct {
	Project      string
	Rules        []review.Rule
	Records      []Record
	Published    map[string]artifact.Manifest
	Generation   map[string]uint64
	Contributors map[string][]access.Identity
	Blocked      map[string]bool
}

func New(project string, rules []review.Rule) *State {
	return &State{Project: project, Rules: slices.Clone(rules), Published: map[string]artifact.Manifest{},
		Generation: map[string]uint64{}, Contributors: map[string][]access.Identity{}, Blocked: map[string]bool{}}
}

func (s *State) Contribute(id string, who access.Identity) {
	if who != "" && !slices.Contains(s.Contributors[id], who) {
		s.Contributors[id] = append(s.Contributors[id], who)
	}
}

// Task is the server's review view. A decision names the full gate and
// Version. Pending includes independent checkpoints, even for running work.
type Task struct {
	Version   string
	Pending   []review.Gate
	Manifest  *artifact.Manifest
	Inputs    map[string]artifact.Manifest // only the results covered by Version
	reviewers []access.Identity
	Readiness strand.Readiness
}

type Engine struct {
	Tasks        map[string]*Task
	Policy       *access.Policy
	state        *State
	authority    Authority
	contributors map[string]map[access.Identity]bool
}

func Digest(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b)), nil
}

// Build runs on the complete locked projection (including legacy parents).
// In particular no check uses the caller's view of a parent, result or status.
func Build(g strand.Graph, metadata map[string]json.RawMessage, state *State, a Authority) (*Engine, error) {
	if state == nil || state.Project != g.ProjectID || a.Verifier == nil || a.Grants == nil {
		return nil, ErrAuthority
	}
	e := &Engine{Tasks: map[string]*Task{}, Policy: access.New(a.Verifier), state: state, authority: a, contributors: map[string]map[access.Identity]bool{}}
	roles := a.Grants(g.ProjectID)
	for id, caps := range roles {
		if err := e.Policy.SetGrant(id, g.ProjectID, caps...); err != nil {
			return nil, err
		}
	}
	rules := review.New(access.Parents(g))
	index := indexGraph(g)
	for _, r := range state.Rules {
		if r.Scope == review.Edge && !index.prerequisite(r.Target, r.From) {
			return nil, fmt.Errorf("missing reviewed prerequisite %s -> %s", r.From, r.Target)
		}
		if err := rules.SetRule(review.Actor{}, r, true); err != nil {
			return nil, err
		}
	}
	// A graph approval is specific to the receiving task and source.
	// Legacy workgraph.approval and session fields are never evidence.
	for _, n := range g.Nodes {
		for _, f := range n.Handoffs {
			if from := index.approvalSource(f); from != "" {
				r := review.Rule{Scope: review.Edge, From: from, Target: n.ID, At: review.Handoff}
				if err := rules.SetRule(review.Actor{}, r, true); err != nil {
					return nil, err
				}
			}
		}
	}
	revs, err := e.versions(index, metadata)
	if err != nil {
		return nil, err
	}
	if err = e.Policy.SetProject(access.Project{Graph: g, Rules: rules, Revisions: revs, Published: state.Published}); err != nil {
		return nil, err
	}
	// Replay only exact approvals still backed by a live Review grant.
	// The exceptions exist only in this ephemeral policy. They never waive
	// another version or become durable review exceptions.
	for _, d := range state.Records {
		if d.Verdict != strand.VerdictApproved || revs[d.Gate.Task] != d.Seen ||
			!strings.HasPrefix(string(d.By), "user:") || !slices.Contains(roles[d.By], access.Review) ||
			e.contributors[d.Gate.Task][d.By] {
			continue
		}
		task := e.Tasks[d.Gate.Task]
		task.reviewers = append(task.reviewers, d.By)
		if err := rules.SetException(review.Actor{ID: string(d.By), VerifiedHuman: true}, d.Gate, true); err != nil {
			return nil, err
		}
	}
	for _, n := range g.Nodes {
		task := e.Tasks[n.ID]
		task.Version = revs[n.ID]
		if m, ok := state.Published[n.ID]; ok {
			task.Manifest = &m
		}
		for _, at := range []review.Checkpoint{review.Start, review.Spawn, review.Handoff, review.Complete} {
			result, err := rules.Check(n.ID, at)
			if err != nil {
				return nil, err
			}
			task.Pending = append(task.Pending, result.Pending...)
		}
		e.Tasks[n.ID] = task
	}
	e.readiness(g, index)
	return e, nil
}

// Independent prevents a reviewer from approving unassigned work and
// then taking it themselves, including through a different assignee label.
func (t *Task) Independent(actor, assignee string) error {
	for _, by := range t.reviewers {
		if string(by) == actor || string(by) == assignee || by == access.User(assignee) {
			return ErrSelf
		}
	}
	return nil
}

func (t *Task) Check(at review.Checkpoint) error {
	var pending []review.Gate
	for _, g := range t.Pending {
		if g.Rule.At == at {
			pending = append(pending, g)
		}
	}
	if len(pending) > 0 {
		return &access.HeldError{Result: review.Result{Pending: pending}}
	}
	return nil
}

// Confirm derives identity from a current login, checks CSRF and Review
// before prompting, then rechecks after the independent human step.
func (e *Engine) Confirm(ctx context.Context, p access.Proof, c Challenge) (review.Actor, error) {
	p.Confirmed = false
	if _, err := e.Policy.Authorize(p, c.Ref, access.Decide, time.Now()); !errors.Is(err, access.ErrUnconfirmed) {
		if err == nil {
			return review.Actor{}, access.ErrForbidden
		}
		return review.Actor{}, err
	}
	if e.authority.Confirm == nil {
		return review.Actor{}, access.ErrUnconfirmed
	}
	session, err := e.authority.Verifier.Verify(p.Cookie, time.Now())
	if err != nil {
		return review.Actor{}, access.ErrUnauthenticated
	}
	c.Who = access.User(session.User)
	if e.contributors[c.Ref.Bead][c.Who] {
		return review.Actor{}, ErrSelf
	}
	if err = e.authority.Confirm(ctx, c); err != nil {
		return review.Actor{}, errors.Join(access.ErrUnconfirmed, err)
	}
	p.Confirmed = true
	actor, err := e.Policy.Authorize(p, c.Ref, access.Decide, time.Now())
	if err != nil {
		return review.Actor{}, err
	}
	if actor.ID != string(c.Who) || !actor.VerifiedHuman {
		return review.Actor{}, access.ErrForbidden
	}
	return actor, nil
}

// Decide appends at most one decision per gate and version. Rejecting
// leaves the gate closed. A different decision needs a new revision.
func (e *Engine) Decide(ctx context.Context, p access.Proof, snapshot string, d Decision) (bool, error) {
	task := e.Tasks[d.Gate.Task]
	if task == nil {
		return false, access.ErrUnknown
	}
	if task.Version != d.Seen {
		return false, access.ErrStale
	}
	if d.Verdict != strand.VerdictApproved && d.Verdict != strand.VerdictRejected {
		return false, access.ErrForbidden
	}
	var prior *Record
	for i, r := range e.state.Records {
		if r.Gate == d.Gate && r.Seen == d.Seen {
			prior = &e.state.Records[i]
			break
		}
	}
	if prior == nil && !slices.Contains(task.Pending, d.Gate) {
		return false, access.ErrUnknown
	}
	ref := strand.BeadRef{Project: e.state.Project, Bead: d.Gate.Task}
	actor, err := e.Confirm(ctx, p, Challenge{Ref: ref, Snapshot: snapshot, Operation: "decide", Decision: d})
	if err != nil {
		return false, err
	}
	if prior != nil {
		if prior.By != access.Identity(actor.ID) || prior.Decision != d {
			return false, ErrDecided
		}
		return false, nil
	}
	if d.Verdict == strand.VerdictApproved {
		p.Confirmed = true
		if err := e.Policy.Approve(p, ref.Project, d.Gate, d.Seen, time.Now()); err != nil {
			return false, err
		}
	}
	e.state.Records = append(e.state.Records, Record{d, access.Identity(actor.ID)})
	return true, nil
}
