package strand

import (
	"fmt"
	"slices"
	"strings"
)

// Column is a bead's place on the board. Being blocked is a separate flag, so
// a blocked bead keeps its place.
type Column string

const (
	ColumnTriage     Column = "triage"
	ColumnBacklog    Column = "backlog"
	ColumnReady      Column = "ready"
	ColumnInProgress Column = "in_progress"
	ColumnVerify     Column = "verify"
	ColumnDone       Column = "done"
	ColumnDiscarded  Column = "discarded"
)

// Verdict is the controller's decision on the current revision of a
// workgraph's results. Only VerdictApproved opens an approval gate. The zero
// value, which is also what a missing map entry yields, means no decision.
type Verdict string

const (
	VerdictNone     Verdict = ""
	VerdictApproved Verdict = "approved"
	VerdictRejected Verdict = "rejected"
	VerdictStale    Verdict = "stale"
)

type HoldKind string

const (
	// These say that a bead isn't waiting to be claimed. It isn't blocked.
	HoldStage      HoldKind = "stage"      // outside the ready column
	HoldContainer  HoldKind = "container"  // an epic or a gate
	HoldDetached   HoldKind = "detached"   // removed from its Herdr graph
	HoldUnverified HoldKind = "unverified" // no bd ready result, as in exports

	// These set the blocked flag.
	HoldStatus       HoldKind = "status" // native blocked, deferred or pinned
	HoldPrerequisite HoldKind = "prerequisite"
	HoldHandoff      HoldKind = "handoff"
	HoldAncestor     HoldKind = "ancestor"
	HoldNative       HoldKind = "bd" // open, yet absent from bd ready
)

func (k HoldKind) blocks() bool {
	switch k {
	case HoldStage, HoldContainer, HoldDetached, HoldUnverified:
		return false
	}
	return true
}

// Hold is one reason a bead can't be claimed. Source is the bead, session or
// workgraph responsible, if it isn't the bead itself.
type Hold struct {
	Kind   HoldKind `json:"kind"`
	Source string   `json:"source,omitempty"`
	Detail string   `json:"detail,omitempty"`
}

// Readiness is claimable only if there are no holds. The zero value isn't
// claimable, so looking up an unknown bead is safe.
type Readiness struct {
	Column    Column `json:"column"`
	Blocked   bool   `json:"blocked"`
	Claimable bool   `json:"claimable"`
	Holds     []Hold `json:"holds,omitempty"`
}

// Evaluate reconciles board columns, bd ready and Herdr handoffs. It can only
// withhold beads that bd lists as ready, never add to them. Anything it can't
// resolve is a hold.
//
// Pass the whole graph from Read, ReadSnapshot or Project. References that a
// Subtree or filter has cut off are held. Verdicts are keyed by the source
// workgraph ID. The caller must check that each one covers the current
// revision, because a Node carries neither approvals nor published artifacts.
//
// The result describes one read. Evaluate again in the write that claims work.
func Evaluate(g Graph, verdicts map[string]Verdict) map[string]Readiness {
	e := newEvaluator(g, verdicts)
	out := make(map[string]Readiness, len(g.Nodes))
	for _, n := range g.Nodes {
		out[n.ID] = e.readiness(n)
	}
	return out
}

type localResult struct {
	column Column
	holds  []Hold
}

type evaluator struct {
	byID     map[string]*Node
	graphs   map[string]*Node   // workgraph ID to its epic
	owner    map[string]string  // bead to its nearest enclosing Herdr epic
	inside   map[string][]*Node // epic to every task below it
	rules    map[string][]*Node // handoff to the epics that declare it
	lost     map[string][]Flow  // epic to handoffs that reached no recipient
	verdicts map[string]Verdict
	pending  map[string][]Hold
	locals   map[string]localResult
}

func newEvaluator(g Graph, verdicts map[string]Verdict) *evaluator {
	e := &evaluator{
		byID: map[string]*Node{}, graphs: map[string]*Node{}, owner: map[string]string{},
		inside: map[string][]*Node{}, rules: map[string][]*Node{}, lost: map[string][]Flow{},
		verdicts: verdicts, pending: map[string][]Hold{}, locals: map[string]localResult{},
	}
	received := map[string]bool{}
	for _, n := range g.Nodes {
		e.byID[n.ID] = n
		if isHerdrEpic(n) && n.Workgraph.ID != "" {
			e.graphs[n.Workgraph.ID] = n
		}
		for _, f := range n.Handoffs {
			received[flowKey(f)] = true
		}
		for _, w := range n.HandoffWarnings {
			received[flowKey(w.Flow)] = true
		}
	}
	for _, n := range g.Nodes {
		chain, _ := e.ancestors(n)
		for _, a := range append([]*Node{n}, chain...) {
			if e.owner[n.ID] == "" && isHerdrEpic(a) {
				e.owner[n.ID] = a.ID
			}
			if a != n && n.Type != "epic" {
				e.inside[a.ID] = append(e.inside[a.ID], n)
			}
		}
		if !isHerdrEpic(n) {
			continue
		}
		for _, f := range n.Workgraph.Flows {
			k := flowKey(f)
			e.rules[k] = append(e.rules[k], n)
			// The projection drops a handoff to an unknown session. Without
			// this, the gate would disappear along with its recipient.
			if !received[k] {
				e.lost[n.ID] = append(e.lost[n.ID], f)
			}
		}
	}
	return e
}

