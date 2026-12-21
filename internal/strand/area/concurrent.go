package area

import (
	"context"
	"os"

	"github.com/base698/amythest/internal/strand/store"
)

// Scoped operations can stage concurrently in different stores. Take the
// per-area lock first so another edit in the same area sees the latest rows
// without holding write.lock while waiting. Validate again under write.lock.
func (c *Catalog) reserveArea(ctx context.Context, in Change) (*os.File, error) {
	v, err := c.Read()
	if err != nil {
		return nil, err
	}
	if err = v.checkVersion(in); err != nil {
		return nil, err
	}
	key := in.Bead
	if in.Action == "new" {
		key = in.Parent
	}
	b := v.Find(key)
	if b == nil {
		return nil, store.ErrStale
	}
	return c.lockFile(ctx, "area-"+hashValue(b.Area)+".lock")
}

// Never replace a newer generation. Only edit, comment and new child can
// reach this code. Their parent and scope are in the same immutable store.
// Titles of areas also have a cross-store uniqueness constraint.
func (c *Catalog) mergeStage(in Change, actor string, g *generation) (*manifest, error) {
	current, latest, err := c.read()
	if err != nil {
		return nil, err
	}
	if err = latest.checkVersion(in); err != nil {
		return nil, err
	}
	for i, a := range current.Stores {
		if a.ProjectID != g.ProjectID {
			continue
		}
		if a.Path != g.Previous {
			return nil, store.ErrStale
		}
		if in.Action == "edit" && in.Title != "" {
			b := latest.Find(in.Bead)
			if b.Level == "area" {
				if _, err = latest.plan(b, nil, actor, in); err != nil {
					return nil, err
				}
			}
		}
		current.Stores[i] = *g
		current.pending = beginEvent(latest, actor, in)
		return current, nil
	}
	return nil, store.ErrStale
}
