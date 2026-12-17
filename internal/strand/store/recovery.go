package store

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"

	"github.com/base698/amythest/internal/strand"
)

// The journal contains no commands, issue bodies or metadata. Only a
// validated native edge batch may be resumed. Never replay a field update,
// controller transfer, claim or create.
type intent struct {
	Version               int
	Ref                   strand.BeadRef
	Before, Middle, After string
	Edges                 edges
	MAC                   []byte `json:",omitempty"`
}

// Recovery reports the interrupted operation. A zero Ref means there was
// no journal. If Applied is false the original write did not take effect.
type Recovery struct {
	Ref     strand.BeadRef
	Applied bool
}

const journal = "strand-pending.lock"

func (t *transaction) clean() error {
	_, err := os.Lstat(t.path(journal))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return ErrPending
}

func (t *transaction) syncDir() error {
	return syncDirectory(t.path(""))
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// A managed recovery can only finish the edge batch that passed
// authorization under the corresponding signed policy state.
func (t *transaction) intentMAC(j intent, state []byte) ([]byte, error) {
	j.MAC = nil
	data, err := json.Marshal([]any{"intent", digest(state), j})
	if err != nil {
		return nil, err
	}
	return t.mac(data), nil
}

func (t *transaction) save(j intent) error {
	if t.auth != nil {
		state, err := t.gateFile()
		if err != nil {
			return err
		}
		j.MAC, err = t.intentMAC(j, state)
		if err != nil {
			return err
		}
	}
	return atomicJSON(t.path(""), t.path(journal), j)
}

func atomicJSON(dir, path string, v any) error {
	f, err := os.CreateTemp(dir, "strand-*.lock")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func (t *transaction) clear() error {
	if err := os.Remove(t.path(journal)); err != nil {
		return err
	}
	return t.syncDir()
}

// Fingerprint only data that can be predicted before bd runs. The read
// revision additionally covers timestamps, counts and unmodeled fields.
func fingerprint[T issue | table](v T) string {
	b, err := json.Marshal(v)
	if err != nil {
		// Internal invariant: raw metadata was validated during decoding.
		panic(err)
	}
	return digest(b)
}

func (t *transaction) execute(rows table, middle, after issue, args []string, e edges, batch string) error {
	j := intent{Version: 1, Ref: strand.BeadRef{Project: t.project.ID, Bead: after.ID},
		Before: fingerprint(rows[after.ID]), After: fingerprint(after)}
	if j.Before == j.After {
		return nil
	}
	if len(args) > 0 && batch != "" {
		stage := maps.Clone(rows)
		stage[after.ID] = middle
		if _, err := t.projectRows(stage); err != nil {
			return err
		}
		j.Middle, j.Edges = fingerprint(stage), e
	}
	if err := t.save(j); err != nil {
		return err
	}
	var err error
	if len(args) > 0 {
		_, err = t.run(false, "", args...)
	} else {
		_, err = t.run(false, batch, "batch")
	}
	if errors.Is(err, ErrStale) {
		// Exit 13 guarantees the guarded update wrote nothing.
		return errors.Join(err, t.clear())
	}
	applied, checkErr := t.reconcile(j)
	if checkErr != nil {
		return errors.Join(ErrPending, err, checkErr)
	}
	if applied {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("bd write had no effect")
}

// Recover reconciles a durable intent under the same lock used by writers.
// A divergent state is left intact for inspection, with writes blocked.
func (s *Store) Recover(ctx context.Context) (Recovery, error) {
	var result Recovery
	err := s.locked(ctx, func(t *transaction) error {
		raw, err := os.ReadFile(t.path(journal))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		var j intent
		if err = json.Unmarshal(raw, &j); err != nil || j.Version != 1 || t.validate(j.Ref) != nil ||
			j.Before == j.After || len(j.Before) != 64 || len(j.After) != 64 {
			return fmt.Errorf("%w: invalid journal or project", ErrConflict)
		}
		raw, err = t.gateFile()
		if err != nil {
			return err
		}
		state, err := t.state(raw)
		if err != nil {
			return err
		}
		if state != nil {
			mac, err := t.intentMAC(j, raw)
			if err != nil || !hmac.Equal(j.MAC, mac) {
				return ErrConflict
			}
		} else if len(j.MAC) > 0 {
			return ErrConflict
		}
		result.Ref = j.Ref
		result.Applied, err = t.reconcile(j)
		if err == nil && state != nil {
			return t.refreshBlocks()
		}
		return err
	})
	return result, err
}

func (t *transaction) reconcile(j intent) (bool, error) {
	rows, _, err := t.list()
	if err != nil {
		return false, err
	}
	id := j.Ref.Bead
	switch fingerprint(rows[id]) {
	case j.After:
		return true, t.clear()
	case j.Before:
		return false, t.clear()
	}
	if j.Middle == "" || fingerprint(rows) != j.Middle {
		return false, fmt.Errorf("%w: %s", ErrConflict, id)
	}
	after, batch, err := t.planEdges(rows, rows[id], j.Edges)
	if err != nil || batch == "" || fingerprint(after) != j.After {
		return false, ErrConflict
	}
	rows[id] = after
	if _, err = t.projectRows(rows); err != nil {
		return false, err
	}
	if _, err = t.run(false, batch, "batch"); err != nil {
		return false, err
	}
	rows, _, err = t.list()
	if err != nil {
		return false, err
	}
	if fingerprint(rows[id]) != j.After {
		return false, ErrConflict
	}
	return true, t.clear()
}
