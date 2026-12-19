package area

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	Sources map[string]Repository `json:"sources,omitempty"`
	Stores  []generation
}
type Catalog struct{ dir string }

func Open(dir string) (*Catalog, error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(real)
	if err != nil || !filepath.IsAbs(real) || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return nil, store.ErrProject
	}
	return &Catalog{real}, nil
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
	return &m, v, err
}
func (c *Catalog) Read() (View, error) { _, v, err := c.read(); return v, err }

func (c *Catalog) publish(m *manifest, id string) (View, error) {
	data, err := json.Marshal(m)
	if err != nil {
		return View{}, err
	}
	v, err := project(m, fmt.Sprintf("%x", sha256.Sum256(data)))
	if err != nil {
		return View{}, err
	}
	if id != "" && v.Find(id) == nil {
		return View{}, store.ErrConflict
	}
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
	f, err := os.OpenFile(filepath.Join(c.dir, "write.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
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

func (c *Catalog) create(ctx context.Context, m *manifest) (*generation, *store.Store, error) {
	path := "store-" + randomID()
	p, err := migration.CreateArea(ctx, filepath.Join(c.dir, path), "a"+randomID()[:10])
	if err != nil {
		return nil, nil, err
	}
	snap, err := p.Read(ctx)
	if err != nil {
		return nil, nil, err
	}
	m.Stores = append(m.Stores, generation{Path: path, Snapshot: snap})
	return &m.Stores[len(m.Stores)-1], p.Store, nil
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
