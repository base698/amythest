package area

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

type Affected struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}
type Deletion struct {
	Revision    string     `json:"revision"`
	Cascade     bool       `json:"cascade"`
	Items       []Affected `json:"items"`
	Moves       []Affected `json:"moves,omitempty"`
	Destination *Affected  `json:"destination,omitempty"`
	Links       []string   `json:"links,omitempty"`
	Reason      string     `json:"reason,omitempty"`
	Confirm     string     `json:"confirm,omitempty"`
}

func manualUser(actor string) bool {
	return actor != "" && actor != "runner" && !strings.HasPrefix(actor, "agent:")
}

// Manual completion is a separate user action. The runner and agents still
// submit for review, then close. Neither path answers a decision request.
func (v View) manualReason(b *Bead, actor, action string) string {
	if !manualUser(actor) {
		return "manual actions require a signed-in user"
	}
	if why := v.parentRestriction(v.Find(b.Parent)); why != "" {
		return why
	}
	if b.Status == "discarded" {
		return "restore the bead first"
	}
	if q := b.LatestRequest(); q != nil && q.State == "pending" {
		return "resolve or withdraw the pending request first"
	}
	if action == "reopen" {
		if b.Status != "closed" {
			return "only a closed bead can be reopened"
		}
		return ""
	}
	if b.Status == "closed" {
		return "already closed"
	}
	if b.Column == "blocked" {
		return "resolve blockers before closing"
	}
	if !b.Coordinator() {
		return ""
	}
	for _, n := range v.Nodes {
		if n.Parent == b.ID && n.Column != "done" && n.Column != "discarded" {
			return "finish the children first"
		}
	}
	return ""
}

func deletionHolds(n *Bead) []string {
	var holds []string
	if n.Status == "in_progress" || n.Session != "" {
		holds = append(holds, fmt.Sprintf("Release the active claim on “%s” (%s).", n.Title, n.ID))
	}
	for _, q := range n.Requests {
		if q.State == "pending" {
			holds = append(holds, fmt.Sprintf("Answer or withdraw the pending question on “%s” (%s).", n.Title, n.ID))
		} else if (q.State == "approved" || q.State == "changes") && q.ReceivedAt == "" {
			holds = append(holds, fmt.Sprintf("The requesting session “%s” must collect the answer on “%s” (%s).", q.Session, n.Title, n.ID))
		}
	}
	return holds
}

