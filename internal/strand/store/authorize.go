package store

import (
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
)

func forward(status string) bool {
	switch status {
	case "in_progress", "hooked", "verify", "review", "closed":
		return true
	}
	return false
}

// Never accept a verdict map as evidence. Even without a configured
// authority, an existing handoff must not be bypassed by a status write.
func localCheck(v view, next strand.Graph, after issue, edit Edit, claim bool) error {
	if edit.Status != nil {
		switch after.Status {
		case "open", "blocked", "deferred", "triage", "backlog", "in_progress", "hooked", "verify", "closed":
		case "review", "discarded":
			if edit.Area == nil {
				return access.ErrForbidden
			}
		default:
			return access.ErrForbidden
		}
	}
	structure := edit.Controller != nil || edit.Parent != nil || len(edit.Remove) > 0
	progress := edit.Status != nil && forward(after.Status) || edit.Assignee != nil && *edit.Assignee != ""
	if !structure && !progress {
		return nil
	}
	if progress {
		r := strand.Evaluate(v.Graph, nil)[after.ID]
		// Only explicit area coordinators can claim an epic. Native readiness,
		// prerequisite and handoff holds still apply.
		coordinator := edit.Area != nil && after.Type == "epic" && edit.Area.Coordinator() &&
			len(r.Holds) == 1 && r.Holds[0].Kind == strand.HoldContainer
		if claim && !r.Claimable && !coordinator {
			return ErrNotReady
		}
		for _, h := range r.Holds {
			if h.Kind == strand.HoldHandoff || h.Kind == strand.HoldAncestor {
				return ErrNotReady
			}
		}
	}
	// Inspect both paths and the moved subtree. Unknown policy data is
	// never imported as an approval. Leave unrelated plain roots usable.
	for _, g := range []strand.Graph{v.Graph, next} {
		affected := map[string]bool{after.ID: true}
		sources := map[string]bool{}
		for _, n := range g.Nodes {
			if structure && affected[n.Parent] {
				affected[n.ID] = true
			}
			if n.Workgraph != nil {
				for _, f := range n.Workgraph.Flows {
					sources[f.From] = true
				}
			}
		}
		for i := len(g.Nodes) - 1; i >= 0; i-- {
			n := g.Nodes[i]
			if !affected[n.ID] {
				continue
			}
			affected[n.Parent] = true
			if n.Type == "gate" || structure && (len(n.Handoffs)+len(n.HandoffWarnings) > 0 ||
				n.Workgraph != nil && (len(n.Workgraph.Flows) > 0 || sources["workgraph:"+n.Workgraph.ID])) {
				return gates.ErrAuthority
			}
			var meta map[string]json.RawMessage
			if b := v.Metadata[n.ID]; len(b) > 0 {
				if err := json.Unmarshal(b, &meta); err != nil {
					return gates.ErrAuthority
				}
			}
			for key := range meta {
				switch strings.ToLower(key) {
				case "strand", "review", "reviews", "approval", "takeover":
					return gates.ErrAuthority
				}
			}
		}
	}
	return nil
}

