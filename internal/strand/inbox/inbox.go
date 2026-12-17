// Package inbox lists the reviews in one enrolled Strand project that need a
// person, and records what that person decides. The gates and store packages
// remain the only authority. A decision covers one gate at one version, and
// nothing here is an approval until the store has recorded it.
package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/store"
)

type Action string

const (
	Approve        Action = "approve"
	Reject         Action = "reject"
	RequestChanges Action = "request_changes"
	TakeOver       Action = "take_over"
)

var actions = []Action{Approve, Reject, RequestChanges, TakeOver}

func (a Action) verdict() strand.Verdict {
	if a == Approve {
		return strand.VerdictApproved
	}
	return strand.VerdictRejected
}

type State string

const (
	NeedsYou         State = "needs_you"
	Early            State = "early" // nothing to review yet, see Item.WaitingOn
	Rejected         State = "rejected"
	ChangesRequested State = "changes_requested"
	// Void is an approval of this version that doesn't count, because its
	// reviewer lost Review or worked on the bead. Only a new version helps.
	Void State = "void"
)

// Why an action is unavailable.
const (
	NoConfirmation = "no_confirmation" // the service can't verify a person
	Contributor    = "contributor"     // this person worked on what is reviewed
	TooEarly       = "too_early"
	Decided        = "decided" // this version already has a decision
	NoGrant        = "no_grant"
	Held           = "held"          // a review or prerequisite holds the bead
	Claimed        = "claimed"       // someone else is working on it
	OnlyReviewer   = "only_reviewer" // taking over would leave nobody to review
	AlreadyYours   = "already_yours"
)

// UnavailableError refuses an action that Queue lists as unavailable.
type UnavailableError struct {
	Action Action
	Reason string
}

func (e *UnavailableError) Error() string {
	return "strand: cannot " + string(e.Action) + ": " + e.Reason
}

var (
	ErrInvalid = errors.New("strand: invalid decision request")
	errModel   = errors.New("strand: inbox and store disagree about readiness")
	errPreview = errors.New("strand: preview only")
)

// Store is the part of a store.Store request handle that the inbox uses.
type Store interface {
	Reviews(context.Context) (store.Reviews, error)
	Read(context.Context) (store.Snapshot, error)
	Decide(ctx context.Context, revision string, d gates.Decision) error
	Claim(ctx context.Context, revision string, ref strand.BeadRef, assignee string, _ map[string]strand.Verdict) error
	Update(ctx context.Context, revision string, ref strand.BeadRef, edit store.Edit) error
}

// Confirm is gates.Authority.Confirm.
type Confirm func(context.Context, gates.Challenge) error

// Ceremony proves that a person agrees to one exact challenge. Agents can hold
// the owner's cookie and password, so neither is enough. The challenge's Digest
// covers the action and note, and Snapshot is the project revision.
type Ceremony interface {
	// Begin returns what the browser needs to ask the person. It confirms nothing.
	Begin(context.Context, gates.Challenge) (prompt string, err error)
	// Finish verifies and consumes the response. It must refuse a different
	// challenge, a second use and an expired prompt. It can run under the
	// project's write lock, so it must not wait for anyone or call the store.
	Finish(ctx context.Context, c gates.Challenge, response string) error
}

// Release is the one bead that an approval made ready to start.
type Release struct {
	ID       string // the same for every attempt to start this version
	Bead     strand.BeadRef
	Version  string
	Revision string
}

// Start asks for one agent on one released bead. A reviewer can't dispatch work
// on their own approval, so the callee must use its own identity and check the
// bead again, as store.Dispatch does. It is called at most once per version.
type Start func(context.Context, Release) error

// Service handles one request by one signed-in person.
type Service struct {
	Project string // verified project ID
	Root    string // optional exact root of a shared library, selected by the host
	User    string // from the verified session
	Grants  map[access.Identity][]access.Capability
	// Open returns a handle for this request whose authority uses confirm.
	Open     func(confirm Confirm) Store
	Dir      string   // private folder for the decision log
	Key      [32]byte // signs the log
	Ceremony Ceremony // nil makes the inbox read-only
	Start    Start    // nil starts nothing
}

func (s Service) who() access.Identity { return access.User(s.User) }

