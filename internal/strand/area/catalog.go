package area

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/base698/amythest/internal/strand/migration"
	"github.com/base698/amythest/internal/strand/store"
)

// A manifest publishes all changed stores together. Snapshots are derived
// from the immutable databases, so browsing never starts a subprocess.
type generation struct {
	Path     string
	expired  string
	Previous string `json:"previous,omitempty"`
	store.Snapshot
}
type manifest struct {
	ColumnOrder  map[string][]string `json:"column_order,omitempty"`
	HistoryHead  string              `json:"history_head,omitempty"`
	pending      *changeEvent
	DeletedCards map[string]bool       `json:"deleted_cards,omitempty"`
	Sources      map[string]Repository `json:"sources,omitempty"`
	Stores       []generation
}
type Catalog struct {
	events   requestEvents
	versions atomic.Pointer[versionIndex]
	dir      string
	spare    chan emptyArea
	native   sync.Map // project ID -> *store.AreaCache, held only for active generations
}

func Open(dir string) (*Catalog, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(real)
	if err != nil || !filepath.IsAbs(real) || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return nil, store.ErrProject
	}
	return &Catalog{dir: real}, nil
}

func (c *Catalog) read() (*manifest, View, error) {
	var m manifest
	data, err := os.ReadFile(filepath.Join(c.dir, "CURRENT"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, View{}, err
	}
	if err == nil && json.Unmarshal(data, &m) != nil {
		return nil, View{}, store.ErrProject
	}
	v, err := project(&m, fmt.Sprintf("%x", sha256.Sum256(data)))
	if err == nil {
		c.versionTree(&m, &v)
	}
	return &m, v, err
}
func (c *Catalog) Read() (View, error) { _, v, err := c.read(); return v, err }

func (c *Catalog) publish(m *manifest, id string) (View, error) {
	v, err := project(m, "")
	if err != nil {
		return View{}, err
	}
	if id != "" && v.Find(id) == nil {
		return View{}, store.ErrConflict
	}
	m.ColumnOrder = v.ColumnOrder
	c.versionTree(m, &v)
	if m.pending != nil {
		head, err := c.writeEvent(m.pending, v, id)
		if err != nil {
			return View{}, err
		}
		v.HistoryHead, m.HistoryHead = head, head
	}
	data, err := json.Marshal(m)
	if err != nil {
		return View{}, err
	}
	v.Revision = fmt.Sprintf("%x", sha256.Sum256(data))
	f, err := os.CreateTemp(c.dir, ".publish-")
	if err != nil {
		return View{}, err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return View{}, err
	}
	if err = os.Rename(f.Name(), filepath.Join(c.dir, "CURRENT")); err != nil {
		return View{}, err
	}
	d, err := os.Open(c.dir)
	if err != nil {
		return View{}, err
	}
	defer d.Close()
	v.Changed = id
	return v, d.Sync()
}

func (c *Catalog) lock(ctx context.Context) (*os.File, error) {
	return c.lockFile(ctx, "write.lock")
}
func (c *Catalog) lockFile(ctx context.Context, name string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(c.dir, name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}
}

func randomID() string {
	var b [8]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

type emptyArea struct {
	dir      string
	snapshot store.Snapshot
	cache    *store.AreaCache
	err      error
}

// StartPreparation is called once, before serving requests. Each blank is
// independently initialized and exclusively handed off to one writer.
// It contains no user data and is never referenced by the live manifest.
func (c *Catalog) StartPreparation(ctx context.Context, wg *sync.WaitGroup) {
	// One queued blank plus the one waiting in the producer makes two.
	c.spare = make(chan emptyArea, 1)
	wg.Go(func() {
		defer func() {
			close(c.spare)
			for b := range c.spare {
				if b.dir != "" {
					_ = os.RemoveAll(b.dir)
				}
			}
		}()
		for ctx.Err() == nil {
			initCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			blank := c.prepare(initCtx)
			cancel()
			if blank.err != nil && ctx.Err() == nil {
				slog.Warn("Could not prepare an empty area", "error", blank.err)
			}
			select {
			case c.spare <- blank:
				// Only the recipient can move or remove this directory now.
			case <-ctx.Done():
				if blank.dir != "" {
					_ = os.RemoveAll(blank.dir)
				}
				return
			}
		}
	})
}

func (c *Catalog) prepare(ctx context.Context) (out emptyArea) {
	dir, err := os.MkdirTemp(c.dir, ".prepare-area-")
	if err != nil {
		return emptyArea{err: err}
	}
	defer func() {
		if out.err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	p, err := migration.CreateArea(ctx, filepath.Join(dir, "db"), "a"+randomID()[:10])
	if err != nil {
		return emptyArea{err: err}
	}
	snap, cache, err := p.Store.ReadBlank(ctx)
	if err != nil {
		return emptyArea{err: err}
	}
	if len(snap.Nodes) != 0 || snap.ProjectID == "" {
		return emptyArea{err: store.ErrProject}
	}
	return emptyArea{dir: dir, snapshot: snap, cache: cache}
}

func (c *Catalog) takeEmpty(ctx context.Context) (emptyArea, error) {
	if err := ctx.Err(); err != nil {
		return emptyArea{}, err
	}
	if c.spare != nil {
		select {
		case blank, ok := <-c.spare:
			if !ok {
				return emptyArea{}, context.Canceled
			}
			if blank.err == nil {
				return blank, nil
			}
			// Retry a transient preparation failure on demand.
		case <-ctx.Done():
			return emptyArea{}, ctx.Err()
		}
	}
	blank := c.prepare(ctx)
	return blank, blank.err
}

func (c *Catalog) create(ctx context.Context, m *manifest, blank emptyArea) (*generation, *store.Store, error) {
	path := "store-" + randomID()
	dst := filepath.Join(c.dir, path)
	if err := os.Rename(filepath.Join(blank.dir, "db"), dst); err != nil {
		return nil, nil, err
	}
	m.Stores = append(m.Stores, generation{Path: path, Snapshot: blank.snapshot})
	s, err := store.Open(ctx, dst)
	return &m.Stores[len(m.Stores)-1], s, err
}

func (c *Catalog) stage(ctx context.Context, m *manifest, area string) (*generation, *store.Store, error) {
	for i := range m.Stores {
		g := &m.Stores[i]
		if g.ProjectID != area {
			continue
		}
		if !filepath.IsLocal(g.Path) || filepath.Base(g.Path) != g.Path {
			return nil, nil, store.ErrProject
		}
		path := "store-" + randomID()
		dst := filepath.Join(c.dir, path)
		if err := os.Mkdir(dst, 0700); err != nil {
			return nil, nil, err
		}
		defer func() {
			if g.Path != path {
				_ = os.RemoveAll(dst)
			}
		}()
		if err := os.CopyFS(dst, os.DirFS(filepath.Join(c.dir, g.Path))); err != nil {
			return nil, nil, err
		}
		s, err := store.Open(ctx, dst)
		if err != nil {
			return nil, nil, err
		}
		// Create, Update and ImportAreaRows check the native revision
		// under the writer lock before any mutation.
		g.expired, g.Previous, g.Path = g.Previous, g.Path, path
		return g, s, nil
	}
	return nil, nil, store.ErrProject
}

var storeDir = regexp.MustCompile("^store-[0-9a-f]{16}$")

// While still holding write.lock, drop only a superseded generation or
// this writer's failed staging copy. Never sweep unrelated directories.
// Re-read CURRENT in case publish returned an error after the rename.
func (c *Catalog) retire(m *manifest) {
	var current manifest
	data, err := os.ReadFile(filepath.Join(c.dir, "CURRENT"))
	if err != nil || json.Unmarshal(data, &current) != nil || len(current.Stores) == 0 {
		return
	}
	keep := map[string]bool{}
	for _, g := range current.Stores {
		keep[g.Path], keep[g.Previous] = true, true
	}
	for _, g := range m.Stores {
		for _, path := range []string{g.Path, g.Previous, g.expired} {
			if storeDir.MatchString(path) && !keep[path] {
				_ = os.RemoveAll(filepath.Join(c.dir, path))
			}
		}
	}
}