func (v View) preview(b *Bead, in Change) *Deletion {
	d := &Deletion{Revision: v.Revision, Cascade: in.Cascade}
	removed := map[string]bool{b.ID: true}
	if b.Level == "area" {
		d.Reason = "Area roots own the database and cannot be deleted here."
		return d
	}
	d.Reason = v.parentRestriction(v.Find(b.Parent))
	// The catalog is in parent-first order. Never follow prerequisite edges.
	for _, n := range v.Nodes {
		if in.Cascade && removed[n.Parent] {
			removed[n.ID] = true
		}
		if removed[n.ID] {
			d.Items = append(d.Items, Affected{n.ID, n.Title})
		} else if n.Parent == b.ID {
			d.Moves = append(d.Moves, Affected{n.ID, n.Title})
		}
	}
	if len(d.Moves) > 0 {
		dest := v.Find(b.Parent)
		if b.Level == "project" {
			dest = v.Find(in.Parent)
		}
		if dest == nil || dest.Area != b.Area || dest.Level != "project" || dest.ID == b.ID || v.parentRestriction(dest) != "" {
			d.Reason = "Choose another open project in this area for the children, or move them first."
		} else {
			d.Destination = &Affected{dest.ID, dest.Title}
		}
	}
	var reasons []string
	if d.Reason != "" {
		reasons = append(reasons, d.Reason)
	}
	for _, n := range v.Nodes {
		affected := removed[n.ID] || removed[n.Parent]
		if removed[n.ID] {
			for _, note := range n.Notes {
				d.Links = append(d.Links, n.ID+" → note "+note)
			}
			for repo := range n.Repositories {
				d.Links = append(d.Links, n.ID+" → repository "+repo)
			}
			if n.OriginalID != "" {
				d.Links = append(d.Links, n.ID+" → imported ID "+n.OriginalID+" (original stays deferred)")
			}
			if n.Card != nil && len(n.Card.Attachments) > 0 {
				d.Links = append(d.Links, fmt.Sprintf("%s · %d attachment links", n.ID, len(n.Card.Attachments)))
			}
		}
		for _, e := range n.Dependencies {
			other := v.Find(e.Target)
			if other == nil || (!removed[n.ID] && !removed[other.ID]) {
				continue
			}
			affected = true
			verb := e.Type
			switch verb {
			case "parent-child":
				verb = "belongs to"
			case "blocks":
				verb = "requires"
			case "related":
				verb = "links to"
			}
			d.Links = append(d.Links, fmt.Sprintf("%s (%s) %s %s (%s)", n.Title, n.ID, verb, other.Title, other.ID))
		}
		if affected {
			reasons = append(reasons, deletionHolds(n)...)
		}
	}
	d.Reason = strings.Join(reasons, "\n")
	slices.Sort(d.Links)
	if d.Reason == "" {
		raw, _ := json.Marshal(d)
		d.Confirm = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	return d
}

// Every affected database is staged privately. Publishing a single manifest
// makes native deletes, cross-area edge removal and reparenting visible together.
func (c *Catalog) deleteBeads(ctx context.Context, m *manifest, v View, b *Bead, actor string, in Change) (View, error) {
	if !manualUser(actor) || b == nil {
		return View{}, invalid("choose a bead as a signed-in user")
	}
	d := v.preview(b, in)
	if in.Action == "preview-delete" {
		v.Deletion = d
		return v, nil
	}
	if d.Reason != "" {
		return View{}, invalid(d.Reason)
	}
	if in.Confirm == "" || in.Confirm != d.Confirm {
		return View{}, invalid("preview this exact deletion before confirming")
	}
	removed := map[string]bool{}
	for _, x := range d.Items {
		removed[x.ID] = true
		n := v.Find(x.ID)
		if n.Card != nil {
			if m.DeletedCards == nil {
				m.DeletedCards = map[string]bool{}
			}
			m.DeletedCards[n.Card.ID] = true
		}
		if n.Origin != "" {
			repo := m.Sources[n.Origin]
			if repo.Items[n.OriginalID].Destination == "" {
				return View{}, store.ErrConflict
			}
			repo.Items[n.OriginalID] = Selection{Deleted: true}
		}
	}
	for alias, id := range v.Aliases {
		if removed[id] {
			removed[alias] = true
		}
	}
	for _, generation := range m.Stores {
		var ids []string
		moves := map[string]string{}
		edits := map[string]store.Edit{}
		for _, n := range generation.Nodes {
			if removed[n.ID] {
				ids = append(ids, n.ID)
				continue
			}
			survivor := v.byID[n.ID]
			if survivor == nil {
				continue
			}
			f := survivor.AreaFields
			drop := func(r strand.BeadRef) bool { return removed[r.Bead] }
			edit := store.Edit{}
			if slices.ContainsFunc(f.External, drop) || slices.ContainsFunc(f.Related, drop) {
				f.External = slices.DeleteFunc(slices.Clone(f.External), drop)
				f.Related = slices.DeleteFunc(slices.Clone(f.Related), drop)
				edit.Area = &f
			}
			if n.Parent == b.ID && d.Destination != nil {
				moves[n.ID] = d.Destination.ID
			}
			if edit.Area != nil {
				edits[n.ID] = edit
			}
		}
		if len(ids)+len(edits) == 0 {
			continue
		}
		g, s, err := c.stage(ctx, m, generation.ProjectID)
		if err != nil {
			return View{}, err
		}
		for id, edit := range edits {
			if err = s.Update(ctx, g.Revision, strand.BeadRef{Project: g.ProjectID, Bead: id}, edit); err != nil {
				return View{}, err
			}
			if g.Snapshot, err = s.Read(ctx); err != nil {
				return View{}, err
			}
		}
		if len(ids) > 0 {
			if g.Snapshot, err = s.DeleteAreaRows(ctx, g.Revision, ids, moves); err != nil {
				return View{}, err
			}
		}
	}
	next, err := project(m, "")
	if err != nil {
		return View{}, err
	}
	if len(next.Nodes) != len(v.Nodes)-len(d.Items) {
		return View{}, store.ErrConflict
	}
	for _, n := range next.Nodes {
		if removed[n.ID] {
			return View{}, store.ErrConflict
		}
		for _, e := range n.Dependencies {
			if removed[e.Target] {
				return View{}, store.ErrConflict
			}
		}
	}
	return c.publish(m, b.Parent)
}
