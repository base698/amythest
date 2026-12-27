package area

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/migration"
	"github.com/base698/amythest/internal/strand/store"
)

// Both native databases stay private until one manifest rename. The source
// retains the old records and their Dolt history as forwarding markers.
func (c *Catalog) transfer(ctx context.Context, m *manifest, v View, b, p *Bead) (View, error) {
	src, s, err := c.stage(ctx, m, b.Area)
	if err != nil {
		return View{}, err
	}
	dst, _, err := c.stage(ctx, m, p.Area)
	if err != nil {
		return View{}, err
	}
	dest, err := migration.OpenProject(ctx, filepath.Join(c.dir, dst.Path))
	if err != nil {
		return View{}, err
	}
	ids := map[string]string{}
	for _, n := range src.Nodes {
		if v.byID[n.ID] != nil && (n.ID == b.ID || ids[n.Parent] != "") {
			ids[n.ID] = dest.Prefix() + "-" + randomID()
		}
	}
	rows := []migration.AreaRow{}
	type patch struct {
		id   string
		edit store.Edit
	}
	var updates []patch
	for _, n := range src.Nodes {
		old := v.byID[n.ID]
		if old == nil {
			continue
		}
		next := old.AreaFields
		var remove []store.Link
		var deps []strand.Dependency
		moving := ids[n.ID] != ""
		for _, d := range n.Dependencies {
			if d.Type == "parent-child" {
				continue
			}
			target := ids[d.Target]
			switch {
			case moving && target != "":
				deps = append(deps, strand.Dependency{Type: d.Type, Target: target})
				continue
			case !moving && target == "":
				continue
			}
			ref := strand.BeadRef{Project: b.Area, Bead: d.Target}
			if !moving {
				remove = append(remove, store.Link{Type: d.Type, Target: ref})
				ref = strand.BeadRef{Project: p.Area, Bead: target}
			}
			switch d.Type {
			case "blocks":
				next.External = append(next.External, ref)
			case "related":
				next.Related = append(next.Related, ref)
			default:
				return View{}, invalid("cannot move an unsupported dependency")
			}
		}
		if !moving {
			if len(remove) > 0 {
				updates = append(updates, patch{n.ID, store.Edit{Area: &next, Remove: remove}})
			}
			continue
		}
		x := *n
		x.ID = ids[n.ID]
		x.Parent = ids[n.Parent]
		if n.ID == b.ID {
			x.Parent = p.ID
		}
		x.Dependencies = deps
		raw, err := json.Marshal(metadata{Fields: next, Legacy: old.Card, Board: old.Board})
		if err != nil {
			return View{}, err
		}
		rows = append(rows, migration.AreaRow{Node: x, Metadata: raw, Card: old.Card, DueDate: old.date()})
		marker := old.AreaFields
		marker.MovedTo = x.ID
		discarded := "discarded"
		updates = append(updates, patch{n.ID, store.Edit{Area: &marker, Status: &discarded}})
	}
	dst.Snapshot, err = dest.ImportAreaRows(ctx, rows, dst.Revision)
	if err != nil {
		return View{}, err
	}
	// Children are retired before their parents.
	for _, u := range slices.Backward(updates) {
		if err = s.Update(ctx, src.Revision, strand.BeadRef{Project: b.Area, Bead: u.id}, u.edit); err != nil {
			return View{}, err
		}
		src.Snapshot, err = s.Read(ctx)
		if err != nil {
			return View{}, err
		}
	}
	return c.publish(m, ids[b.ID])
}
