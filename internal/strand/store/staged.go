package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/base698/amythest/internal/strand"
)

// AreaCache holds immutable native replies from one published generation.
// No issue data is reconstructed from the web projection. Reuse requires
// both the requested native revision and an identical private database.
type AreaCache struct {
	seal        string
	revision    string
	list, ready []byte
}

type stageRead struct {
	seed AreaCache
	last AreaCache
}

// Include configuration, journals and the embedded database, in path order.
// A cache miss (including any unsupported file) just does a cold read.
func (s *Store) areaSeal() string {
	h := sha256.New()
	root := os.DirFS(s.path(""))
	err := fs.WalkDir(root, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return ErrProject
		}
		fmt.Fprintf(h, "%d:%s:%d:", len(path), path, info.Size())
		f, err := root.Open(path)
		if err != nil {
			return err
		}
		n, err := io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		if n != info.Size() {
			return ErrStale
		}
		return nil
	})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// Only the fixed list and ready queries in read.go can use this cache.
// Consume each answer once. In particular reconciliation always sees the
// native rows after the write, even if bd reported an error.
func (t *transaction) snapshotQuery(out any, args ...string) error {
	if t.stage == nil {
		return t.query(out, args...)
	}
	src, dst := &t.stage.seed.list, &t.stage.last.list
	if args[0] == "ready" {
		src, dst = &t.stage.seed.ready, &t.stage.last.ready
	}
	data := *src
	*src = nil
	if data == nil {
		var err error
		data, err = t.run(true, "", args...)
		if err != nil {
			return err
		}
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("bd %s: %w", args[0], err)
	}
	*dst = data
	return nil
}

// ApplyStagedArea is only for a fresh, unpublished, exclusively owned copy
// under the area catalog. Regular checkouts always use the bracketed reads.
// Keep native revision guards, policy, intent and reconciliation under the
// same lock. Return the verified snapshot alongside the changed ID.
func (s *Store) ApplyStagedArea(ctx context.Context, previous *AreaCache, revision, id string, create *NewIssue, edit Edit, claim bool) (Snapshot, string, *AreaCache, error) {
	var snap Snapshot
	var cache *AreaCache
	if !strings.HasPrefix(filepath.Base(s.dir), "store-") || revision == "" || (create == nil) == (id == "") {
		return snap, "", nil, ErrProject
	}
	err := s.locked(ctx, func(t *transaction) error {
		if err := t.clean(); err != nil {
			return err
		}
		t.stage = &stageRead{}
		if previous != nil && previous.revision == revision && previous.seal != "" && previous.seal == s.areaSeal() {
			t.stage.seed = *previous
		}
		if create != nil {
			if create.Area == nil || claim {
				return ErrProject
			}
			var ref strand.BeadRef
			if err := t.create(revision, *create, &ref); err != nil {
				return err
			}
			id = ref.Bead
		} else {
			if edit.Area == nil {
				return ErrProject
			}
			ref := strand.BeadRef{Project: s.project.ID, Bead: id}
			if err := s.validate(ref); err != nil {
				return err
			}
			if claim {
				if strings.TrimSpace(edit.Area.Session) == "" {
					return ErrNotReady
				}
				status := "in_progress"
				edit.Status, edit.Assignee = &status, &edit.Area.Session
			}
			if err := t.update(revision, ref, edit, claim); err != nil {
				return err
			}
		}
		if err := t.clean(); err != nil {
			return err
		}
		// reconcile's final list is authoritative. Re-evaluate native readiness
		// after every mutation, including changes that affect other beads.
		t.stage.seed = AreaCache{list: t.stage.last.list}
		after, err := t.read("")
		if err != nil {
			return err
		}
		snap = after.Snapshot
		result := t.stage.last
		result.revision, result.seal = snap.Revision, s.areaSeal()
		cache = &result
		return nil
	})
	return snap, id, cache, err
}

// ReadBlank seeds the cache while an empty database is still private.
func (s *Store) ReadBlank(ctx context.Context) (Snapshot, *AreaCache, error) {
	var snap Snapshot
	var cache *AreaCache
	err := s.locked(ctx, func(t *transaction) error {
		if err := t.clean(); err != nil {
			return err
		}
		t.stage = &stageRead{}
		v, err := t.read("")
		if err != nil {
			return err
		}
		if len(v.Nodes) != 0 {
			return ErrProject
		}
		snap = v.Snapshot
		result := t.stage.last
		result.seal, result.revision = s.areaSeal(), v.Revision
		cache = &result
		return nil
	})
	return snap, cache, err
}
