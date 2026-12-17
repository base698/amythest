// Package routing decides which bead a new run belongs to and which Herdr
// workspace it starts in. It launches nothing, grants no access and changes no
// bead. Display names, panes and folders aren't inputs, so they can't affect a
// route.
package routing

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/review"
)

// ErrOffline means a workspace is disconnected or a Beads project isn't loaded.
// Something that no longer exists is history.ErrUnknown instead.
var ErrOffline = errors.New("destination is offline")

// Space identifies a Herdr workspace. The same ID on another machine is a clone,
// not the same workspace.
type Space struct {
	Machine string `json:"machine"`
	ID      string `json:"id"`
}

// World is what the caller can see right now. Each graph must be a whole project
// from strand.Read, because a subtree hides the Strand above it.
type World struct {
	Graphs map[string]strand.Graph // by Beads project ID
	Spaces map[Space]bool          // every known workspace, true if connected
}

// Link pairs a workspace with a Strand or a nested workgraph.
type Link struct {
	Space  Space          `json:"space"`
	Bead   strand.BeadRef `json:"bead"`
	Pinned bool           `json:"pinned,omitempty"` // the workspace's default
	Launch bool           `json:"launch,omitempty"` // where the bead's new sessions start
}

// Request describes a run that needs a route. Leave Run and Session empty if
// they don't exist until after the launch.
type Request struct {
	Run     string
	Session string // history.Session ID
	// In is the workspace a person opened the session in, as reported by Herdr.
	// Leave it zero when launching from a card.
	In       Space
	Bead     strand.BeadRef  // named for this run
	Binding  history.Binding // the session's current binding
	Parent   string          // the delegating run
	Override Override
}

// Override sends one launch to another workspace. Only a verified human can use
// it, and it doesn't change any link.
type Override struct {
	Space Space
	By    review.Actor
}

// Rule says why a bead was chosen.
type Rule string

const (
	ByBead    Rule = "bead"
	BySession Rule = "session"
	ByParent  Rule = "parent"
	ByDefault Rule = "default"
)

// Route is where a run belongs. Strand is the top-level bead above Bead when the
// run started.
type Route struct {
	Session string         `json:"session_id"`
	Parent  string         `json:"parent_run_id,omitempty"`
	Bead    strand.BeadRef `json:"bead"`
	Strand  strand.BeadRef `json:"strand"`
	Space   Space          `json:"space"`
	Rule    Rule           `json:"rule"`
}

// Choice is the error for an ambiguous route. It lists either beads or
// workspaces, including offline ones. Both are empty if nothing is paired. Repeat
// the request with Bead or Override set to answer it.
type Choice struct {
	Beads  []strand.BeadRef
	Spaces []Space
}

func (c *Choice) Error() string {
	return fmt.Sprintf("choose a destination: %d beads, %d workspaces paired", len(c.Beads), len(c.Spaces))
}

// Router holds one person's links and the routes of runs that have started. It
// is not safe for concurrent use. A rejected call changes nothing.
type Router struct {
	Links []Link           `json:"links"`
	Runs  map[string]Route `json:"runs"`
}

// Pair adds or replaces a link. A workspace has one pinned bead and a bead has
// one launch workspace, so setting either clears the previous one.
func (r *Router) Pair(w World, l Link) error {
	if _, err := w.lineage(l.Bead); err != nil {
		return err
	}
	if err := w.reach(l.Space); err != nil {
		return err
	}
	links := []Link{l}
	for _, old := range r.Links {
		if old.Space == l.Space && old.Bead == l.Bead {
			continue
		}
		old.Pinned = old.Pinned && !(l.Pinned && old.Space == l.Space)
		old.Launch = old.Launch && !(l.Launch && old.Bead == l.Bead)
		links = append(links, old)
	}
	r.Links = links
	return nil
}

// Unpair removes one link with its preferences. It works offline.
func (r *Router) Unpair(s Space, ref strand.BeadRef) {
	r.Links = slices.DeleteFunc(r.Links, func(l Link) bool { return l.Space == s && l.Bead == ref })
}

// Plan returns the route for a run without recording it. A run that has started
// always gets its recorded route. If the destination is offline or missing, the
// route still names it, next to the error. Plan never picks a replacement.
func (r *Router) Plan(w World, q Request) (Route, error) {
	if q.Override.Space != (Space{}) && (!q.Override.By.VerifiedHuman || blank(q.Override.By.ID)) {
		return Route{}, fmt.Errorf("%w: launch override", review.ErrHumanRequired)
	}
	if old, ok := r.Runs[q.Run]; ok {
		if q.Session != old.Session || differs(q.Parent, old.Parent) ||
			differs(q.Bead, old.Bead) || differs(q.Override.Space, old.Space) {
			return Route{}, fmt.Errorf("%w: run %q has already started", history.ErrConflict, q.Run)
		}
		return old, w.reach(old.Space)
	}
	if q.Binding != (history.Binding{}) && q.Binding.Session != q.Session {
		return Route{}, fmt.Errorf("%w: binding %q is for another session", history.ErrInvalid, q.Binding.ID)
	}
	parent, ok := r.Runs[q.Parent]
	if q.Parent != "" && !ok {
		return Route{}, fmt.Errorf("%w: parent run %q", history.ErrUnknown, q.Parent)
	}

	route := Route{Session: q.Session, Parent: q.Parent}
	switch none := (strand.BeadRef{}); {
	case q.Bead != none:
		route.Bead, route.Rule = q.Bead, ByBead
	case q.Binding.Bead != none:
		route.Bead, route.Rule = q.Binding.Bead, BySession
	case q.Parent != "":
		route.Bead, route.Rule = parent.Bead, ByParent
	default:
		linked := r.beads(q.In, false)
		pick := r.beads(q.In, true)
		if len(pick) == 0 {
			pick = linked
		}
		// A binding without a bead means someone unassigned this session. A
		// default must not undo that.
		if len(pick) != 1 || q.Binding != (history.Binding{}) {
			return route, &Choice{Beads: linked}
		}
		route.Bead, route.Rule = pick[0], ByDefault
	}

	path, err := w.lineage(route.Bead)
	if err != nil {
		return route, err
	}
	route.Strand = path[len(path)-1]
	if route.Space, err = r.place(path, q); err != nil {
		return route, err
	}
	return route, w.reach(route.Space)
}

