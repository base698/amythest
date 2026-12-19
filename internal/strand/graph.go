// Package strand provides read-only views of a Beads project. Identity comes
// from the issue ID, never from the current controller or its position.
package strand

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

type Session struct {
	ID          string `json:"id"`
	Provider    string `json:"provider"`
	Title       string `json:"title,omitempty"`
	Bead        string `json:"bead,omitempty"`
	TerminalKey string `json:"terminalKey,omitempty"`
	Review      string `json:"review,omitempty"`
	Helper      bool   `json:"helper,omitempty"`
	Queued      bool   `json:"queued,omitempty"`
}

// Workgraph is the subset of Herdr metadata used for navigation. Older graphs
// can have a parentId but no native parent-child edge.
type Workgraph struct {
	Archived         bool      `json:"archived,omitempty"`
	ID               string    `json:"id,omitempty"`
	ParentID         string    `json:"parentId,omitempty"`
	Space            string    `json:"space,omitempty"`
	SpaceName        string    `json:"spaceName,omitempty"`
	PriorControllers []Session `json:"priorControllers,omitempty"`
	Controller       *Session  `json:"controller,omitempty"`
	Member           *Session  `json:"member,omitempty"`
	Position         int       `json:"position,omitempty"`
	Flows            []Flow    `json:"flows,omitempty"`
}

type Flow struct {
	From  string   `json:"from"`
	To    string   `json:"to"`
	Entry string   `json:"entry,omitempty"`
	Gate  string   `json:"gate,omitempty"`
	Beads []string `json:"beads,omitempty"`
}

// HandoffWarning identifies an ambiguous destination, never an evaluated gate.
type HandoffWarning struct {
	Scope  string `json:"scope"`
	Reason string `json:"reason"`
	Flow   Flow   `json:"flow"`
}

type Dependency struct {
	Target string `json:"depends_on_id"`
	Type   string `json:"type"`
}

// Progress counts descendant issues once along the containment tree.
type Progress struct {
	Completed int `json:"completed"`
	Total     int `json:"total"`
}

type Node struct {
	// UpdatedAt is display metadata only. Keep it out of writer fingerprints.
	UpdatedAt    string       `json:"-"`
	ID           string       `json:"id"`
	Title        string       `json:"title"`
	Type         string       `json:"issue_type"`
	Status       string       `json:"status"`
	Priority     int          `json:"priority"`
	Description  string       `json:"description,omitempty"`
	Acceptance   string       `json:"acceptance_criteria,omitempty"`
	Assignee     string       `json:"assignee,omitempty"`
	Labels       []string     `json:"labels,omitempty"`
	ExternalRef  string       `json:"external_ref,omitempty"`
	Parent       string       `json:"parent,omitempty"`
	LegacyParent bool         `json:"legacy_parent,omitempty"`
	Dependencies []Dependency `json:"dependencies,omitempty"`
	Workgraph    *Workgraph   `json:"workgraph,omitempty"`
	// BDReady reports membership in bd ready. It is unknown for exports and
	// independent of Herdr approvals, which are not evaluated by this reader.
	BDReady         *bool            `json:"bd_ready,omitempty"`
	Handoffs        []Flow           `json:"handoffs,omitempty"`
	HandoffWarnings []HandoffWarning `json:"handoff_warnings,omitempty"`
	Depth           int              `json:"depth"`
	ChildProgress   *Progress        `json:"childProgress,omitempty"`
}

type Graph struct {
	ProjectID string  `json:"project_id,omitempty"`
	Nodes     []*Node `json:"nodes"`
}

// Project creates a stable, parent-first traversal. Cross-project links stay
// visible even when their targets aren't available. Only containment is a tree.
func Project(nodes []*Node) (Graph, error) {
	byID := map[string]*Node{}
	epics := map[string]string{}
	for _, n := range nodes {
		if n == nil || n.ID == "" {
			return Graph{}, fmt.Errorf("bead missing ID")
		}
		if byID[n.ID] != nil {
			return Graph{}, fmt.Errorf("duplicate bead %q", n.ID)
		}
		// Derived fields must be local to this projection.
		row := *n
		row.Depth = 0
		row.ChildProgress = nil
		row.Handoffs = nil
		row.HandoffWarnings = nil
		byID[n.ID] = &row
		if w := n.Workgraph; w != nil && w.ID != "" && n.Type == "epic" {
			if epics[w.ID] != "" {
				return Graph{}, fmt.Errorf("duplicate Strand ID %q", w.ID)
			}
			epics[w.ID] = n.ID
		}
	}
	children := map[string][]*Node{}
	for _, n := range byID {
		for _, d := range n.Dependencies {
			if d.Type != "parent-child" {
				continue
			}
			if n.Parent != "" && n.Parent != d.Target {
				return Graph{}, fmt.Errorf("conflicting parents for %s", n.ID)
			}
			n.Parent = d.Target
		}
		if w := n.Workgraph; w != nil && n.Parent == "" && w.ParentID != "" {
			n.Parent = epics[w.ParentID]
			if n.Parent == "" {
				n.Parent = w.ParentID
			}
			n.LegacyParent = true
		}
		parent := n.Parent
		if byID[parent] == nil {
			parent = ""
		}
		children[parent] = append(children[parent], n)
	}

	for _, ch := range children {
		slices.SortFunc(ch, compareNodes)
	}
	out := Graph{Nodes: make([]*Node, 0, len(nodes))}
	var walk func(string, int, bool) Progress
	walk = func(id string, depth int, archived bool) (sum Progress) {
		for _, n := range children[id] {
			n.Depth = depth
			out.Nodes = append(out.Nodes, n)
			// Archived branches remain navigable but contribute no work.
			skip := archived || n.Status == "discarded" || n.Status == "archived" || (n.Workgraph != nil && n.Workgraph.Archived)
			below := walk(n.ID, depth+1, skip)
			if skip {
				continue
			}
			if below.Total > 0 {
				n.ChildProgress = &below
				sum.Total += below.Total
				sum.Completed += below.Completed
			}
			if n.Type != "epic" && n.Type != "gate" {
				sum.Total++
				if n.Status == "closed" {
					sum.Completed++
				}
			}
		}
		return sum
	}
	walk("", 0, false)
	// With one parent per node, cycles never have a root.
	if len(out.Nodes) != len(nodes) {
		return Graph{}, fmt.Errorf("containment cycle in Beads project")
	}
	projectHandoffs(out.Nodes, byID, epics)
	return out, nil
}

