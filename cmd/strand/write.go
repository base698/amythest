package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

type receipt struct {
	Operation string `json:"operation"`
	Project   string `json:"project_id"`
	ID        string `json:"id,omitempty"`
	Recovery  string `json:"recovery,omitempty"`
}

func (c command) printReceipt(out io.Writer, r receipt) error {
	if c.json {
		return json.NewEncoder(out).Encode(r)
	}
	_, err := fmt.Fprintln(out, strings.TrimSpace(r.Operation+" "+r.ID+" "+r.Recovery))
	return err
}

func (c command) recover(ctx context.Context, out io.Writer, s *store.Store, repo string) error {
	// Recheck the caller's project after Open. Recover will revalidate
	// the pinned project and journal under the store lock.
	p, err := readProject(repo)
	if err != nil {
		return err
	}
	if p.ID != c.value["project"] {
		return store.ErrProject
	}
	result, err := s.Recover(ctx)
	if err != nil {
		return err
	}
	r := receipt{Operation: c.op, Project: p.ID, ID: result.Ref.Bead, Recovery: "none"}
	if r.ID != "" {
		r.Recovery = "unapplied"
		if result.Applied {
			r.Recovery = "applied"
		}
	}
	return c.printReceipt(out, r)
}

func (c command) write(ctx context.Context, out io.Writer, s *store.Store, v store.Snapshot) error {
	if c.value["if-revision"] != v.Revision {
		return store.ErrStale
	}
	// The store rechecks this same whole-project revision under its
	// writer lock. Never silently replace a caller's stale guard.
	check := newChecks(v)
	var ref strand.BeadRef
	var err error
	if c.op == "create" {
		in := store.NewIssue{
			Title: c.value["title"], Type: c.value["type"], Priority: c.priority,
			Description: c.value["description"], Acceptance: c.value["acceptance"],
			Assignee: c.value["assignee"], ExternalRef: c.value["external-ref"],
		}
		if id := c.value["parent"]; id != "" {
			parent, err := check.parent(id)
			if err != nil {
				return err
			}
			in.Parent = &parent
		}
		ref, err = s.Create(ctx, v.Revision, in)
	} else {
		ref, err = check.ref(c.args[0])
		if err != nil {
			return err
		}
		edit, planErr := c.edit(check, ref.Bead)
		if planErr != nil {
			return planErr
		}
		err = s.Update(ctx, v.Revision, ref, edit)
	}
	if err != nil {
		return err
	}
	return c.printReceipt(out, receipt{Operation: c.op, Project: ref.Project, ID: ref.Bead})
}

func (c command) edit(check checks, id string) (store.Edit, error) {
	var e store.Edit
	switch c.op {
	case "update":
		field := func(key string) *string {
			if value, ok := c.value[key]; ok {
				return &value
			}
			return nil
		}
		e.Title, e.Description = field("title"), field("description")
		e.Acceptance, e.Assignee = field("acceptance"), field("assignee")
		e.Priority = c.priority
	case "nest":
		p, err := check.parent(c.args[1])
		if err != nil {
			return e, err
		}
		e.Parent = &p
	case "link":
		target, err := check.ref(c.args[1])
		if err != nil {
			return e, err
		}
		e.Add = []store.Link{{Type: c.value["type"], Target: target}}
	case "close":
		if check.nodes[id].Status == "closed" {
			return e, fmt.Errorf("%s is already closed", id)
		}
		status := "closed"
		e.Status = &status
	case "reopen":
		if check.nodes[id].Status != "closed" {
			return e, fmt.Errorf("reopen requires a closed bead, %s is %s", id, check.nodes[id].Status)
		}
		status := "open"
		e.Status = &status
	default:
		return e, fmt.Errorf("unsupported edit %q", c.op)
	}
	// A new prerequisite on a container also holds its descendants.
	if c.op == "nest" || c.op == "close" || c.op == "reopen" || c.op == "link" && c.value["type"] == "blocks" {
		if err := check.descendants(id, c.op); err != nil {
			return e, err
		}
	}
	return e, nil
}

var errHeld = errors.New("write held")

// Local edits are limited to plain work. Evaluate the unfiltered snapshot
// without any verdicts. A closed task can lack ancestor holds, so check the
// entire path explicitly, including the old path before a move.
type checks struct {
	view   store.Snapshot
	nodes  map[string]*strand.Node
	states map[string]strand.Readiness
}

func newChecks(v store.Snapshot) checks {
	nodes := make(map[string]*strand.Node, len(v.Nodes))
	for _, n := range v.Nodes {
		nodes[n.ID] = n
	}
	return checks{v, nodes, strand.Evaluate(v.Graph, nil)}
}

func (c checks) ref(id string) (strand.BeadRef, error) {
	ref, err := c.view.Ref(id)
	if err != nil {
		return ref, fmt.Errorf("%w (writes require full local bead IDs)", err)
	}
	for key := id; key != ""; key = c.nodes[key].Parent {
		n := c.nodes[key]
		if n == nil {
			return ref, fmt.Errorf("%w: missing ancestor %s", errHeld, key)
		}
		if key != id && n.Status == "closed" {
			return ref, fmt.Errorf("%w: closed ancestor %s", errHeld, key)
		}
		if err := c.plain(n); err != nil {
			return ref, err
		}
	}
	return ref, nil
}

func (c checks) plain(n *strand.Node) error {
	if n.Type == "gate" || n.Workgraph != nil || len(n.Handoffs) != 0 || len(n.HandoffWarnings) != 0 {
		return fmt.Errorf("%w: %s is a gate or managed by a workgraph", errHeld, n.ID)
	}
	// Don't interpret approval records or assume unfamiliar Strand policy
	// data grants permission. Ordinary third-party fields stay in the store.
	if raw := c.view.Metadata[n.ID]; len(raw) != 0 {
		var meta map[string]json.RawMessage
		if err := json.Unmarshal(raw, &meta); err != nil {
			return fmt.Errorf("%w: can't verify metadata on %s", errHeld, n.ID)
		}
		for key := range meta {
			switch strings.ToLower(key) {
			case "strand", "workgraph", "review", "reviews", "approval", "takeover":
				return fmt.Errorf("%w: cannot verify %s on %s", errHeld, key, n.ID)
			}
		}
	}
	if n.Status != "open" && n.Status != "in_progress" && n.Status != "closed" {
		return fmt.Errorf("%w: %s has status %q", errHeld, n.ID, n.Status)
	}
	for _, h := range c.states[n.ID].Holds {
		if h.Kind != strand.HoldStage && h.Kind != strand.HoldContainer {
			return fmt.Errorf("%w: %s: %s %s %s", errHeld, n.ID, h.Kind, h.Source, h.Detail)
		}
	}
	return nil
}

func (c checks) parent(id string) (strand.BeadRef, error) {
	ref, err := c.ref(id)
	if err != nil {
		return ref, err
	}
	n := c.nodes[id]
	if n.Type != "epic" || n.Status == "closed" {
		return ref, fmt.Errorf("parent %s must be an open or in-progress epic", id)
	}
	return ref, nil
}

func (c checks) descendants(id, op string) error {
	tree, err := c.view.Subtree(id)
	if err != nil {
		return err
	}
	for _, child := range tree.Nodes[1:] {
		if err := c.plain(child); err != nil {
			return err
		}
		if op == "close" && child.Status != "closed" {
			return fmt.Errorf("%w: unfinished descendant %s", errHeld, child.ID)
		}
	}
	return nil
}