func (s Service) can(caps ...access.Capability) bool {
	have := s.Grants[s.who()]
	return s.who() != "" && !slices.ContainsFunc(caps, func(c access.Capability) bool { return !slices.Contains(have, c) })
}

// Item is one gate waiting on its bead's current version.
type Item struct {
	Review string `json:"review"` // identifies the project, gate and version
	Bead   string `json:"bead"`
	Title  string `json:"title"`
	Status string `json:"status"`
	// Request is the step that approval would allow.
	Request     review.Checkpoint `json:"request"`
	Source      string            `json:"source,omitempty"`      // whose result is handed over
	RequiredBy  string            `json:"required_by,omitempty"` // the epic, if the rule covers its subtree
	Version     string            `json:"version"`
	State       State             `json:"state"`
	WaitingOn   []string          `json:"waiting_on,omitempty"`
	Evidence    []Evidence        `json:"evidence"`
	Changes     Changes           `json:"changes"`
	Impact      Impact            `json:"impact"`
	Actions     []Action          `json:"actions"`
	Unavailable map[Action]string `json:"unavailable,omitempty"`
	Decision    *Past             `json:"decision,omitempty"` // on this version

	gate review.Gate
}

// Past is a recorded decision or takeover.
type Past struct {
	Review  string            `json:"review"`
	Bead    string            `json:"bead"`
	Request review.Checkpoint `json:"request"`
	Source  string            `json:"source,omitempty"`
	Version string            `json:"version"`
	Action  Action            `json:"action"`
	Note    string            `json:"note,omitempty"`
	By      access.Identity   `json:"by"`
	At      time.Time         `json:"at,omitzero"` // unknown if decided elsewhere
	Current bool              `json:"current"`     // still applies
}

type Queue struct {
	ProjectID string `json:"project_id"`
	Revision  string `json:"revision"`
	Items     []Item `json:"items"`
	History   []Past `json:"history"` // oldest first
}

// Queue never writes. Looking at a review, or at an agent's finished turn, is
// not a decision.
func (s Service) Queue(ctx context.Context) (Queue, error) {
	p, err := s.load(ctx)
	if err != nil {
		return Queue{}, err
	}
	out := Queue{ProjectID: s.Project, Revision: p.revision}
	if out.Items, err = p.items(); err != nil {
		return Queue{}, err
	}
	out.History, err = p.history()
	return out, err
}

// project is one consistent, authorized read.
type project struct {
	Service
	log      ledger
	revision string
	graph    strand.Graph
	metadata map[string]json.RawMessage
	tasks    map[string]*gates.Task
	records  []gates.Record
	index
}

func (s Service) load(ctx context.Context) (*project, error) {
	if !s.can(access.Read, access.Review) {
		return nil, access.ErrForbidden
	}
	// Use ReviewedSnapshot when supported (*store.Store) so enrollment, MAC,
	// reviews, and snapshot come from one lock and one bd pass instead of two.
	client := s.Open(nil)
	var (
		snap    store.Snapshot
		reviews store.Reviews
		err     error
	)
	if rs, ok := client.(interface {
		ReviewedSnapshot(context.Context) (store.Snapshot, store.Reviews, error)
	}); ok {
		snap, reviews, err = rs.ReviewedSnapshot(ctx)
	} else {
		reviews, err = client.Reviews(ctx)
		if err == nil {
			snap, err = client.Read(ctx)
		}
	}
	if err != nil {
		return nil, err
	}
	if s.Project == "" || snap.ProjectID != s.Project {
		return nil, access.ErrForbidden
	}
	if reviews.Revision == "" || reviews.Revision != snap.Revision {
		return nil, store.ErrStale
	}
	if s.Root != "" {
		sub, err := snap.Graph.Subtree(s.Root)
		if err != nil || len(sub.Nodes) == 0 || sub.Nodes[0].ID != s.Root || sub.Nodes[0].Parent != "" {
			return nil, access.ErrForbidden
		}
		snap.Graph = sub
		ids := map[string]bool{}
		for _, n := range sub.Nodes {
			ids[n.ID] = true
		}
		reviews.Records = slices.DeleteFunc(slices.Clone(reviews.Records), func(r gates.Record) bool { return !ids[r.Gate.Task] })
	}
	p := &project{Service: s, log: s.ledger(), revision: snap.Revision, graph: snap.Graph, metadata: snap.Metadata,
		tasks: reviews.Tasks, records: reviews.Records, index: indexGraph(snap.Graph)}
	// Impact repeats the store's private readiness rules. If the two ever
	// differ, show nothing rather than a wrong prediction.
	for id, r := range evaluate(p.graph, p.pending(nil)) {
		if t := p.tasks[id]; t == nil || !reflect.DeepEqual(t.Readiness, r) {
			return nil, errModel
		}
	}
	return p, nil
}