func isHerdrEpic(n *Node) bool {
	return n.Type == "epic" && n.Workgraph != nil && (n.Workgraph.ID != "" || len(n.Workgraph.Flows) > 0)
}

func flowKey(f Flow) string {
	return fmt.Sprintf("%q %q %q %q %q", f.From, f.To, f.Entry, f.Gate, f.Beads)
}

// ancestors lists containers from the nearest up. They include legacy Herdr
// parents, which bd doesn't know about. A non-empty second value is a parent
// that isn't in the graph.
func (e *evaluator) ancestors(n *Node) ([]*Node, string) {
	var chain []*Node
	id := n.Parent
	for id != "" {
		p := e.byID[id]
		// Project rejects cycles. The limit covers a graph that skipped it.
		if p == nil || len(chain) > len(e.byID) {
			return chain, id
		}
		chain = append(chain, p)
		id = p.Parent
	}
	return chain, ""
}

func (e *evaluator) readiness(n *Node) Readiness {
	column, holds := e.local(n)
	if n.Type == "epic" || n.Type == "gate" {
		holds = append(holds, Hold{Kind: HoldContainer, Detail: n.Type})
	} else if n.Workgraph != nil && n.Workgraph.Member == nil {
		holds = append(holds, Hold{Kind: HoldDetached, Detail: "not a member of its workgraph"})
	}
	// Finished work stays finished when its epic closes.
	if column != ColumnDone {
		holds = append(holds, e.ancestorHolds(n)...)
	}
	return Readiness{
		Column:    column,
		Blocked:   slices.ContainsFunc(holds, func(h Hold) bool { return h.Kind.blocks() }),
		Claimable: len(holds) == 0,
		Holds:     holds,
	}
}

// place maps a status to its column. Every column except ready comes with a
// hold. Custom statuses need an explicit case here. Their bd category isn't
// enough, because bd ready includes every custom status that is "active".
func place(status string) (Column, []Hold) {
	hold := func(c Column, k HoldKind, detail string) (Column, []Hold) {
		return c, []Hold{{Kind: k, Detail: detail}}
	}
	switch status {
	case "open":
		return ColumnReady, nil
	case "in_progress", "hooked":
		return hold(ColumnInProgress, HoldStage, status)
	case "closed":
		return hold(ColumnDone, HoldStage, status)
	case "review":
		return hold(ColumnVerify, HoldStage, status)
	case "discarded":
		return hold(ColumnDiscarded, HoldStage, status)
	case "triage", "backlog", "verify":
		return hold(Column(status), HoldStage, status)
	case "blocked", "deferred", "pinned":
		return hold(ColumnBacklog, HoldStatus, status)
	}
	return hold(ColumnTriage, HoldStage, fmt.Sprintf("unmapped status %q", status))
}

// local finds the holds on the bead itself, ignoring its ancestors.
func (e *evaluator) local(n *Node) (Column, []Hold) {
	column, holds := place(n.Status)
	if n.Workgraph != nil && n.Workgraph.Archived {
		holds = append(holds, Hold{Kind: HoldStatus, Detail: "archived"})
	}
	for _, d := range n.Dependencies {
		switch d.Type {
		// Older bd batches could store the last two as literal types. bd
		// itself doesn't treat those as blocking.
		case "blocks", "conditional-blocks", "waits-for", "depends-on", "blocked-by":
		default:
			continue
		}
		// Like the Herdr runner, require actual closure. bd also lets a pinned
		// prerequisite through.
		if p := e.byID[d.Target]; p == nil {
			holds = append(holds, Hold{HoldPrerequisite, d.Target, "not in this graph"})
		} else if p.Status != "closed" {
			holds = append(holds, Hold{HoldPrerequisite, d.Target, p.Status})
		}
	}
	holds = append(holds, e.handoffHolds(n)...)
	if column == ColumnReady {
		if n.BDReady == nil {
			holds = append(holds, Hold{Kind: HoldUnverified, Detail: "no bd ready result"})
		} else if !*n.BDReady {
			holds = append(holds, Hold{Kind: HoldNative, Detail: "not in bd ready"})
		}
	}
	return column, holds
}

