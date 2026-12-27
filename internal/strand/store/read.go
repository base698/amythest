package store

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/base698/amythest/internal/strand"
)

// Snapshot.Revision covers the whole project, including raw issue metadata,
// typed edges and native ready membership. Pass it unchanged to a write.
type Snapshot struct {
	strand.Graph
	Revision string                     `json:"revision"`
	Metadata map[string]json.RawMessage `json:"metadata"`
}

func (s *Store) Read(ctx context.Context) (Snapshot, error) {
	var out Snapshot
	err := s.locked(ctx, func(t *transaction) error {
		if err := t.clean(); err != nil {
			return err
		}
		view, err := t.read("")
		if err == nil {
			out = view.Snapshot
		}
		return err
	})
	return out, err
}

// Keep the native row separate from the projection. In particular, a
// parent projected from workgraph.parentId is not a removable native edge.
type issue struct {
	strand.Node
	DueAt    string          `json:"due_at,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

type table map[string]issue

type view struct {
	Snapshot
	rows  table
	guard string
	gates []byte
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Canonicalize objects without passing unknown numbers through float64.
func canonical(b []byte) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

func order(a, b strand.Dependency) int {
	return cmp.Or(cmp.Compare(a.Target, b.Target), cmp.Compare(a.Type, b.Type))
}

func (t *transaction) list() (table, string, error) {
	var all []map[string]json.RawMessage
	if err := t.snapshotQuery(&all, "list", "--all", "--include-gates", "--include-infra", "--include-templates", "--limit", "0"); err != nil {
		return nil, "", err
	}
	if all == nil {
		return nil, "", errors.New("bd list: missing rows")
	}
	rows := make(table, len(all))
	raw := make(map[string]json.RawMessage, len(all))
	for _, fields := range all {
		// bd doesn't promise order for these sets. Preserve the full edge
		// records (including attributes Strand doesn't own) in the revision.
		for _, k := range []string{"labels", "dependencies"} {
			if fields[k] == nil {
				continue
			}
			var set []json.RawMessage
			if err := json.Unmarshal(fields[k], &set); err != nil {
				return nil, "", err
			}
			for i, b := range set {
				c, err := canonical(b)
				if err != nil {
					return nil, "", err
				}
				set[i] = c
			}
			slices.SortFunc(set, func(a, b json.RawMessage) int { return bytes.Compare(a, b) })
			fields[k], _ = json.Marshal(set)
		}
		b, err := json.Marshal(fields)
		if err != nil {
			return nil, "", err
		}
		b, err = canonical(b)
		if err != nil {
			return nil, "", err
		}
		var r issue
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, "", err
		}
		if r.ID == "" || raw[r.ID] != nil {
			return nil, "", fmt.Errorf("missing or duplicate issue %q", r.ID)
		}
		// bd advances updated_at on writes, outside our recovery journal.
		_ = json.Unmarshal(fields["updated_at"], &r.UpdatedAt)
		slices.SortFunc(r.Dependencies, order)
		slices.Sort(r.Labels)
		raw[r.ID], rows[r.ID] = b, r
	}
	b, err := json.Marshal(raw)
	return rows, digest(b), err
}

// Use the existing JSONL reader for Herdr archive, handoff and legacy
// parent semantics, both for real rows and to validate proposed changes.
func (t *transaction) projectRows(rows table) (strand.Graph, error) {
	var data bytes.Buffer
	enc := json.NewEncoder(&data)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			return strand.Graph{}, err
		}
	}
	g, err := strand.ReadSnapshotReader(&data)
	g.ProjectID = t.project.ID
	return g, err
}

// Bracket ready and the signed bd update guard with identical lists. A
// moving database is a conflict, never an excuse to use an older export.
func (t *transaction) read(target string) (view, error) {
	for range 3 {
		rows, first, err := t.list()
		if err != nil {
			return view{}, err
		}
		var candidates []struct{ ID string }
		if err := t.snapshotQuery(&candidates, "ready", "--brief", "--limit", "0"); err != nil {
			return view{}, err
		}
		if candidates == nil {
			return view{}, errors.New("bd ready: missing rows")
		}
		ready := make(map[string]bool, len(candidates))
		for _, n := range candidates {
			if n.ID == "" {
				return view{}, errors.New("bd ready: missing issue ID")
			}
			ready[n.ID] = true
		}
		var guard string
		if target != "" {
			if rows[target].ID == "" {
				return view{}, fmt.Errorf("%w: unknown bead %q", ErrStale, target)
			}
			var shown []struct{ ID, Revision string }
			if err := t.query(&shown, "show", "--brief-deps", "--id="+target); err != nil {
				return view{}, err
			}
			if len(shown) != 1 || shown[0].ID != target {
				return view{}, ErrProject
			}
			guard = shown[0].Revision
			if _, err := strconv.ParseInt(guard, 10, 64); err != nil {
				return view{}, fmt.Errorf("bd show revision: %w", err)
			}
		}
		// Only an unpublished copy under exclusive ownership can omit the second list.
		if t.stage == nil {
			_, last, err := t.list()
			if err != nil {
				return view{}, err
			}
			if first != last {
				continue
			}
		}
		g, err := t.projectRows(rows)
		if err != nil {
			return view{}, err
		}
		meta := make(map[string]json.RawMessage)
		for _, n := range g.Nodes {
			ok := ready[n.ID]
			n.BDReady = &ok
			n.UpdatedAt = rows[n.ID].UpdatedAt
			if b := rows[n.ID].Metadata; len(b) > 0 {
				meta[n.ID] = b
			}
		}
		raw, err := t.gateFile()
		if err != nil {
			return view{}, err
		}
		input := []any{t.project.ID, first, ready}
		if raw != nil {
			input = append(input, digest(raw))
		}
		key, _ := json.Marshal(input)
		return view{Snapshot: Snapshot{Graph: g, Revision: digest(key), Metadata: meta}, rows: rows, guard: guard, gates: raw}, nil
	}
	return view{}, fmt.Errorf("%w: changing bd list", ErrStale)
}