// place picks the workspace. Path runs from the bead up to its Strand.
func (r *Router) place(path []strand.BeadRef, q Request) (Space, error) {
	if open, ok := r.home(q.Session); ok {
		if differs(q.Override.Space, open) {
			return Space{}, fmt.Errorf("%w: session %q is open in another workspace", history.ErrConflict, q.Session)
		}
		return open, nil
	}
	switch {
	case q.Override.Space != (Space{}):
		return q.Override.Space, nil
	case q.Parent == "" && q.In != (Space{}):
		return q.In, nil
	}
	// A launch preference anywhere above the bead beats a plain link.
	for _, launch := range []bool{true, false} {
		for _, ref := range path {
			switch spaces := r.spaces(ref, launch); len(spaces) {
			case 0:
			case 1:
				return spaces[0], nil
			default:
				return Space{}, &Choice{Spaces: spaces}
			}
		}
	}
	return Space{}, &Choice{}
}

// Record keeps the route a run was launched with. Fill in Session first if the
// launch created it. Recording the same route again is harmless.
func (r *Router) Record(run string, route Route) error {
	if blank(run, route.Session, route.Bead.Project, route.Bead.Bead, route.Strand.Project, route.Strand.Bead,
		route.Space.Machine, route.Space.ID, string(route.Rule)) {
		return fmt.Errorf("%w: incomplete route for run %q", history.ErrInvalid, run)
	}
	if old, ok := r.Runs[run]; ok {
		if old != route {
			return fmt.Errorf("%w: run %q has already started", history.ErrConflict, run)
		}
		return nil
	}
	if _, ok := r.Runs[route.Parent]; route.Parent != "" && !ok {
		return fmt.Errorf("%w: parent run %q", history.ErrUnknown, route.Parent)
	}
	if open, ok := r.home(route.Session); ok && open != route.Space {
		return fmt.Errorf("%w: session %q is open in another workspace", history.ErrConflict, route.Session)
	}
	if r.Runs == nil {
		r.Runs = map[string]Route{}
	}
	r.Runs[run] = route
	return nil
}

// home is the workspace a session already runs in. Record keeps it unique.
func (r *Router) home(session string) (Space, bool) {
	for _, old := range r.Runs {
		if session != "" && old.Session == session {
			return old.Space, true
		}
	}
	return Space{}, false
}

func (r *Router) beads(in Space, pinned bool) []strand.BeadRef {
	var out []strand.BeadRef
	for _, l := range r.Links {
		if l.Space == in && (l.Pinned || !pinned) {
			out = append(out, l.Bead)
		}
	}
	slices.SortFunc(out, func(a, b strand.BeadRef) int {
		return cmp.Or(cmp.Compare(a.Project, b.Project), cmp.Compare(a.Bead, b.Bead))
	})
	return out
}

func (r *Router) spaces(ref strand.BeadRef, launch bool) []Space {
	var out []Space
	for _, l := range r.Links {
		if l.Bead == ref && (l.Launch || !launch) {
			out = append(out, l.Space)
		}
	}
	slices.SortFunc(out, func(a, b Space) int {
		return cmp.Or(cmp.Compare(a.Machine, b.Machine), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func (w World) reach(s Space) error {
	connected, known := w.Spaces[s]
	switch {
	case !known:
		return fmt.Errorf("%w: workspace %q on %q", history.ErrUnknown, s.ID, s.Machine)
	case !connected:
		return fmt.Errorf("%w: workspace %q on %q", ErrOffline, s.ID, s.Machine)
	}
	return nil
}

// lineage lists a bead and everything above it, nearest first. A parent that
// can't be found is an error, since the Strand would be a guess.
func (w World) lineage(ref strand.BeadRef) ([]strand.BeadRef, error) {
	if blank(ref.Project, ref.Bead) {
		return nil, fmt.Errorf("%w: a bead needs a project ID and an issue ID", history.ErrInvalid)
	}
	g, ok := w.Graphs[ref.Project]
	if !ok {
		return nil, fmt.Errorf("%w: Beads project %q", ErrOffline, ref.Project)
	}
	parents := map[string]string{}
	for _, n := range g.Nodes {
		parents[n.ID] = n.Parent
	}
	var path []strand.BeadRef
	seen := map[string]bool{}
	for id := ref.Bead; id != ""; id = parents[id] {
		if seen[id] {
			return nil, fmt.Errorf("%w: parent cycle at %q", history.ErrUnknown, id)
		}
		seen[id] = true
		at, err := g.Ref(id)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", history.ErrUnknown, err)
		}
		if at.Project != ref.Project {
			return nil, fmt.Errorf("%w: expected %q, loaded %q", history.ErrProject, ref.Project, at.Project)
		}
		path = append(path, at)
	}
	return path, nil
}

// differs ignores a zero value, which means the caller didn't ask.
func differs[T comparable](asked, recorded T) bool {
	var zero T
	return asked != zero && asked != recorded
}

func blank(values ...string) bool {
	return slices.ContainsFunc(values, func(s string) bool { return strings.TrimSpace(s) == "" })
}
