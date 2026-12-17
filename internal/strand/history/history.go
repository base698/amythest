// Package history binds records kept by the Work collector to beads. It holds
// identities only: Work keeps the content, and Strand keeps the tasks. Nothing
// here changes a bead, so no amount of activity can close one.
package history

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/strand"
)

var (
	// ErrConflict means an ID or version came back with different content.
	ErrConflict = errors.New("conflicts with recorded history")
	// ErrProject means a bead reference names another Beads project.
	ErrProject = errors.New("bead belongs to another project")
	// ErrUnknown means a record refers to something not recorded yet.
	ErrUnknown = errors.New("unknown reference")
	ErrInvalid = errors.New("invalid record")
)

// Session is one agent incarnation, under the ID its collector created. Project
// is the Work label it started with, which is unrelated to a Beads project ID.
type Session struct {
	ID          string `json:"session_id"`
	Collector   string `json:"collector"`
	Agent       string `json:"agent"`
	ProviderRef string `json:"provider_ref,omitempty"`
	Project     string `json:"project,omitempty"`
}

// StrandID is the session ID used in bead metadata, such as "codex:abc". A
// resumed session keeps it, so several Work sessions can share one.
func (s Session) StrandID() string {
	if s.Agent == "" || s.ProviderRef == "" {
		return ""
	}
	return s.Agent + ":" + s.ProviderRef
}

// Binding assigns a session's future runs to a bead. ID and Version come from
// Work. By is who decided: a Strand session ID, or "owner". A zero Bead
// unassigns the session.
type Binding struct {
	ID      string         `json:"id"`
	Session string         `json:"session_id"`
	Version int64          `json:"version"`
	Bead    strand.BeadRef `json:"bead"`
	By      string         `json:"by"`
}

// Run keeps the binding it started with. An empty Binding means it started
// unassigned. Outcome describes the agent's turn, never the task.
type Run struct {
	ID      string `json:"run_id"`
	Session string `json:"session_id"`
	Binding string `json:"binding_id,omitempty"`
	Outcome string `json:"outcome,omitempty"`
}

type Kind string

const (
	Message    Kind = "message"    // Work document key
	Attachment Kind = "attachment" // Work identity key of any artifact but a commit
	Commit     Kind = "commit"     // Work identity key: repository and SHA
	Review     Kind = "review"     // output version the owner reviewed through
	Milestone  Kind = "milestone"  // Work milestone ID; it has no run
)

// Evidence points at one item in Work. Several runs can share an attachment or
// commit, and each of those links is separate evidence.
type Evidence struct {
	Kind Kind   `json:"kind"`
	ID   string `json:"id"`
	Run  string `json:"run_id,omitempty"`
}

// Filing puts evidence on a bead by explicit decision. It adds to what the run
// recorded and never replaces it. A zero Bead withdraws the filing.
type Filing struct {
	Evidence
	Version int64          `json:"version"`
	Bead    strand.BeadRef `json:"bead"`
	By      string         `json:"by"`
}

// Assignment moves all of a session's runs to another Work project label. An
// empty Project restores the label the session started with.
type Assignment struct {
	Session string `json:"session_id"`
	Version int64  `json:"version"`
	Project string `json:"project"`
}

type sessionVersion struct {
	session string
	version int64
}

// History is not safe for concurrent use. A rejected record changes nothing.
type History struct {
	sessions    map[string]Session
	bindings    map[string]Binding
	versions    map[sessionVersion]string // to binding ID
	runs        map[string]Run
	messages    map[string]string // to the only run that can hold it
	evidence    map[Evidence]bool // whether the collector was certain
	filings     map[Evidence]Filing
	assignments map[string]Assignment
}

func New() *History {
	return &History{
		sessions: map[string]Session{}, bindings: map[string]Binding{}, versions: map[sessionVersion]string{},
		runs: map[string]Run{}, messages: map[string]string{}, evidence: map[Evidence]bool{},
		filings: map[Evidence]Filing{}, assignments: map[string]Assignment{},
	}
}

