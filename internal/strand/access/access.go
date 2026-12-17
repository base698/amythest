// Package access decides what a verified caller may do in one Strand project.
// It reuses Amythest's private login and revocable agent credentials, and adds
// project grants and review checks. State is in memory and nothing calls this
// yet. It is not safe for concurrent use.
package access

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/review"
)

var (
	ErrUnauthenticated = errors.New("sign in required")
	// ErrForbidden also covers unknown projects, so callers can't probe for them.
	ErrForbidden   = errors.New("not permitted in this project")
	ErrUnconfirmed = errors.New("human confirmation required")
	ErrUnknown     = errors.New("unknown reference")
	ErrStale       = errors.New("review covers another revision")
)

// HeldError stops a permitted caller at a review or takeover.
type HeldError struct{ review.Result }

func (e *HeldError) Error() string {
	if e.TakenOverBy != "" {
		return "taken over by " + e.TakenOverBy
	}
	return fmt.Sprintf("%d reviews pending", len(e.Pending))
}

// Capability is granted per project. None implies another.
type Capability string

const (
	Read   Capability = "read"
	Edit   Capability = "edit"
	Run    Capability = "run"    // start agents
	Review Capability = "review" // decide for a human
)

var browserCeiling = []Capability{Read, Edit, Run, Review}

// ceilings caps each credential kind, whatever its grants say. Existing reader
// tokens stay read-only and no token can review. The private guard restricts
// agent bearers to sync. Other kinds, including collector and session, get nothing.
var ceilings = map[string][]Capability{
	"reader": {Read},
	"agent":  {Read, Edit, Run},
}

// Action is something a caller asks to do to one bead. The zero value is
// never permitted. Status writes go through AuthorizeStatus instead.
type Action struct {
	needs Capability
	at    review.Checkpoint
}

var (
	View    = Action{needs: Read}
	Change  = Action{needs: Edit} // fields, comments, added review requirements
	Spawn   = Action{needs: Run, at: review.Spawn}
	Handoff = Action{needs: Edit, at: review.Handoff} // checked on the receiving bead
	// Decide covers every change that could loosen a review: waivers, takeovers,
	// removed requirements, and moving, unlinking, archiving or deleting a bead.
	Decide = Action{needs: Review}

	start    = Action{needs: Run, at: review.Start}
	complete = Action{needs: Edit, at: review.Complete}
)

// Identity names a person or an agent client. The two never overlap.
type Identity string

func identity(kind, id string) Identity {
	if strings.TrimSpace(id) == "" {
		return ""
	}
	return Identity(kind + ":" + id)
}

// User is the private login's username.
func User(name string) Identity { return identity("user", name) }

// Client is a credential's ClientID, which survives token replacement.
func Client(id string) Identity { return identity("client", id) }

// Verifier checks secrets against the current store. *auth.Manager is one.
type Verifier interface {
	Verify(token string, now time.Time) (auth.Session, error)
	Credential(token string, now time.Time) (auth.Credential, error)
}

// Proof is what the server took from one request's headers and route. Never
// fill it from a body, and never reuse it for a later request.
type Proof struct {
	Bearer string // takes precedence, with no fallback to the cookie
	Cookie string
	CSRF   string
	MCP    bool // the request arrived on /mcp, which accepts only a bearer
	// Confirmed means the server just verified a human step for this exact
	// decision. A session isn't enough, because amy holds one too.
	Confirmed bool
}

// Project is the server's own view of a Beads project, never a client's.
type Project struct {
	Graph strand.Graph
	Rules *review.Policy // built from Parents(Graph)
	// Revisions identifies the content and artifacts that a review of each bead
	// covers. A bead without one can't be approved.
	Revisions map[string]string
	Published map[string]artifact.Manifest // by bead
}

// Parents returns the containment links for review.New. A parent missing from
// the graph stays in place, so checks below it fail instead of losing rules.
func Parents(g strand.Graph) map[string]string {
	out := make(map[string]string, len(g.Nodes))
	for _, n := range g.Nodes {
		out[n.ID] = n.Parent
	}
	return out
}

