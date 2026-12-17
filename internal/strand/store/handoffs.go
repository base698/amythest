package store

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
)

var ErrHandoff = errors.New("invalid Strand handoff")

// Handoff only exposes bead IDs, never raw flow endpoints (which may be
// session IDs). A route survives renames, reordering and changes of policy.
type Handoff struct {
	ID            string      `json:"id"`
	Scope         string      `json:"scope"`
	Source        string      `json:"source"`
	SourceTitle   string      `json:"sourceTitle"`
	Receiver      string      `json:"receiver"`
	ReceiverTitle string      `json:"receiverTitle"`
	Gate          string      `json:"gate"`
	Beads         []string    `json:"beads"`
	Tasks         []Milestone `json:"tasks"`
	Editable      bool        `json:"editable"`
	index         int
}
type Milestone struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
}

// Handoffs lists existing child-Strand handoffs only. A session link,
// ambiguous recipient or dangling edge must never become editable.
func Handoffs(g strand.Graph) []Handoff {
	out := []Handoff{}
	sources := map[string]*strand.Node{}
	members := map[string][]Milestone{}
	targets := map[[2]string][]*strand.Node{}
	for _, n := range g.Nodes {
		if n.Type == "epic" {
			if n.Workgraph != nil && n.Workgraph.ID != "" {
				sources["workgraph:"+n.Workgraph.ID] = n
			}
		} else if n.Type != "gate" && n.Status != "archived" {
			members[n.Parent] = append(members[n.Parent], Milestone{n.ID, n.Title, n.Status == "closed"})
			for _, f := range n.Handoffs {
				k := [2]string{f.From, f.To}
				targets[k] = append(targets[k], n)
			}
		}
	}
	used := map[string]int{}
	for _, scope := range g.Nodes {
		if scope.Type != "epic" || scope.Workgraph == nil || scope.Workgraph.Archived {
			continue
		}
		for i, f := range scope.Workgraph.Flows {
			src := sources[f.From]
			if src == nil || src.Parent != scope.ID || src.Workgraph.Archived {
				continue
			}
			var dst *strand.Node
			for _, n := range targets[[2]string{f.From, f.To}] {
				if f.Entry != "" && f.Entry != n.ID {
					continue
				}
				if dst != nil {
					dst = nil
					break
				}
				dst = n
			}
			if dst == nil {
				continue
			}
			if f.Entry != "" {
				child := sources[f.To]
				if child == nil || child.Parent != scope.ID || child.ID != dst.Parent || child.Workgraph.Archived {
					continue
				}
			} else if dst.Parent != scope.ID {
				continue
			}
			id, _ := gates.Digest([]string{g.ProjectID, scope.ID, src.ID, dst.ID})
			if j, ok := used[id]; ok {
				out[j].Editable = false
				continue
			}
			gate := f.Gate
			if gate == "" {
				gate = "approval"
			}
			editable := scope.Status != "closed" && (dst.Status == "open" || dst.Status == "blocked") && (gate == "complete" || gate == "approval" || gate == "milestone")
			used[id] = len(out)
			out = append(out, Handoff{ID: id, Scope: scope.ID, Source: src.ID, SourceTitle: src.Title, Receiver: dst.ID, ReceiverTitle: dst.Title,
				Gate: gate, Beads: append([]string{}, f.Beads...), Tasks: append([]Milestone{}, members[src.ID]...), Editable: editable, index: i})
		}
	}
	// Surface the routes that can still change before historical ones.
	slices.SortStableFunc(out, func(a, b Handoff) int {
		if a.Editable == b.Editable {
			return 0
		}
		if a.Editable {
			return -1
		}
		return 1
	})
	return out
}