// AddSession keeps the first project label, since a pane can be relabelled later.
func (h *History) AddSession(s Session) error {
	if blank(s.ID, s.Collector, s.Agent) {
		return fmt.Errorf("%w: session needs an ID, collector and agent", ErrInvalid)
	}
	if old, ok := h.sessions[s.ID]; ok {
		s.Project = old.Project
	}
	return put(h.sessions, s.ID, s)
}

// Bind checks a new binding against g, which must come from the project that
// holds the bead. A replay needs no check, so it survives the bead's removal.
func (h *History) Bind(g strand.Graph, b Binding) error {
	if _, ok := h.bindings[b.ID]; ok {
		return put(h.bindings, b.ID, b)
	}
	if blank(b.ID, b.By) || b.Version < 1 {
		return fmt.Errorf("%w: binding needs an ID, version and author", ErrInvalid)
	}
	if _, ok := h.sessions[b.Session]; !ok {
		return fmt.Errorf("%w: session %q", ErrUnknown, b.Session)
	}
	if err := verify(g, b.Bead); err != nil {
		return err
	}
	if err := put(h.versions, sessionVersion{b.Session, b.Version}, b.ID); err != nil {
		return err
	}
	return put(h.bindings, b.ID, b)
}

// AddRun accepts a start, a finish or both in one record, in any order.
func (h *History) AddRun(r Run) error {
	if blank(r.ID) {
		return fmt.Errorf("%w: run needs an ID", ErrInvalid)
	}
	if _, ok := h.sessions[r.Session]; !ok {
		return fmt.Errorf("%w: session %q", ErrUnknown, r.Session)
	}
	if r.Binding != "" && h.bindings[r.Binding].Session != r.Session {
		return fmt.Errorf("%w: binding %q for session %q", ErrUnknown, r.Binding, r.Session)
	}
	if old, ok := h.runs[r.ID]; ok {
		r.Outcome = cmp.Or(r.Outcome, old.Outcome) // a replayed start can't reopen it
		old.Outcome = cmp.Or(old.Outcome, r.Outcome)
		if old != r {
			return fmt.Errorf("%w: run %q", ErrConflict, r.ID)
		}
	}
	h.runs[r.ID] = r
	return nil
}

// AddEvidence records an item from Work. Pass exact only if Work attributes it
// exactly. Anything else, such as a repository scan, stays a suggestion.
func (h *History) AddEvidence(e Evidence, exact bool) error {
	if blank(e.ID) {
		return fmt.Errorf("%w: %s needs an ID", ErrInvalid, e.Kind)
	}
	switch e.Kind {
	case Milestone:
		if e.Run != "" {
			return fmt.Errorf("%w: a milestone has no run", ErrInvalid)
		}
	case Message, Attachment, Commit, Review:
		if _, ok := h.runs[e.Run]; !ok {
			return fmt.Errorf("%w: run %q", ErrUnknown, e.Run)
		}
	default:
		return fmt.Errorf("%w: evidence kind %q", ErrInvalid, e.Kind)
	}
	if e.Kind == Message {
		if err := put(h.messages, e.ID, e.Run); err != nil {
			return err
		}
	}
	h.evidence[e] = h.evidence[e] || exact
	return nil
}

// File records a decision about evidence that is already known. The highest
// version wins.
func (h *History) File(g strand.Graph, f Filing) error {
	if _, ok := h.evidence[f.Evidence]; !ok {
		return fmt.Errorf("%w: %s %q", ErrUnknown, f.Kind, f.ID)
	}
	if blank(f.By) {
		return fmt.Errorf("%w: filing needs an author", ErrInvalid)
	}
	if f.Version > h.filings[f.Evidence].Version {
		if err := verify(g, f.Bead); err != nil {
			return err
		}
	}
	return advance(h.filings, f.Evidence, f)
}

// Assign changes a session's Work label. It never affects which bead owns a run.
func (h *History) Assign(a Assignment) error {
	if _, ok := h.sessions[a.Session]; !ok {
		return fmt.Errorf("%w: session %q", ErrUnknown, a.Session)
	}
	return advance(h.assignments, a.Session, a)
}