// pending returns every open gate, without one that is assumed approved.
func (p *project) pending(without *review.Gate) map[string][]review.Gate {
	out := make(map[string][]review.Gate, len(p.tasks))
	for id, t := range p.tasks {
		for _, g := range t.Pending {
			if without == nil || g != *without {
				out[id] = append(out[id], g)
			}
		}
	}
	return out
}

func (p *project) key(g review.Gate, version string) string {
	return key("review", p.Project, g, version)
}

func finished(n *strand.Node) bool {
	return n.Status == "closed" || n.Status == "archived" || n.Workgraph != nil && n.Workgraph.Archived
}

func (p *project) items() ([]Item, error) {
	out := []Item{}
	for _, n := range p.graph.Nodes {
		if finished(n) {
			continue // reopening makes a new version
		}
		for _, g := range p.tasks[n.ID].Pending {
			item, err := p.item(n, g)
			if err != nil {
				return nil, err
			}
			out = append(out, item)
		}
	}
	return out, nil
}

func (p *project) item(n *strand.Node, g review.Gate) (Item, error) {
	t := p.tasks[n.ID]
	it := Item{
		Review: p.key(g, t.Version), Bead: n.ID, Title: n.Title, Status: n.Status, Request: g.Rule.At, Source: g.Rule.From,
		Version: t.Version, State: NeedsYou, WaitingOn: p.waiting(n, g), Evidence: p.evidence(n.ID), Actions: []Action{}, gate: g,
	}
	if g.Rule.Scope == review.Subtree {
		it.RequiredBy = g.Rule.Target
	}
	if len(it.WaitingOn) > 0 {
		it.State = Early
	}
	var err error
	if it.Changes, err = p.changes(g); err != nil {
		return it, err
	}
	it.Impact = p.impact(g)
	if rec := p.record(it.Review); rec != nil {
		past, err := p.past(*rec)
		if err != nil {
			return it, err
		}
		it.Decision = &past
		switch past.Action {
		case Approve:
			it.State = Void
		case RequestChanges:
			it.State = ChangesRequested
		default:
			it.State = Rejected
		}
	}
	for _, a := range actions {
		why := p.refusal(n, it, a)
		if why == "" {
			it.Actions = append(it.Actions, a)
			continue
		}
		if it.Unavailable == nil {
			it.Unavailable = map[Action]string{}
		}
		it.Unavailable[a] = why
	}
	return it, nil
}

