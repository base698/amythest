package area

import "slices"

// Board order belongs to a set of siblings in one projected column. Keep
// native graph traversal, runner selection and bead versions independent.
func (b *Bead) columnKey() string { return b.Column + "/" + b.Parent }

// Only manually ordered columns need a list. Drop departed cards and append
// newcomers in native order. The next publication saves the reconciled lists.
func (v *View) projectColumnOrder(saved map[string][]string) {
	v.ColumnOrder = map[string][]string{}
	if len(saved) == 0 {
		return
	}
	seen := map[string]bool{}
	for key, ids := range saved {
		for _, id := range ids {
			if b := v.byID[id]; b != nil && b.columnKey() == key && !seen[id] {
				v.ColumnOrder[key] = append(v.ColumnOrder[key], id)
				seen[id] = true
			}
		}
	}
	for _, b := range v.Nodes {
		key := b.columnKey()
		if !seen[b.ID] && len(v.ColumnOrder[key]) > 0 {
			v.ColumnOrder[key] = append(v.ColumnOrder[key], b.ID)
		}
	}
}

func (c *Catalog) reorder(m *manifest, v View, b *Bead, actor string, in Change) (View, error) {
	if !manualUser(actor) {
		return View{}, invalid("reordering requires a signed-in user")
	}
	target := v.Find(in.Target)
	if target == nil || target == b || target.Parent != b.Parent || target.Column != b.Column ||
		b.Column == "discarded" || (in.Kind != "before" && in.Kind != "after") {
		return View{}, invalid("choose a position before or after a sibling in this column")
	}
	key := b.columnKey()
	ids := v.ColumnOrder[key]
	if len(ids) == 0 {
		for _, n := range v.Nodes {
			if n.columnKey() == key {
				ids = append(ids, n.ID)
			}
		}
	}
	from, to := slices.Index(ids, b.ID), slices.Index(ids, target.ID)
	if from < to {
		to--
	}
	if in.Kind == "after" {
		to++
	}
	if from == to {
		v.Changed = b.ID
		return v, nil
	}
	v.ColumnOrder[key] = slices.Insert(slices.Delete(ids, from, from+1), to, b.ID)
	m.ColumnOrder = v.ColumnOrder
	out, err := c.publish(m, b.ID)
	if err == nil && in.PreferDelta {
		out.changedRows(v)
	}
	return out, err
}