// Resolve member IDs within their owning Herdr graph. A plain epic groups
// work but doesn't introduce a new session namespace.
func projectHandoffs(nodes []*Node, byID map[string]*Node, epics map[string]string) {
	type memberKey struct{ owner, session string }
	owner := map[string]string{}
	members := map[memberKey][]*Node{}
	for _, n := range nodes {
		owner[n.ID] = owner[n.Parent]
		if w := n.Workgraph; w != nil {
			if n.Type == "epic" && (w.ID != "" || len(w.Flows) > 0) {
				owner[n.ID] = n.ID
			}
			if m := w.Member; m != nil && m.ID != "" {
				k := memberKey{owner[n.ID], m.ID}
				members[k] = append(members[k], n)
			}
		}
	}
	for _, n := range nodes {
		if n.Workgraph == nil {
			continue
		}
		for _, f := range n.Workgraph.Flows {
			target, cross := strings.CutPrefix(f.To, "workgraph:")
			if !cross && f.Entry == "" {
				for _, m := range members[memberKey{n.ID, f.To}] {
					m.Handoffs = append(m.Handoffs, f)
				}
				continue
			}
			dest := byID[f.Entry]
			scope := byID[epics[target]]
			// An unresolvable entry gives no evidence of a specific gated task.
			// Flag the receiving graph so descendants retain the uncertainty.
			reason := "unresolved entry"
			switch {
			case dest != nil && dest.Type == "epic" && (scope == nil || dest == scope || owner[dest.ID] == scope.ID):
				scope = dest
				reason = "epic entry"
			case dest != nil && dest.Type != "epic" && (!cross || scope != nil && owner[dest.ID] == scope.ID):
				dest.Handoffs = append(dest.Handoffs, f)
				continue
			case scope == nil:
				scope = dest
			}
			if scope != nil {
				scope.HandoffWarnings = append(scope.HandoffWarnings, HandoffWarning{Scope: scope.ID, Reason: reason, Flow: f})
			}
		}
	}
	// Propagate before Subtree or ready filters remove the relevant ancestor.
	for _, n := range nodes {
		if p := byID[n.Parent]; p != nil {
			n.HandoffWarnings = append(n.HandoffWarnings, p.HandoffWarnings...)
		}
	}
}

// Group epics first, then members in Herdr order, then ordinary issues.
func compareNodes(a, b *Node) int {
	key := func(n *Node) (int, int) {
		if n.Type == "epic" {
			return 0, 0
		}
		if w := n.Workgraph; w != nil && w.Member != nil {
			return 1, w.Position
		}
		return 2, 0
	}
	ra, pa := key(a)
	rb, pb := key(b)
	return cmp.Or(cmp.Compare(ra, rb), cmp.Compare(pa, pb), cmp.Compare(a.Title, b.Title), cmp.Compare(a.ID, b.ID))
}

// Subtree keeps native IDs and unresolved edges. It accepts an exact bead ID
// or, for compatibility with workgraph list, the original graph identifier.
func (g Graph) Subtree(id string) (Graph, error) {
	if id == "" {
		return g, nil
	}
	index := -1
	for i, n := range g.Nodes {
		if n.ID == id {
			index = i
			break
		}
		if n.Type == "epic" && n.Workgraph != nil && n.Workgraph.ID == id {
			index = i
		}
	}
	if index < 0 {
		return Graph{}, fmt.Errorf("unknown bead or Strand %q", id)
	}
	end := index + 1
	for end < len(g.Nodes) && g.Nodes[end].Depth > g.Nodes[index].Depth {
		end++
	}
	return Graph{ProjectID: g.ProjectID, Nodes: g.Nodes[index:end]}, nil
}