// waiting lists what has to happen before there is something to review. Each
// version covers the closure of its prerequisites, so an earlier approval
// would lapse as soon as one of them closed.
func (p *project) waiting(n *strand.Node, g review.Gate) []string {
	var out []string
	for _, h := range p.tasks[n.ID].Readiness.Holds {
		if h.Kind == strand.HoldPrerequisite {
			out = append(out, h.Source)
		}
	}
	if n.Type == "epic" {
		out = append(out, p.unfinished(n.ID)...)
	}
	switch n.Status {
	case "triage", "backlog", "deferred":
		out = append(out, n.ID) // not scheduled
	case "open", "blocked":
		if g.Rule.At == review.Complete && n.Type != "epic" {
			out = append(out, n.ID) // not started
		}
	}
	if from := p.nodes[g.Rule.From]; from != nil && from.Status != "closed" && !p.published(from.ID) &&
		(from.Type != "epic" || len(p.children[from.ID]) == 0 || len(p.unfinished(from.ID)) > 0) {
		out = append(out, from.ID) // no result yet
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// refusal explains why an action isn't offered. The store has the last word.
// It also knows earlier contributors, whom it doesn't list.
func (p *project) refusal(n *strand.Node, it Item, a Action) string {
	if p.Ceremony == nil {
		return NoConfirmation
	}
	if a != TakeOver {
		switch {
		case it.Decision != nil:
			return Decided
		case it.State == Early:
			return TooEarly
		case p.worked(p.who(), n.ID):
			return Contributor
		}
		return ""
	}
	t := p.tasks[n.ID]
	switch {
	case n.Assignee == p.User:
		return AlreadyYours
	case !p.can(access.Edit) || n.Status == "open" && !p.can(access.Run):
		return NoGrant
	case n.Assignee != "" && n.Status != "verify":
		return Claimed // bd protects a live claim, and only its holder can end it
	case t.Check(review.Start) != nil || t.Check(review.Handoff) != nil || t.Readiness.Blocked,
		n.Status == "open" && !t.Readiness.Claimable, n.Status == "triage" || n.Status == "backlog":
		return Held
	}
	for _, id := range it.Impact.CannotReview {
		if !p.otherReviewer(id) {
			return OnlyReviewer
		}
	}
	return ""
}

func (p *project) otherReviewer(id string) bool {
	for who, caps := range p.Grants {
		if who != p.who() && strings.HasPrefix(string(who), "user:") && slices.Contains(caps, access.Review) && !p.worked(who, id) {
			return true
		}
	}
	return false
}

// worked reports visible work by a person on anything that a bead's version
// covers, using the same names that the gates exclude.
func (p *project) worked(who access.Identity, id string) bool {
	is := func(name string) bool {
		return name != "" && (who == access.Identity(name) || who == access.User(name))
	}
	for _, c := range p.covers(id) {
		if is(p.nodes[c.id].Assignee) {
			return true
		}
		if m := p.tasks[c.id].Manifest; m != nil {
			for _, f := range m.Artifacts {
				if is(f.Author) {
					return true
				}
			}
		}
	}
	return false
}

func (p *project) record(review string) *gates.Record {
	for i, r := range p.records {
		if p.key(r.Gate, r.Seen) == review {
			return &p.records[i]
		}
	}
	return nil
}

// past joins a recorded decision with what the log knows about it. A log entry
// counts only if it agrees with the store's record.
func (p *project) past(r gates.Record) (Past, error) {
	out := Past{Review: p.key(r.Gate, r.Seen), Bead: r.Gate.Task, Request: r.Gate.Rule.At, Source: r.Gate.Rule.From,
		Version: r.Seen, Action: Reject, By: r.By}
	if r.Verdict == strand.VerdictApproved {
		out.Action = Approve
	}
	if t := p.tasks[r.Gate.Task]; t != nil && t.Version == r.Seen {
		out.Current = slices.Contains(t.Pending, r.Gate) != (out.Action == Approve)
	}
	e, err := p.entry(r)
	if e != nil {
		out.Action, out.Note, out.At = e.Action, e.Note, e.At
	}
	return out, err
}

func (p *project) entry(r gates.Record) (*entry, error) {
	var e entry
	ok, err := p.log.read(p.key(r.Gate, r.Seen), &e)
	if !ok || e.Gate != r.Gate || e.Version != r.Seen || e.By != r.By || e.Action.verdict() != r.Verdict {
		return nil, err
	}
	return &e, nil
}

func (p *project) history() ([]Past, error) {
	out := []Past{}
	for _, r := range p.records {
		past, err := p.past(r)
		if err != nil {
			return nil, err
		}
		out = append(out, past)
	}
	names, err := p.log.list(takeoverPrefix)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		var e entry
		if _, err := p.log.read(name, &e); err != nil {
			return nil, err
		}
		n := p.nodes[e.Gate.Task]
		if p.Root != "" && n == nil {
			continue
		}
		mine := n != nil && access.User(n.Assignee) == e.By
		if !e.Done && !mine {
			continue // confirmed, but never took effect
		}
		out = append(out, Past{Review: p.key(e.Gate, e.Version), Bead: e.Gate.Task, Request: e.Gate.Rule.At, Source: e.Gate.Rule.From,
			Version: e.Version, Action: TakeOver, Note: e.Note, By: e.By, At: e.At, Current: mine})
	}
	slices.SortStableFunc(out, func(a, b Past) int { return a.At.Compare(b.At) })
	return out, nil
}
