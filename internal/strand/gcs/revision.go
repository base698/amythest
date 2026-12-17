package gcs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/storage"
)

// Revision pins one published manifest, which is stored as an object like any
// other. The list of revisions is the only root: losing it orphans everything.
type Revision struct {
	Manifest artifact.Pointer `json:"manifest"`
	// Superseded is when a newer revision replaced this one, or zero.
	Superseded time.Time `json:"superseded,omitzero"`
}

// Publish stores the files that m names in dir, then m itself. Record the
// returned pointer as a Revision. Until then the objects count as orphans.
func Publish(ctx context.Context, dst storage.Store, dir string, m artifact.Manifest, author string) (artifact.Pointer, error) {
	if err := m.Verify(dir); err != nil {
		return artifact.Pointer{}, err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return artifact.Pointer{}, err
	}
	pin := artifact.Pointer{Path: "manifest.json", Author: author, Size: int64(len(raw)),
		OID: fmt.Sprintf("sha256:%x", sha256.Sum256(raw))}
	if err := pin.Validate(); err != nil {
		return artifact.Pointer{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return artifact.Pointer{}, err
	}
	defer root.Close()
	for _, p := range objects(m) {
		f, err := root.Open(p.Path)
		if err != nil {
			return artifact.Pointer{}, err
		}
		err = dst.Put(ctx, p, f)
		f.Close()
		if err != nil {
			return artifact.Pointer{}, fmt.Errorf("publish %q: %w", p.Path, err)
		}
	}
	if err := dst.Put(ctx, pin, bytes.NewReader(raw)); err != nil {
		return artifact.Pointer{}, fmt.Errorf("publish manifest: %w", err)
	}
	return pin, nil
}

// Resolve proves that src itself holds a manifest and every file it names.
func Resolve(ctx context.Context, src storage.Store, manifest artifact.Pointer) (artifact.Manifest, error) {
	m, err := load(ctx, src, manifest)
	if err != nil {
		return artifact.Manifest{}, err
	}
	for _, p := range objects(m) {
		if err := check(ctx, src, p); err != nil {
			return artifact.Manifest{}, fmt.Errorf("%q: %w", p.Path, err)
		}
	}
	return m, nil
}

// Copy makes dst hold every revision in full. Backup and restore are the same
// copy in opposite directions. A lost object fails only the revisions that need
// it, and the rest still copy. Each manifest goes last, so dst never gains one
// without its files. Objects that dst already holds are not read from src.
func Copy(ctx context.Context, src, dst storage.Store, revisions []Revision) error {
	type key struct {
		oid  string
		size int64
	}
	var lost []error
	done := map[key]error{}
	move := func(p artifact.Pointer) error {
		k := key{p.OID, p.Size}
		if _, ok := done[k]; !ok {
			done[k] = transfer(ctx, src, dst, p)
		}
		return done[k]
	}
	fail := func(r Revision, err error) (stop bool) {
		lost = append(lost, fmt.Errorf("revision %s: %w", r.Manifest.OID, err))
		return !gone(err)
	}
	for _, r := range revisions {
		m, err := load(ctx, src, r.Manifest)
		if err != nil {
			if fail(r, err) {
				break
			}
			continue
		}
		whole := true
		for _, p := range objects(m) {
			if err := move(p); err != nil {
				whole = false
				if fail(r, fmt.Errorf("%q: %w", p.Path, err)) {
					return errors.Join(lost...)
				}
			}
		}
		if !whole {
			continue
		}
		if err := move(r.Manifest); err != nil && fail(r, err) {
			break
		}
	}
	return errors.Join(lost...)
}

func transfer(ctx context.Context, src, dst storage.Store, p artifact.Pointer) error {
	// Put decides whether a corrupt copy in dst can be repaired.
	if ok, err := dst.Has(ctx, p); ok || (err != nil && !errors.Is(err, storage.ErrIntegrity)) {
		return err
	}
	if err := check(ctx, src, p); err != nil {
		return err
	}
	r, err := src.Get(ctx, p)
	if err != nil {
		return err
	}
	defer r.Close()
	return dst.Put(ctx, p, r)
}

// objects returns one pointer per digest, in manifest order.
func objects(m artifact.Manifest) []artifact.Pointer {
	seen := map[string]bool{}
	return slices.DeleteFunc(slices.Clone(m.Artifacts), func(p artifact.Pointer) bool {
		dup := seen[p.OID]
		seen[p.OID] = true
		return dup
	})
}

// check asks the store rather than Get, which may answer from a cache.
func check(ctx context.Context, s storage.Store, p artifact.Pointer) error {
	ok, err := s.Has(ctx, p)
	if err == nil && !ok {
		err = fmt.Errorf("%s: %w", p.OID, fs.ErrNotExist)
	}
	return err
}

var errManifest = errors.New("invalid manifest")

func load(ctx context.Context, s storage.Store, p artifact.Pointer) (artifact.Manifest, error) {
	var m artifact.Manifest
	if err := check(ctx, s, p); err != nil {
		return m, fmt.Errorf("manifest %w", err)
	}
	r, err := s.Get(ctx, p)
	if err != nil {
		return m, fmt.Errorf("manifest %w", err)
	}
	defer r.Close()
	raw, err := io.ReadAll(r)
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("%w %s: %v", errManifest, p.OID, err)
	}
	return m, nil
}

// gone reports that the data is lost, rather than out of reach for now.
func gone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, storage.ErrIntegrity) || errors.Is(err, errManifest)
}
