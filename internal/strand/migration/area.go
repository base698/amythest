package migration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

// AreaRow is a fresh issue on a private staging copy. The original card
// preserves timestamps at their native precision and its full audit trail.
type AreaRow struct {
	strand.Node
	Metadata json.RawMessage
	Card     *board.Card
	DueDate  string
}

func (p *Project) Prefix() string { return p.prefix }

func (p *Project) ImportAreaRows(ctx context.Context, rows []AreaRow, revision string) (store.Snapshot, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	before, err := p.Read(ctx)
	if err != nil {
		return store.Snapshot{}, err
	}
	if revision != "" && before.Revision != revision {
		return store.Snapshot{}, store.ErrStale
	}
	ids := map[string]bool{}
	for _, n := range before.Nodes {
		ids[n.ID] = true
	}
	for _, x := range rows {
		if x.ID == "" || ids[x.ID] {
			return store.Snapshot{}, store.ErrConflict
		}
		ids[x.ID] = true
		r := bead{ID: x.ID, Type: x.Type, Title: x.Title, Description: x.Description, Acceptance: x.Acceptance, Priority: x.Priority, Assignee: x.Assignee, Status: x.Status, Labels: x.Labels, ExternalRef: x.ExternalRef}
		if err := json.Unmarshal(x.Metadata, &r.Metadata); err != nil {
			return store.Snapshot{}, err
		}
		dueDate := x.DueDate
		at := time.Now().UTC()
		if c := x.Card; c != nil {
			at = c.CreatedAt
			r.CreatedAt, r.UpdatedAt = stamp(at), stamp(c.UpdatedAt)
			if c.DoneAt != nil && x.Status == "closed" {
				r.ClosedAt = stamp(*c.DoneAt)
			}
			dueDate = c.DueDate
			for _, m := range c.Comments {
				r.Comments = append(r.Comments, beadComment{commentID(c.ID, m.ID), x.ID, m.Author, m.Body, *stamp(m.CreatedAt)})
			}
		}
		if dueDate != "" {
			due, err := time.Parse(time.DateOnly, dueDate)
			if err != nil {
				return store.Snapshot{}, err
			}
			r.DueAt = &due
		}
		if x.Parent != "" {
			r.Dependencies = append(r.Dependencies, beadLink{x.ID, x.Parent, "parent-child", *stamp(at)})
		}
		for _, d := range x.Dependencies {
			if d.Type != "parent-child" {
				r.Dependencies = append(r.Dependencies, beadLink{x.ID, d.Target, d.Type, *stamp(at)})
			}
		}
		if err := enc.Encode(r); err != nil {
			return store.Snapshot{}, err
		}
	}
	err = p.locked(ctx, func(lock *os.File) error { _, err := p.bd(ctx, lock, buf.Bytes(), "import", "-"); return err })
	if err != nil {
		return store.Snapshot{}, err
	}
	snap, err := p.Read(ctx)
	if err != nil {
		return snap, err
	}
	if len(snap.Nodes) != len(ids) {
		return snap, fmt.Errorf("expected %d beads after import, got %d", len(ids), len(snap.Nodes))
	}
	byID := map[string]*strand.Node{}
	for _, n := range snap.Nodes {
		byID[n.ID] = n
	}
	for _, x := range rows {
		n := byID[x.ID]
		if n == nil || n.Type != x.Type || n.Title != x.Title || n.Description != x.Description || n.Acceptance != x.Acceptance || n.Status != x.Status || n.Parent != x.Parent || n.Assignee != x.Assignee || n.Priority != x.Priority || !slices.Equal(n.Labels, slices.Sorted(slices.Values(x.Labels))) {
			return snap, fmt.Errorf("area import mismatch for %s", x.ID)
		}
		for _, d := range x.Dependencies {
			if d.Type != "parent-child" && !slices.Contains(n.Dependencies, d) {
				return snap, fmt.Errorf("missing dependency on %s", x.ID)
			}
		}
	}
	return snap, nil
}
