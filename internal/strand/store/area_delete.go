package store

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/gates"
)

// DeleteAreaRows is only for an unpublished copy of a managed area.
// Pass exact IDs, never a graph traversal or a native cascade flag.
func (s *Store) DeleteAreaRows(ctx context.Context, revision string, ids []string, moves map[string]string) (Snapshot, error) {
	var result Snapshot
	err := s.locked(ctx, func(t *transaction) error {
		if err := t.clean(); err != nil {
			return err
		}
		v, err := t.read("")
		if err != nil {
			return err
		}
		if v.Revision != revision {
			return ErrStale
		}
		if len(ids) == 0 || len(v.gates) > 0 {
			return gates.ErrAuthority
		}
		remaining := map[string]bool{}
		for id := range v.rows {
			remaining[id] = true
		}
		for _, id := range ids {
			var meta struct {
				Area strand.AreaFields `json:"amythest_area"`
			}
			r := v.rows[id]
			if !token.MatchString(id) || !remaining[id] || json.Unmarshal(r.Metadata, &meta) != nil || !slices.Contains([]string{"project", "strand", "task"}, meta.Area.Level) {
				return ErrProject
			}
			if err := localCheck(v, v.Graph, r, Edit{Parent: &strand.BeadRef{}}, false); err != nil {
				return err
			}
			delete(remaining, id)
		}
		// Batch all surviving children under their new parent. A project
		// with many tasks should cost one edge write, not a full read of
		// the database per child. Only staged stores use this operation.
		var batch strings.Builder
		for id, parent := range moves {
			r := v.rows[id]
			if !remaining[id] || !remaining[parent] || remaining[r.Parent] || !token.MatchString(id) {
				return ErrProject
			}
			dest := &strand.BeadRef{Project: t.project.ID, Bead: parent}
			_, ops, err := t.planEdges(v.rows, r, edges{Parent: dest})
			if err != nil {
				return err
			}
			if err := localCheck(v, v.Graph, r, Edit{Parent: dest}, false); err != nil {
				return err
			}
			batch.WriteString(ops)
		}
		if batch.Len() > 0 {
			if _, err = t.run(false, batch.String(), "batch"); err != nil {
				return err
			}
		}
		if _, err = t.run(false, "", append([]string{"delete", "--force"}, ids...)...); err != nil {
			return err
		}
		after, err := t.read("")
		if err != nil {
			return err
		}
		if len(after.rows) != len(remaining) {
			return ErrConflict
		}
		for id := range remaining {
			if after.rows[id].ID != id || moves[id] != "" && after.rows[id].Parent != moves[id] {
				return ErrConflict
			}
		}
		result = after.Snapshot
		return nil
	})
	return result, err
}