// ancestorHolds requires every container to be accepted and unblocked.
func (e *evaluator) ancestorHolds(n *Node) []Hold {
	var holds []Hold
	chain, missing := e.ancestors(n)
	for _, a := range chain {
		res, ok := e.locals[a.ID]
		if !ok {
			col, own := e.local(a)
			res = localResult{column: col, holds: own}
			e.locals[a.ID] = res
		}
		column, own := res.column, res.holds
		i := slices.IndexFunc(own, func(h Hold) bool { return h.Kind.blocks() })
		if i >= 0 {
			holds = append(holds, Hold{HoldAncestor, a.ID, string(own[i].Kind) + ": " + own[i].Detail})
		} else if column != ColumnReady && column != ColumnInProgress {
			holds = append(holds, Hold{HoldAncestor, a.ID, "in " + string(column)})
		}
	}
	if missing != "" {
		holds = append(holds, Hold{HoldAncestor, missing, "not in this graph"})
	}
	return holds
}

// handoffHolds follows handoffs upstream. As in Herdr, an approval or closed
// milestone doesn't count while one of its own handoffs is pending.
func (e *evaluator) handoffHolds(n *Node) []Hold {
	if holds, ok := e.pending[n.ID]; ok {
		return holds
	}
	// Seen again before it is resolved, this bead is waiting on itself.
	e.pending[n.ID] = []Hold{{HoldHandoff, n.ID, "handoff cycle"}}
	var holds []Hold
	for _, f := range n.Handoffs {
		if why := e.gate(f); why != "" {
			holds = append(holds, Hold{HoldHandoff, f.From, why})
		}
	}
	for _, w := range n.HandoffWarnings {
		holds = append(holds, Hold{HoldHandoff, w.Flow.From, w.Reason})
	}
	for _, f := range e.lost[n.ID] {
		holds = append(holds, Hold{HoldHandoff, f.From, "no recipient found for " + f.To})
	}
	e.pending[n.ID] = holds
	return holds
}

// gate explains why a handoff is pending. Empty means it is satisfied.
func (e *evaluator) gate(f Flow) string {
	graph, cross := strings.CutPrefix(f.From, "workgraph:")
	if !cross {
		sources := e.sessions(f)
		if len(sources) == 0 {
			return "unknown source session"
		}
		return e.settled(sources, true)
	}
	epic := e.graphs[graph]
	if epic == nil {
		return "unknown source workgraph"
	}
	if epic.Workgraph.Archived {
		return "source workgraph is archived"
	}
	tasks := e.inside[epic.ID]
	switch f.Gate {
	case "", "approval":
		switch v := e.verdicts[graph]; v {
		case VerdictApproved:
			return e.settled(append([]*Node{epic}, tasks...), false)
		case VerdictNone:
			return "no approval verdict"
		default:
			return fmt.Sprintf("approval verdict is %q", v)
		}
	case "complete":
		if len(tasks) == 0 {
			return "source has no tasks"
		}
		return e.settled(tasks, true)
	case "milestone":
		var sources []*Node
		for _, id := range f.Beads {
			n := e.byID[id]
			if n == nil || !slices.Contains(tasks, n) {
				return "unknown milestone " + id
			}
			sources = append(sources, n)
		}
		if len(sources) == 0 {
			return "no milestone selected"
		}
		return e.settled(sources, true)
	}
	return fmt.Sprintf("unknown gate %q", f.Gate)
}

// settled checks that no source is waiting on a handoff and, unless the gate
// is an approval, that each one is closed.
func (e *evaluator) settled(sources []*Node, closed bool) string {
	for _, n := range sources {
		if closed && n.Status != "closed" {
			return n.ID + " is not closed"
		}
		if len(e.handoffHolds(n)) > 0 {
			return n.ID + " has a pending handoff"
		}
	}
	return ""
}

// sessions finds the member beads for a handoff from a local session. Session
// IDs are only unique within the graph that declares the handoff. An
// unresolved one leaves the handoff without sources.
func (e *evaluator) sessions(f Flow) []*Node {
	var found []*Node
	for _, epic := range e.rules[flowKey(f)] {
		before := len(found)
		for _, n := range e.inside[epic.ID] {
			if w := n.Workgraph; e.owner[n.ID] == epic.ID && w != nil && w.Member != nil && w.Member.ID == f.From {
				found = append(found, n)
			}
		}
		if len(found) == before {
			return nil
		}
	}
	return found
}

// HandoffSources resolves input workgraphs and sessions to local bead IDs.
// It shares the evaluator's ownership rules, including repeated session IDs.
// A handoff is a navigation edge, never an editable bd dependency.
func HandoffSources(g Graph) map[string][]string {
	e := newEvaluator(g, nil)
	out := make(map[string][]string)
	for _, n := range g.Nodes {
		for _, f := range n.Handoffs {
			if key, cross := strings.CutPrefix(f.From, "workgraph:"); cross {
				if src := e.graphs[key]; src != nil {
					out[n.ID] = append(out[n.ID], src.ID)
				}
				continue
			}
			for _, src := range e.sessions(f) {
				out[n.ID] = append(out[n.ID], src.ID)
			}
		}
		slices.Sort(out[n.ID])
		out[n.ID] = slices.Compact(out[n.ID])
	}
	return out
}
