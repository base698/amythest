// Package sessionview builds a read-only bead history from an authorized
// snapshot. The graph supplies today's roles. Only history owns the runs.
package sessionview

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/history"
	"github.com/base698/amythest/internal/strand/routing"
)

// Details enriches existing records only. Supply recorded Router.Runs, Work
// timestamps by run ID, and available, readable media by full evidence key.
type Details struct {
	Routes map[string]routing.Route
	Times  map[string]Timing
	Media  map[history.Evidence]string
}

type Timing struct {
	Started, Finished time.Time
}

type View struct {
	Bead            strand.BeadRef `json:"bead"`
	ControllerScope string         `json:"controller_scope,omitempty"` // owning bead ID
	Sessions        []Session      `json:"sessions"`
	// Filed holds milestones and filings whose producing run isn't on this bead.
	Filed []Item `json:"filed,omitempty"`
}

// A conversation may have held several roles and resumed in several Work
// sessions. A role does not establish who ran a particular turn.
type Session struct {
	StrandID          string        `json:"strand_id,omitempty"`
	Provider          string        `json:"provider"`
	Title             string        `json:"title,omitempty"`
	CurrentController bool          `json:"current_controller,omitempty"`
	FormerController  bool          `json:"former_controller,omitempty"`
	Members           []Member      `json:"members,omitempty"`
	Work              []WorkSession `json:"work,omitempty"`
}

type Member struct {
	Bead   string `json:"bead"`
	Queued bool   `json:"queued,omitempty"`
	Helper bool   `json:"helper,omitempty"`
}

type WorkSession struct {
	history.Session                   // includes the original Work project label
	CurrentProject  string            `json:"current_project,omitempty"`
	Bindings        []history.Binding `json:"bindings"`
	Runs            []Run             `json:"runs"`
}

type Run struct {
	history.Run
	StartedAt     *time.Time     `json:"started_at,omitempty"`
	FinishedAt    *time.Time     `json:"finished_at,omitempty"`
	DurationMS    *int64         `json:"duration_ms,omitempty"`
	Route         *routing.Route `json:"route,omitempty"`
	RouteConflict bool           `json:"route_conflict,omitempty"`
	Evidence      []Item         `json:"evidence,omitempty"`
}

type Item struct {
	history.Evidence
	Source        string `json:"source"` // exact, suggested or filed
	FiledBy       string `json:"filed_by,omitempty"`
	FilingVersion int64  `json:"filing_version,omitempty"`
	MediaHash     string `json:"media_hash,omitempty"`
}

// Build expects a whole parent-first graph from Strand and a stable History.
// Call under the owner's read lock. It neither plans routes nor reads Work.
func Build(g strand.Graph, ref strand.BeadRef, h *history.History, d Details) (View, error) {
	if h == nil || strings.TrimSpace(ref.Project) == "" || strings.TrimSpace(ref.Bead) == "" {
		return View{}, fmt.Errorf("%w: need history, project and bead", history.ErrInvalid)
	}
	if g.ProjectID != ref.Project {
		return View{}, history.ErrProject
	}
	if _, err := g.Ref(ref.Bead); err != nil {
		return View{}, fmt.Errorf("%w: %w", history.ErrUnknown, err)
	}

	v := View{Bead: ref, Sessions: []Session{}}
	// Indices remain stable across appends. Without a provider reference,
	// never join on an empty ID, pane, label, or even a matching Work ID.
	byID := map[string]int{}
	session := func(id string) *Session {
		if i, ok := byID[id]; ok {
			return &v.Sessions[i]
		}
		if id != "" {
			byID[id] = len(v.Sessions)
		}
		v.Sessions = append(v.Sessions, Session{StrandID: id})
		return &v.Sessions[len(v.Sessions)-1]
	}
	v.addRoles(g, session)

	a := h.On(ref)
	items, filed := evidence(a, d.Media)
	v.Filed = filed
	bindings := map[string][]history.Binding{}
	for _, b := range a.Bindings {
		bindings[b.Session] = append(bindings[b.Session], b)
	}
	runs := map[string][]Run{}
	for _, r := range a.Runs {
		row := Run{Run: r, Evidence: items[r.ID]}
		row.setTiming(d.Times[r.ID])
		if route, ok := d.Routes[r.ID]; ok {
			if route.Session == r.Session && route.Bead == ref && route.Strand.Project == ref.Project {
				row.Route = &route
			} else {
				// A stale join must neither disclose another route nor hide this run.
				row.RouteConflict = true
			}
		}
		runs[r.Session] = append(runs[r.Session], row)
	}
	for _, s := range a.Sessions {
		group := session(s.StrandID())
		group.Provider = cmp.Or(group.Provider, s.Agent)
		work := WorkSession{
			Session: s, CurrentProject: h.Project(s.ID), Bindings: bindings[s.ID], Runs: runs[s.ID],
		}
		if work.Runs == nil {
			work.Runs = []Run{}
		}
		slices.SortFunc(work.Bindings, func(a, b history.Binding) int { return cmp.Compare(a.Version, b.Version) })
		slices.SortFunc(work.Runs, func(a, b Run) int {
			return cmp.Or(start(b).Compare(start(a)), cmp.Compare(a.ID, b.ID))
		})
		group.Work = append(group.Work, work)
	}
	for _, group := range v.Sessions {
		slices.SortFunc(group.Work, func(a, b WorkSession) int {
			return cmp.Or(latest(b).Compare(latest(a)), cmp.Compare(a.ID, b.ID))
		})
	}
	return v, nil
}

