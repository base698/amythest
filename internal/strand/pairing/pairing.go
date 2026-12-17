// Package pairing keeps one person's workspace picker and routing preferences.
// Graphs, sessions and recorded runs belong to their respective owners.
package pairing

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/routing"
)

// A place survives unpairing. Draft keys are full issue IDs within Graph.Project.
type place struct {
	Space    routing.Space     `json:"space"`
	Graph    strand.BeadRef    `json:"graph"`
	Bead     strand.BeadRef    `json:"bead"`
	Selected bool              `json:"selected,omitempty"`
	Drafts   map[string]string `json:"drafts,omitempty"`
}

// State is a private snapshot from Store.Load. Give clients a View, never the file.
type State struct {
	Version  int            `json:"version"`
	Revision string         `json:"revision"`
	Links    []routing.Link `json:"links"`
	Places   []place        `json:"places"` // most recently selected first
}

// Router joins the preferences to a caller-owned history snapshot. Only the
// owner of runs should call Record, under its own lock.
func (s State) Router(runs map[string]routing.Route) routing.Router {
	return routing.Router{Links: slices.Clone(s.Links), Runs: runs}
}

// Selection guards actions on the current bead, including delayed saves.
type Selection struct {
	Revision string         `json:"revision"`
	Space    routing.Space  `json:"space"`
	Graph    strand.BeadRef `json:"graph"`
	Bead     strand.BeadRef `json:"bead"`
}

type Draft struct {
	Graph strand.BeadRef `json:"graph"`
	Bead  strand.BeadRef `json:"bead"`
	Text  string         `json:"text"` // empty explicitly clears this draft
}

// Change optionally saves the outgoing editor in the same transaction.
// Only select accepts Bead. A nil Bead restores the last visit.
type Change struct {
	Revision string          `json:"revision"`
	Space    routing.Space   `json:"space"`
	Op       string          `json:"op"`
	Graph    strand.BeadRef  `json:"graph"`
	Bead     *strand.BeadRef `json:"bead,omitempty"`
	Save     *Draft          `json:"save,omitempty"`
}

var ErrStale = errors.New("picker changed, refresh before retrying")