type grantKey struct {
	who     Identity
	project string
}

type approval struct {
	by       Identity
	revision string
}

type Policy struct {
	verifier  Verifier
	grants    map[grantKey][]Capability
	projects  map[string]Project
	approvals map[strand.BeadRef]map[review.Gate]approval
}

func New(v Verifier) *Policy {
	return &Policy{
		verifier: v, grants: map[grantKey][]Capability{}, projects: map[string]Project{},
		approvals: map[strand.BeadRef]map[review.Gate]approval{},
	}
}

// SetGrant replaces an identity's capabilities in a project. None removes it.
// It checks no caller. Expose it only through the owner's access settings.
func (p *Policy) SetGrant(who Identity, project string, caps ...Capability) error {
	if who == "" || strings.TrimSpace(project) == "" {
		return errors.New("a grant needs an identity and a project")
	}
	for _, c := range caps {
		if !slices.Contains(browserCeiling, c) {
			return fmt.Errorf("unknown capability %q", c)
		}
	}
	p.grants[grantKey{who, project}] = slices.Clone(caps)
	return nil
}

// SetProject adds or refreshes a project. Approvals are kept, but count only
// while their revision is current.
func (p *Policy) SetProject(next Project) error {
	if strings.TrimSpace(next.Graph.ProjectID) == "" || next.Rules == nil {
		return errors.New("a project needs a verified ID and review rules")
	}
	for bead, m := range next.Published {
		if err := m.Validate(); err != nil {
			return fmt.Errorf("artifacts of %q: %w", bead, err)
		}
		if m.Bead != "" && m.Bead != bead {
			return fmt.Errorf("artifacts of %q name bead %q", bead, m.Bead)
		}
	}
	next.Revisions, next.Published = maps.Clone(next.Revisions), maps.Clone(next.Published)
	p.projects[next.Graph.ProjectID] = next
	return nil
}

type caller struct {
	id        Identity
	ceiling   []Capability
	confirmed bool
}

// authenticate asks the store every time, so a revoked secret fails at once.
func (p *Policy) authenticate(proof Proof, do Action, now time.Time) (caller, error) {
	if proof.Bearer != "" {
		c, err := p.verifier.Credential(proof.Bearer, now)
		if err != nil {
			return caller{}, ErrUnauthenticated
		}
		return caller{id: Client(c.ClientID), ceiling: ceilings[c.Kind]}, nil
	}
	if proof.MCP || proof.Cookie == "" {
		return caller{}, ErrUnauthenticated
	}
	s, err := p.verifier.Verify(proof.Cookie, now)
	if err != nil {
		return caller{}, ErrUnauthenticated
	}
	if do.needs != Read && (s.CSRF == "" || subtle.ConstantTimeCompare([]byte(proof.CSRF), []byte(s.CSRF)) != 1) {
		return caller{}, ErrForbidden
	}
	return caller{id: User(s.User), ceiling: browserCeiling, confirmed: proof.Confirmed}, nil
}

