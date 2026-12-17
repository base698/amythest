package inbox

import (
	"slices"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/review"
)

// Impact predicts what approving one gate changes. Every other action leaves
// all of these beads held.
type Impact struct {
	// Releases are the beads whose last review hold this clears. One of them can
	// be further on, if it was approved earlier and waited on this review.
	Releases []Effect `json:"releases"`
	// Held are this bead and the ones right after it, if they stay held.
	Held []Effect `json:"held"`
	// Starts is the only bead that the decision itself would start, if the bead
	// is ready once the store has recorded it.
	Starts string `json:"starts,omitempty"`
	// LapsesWhenClosed are open beads that the version covers. An approval
	// given now stops counting when one of them closes.
	LapsesWhenClosed []string `json:"lapses_when_closed,omitempty"`
	// CannotReview are the beads this person could no longer review after
	// taking over, because they would be reviewing their own work.
	CannotReview []string `json:"cannot_review_after_take_over,omitempty"`
}

type Effect struct {
	Bead  string `json:"bead"`
	Title string `json:"title"`
	// Ready means that nothing else is known to hold the bead.
	Ready bool `json:"ready"`
	// MayStayBlocked marks a bead with the blocked status. The store reopens
	// the ones it blocked itself, and doesn't say which those are.
	MayStayBlocked bool   `json:"may_stay_blocked,omitempty"`
	Waiting        []Wait `json:"waiting,omitempty"`
}

// Wait is a hold without the evaluator's text, which can name sessions.
type Wait struct {
	Kind string `json:"kind"`
	Bead string `json:"bead,omitempty"`
}

// evaluate mirrors gates.Engine.readiness for a given set of open gates.
func evaluate(g strand.Graph, pending map[string][]review.Gate) map[string]strand.Readiness {
	graphs := map[string]bool{}
	for _, n := range g.Nodes {
		if n.Type == "epic" && n.Workgraph != nil && n.Workgraph.ID != "" {
			graphs[n.Workgraph.ID] = true
		}
	}
	verdicts := map[string]strand.Verdict{}
	nodes := slices.Clone(g.Nodes)
	for i, n := range nodes {
		row := *n
		row.HandoffWarnings = slices.Clone(n.HandoffWarnings)
		for _, f := range n.Handoffs {
			source, cross := strings.CutPrefix(f.From, "workgraph:")
			if !cross || f.Gate != "" && f.Gate != "approval" || !graphs[source] {
				continue
			}
			if open(pending[n.ID], review.Handoff) {
				row.HandoffWarnings = append(row.HandoffWarnings, strand.HandoffWarning{Scope: n.ID, Flow: f, Reason: "pending review"})
			} else {
				verdicts[source] = strand.VerdictApproved
			}
		}
		nodes[i] = &row
	}
	out := strand.Evaluate(strand.Graph{ProjectID: g.ProjectID, Nodes: nodes}, verdicts)
	for id, r := range out {
		if open(pending[id], review.Start, review.Handoff) {
			r.Blocked, r.Claimable = true, false
			r.Holds = append(r.Holds, strand.Hold{Kind: strand.HoldHandoff, Source: id, Detail: "review pending"})
			out[id] = r
		}
	}
	return out
}

func open(pending []review.Gate, at ...review.Checkpoint) bool {
	return slices.ContainsFunc(pending, func(g review.Gate) bool { return slices.Contains(at, g.Rule.At) })
}

func reviewHeld(r strand.Readiness) bool {
	return slices.ContainsFunc(r.Holds, func(h strand.Hold) bool { return h.Kind == strand.HoldHandoff })
}

func (p *project) impact(g review.Gate) Impact {
	out := Impact{Releases: []Effect{}, Held: []Effect{}}
	pending := p.pending(&g)
	first := evaluate(p.graph, pending)
	// The store reopens a bead that it blocked for a review. Look again with
	// those open, as bd would list them.
	freed := map[string]bool{}
	after := p.graph
	after.Nodes = slices.Clone(after.Nodes)
	for i, n := range after.Nodes {
		if !reviewHeld(p.tasks[n.ID].Readiness) || reviewHeld(first[n.ID]) {
			continue
		}
		freed[n.ID] = true
		if n.Status == "blocked" {
			row, ready := *n, true
			row.Status, row.BDReady = "open", &ready
			after.Nodes[i] = &row
		}
	}
	then := evaluate(after, pending)
	effect := func(n *strand.Node) Effect {
		return Effect{Bead: n.ID, Title: n.Title, Ready: then[n.ID].Claimable,
			MayStayBlocked: freed[n.ID] && n.Status == "blocked", Waiting: p.waits(then[n.ID])}
	}
	next := p.next(g.Task)
	for _, n := range p.graph.Nodes {
		if freed[n.ID] {
			out.Releases = append(out.Releases, effect(n))
		} else if next[n.ID] && !finished(n) && then[n.ID].Blocked {
			out.Held = append(out.Held, effect(n))
		}
	}
	if p.Start != nil && g.Rule.At != review.Complete && startable(p.nodes[g.Task], then[g.Task], pending[g.Task]) {
		out.Starts = g.Task
	}
	for _, c := range p.covers(g.Task) {
		if c.closure && p.nodes[c.id].Status != "closed" {
			out.LapsesWhenClosed = append(out.LapsesWhenClosed, c.id)
		}
	}
	for _, n := range p.graph.Nodes {
		if finished(n) || !slices.ContainsFunc(p.covers(n.ID), func(c cover) bool { return c.id == g.Task }) || p.worked(p.who(), n.ID) {
			continue
		}
		if t := p.tasks[n.ID]; len(t.Pending) > 0 || p.approvedByUser(n.ID, t.Version) {
			out.CannotReview = append(out.CannotReview, n.ID)
		}
	}
	return out
}