// authorize checks the complete plan under strand.lock, before any command
// or intent. It can only tighten the durable state before a bd mutation.
// A lost write may invalidate a review unnecessarily, never reuse one.
func (t *transaction) authorize(v view, next strand.Graph, after issue, edit Edit, claim bool) (*gates.State, error) {
	before := v.rows[after.ID]
	create := before.ID == ""
	if create && forward(after.Status) {
		return nil, access.ErrForbidden
	}
	state, err := t.state(v.gates)
	if err != nil {
		return nil, err
	}
	if state == nil {
		return nil, localCheck(v, next, after, edit, claim)
	}
	if edit.Area != nil {
		return nil, gates.ErrAuthority
	}
	planned := v
	planned.Graph = next
	planned.Metadata = maps.Clone(v.Metadata)
	planned.Metadata[after.ID] = after.Metadata
	engine, err := t.build(v, state)
	if err != nil {
		return nil, err
	}
	ref := strand.BeadRef{Project: t.project.ID, Bead: after.ID}
	proof := t.auth.proof
	now := time.Now()
	var actor review.Actor
	structural := edit.Controller != nil || !create && (edit.Parent != nil || len(edit.Remove) != 0)
	content := edit.Title != nil || edit.Description != nil || edit.Acceptance != nil || edit.Priority != nil || len(edit.Add) > 0 || structural
	advance := edit.Status != nil && forward(after.Status)
	if create {
		// New roots have no existing ref. Check project Edit against
		// their actual, proposed identity. Check children on the parent.
		switch after.Status {
		case "open", "blocked", "deferred", "triage", "backlog":
		default:
			return nil, access.ErrForbidden
		}
		engine, err = t.build(planned, state)
		if err != nil {
			return nil, err
		}
		target := ref
		if after.Parent != "" {
			target.Bead = after.Parent
		}
		actor, err = engine.Policy.Authorize(proof, target, access.Change, now)
		if err != nil {
			return nil, err
		}
		if after.Assignee != "" && engine.Tasks[ref.Bead].Block() {
			return nil, ErrNotReady
		}
	} else {
		task := engine.Tasks[ref.Bead]
		if content || edit.Assignee != nil || edit.Status == nil {
			actor, err = engine.Policy.Authorize(proof, ref, access.Change, now)
			if err != nil {
				return nil, err
			}
		}
		if edit.Status != nil {
			statusActor, err := engine.Policy.AuthorizeStatus(proof, ref, after.Status, now)
			if err != nil {
				return nil, err
			}
			actor = statusActor
		}
		if advance || edit.Assignee != nil && after.Assignee != "" {
			if err = task.Independent(actor.ID, after.Assignee); err != nil {
				return nil, err
			}
			if err = task.Check(review.Start); err != nil {
				return nil, err
			}
			if err = task.Check(review.Handoff); err != nil {
				return nil, err
			}
			if task.Readiness.Blocked || claim && !task.Readiness.Claimable {
				return nil, ErrNotReady
			}
			// Changing reviewed inputs in the same write would authorize
			// a different result. Require two writes and a fresh read.
			if content {
				return nil, access.ErrForbidden
			}
		}
		if state.Blocked[after.ID] && edit.Status != nil && after.Status != before.Status {
			return nil, ErrNotReady
		}
		if before.Status == "closed" && (content || edit.Assignee != nil || advance && after.Status != "closed") {
			return nil, access.ErrForbidden
		}
	}
	if structural {
		hash, err := gates.Digest(after)
		if err != nil {
			return nil, err
		}
		human, err := engine.Confirm(t.ctx, proof, gates.Challenge{Ref: ref, Snapshot: v.Revision, Operation: "structure", Digest: hash})
		if err != nil {
			return nil, err
		}
		if actor.ID != human.ID {
			return nil, access.ErrForbidden
		}
	}
	if !create && fingerprint(before) == fingerprint(after) {
		return state, nil
	}
	// Invalidate before a possible interrupted command, including retries
	// that restore the same text, parent, dependencies or manifest.
	if content || forward(before.Status) && !forward(after.Status) {
		state.Generation[after.ID]++
	}
	if content || claim || advance && after.Status != "closed" {
		state.Contribute(after.ID, access.Identity(actor.ID))
	}
	if strings.TrimSpace(after.Assignee) != "" {
		state.Contribute(after.ID, access.User(after.Assignee))
		state.Contribute(after.ID, access.Identity(after.Assignee))
	}
	if _, err = t.build(planned, state); err != nil {
		return nil, err
	}
	if err = t.persist(state); err != nil {
		return nil, err
	}
	return state, nil
}

func (t *transaction) refreshBlocks() error {
	v, err := t.read("")
	if err != nil {
		return err
	}
	state, err := t.state(v.gates)
	if err != nil {
		return err
	}
	if state == nil {
		return gates.ErrAuthority
	}
	engine, err := t.build(v, state)
	if err != nil {
		return err
	}
	return t.projectBlocks(v, state, engine)
}