func id(s string) bool {
	return s != "" && utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

// ValidSpace checks the identity format. The host separately checks access.
func ValidSpace(s routing.Space) bool { return id(s.Machine) && id(s.ID) }
func validRef(b strand.BeadRef) bool  { return id(b.Project) && id(b.Bead) }

func (s State) current(space routing.Space) *place {
	for i := range s.Places {
		if s.Places[i].Space == space && s.Places[i].Selected {
			return &s.Places[i]
		}
	}
	return nil
}

// Use the complete, parent-first project. Reject aliases, duplicate IDs,
// cycles and a project mounted under another project's ID.
func index(w routing.World, project string) (map[string]*strand.Node, error) {
	g, ok := w.Graphs[project]
	if !ok {
		return nil, routing.ErrOffline
	}
	if !id(project) || g.ProjectID != project {
		return nil, history.ErrProject
	}
	nodes := make(map[string]*strand.Node, len(g.Nodes))
	for _, n := range g.Nodes {
		if n == nil || !id(n.ID) || nodes[n.ID] != nil || (n.Parent != "" && nodes[n.Parent] == nil) {
			return nil, fmt.Errorf("%w: incomplete Strand hierarchy", history.ErrInvalid)
		}
		nodes[n.ID] = n
	}
	return nodes, nil
}

// A Strand root can be a plain task. Nested epics are also selectable.
func isGraph(n *strand.Node) bool { return n != nil && (n.Parent == "" || n.Type == "epic") }

func contains(nodes map[string]*strand.Node, graph, bead strand.BeadRef) bool {
	if graph.Project != bead.Project || !isGraph(nodes[graph.Bead]) {
		return false
	}
	for n := nodes[bead.Bead]; n != nil; n = nodes[n.Parent] {
		if n.ID == graph.Bead {
			return true
		}
	}
	return false
}

func (s State) check(w routing.World, sel Selection) (map[string]*strand.Node, error) {
	p := s.current(sel.Space)
	if p == nil || sel.Revision != s.Revision || sel.Graph != p.Graph || sel.Bead != p.Bead {
		return nil, ErrStale
	}
	nodes, err := index(w, sel.Graph.Project)
	if err != nil {
		return nil, err
	}
	if !contains(nodes, sel.Graph, sel.Bead) {
		return nil, history.ErrUnknown
	}
	return nodes, nil
}

// CheckSelection also requires a loaded, verified graph. The local CLI can
// save offline, while a server must check membership before accepting text.
func (s State) CheckSelection(w routing.World, sel Selection) error {
	_, err := s.check(w, sel)
	return err
}

// apply is only called on a fresh, unshared snapshot inside Store.Update.
func (s *State) apply(w routing.World, c Change) error {
	if c.Revision != s.Revision {
		return ErrStale
	}
	if !ValidSpace(c.Space) || !validRef(c.Graph) || (c.Bead != nil && c.Op != "select") {
		return history.ErrInvalid
	}
	old := s.current(c.Space)
	if d := c.Save; d != nil {
		if old == nil || old.Graph != d.Graph || old.Bead != d.Bead {
			return ErrStale
		}
		if !utf8.ValidString(d.Text) {
			return history.ErrInvalid
		}
		if d.Text == "" {
			delete(old.Drafts, d.Bead.Bead)
			if len(old.Drafts) == 0 {
				old.Drafts = nil
			}
		} else {
			if old.Drafts == nil {
				old.Drafts = map[string]string{}
			}
			old.Drafts[d.Bead.Bead] = d.Text
		}
	}
	r := s.Router(nil)
	link := routing.Link{Space: c.Space, Bead: c.Graph}
	paired := false
	for _, l := range r.Links {
		if l.Space == c.Space && l.Bead == c.Graph {
			link, paired = l, true
			break
		}
	}
	switch c.Op {
	case "save":
		if c.Save == nil || c.Save.Graph != c.Graph {
			return history.ErrInvalid
		}
		return nil
	case "unpair":
		if !paired {
			return history.ErrUnknown
		}
		r.Unpair(c.Space, c.Graph)
		if old != nil && old.Graph == c.Graph {
			old.Selected = false
		}
		s.Links = r.Links
		return nil
	case "select":
		p := place{Space: c.Space, Graph: c.Graph, Bead: c.Graph, Selected: true}
		if old != nil {
			old.Selected = false
		}
		for i, prev := range s.Places {
			if prev.Space == c.Space && prev.Graph == c.Graph {
				p.Bead, p.Drafts = prev.Bead, prev.Drafts
				s.Places = slices.Delete(s.Places, i, i+1)
				break
			}
		}
		if c.Bead != nil {
			p.Bead = *c.Bead
		}
		nodes, err := index(w, c.Graph.Project)
		if err != nil {
			return err
		}
		if !contains(nodes, c.Graph, p.Bead) {
			return fmt.Errorf("%w: bead is outside this graph, select a current bead explicitly", history.ErrUnknown)
		}
		s.Places = append([]place{p}, s.Places...)
	case "pin", "unpin", "prefer", "unprefer":
		if !paired {
			return history.ErrUnknown
		}
		nodes, err := index(w, c.Graph.Project)
		if err != nil {
			return err
		}
		if !isGraph(nodes[c.Graph.Bead]) {
			return history.ErrUnknown
		}
		if c.Op == "pin" || c.Op == "unpin" {
			link.Pinned = c.Op == "pin"
		} else {
			link.Launch = c.Op == "prefer"
		}
	default:
		return history.ErrInvalid
	}
	if err := r.Pair(w, link); err != nil {
		return err
	}
	if !paired || c.Op != "select" {
		s.Links = r.Links
	}
	return nil
}

type Entry struct {
	Graph     strand.BeadRef `json:"graph"`
	Title     string         `json:"title"`
	Available bool           `json:"available"`
	Paired    bool           `json:"paired"`
	Pinned    bool           `json:"pinned"`
	Launch    bool           `json:"launch"`
	Recent    int            `json:"recent"` // 1 is newest, 0 means never paired here
	Stale     bool           `json:"stale"`  // last bead left the graph
}

type Destination struct {
	Space  routing.Space `json:"space"`
	Online bool          `json:"online"`
}

type Bead struct {
	Ref   strand.BeadRef `json:"ref"`
	Title string         `json:"title"`
}

type Editor struct {
	Graph strand.BeadRef `json:"graph"`
	Bead  strand.BeadRef `json:"bead"`
	Draft string         `json:"draft"`
	Beads []Bead         `json:"beads"`
}

type View struct {
	Revision string        `json:"revision"`
	Space    routing.Space `json:"space"`
	Graphs   []Entry       `json:"graphs"`
	Current  *Editor       `json:"current,omitempty"`
	Spaces   []Destination `json:"spaces"`
}

// Pick lists known graphs and keeps unavailable links visible for offline
// unpair. Do not expose private drafts for a missing or reparented bead.
func (s State) Pick(w routing.World, space routing.Space) (View, error) {
	if !ValidSpace(space) {
		return View{}, history.ErrInvalid
	}
	v := View{Revision: s.Revision, Space: space, Graphs: []Entry{}, Spaces: []Destination{}}
	for dest, online := range w.Spaces {
		if !ValidSpace(dest) {
			return View{}, history.ErrInvalid
		}
		v.Spaces = append(v.Spaces, Destination{dest, online})
	}
	slices.SortFunc(v.Spaces, func(a, b Destination) int {
		return cmp.Or(cmp.Compare(a.Space.Machine, b.Space.Machine), cmp.Compare(a.Space.ID, b.Space.ID))
	})
	entries := map[strand.BeadRef]Entry{}
	projects := map[string]map[string]*strand.Node{}
	for project, g := range w.Graphs {
		nodes, err := index(w, project)
		if err != nil {
			return View{}, err
		}
		projects[project] = nodes
		for _, n := range g.Nodes {
			if isGraph(n) {
				ref := strand.BeadRef{Project: project, Bead: n.ID}
				entries[ref] = Entry{Graph: ref, Title: n.Title, Available: true}
			}
		}
	}
	for _, l := range s.Links {
		if l.Space == space {
			e := entries[l.Bead]
			e.Graph, e.Paired, e.Pinned, e.Launch = l.Bead, true, l.Pinned, l.Launch
			entries[l.Bead] = e
		}
	}
	recent := 0
	for _, p := range s.Places {
		e, known := entries[p.Graph]
		if p.Space != space || !known {
			continue
		}
		nodes := projects[p.Graph.Project]
		e.Stale = !contains(nodes, p.Graph, p.Bead)
		if e.Paired {
			recent++
			e.Recent = recent
		}
		entries[p.Graph] = e
		if p.Selected {
			v.Current = &Editor{Graph: p.Graph, Bead: p.Bead, Beads: []Bead{}}
			if e.Stale {
				continue
			}
			v.Current.Draft = p.Drafts[p.Bead.Bead]
			// The project is parent-first, so membership takes one pass.
			inside := map[string]bool{p.Graph.Bead: true}
			for _, n := range w.Graphs[p.Graph.Project].Nodes {
				if inside[n.ID] || inside[n.Parent] {
					inside[n.ID] = true
					ref := strand.BeadRef{Project: p.Graph.Project, Bead: n.ID}
					v.Current.Beads = append(v.Current.Beads, Bead{ref, n.Title})
				}
			}
		}
	}
	for _, e := range entries {
		v.Graphs = append(v.Graphs, e)
	}
	slices.SortFunc(v.Graphs, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(a.Title, b.Title), cmp.Compare(a.Graph.Project, b.Graph.Project), cmp.Compare(a.Graph.Bead, b.Graph.Bead))
	})
	return v, nil
}