func (p *project) approvedByUser(id, version string) bool {
	for _, r := range p.records {
		if r.Gate.Task == id && r.Seen == version && r.By == p.who() && r.Verdict == strand.VerdictApproved {
			return true
		}
	}
	return false
}

// startable requires everything an agent launch does, including Spawn.
func startable(n *strand.Node, r strand.Readiness, pending []review.Gate) bool {
	return r.Claimable && n.Assignee == "" && !open(pending, review.Start, review.Handoff, review.Spawn)
}

func (p *project) waits(r strand.Readiness) []Wait {
	var out []Wait
	for _, h := range r.Holds {
		w := Wait{Kind: string(h.Kind)}
		switch h.Kind {
		case strand.HoldPrerequisite, strand.HoldAncestor:
			w.Bead = h.Source
		case strand.HoldHandoff:
			if h.Detail == "review pending" || h.Detail == "pending review" {
				w.Kind = "review"
			} else {
				w.Bead = p.graphs[strings.TrimPrefix(h.Source, "workgraph:")]
			}
		case strand.HoldStatus, strand.HoldNative:
		default:
			continue // not a block
		}
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

type memberKey struct{ owner, id string }

type index struct {
	nodes    map[string]*strand.Node
	children map[string][]string
	graphs   map[string]string // workgraph ID to its epic
	owner    map[string]string // bead to its workgraph ID
	members  map[memberKey][]string
	sources  map[string][]string
	covered  map[string][]cover // cached, so an index serves one request
}

func indexGraph(g strand.Graph) index {
	i := index{
		nodes:    map[string]*strand.Node{},
		children: map[string][]string{},
		graphs:   map[string]string{},
		owner:    map[string]string{},
		members:  map[memberKey][]string{},
		sources:  strand.HandoffSources(g),
		covered:  map[string][]cover{},
	}
	for _, n := range g.Nodes { // parents come first
		i.nodes[n.ID] = n
		i.children[n.Parent] = append(i.children[n.Parent], n.ID)
		i.owner[n.ID] = i.owner[n.Parent]
		if n.Type == "epic" && n.Workgraph != nil && n.Workgraph.ID != "" {
			i.graphs[n.Workgraph.ID] = n.ID
			i.owner[n.ID] = n.Workgraph.ID
		}
		if n.Workgraph != nil && n.Workgraph.Member != nil && n.Workgraph.Member.ID != "" {
			k := memberKey{i.owner[n.ID], n.Workgraph.Member.ID}
			i.members[k] = append(i.members[k], n.ID)
		}
	}
	return i
}

type cover struct {
	id      string
	closure bool // the version also records whether this bead is closed
}

// covers lists the beads behind a version, mirroring gates.Engine.versions.
// The bead itself comes first.
func (i index) covers(task string) []cover {
	if out, ok := i.covered[task]; ok {
		return out
	}
	var out []cover
	seen := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		n := i.nodes[id]
		if n == nil || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, cover{id, id != task})
		for _, child := range i.children[id] {
			visit(child)
		}
		for _, d := range n.Dependencies {
			if d.Type == "blocks" {
				visit(d.Target)
			}
		}
		for _, f := range n.Handoffs {
			if graph, cross := strings.CutPrefix(f.From, "workgraph:"); cross {
				visit(i.graphs[graph])
				continue
			}
			for _, source := range i.members[memberKey{i.owner[id], f.From}] {
				visit(source)
			}
		}
	}
	visit(task)
	if len(out) > 1 {
		slices.SortFunc(out[1:], func(a, b cover) int { return strings.Compare(a.id, b.id) })
	}
	for _, id := range i.above(task) {
		if seen[id] {
			break // as the gates do, even if there are more above it
		}
		out = append(out, cover{id, false})
	}
	i.covered[task] = out
	return out
}

// above lists the known containers from the nearest up. Project rejects cycles.
func (i index) above(id string) []string {
	var out []string
	for n := i.nodes[i.nodes[id].Parent]; n != nil; n = i.nodes[n.Parent] {
		out = append(out, n.ID)
	}
	return out
}

// next finds this bead and those that directly wait on it or a container of it.
func (i index) next(id string) map[string]bool {
	out := map[string]bool{id: true}
	from := append(i.above(id), id)
	for _, n := range i.nodes {
		for _, d := range n.Dependencies {
			switch d.Type {
			case "blocks", "conditional-blocks", "waits-for", "depends-on", "blocked-by":
				if slices.Contains(from, d.Target) {
					out[n.ID] = true
				}
			}
		}
		if slices.ContainsFunc(i.sources[n.ID], func(s string) bool { return slices.Contains(from, s) }) {
			out[n.ID] = true
		}
	}
	return out
}

// unfinished lists the open tasks inside an epic.
func (i index) unfinished(id string) []string {
	var out []string
	for _, child := range i.children[id] {
		n := i.nodes[child]
		if finished(n) {
			continue
		}
		if n.Type != "epic" {
			out = append(out, child)
		}
		out = append(out, i.unfinished(child)...)
	}
	return out
}

func (p *project) published(id string) bool {
	if t := p.tasks[id]; t != nil && t.Manifest != nil {
		return true
	}
	return slices.ContainsFunc(p.children[id], p.published)
}
