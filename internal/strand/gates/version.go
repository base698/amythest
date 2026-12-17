package gates

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/review"
)

type memberKey struct{ owner, id string }

type index struct {
	nodes    map[string]*strand.Node
	children map[string][]string
	graphs   map[string]string
	owner    map[string]string
	members  map[memberKey][]string
}

func indexGraph(g strand.Graph) index {
	i := index{
		nodes:    map[string]*strand.Node{},
		children: map[string][]string{},
		graphs:   map[string]string{},
		owner:    map[string]string{},
		members:  map[memberKey][]string{},
	}
	for _, n := range g.Nodes {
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

func (i index) prerequisite(task, from string) bool {
	n := i.nodes[task]
	return n != nil && slices.Contains(n.Dependencies, strand.Dependency{Type: "blocks", Target: from})
}

func (i index) approvalSource(f strand.Flow) string {
	id, ok := strings.CutPrefix(f.From, "workgraph:")
	if !ok || f.Gate != "" && f.Gate != "approval" {
		return ""
	}
	return i.graphs[id]
}

// Each revision covers the task's result, lineage and incoming results.
// Never hash presentation fields, bd ready, assignments or the status of
// the task being reviewed. Reopening advances its generation instead.
func (e *Engine) versions(i index, metadata map[string]json.RawMessage) (map[string]string, error) {
	s := e.state
	base := map[string]string{}
	for id, n := range i.nodes {
		m, ok := s.Published[id]
		if ok && (m.Bead != id || m.Graph != "" && m.Graph != i.owner[id]) {
			return nil, access.ErrUnknown
		}
		row := *n
		row.Status, row.Assignee, row.Depth, row.ChildProgress, row.BDReady = "", "", 0, nil, nil
		row.Workgraph = nil // the complete canonical JSON is included below
		var err error
		var manifest *artifact.Manifest
		if ok {
			manifest = &m
		}
		base[id], err = Digest([]any{row, metadata[id], s.Generation[id], manifest})
		if err != nil {
			return nil, err
		}
	}
	out := map[string]string{}
	for task := range i.nodes {
		inputs := map[string]artifact.Manifest{}
		e.Tasks[task] = &Task{Inputs: inputs}
		parts := map[string]string{}
		seen := map[string]bool{}
		by := map[access.Identity]bool{}
		add := func(id string) {
			parts[id] = base[id]
			if m, ok := s.Published[id]; ok {
				inputs[id] = m
			}
			for _, who := range s.Contributors[id] {
				by[who] = true
			}
			mark := func(name string) {
				if name == "" {
					return
				}
				by[access.Identity(name)] = true
				by[access.User(name)] = true
			}
			mark(i.nodes[id].Assignee)
			for _, f := range s.Published[id].Artifacts {
				mark(f.Author)
			}
		}
		var visit func(string)
		visit = func(id string) {
			if seen[id] || i.nodes[id] == nil {
				return
			}
			seen[id] = true
			n := i.nodes[id]
			add(id)
			if id != task && n.Status == "closed" {
				parts[id] += "/closed"
			}
			for _, child := range i.children[id] {
				visit(child)
			}
			for _, dep := range n.Dependencies {
				if dep.Type == "blocks" {
					visit(dep.Target)
				}
			}
			for _, f := range n.Handoffs {
				if graph, cross := strings.CutPrefix(f.From, "workgraph:"); cross {
					visit(i.graphs[graph])
				} else {
					for _, source := range i.members[memberKey{i.owner[id], f.From}] {
						visit(source)
					}
				}
			}
		}
		visit(task)
		for parent := i.nodes[task].Parent; i.nodes[parent] != nil && !seen[parent]; parent = i.nodes[parent].Parent {
			seen[parent] = true
			add(parent)
		}
		v, err := Digest([]any{"strand-review-v1", s.Project, task, parts})
		if err != nil {
			return nil, err
		}
		out[task] = v
		e.contributors[task] = by
	}
	return out, nil
}

// Evaluate expects one verdict per graph. Do not let approval of one
// recipient release another, even indirectly through an upstream handoff.
// Preserve the original flow keys (so the declaring epic still sees the
// recipient), and propagate a hold on each pending receiver upstream.
func (e *Engine) readiness(g strand.Graph, i index) {
	verdicts := map[string]strand.Verdict{}
	g.Nodes = slices.Clone(g.Nodes)
	for k, n := range g.Nodes {
		if len(n.Handoffs) == 0 {
			continue
		}
		copy := *n
		copy.HandoffWarnings = slices.Clone(n.HandoffWarnings)
		for _, f := range n.Handoffs {
			if i.approvalSource(f) == "" {
				continue
			}
			if e.Tasks[n.ID].Check(review.Handoff) != nil {
				copy.HandoffWarnings = append(copy.HandoffWarnings, strand.HandoffWarning{Scope: n.ID, Flow: f, Reason: "pending review"})
			} else {
				verdicts[strings.TrimPrefix(f.From, "workgraph:")] = strand.VerdictApproved
			}
		}
		g.Nodes[k] = &copy
	}
	for id, r := range strand.Evaluate(g, verdicts) {
		t := e.Tasks[id]
		if t.Check(review.Start) != nil || t.Check(review.Handoff) != nil {
			r.Blocked, r.Claimable = true, false
			r.Holds = append(r.Holds, strand.Hold{Kind: strand.HoldHandoff, Source: id, Detail: "review pending"})
		}
		t.Readiness = r
	}
}

// Block reports a review or handoff hold independent of the current native
// status. A manual block must never be released by this projection.
func (t *Task) Block() bool {
	return slices.ContainsFunc(t.Readiness.Holds, func(h strand.Hold) bool { return h.Kind == strand.HoldHandoff })
}