// The nearest workgraph supplies controller context, even through plain
// grouping epics. At its root show its member roster, stopping at nested
// workgraphs. On a member bead show only that bead's own membership.
func (v *View) addRoles(g strand.Graph, session func(string) *Session) {
	owner := map[string]*strand.Node{}
	for _, n := range g.Nodes {
		owner[n.ID] = owner[n.Parent]
		if w := n.Workgraph; w != nil && (w.Controller != nil || len(w.PriorControllers) > 0 ||
			n.Type == "epic" && (w.ID != "" || len(w.Flows) > 0)) {
			owner[n.ID] = n
		}
	}
	metadata := func(m strand.Session) *Session {
		s := session(m.ID)
		s.Provider = cmp.Or(s.Provider, m.Provider)
		s.Title = cmp.Or(s.Title, m.Title)
		return s
	}
	if root := owner[v.Bead.Bead]; root != nil {
		v.ControllerScope = root.ID
		w := root.Workgraph
		if c := w.Controller; c != nil && c.ID != "" {
			metadata(*c).CurrentController = true
		}
		for _, c := range slices.Backward(w.PriorControllers) {
			if c.ID != "" {
				metadata(c).FormerController = true
			}
		}
	}
	for _, n := range g.Nodes {
		if n.ID != v.Bead.Bead && (owner[n.ID] == nil || owner[n.ID].ID != v.Bead.Bead) {
			continue
		}
		if w := n.Workgraph; w != nil && w.Member != nil && w.Member.ID != "" {
			m := w.Member
			s := metadata(*m)
			s.Members = append(s.Members, Member{Bead: n.ID, Queued: m.Queued, Helper: m.Helper})
		}
	}
}

func (r *Run) setTiming(t Timing) {
	if !t.Started.IsZero() {
		r.StartedAt = &t.Started
	}
	if !t.Finished.IsZero() {
		r.FinishedAt = &t.Finished
	}
	if r.StartedAt != nil && r.FinishedAt != nil && !t.Finished.Before(t.Started) {
		ms := t.Finished.Sub(t.Started).Milliseconds()
		r.DurationMS = &ms
	}
}

func start(r Run) time.Time {
	if r.StartedAt != nil {
		return *r.StartedAt
	}
	return time.Time{}
}

func latest(s WorkSession) time.Time {
	if len(s.Runs) > 0 {
		return start(s.Runs[0])
	}
	return time.Time{}
}

var digest = regexp.MustCompile(`^[a-f0-9]{64}$`)

// History.On has already resolved exact vs suggested and the latest filing.
// A filing annotates a local reference, including a suggestion. A shared
// commit on another run is a different reference.
func evidence(a history.Activity, media map[history.Evidence]string) (map[string][]Item, []Item) {
	filings := map[history.Evidence]history.Filing{}
	for _, f := range a.Filed {
		filings[f.Evidence] = f
	}
	item := func(e history.Evidence, source string) Item {
		f := filings[e]
		delete(filings, e)
		i := Item{Evidence: e, Source: source, FiledBy: f.By, FilingVersion: f.Version}
		if (e.Kind == history.Commit || e.Kind == history.Attachment) && digest.MatchString(media[e]) {
			i.MediaHash = media[e]
		}
		return i
	}
	runs := map[string][]Item{}
	for _, e := range a.Evidence {
		runs[e.Run] = append(runs[e.Run], item(e, "exact"))
	}
	for _, e := range a.Suggested {
		runs[e.Run] = append(runs[e.Run], item(e, "suggested"))
	}
	var filed []Item
	for _, f := range a.Filed {
		if _, ok := filings[f.Evidence]; ok {
			filed = append(filed, item(f.Evidence, "filed"))
		}
	}
	return runs, filed
}