// Authorize checks one action on one bead and returns who to record. Only
// Decide returns a verified human. Call it again in the write that follows.
func (p *Policy) Authorize(proof Proof, ref strand.BeadRef, do Action, now time.Time) (review.Actor, error) {
	who, err := p.authenticate(proof, do, now)
	if err != nil {
		return review.Actor{}, err
	}
	project, ok := p.projects[ref.Project]
	if !ok || !slices.Contains(who.ceiling, do.needs) || !p.granted(who.id, ref.Project, do.needs) {
		return review.Actor{}, ErrForbidden
	}
	if do.needs == Review && !who.confirmed {
		return review.Actor{}, ErrUnconfirmed
	}
	if _, err := project.Graph.Ref(ref.Bead); err != nil {
		return review.Actor{}, fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	if do.at != "" {
		held, err := project.Rules.Check(ref.Bead, do.at, p.current(ref, project)...)
		if err != nil {
			return review.Actor{}, err
		}
		// A takeover stops everyone except the person who holds it. Pending
		// reviews stop them too.
		holder := who.confirmed && held.TakenOverBy == string(who.id)
		if len(held.Pending) > 0 || held.TakenOverBy != "" && !holder {
			return review.Actor{}, &HeldError{held}
		}
	}
	return review.Actor{ID: string(who.id), VerifiedHuman: do.needs == Review}, nil
}

// AuthorizeStatus checks every checkpoint a status write crosses, starting
// from the server's recorded status. Closing a bead that never started crosses
// both, so a plain edit can't skip a review.
func (p *Policy) AuthorizeStatus(proof Proof, ref strand.BeadRef, to string, now time.Time) (review.Actor, error) {
	var from string
	for _, n := range p.projects[ref.Project].Graph.Nodes {
		if n.ID == ref.Bead {
			from = n.Status
		}
	}
	steps, err := crossings(from, to)
	if err != nil {
		return review.Actor{}, err
	}
	var actor review.Actor
	for _, do := range steps {
		if actor, err = p.Authorize(proof, ref, do, now); err != nil {
			return review.Actor{}, err
		}
	}
	return actor, nil
}

func crossings(from, to string) ([]Action, error) {
	working := func(s string) bool { return s == "in_progress" || s == "hooked" }
	started := working(from) || from == "verify" || from == "closed"
	var steps []Action
	switch to {
	case "open", "triage", "backlog", "blocked", "deferred":
	case "in_progress", "hooked":
		if !working(from) {
			steps = append(steps, start)
		}
	case "verify", "closed":
		if !started {
			steps = append(steps, start)
		}
		if to == "closed" && from != "closed" {
			steps = append(steps, complete)
		}
	default:
		// This includes pinned, which bd treats as a finished prerequisite.
		return nil, fmt.Errorf("%w: status %q", ErrForbidden, to)
	}
	if steps == nil {
		steps = []Action{Change}
	}
	return steps, nil
}

// Approve records a confirmed human's approval of one pending gate. Seen is
// the revision that person was shown.
func (p *Policy) Approve(proof Proof, project string, gate review.Gate, seen string, now time.Time) error {
	ref := strand.BeadRef{Project: project, Bead: gate.Task}
	actor, err := p.Authorize(proof, ref, Decide, now)
	if err != nil {
		return err
	}
	if rev := p.projects[project].Revisions[gate.Task]; rev == "" || seen != rev {
		return ErrStale
	}
	required, err := p.projects[project].Rules.Check(gate.Task, gate.Rule.At)
	if err != nil {
		return err
	}
	if !slices.Contains(required.Pending, gate) {
		return fmt.Errorf("%w: no such review on %q", ErrUnknown, gate.Task)
	}
	if p.approvals[ref] == nil {
		p.approvals[ref] = map[review.Gate]approval{}
	}
	p.approvals[ref][gate] = approval{by: Identity(actor.ID), revision: seen}
	return nil
}

// Artifact authorizes reading one file that a bead published. The caller names
// a path, never a digest, so knowing a digest from elsewhere gives nothing.
func (p *Policy) Artifact(proof Proof, ref strand.BeadRef, path string, now time.Time) (artifact.Pointer, error) {
	if _, err := p.Authorize(proof, ref, View, now); err != nil {
		return artifact.Pointer{}, err
	}
	for _, f := range p.projects[ref.Project].Published[ref.Bead].Artifacts {
		if f.Path == path {
			f.Assets = slices.Clone(f.Assets)
			return f, nil
		}
	}
	return artifact.Pointer{}, fmt.Errorf("%w: artifact %q", ErrUnknown, path)
}

func (p *Policy) granted(who Identity, project string, c Capability) bool {
	return slices.Contains(p.grants[grantKey{who, project}], c)
}

// current returns approvals of this revision by people who can still review.
func (p *Policy) current(ref strand.BeadRef, project Project) []review.Approval {
	var out []review.Approval
	for gate, a := range p.approvals[ref] {
		if a.revision == project.Revisions[ref.Bead] && p.granted(a.by, ref.Project, Review) {
			out = append(out, review.Approval{Gate: gate, By: review.Actor{ID: string(a.by), VerifiedHuman: true}})
		}
	}
	return out
}