// Project returns the session's current Work label.
func (h *History) Project(session string) string {
	return cmp.Or(h.assignments[session].Project, h.sessions[session].Project)
}

// Activity is everything recorded for one bead, sorted by ID. It includes
// earlier controllers and members. It says nothing about the bead's status.
type Activity struct {
	Sessions  []Session // as first recorded
	Bindings  []Binding
	Runs      []Run
	Evidence  []Evidence // certain, through a run
	Suggested []Evidence // uncertain, through a run
	Filed     []Filing   // by explicit decision
}

func (h *History) On(ref strand.BeadRef) Activity {
	a := Activity{}
	if ref == (strand.BeadRef{}) {
		return a
	}
	sessions := map[string]bool{}
	for _, b := range h.bindings {
		if b.Bead == ref {
			a.Bindings = append(a.Bindings, b)
			sessions[b.Session] = true
		}
	}
	for id := range sessions {
		a.Sessions = append(a.Sessions, h.sessions[id])
	}
	for _, r := range h.runs {
		if h.bindings[r.Binding].Bead == ref {
			a.Runs = append(a.Runs, r)
		}
	}
	for e, exact := range h.evidence {
		switch {
		case h.bindings[h.runs[e.Run].Binding].Bead != ref:
		case exact:
			a.Evidence = append(a.Evidence, e)
		default:
			a.Suggested = append(a.Suggested, e)
		}
	}
	for _, f := range h.filings {
		if f.Bead == ref {
			a.Filed = append(a.Filed, f)
		}
	}
	slices.SortFunc(a.Sessions, func(x, y Session) int { return cmp.Compare(x.ID, y.ID) })
	slices.SortFunc(a.Bindings, func(x, y Binding) int { return cmp.Compare(x.ID, y.ID) })
	slices.SortFunc(a.Runs, func(x, y Run) int { return cmp.Compare(x.ID, y.ID) })
	slices.SortFunc(a.Evidence, compareEvidence)
	slices.SortFunc(a.Suggested, compareEvidence)
	slices.SortFunc(a.Filed, func(x, y Filing) int { return compareEvidence(x.Evidence, y.Evidence) })
	return a
}

func compareEvidence(x, y Evidence) int {
	return cmp.Or(cmp.Compare(x.Kind, y.Kind), cmp.Compare(x.ID, y.ID), cmp.Compare(x.Run, y.Run))
}

// verify checks the project before the issue ID, because two projects can use
// the same issue ID.
func verify(g strand.Graph, ref strand.BeadRef) error {
	if ref == (strand.BeadRef{}) {
		return nil
	}
	if ref.Project != g.ProjectID {
		return fmt.Errorf("%w: %q is in %q, not %q", ErrProject, ref.Bead, ref.Project, g.ProjectID)
	}
	if _, err := g.Ref(ref.Bead); err != nil {
		return fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	return nil
}

func put[K, V comparable](m map[K]V, key K, next V) error {
	if old, ok := m[key]; ok && old != next {
		return fmt.Errorf("%w: %v", ErrConflict, key)
	}
	m[key] = next
	return nil
}

func (f Filing) version() int64     { return f.Version }
func (a Assignment) version() int64 { return a.Version }

// advance keeps the highest version, so a late replay can't undo a newer decision.
func advance[K comparable, V interface {
	comparable
	version() int64
}](m map[K]V, key K, next V) error {
	old := m[key]
	switch {
	case next.version() < 1:
		return fmt.Errorf("%w: version must be positive", ErrInvalid)
	case next.version() == old.version() && next != old:
		return fmt.Errorf("%w: version %d of %v", ErrConflict, next.version(), key)
	case next.version() > old.version():
		m[key] = next
	}
	return nil
}

func blank(values ...string) bool {
	return slices.ContainsFunc(values, func(s string) bool { return strings.TrimSpace(s) == "" })
}