func (h Handoff) validate(gate string, beads []string) error {
	if !h.Editable {
		return access.ErrForbidden
	}
	switch gate {
	case "approval", "complete":
		if len(beads) > 0 || gate == "complete" && len(h.Tasks) == 0 {
			return ErrHandoff
		}
	case "milestone":
		if len(beads) == 0 {
			return ErrHandoff
		}
		eligible := map[string]bool{}
		for _, t := range h.Tasks {
			eligible[t.ID] = true
		}
		for _, id := range beads {
			if !eligible[id] {
				return ErrHandoff
			}
			delete(eligible, id)
		}
	default:
		return ErrHandoff
	}
	if h.Gate == gate && slices.Equal(h.Beads, beads) {
		return ErrHandoff
	}
	return nil
}

// Edit just two keys. Preserve publication selections, session bindings,
// opaque extension data and numeric values that do not fit in a float64.
func (h Handoff) patch(raw json.RawMessage, gate string, beads []string) (json.RawMessage, error) {
	var doc, w map[string]json.RawMessage
	var flows []map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil || json.Unmarshal(doc["workgraph"], &w) != nil || json.Unmarshal(w["flows"], &flows) != nil || h.index >= len(flows) || flows[h.index] == nil {
		return nil, ErrHandoff
	}
	f := flows[h.index]
	f["gate"], _ = json.Marshal(gate)
	delete(f, "beads")
	if len(beads) > 0 {
		f["beads"], _ = json.Marshal(beads)
	}
	w["flows"], _ = json.Marshal(flows)
	doc["workgraph"], _ = json.Marshal(w)
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return canonical(b)
}

// ConfigureHandoff requires an approved structural change at the exact version
// the user inspected. It does not approve work or authorize dispatch.
func (s *Store) ConfigureHandoff(ctx context.Context, revision, scope, id, gate string, beads []string) error {
	if revision == "" || !token.MatchString(scope) {
		return ErrStale
	}
	return s.locked(ctx, func(t *transaction) error {
		if err := t.clean(); err != nil {
			return err
		}
		v, err := t.read(scope)
		if err != nil {
			return err
		}
		if v.Revision != revision {
			return ErrStale
		}
		state, err := t.state(v.gates)
		if err != nil {
			return err
		}
		if state == nil {
			return gates.ErrAuthority
		}
		e, err := t.build(v, state)
		if err != nil {
			return err
		}
		var route Handoff
		for _, h := range Handoffs(v.Graph) {
			if h.ID == id && h.Scope == scope {
				route = h
				break
			}
		}
		if route.ID == "" {
			return ErrHandoff
		}
		if err := route.validate(gate, beads); err != nil {
			return err
		}
		ref := strand.BeadRef{Project: v.ProjectID, Bead: route.Receiver}
		actor, err := e.Policy.Authorize(t.auth.proof, ref, access.Change, time.Now())
		if err != nil {
			return err
		}
		next := v.rows[scope]
		next.Metadata, err = route.patch(next.Metadata, gate, beads)
		if err != nil {
			return err
		}
		rows := maps.Clone(v.rows)
		rows[scope] = next
		proposed, err := t.projectRows(rows)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(Handoffs(proposed), func(h Handoff) bool { return h.ID == id && h.Gate == gate && slices.Equal(h.Beads, beads) }) {
			return ErrHandoff
		}
		sum, err := gates.Digest([]any{id, gate, beads})
		if err != nil {
			return err
		}
		human, err := e.Confirm(ctx, t.auth.proof, gates.Challenge{Ref: ref, Snapshot: v.Revision, Operation: "configure-handoff", Digest: sum})
		if err != nil {
			return err
		}
		if actor.ID != human.ID {
			return access.ErrForbidden
		}
		// Never bring back a spent approval when switching away and back.
		state.Generation[route.Receiver]++
		planned := v
		planned.Graph = proposed
		planned.Metadata = maps.Clone(v.Metadata)
		planned.Metadata[scope] = next.Metadata
		if _, err = t.build(planned, state); err != nil {
			return err
		}
		if err = t.persist(state); err != nil {
			return err
		}
		args := []string{"update", scope, "--if-revision=" + v.guard, "--metadata=" + string(next.Metadata)}
		if err = t.execute(v.rows, next, next, args, edges{}, ""); err != nil {
			return err
		}
		return t.refreshBlocks()
	})
}
