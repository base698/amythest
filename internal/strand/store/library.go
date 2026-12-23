package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"io"
	"os"
	"path/filepath"
	"time"
)

// LibraryReader coalesces alias views for ONE enrolled library. It cannot
// authorize edits. Never cache proof, policy, reviews or resolved outputs.
type LibraryReader struct {
	repo    string
	busy    chan struct{}
	db      *Store
	stamp   *libraryStamp
	expires time.Time
	data    []byte
	updated []string
	hits    int
}

func NewLibraryReader(repo string) *LibraryReader {
	return &LibraryReader{repo: repo, busy: make(chan struct{}, 1)}
}
func (r *LibraryReader) Read(ctx context.Context, a gates.Authority, p access.Proof) (Snapshot, Reviews, error) {
	waitStart := time.Now()
	select {
	case r.busy <- struct{}{}:
		defer func() { <-r.busy }()
	case <-ctx.Done():
		return Snapshot{}, Reviews{}, ctx.Err()
	}
	readerWait.observe(waitStart)
	if r.db == nil || !time.Now().Before(r.expires) {
		db, err := checkedStore(r.repo)
		if err != nil {
			return Snapshot{}, Reviews{}, err
		}
		r.db = db
		r.data = nil
		r.stamp = nil
	}
	return r.db.ForRequest(a, p).reviewed(ctx, r)
}

type libraryStamp struct {
	key   string
	files []os.FileInfo
}

func (s *libraryStamp) matches(other *libraryStamp) bool {
	if s == nil || other == nil || s.key != other.key || len(s.files) != len(other.files) {
		return false
	}
	for i, fi := range s.files {
		if !os.SameFile(fi, other.files[i]) {
			return false
		}
	}
	return true
}

// Track the embedded store's manifest AND append journal, not just the
// database directory mtime. Unknown layouts fall back to an uncached read.
func (t *transaction) libraryStamp(stable bool) *libraryStamp {
	dir := t.path(filepath.Join("embeddeddolt", t.project.Database, ".dolt", "noms"))
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	found := false
	for _, entry := range entries {
		if entry.Name() == "LOCK" {
			continue
		}
		if entry.Name() == "manifest" {
			found = true
		}
		names = append(names, filepath.Join(dir, entry.Name()))
	}
	if !found {
		return nil
	}
	names = append(names, t.path("metadata.json"), t.path("config.yaml"), t.bd)
	var stamp string
	var files []os.FileInfo
	for _, name := range names {
		fi, err := os.Lstat(name)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		// Dolt may rewrite the manifest on open. Compare its full content
		// across a cold load, and require identity and mtime on hits too.
		manifest := name == filepath.Join(dir, "manifest")
		if !stable || !manifest {
			files = append(files, fi)
		}
		journal := fi.Name() == "journal.idx" || fi.Name() == "vvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvv"
		// Dolt can touch the journal during a read. Compare all bytes across
		// the load, and use change time on hits even if mtime was restored.
		change, ok := libraryChangeTime(fi)
		if manifest || stable && journal || !ok {
			if !fi.Mode().IsRegular() || manifest && fi.Size() > 8<<20 {
				return nil
			}
			f, err := os.Open(name)
			if err != nil {
				return nil
			}
			h := sha256.New()
			n, err := io.Copy(h, f)
			f.Close()
			if err != nil || n != fi.Size() {
				return nil
			}
			stamp += fmt.Sprintf("%q:%d:%x;", name, n, h.Sum(nil))
			if stable && (manifest || journal) {
				continue
			}
		} else {
			stamp += fmt.Sprintf("ctime:%d;", change)
		}
		stamp += fmt.Sprintf("%q:%d:%d;", name, fi.Size(), fi.ModTime().UnixNano())
	}
	return &libraryStamp{key: digest([]byte(stamp)), files: files}
}

// Called under strand.lock, after checking project identity and recovery.
// Return a new object per caller; authorization and gate MAC checks always
// run in guardedRead. Only a snapshot read across a stable generation is reused.
func (r *LibraryReader) read(t *transaction) (view, error) {
	if r == nil {
		return t.read("")
	}
	before := t.libraryStamp(false)
	if r.data != nil && before.matches(r.stamp) && time.Now().Before(r.expires) {
		raw, err := t.gateFile()
		if err != nil {
			return view{}, err
		}
		var cached struct {
			Snapshot Snapshot
			Gates    string
		}
		if json.Unmarshal(r.data, &cached) == nil && cached.Gates == digest(raw) && len(cached.Snapshot.Nodes) == len(r.updated) {
			for i, n := range cached.Snapshot.Nodes {
				n.UpdatedAt = r.updated[i]
			}
			r.hits++
			cacheHits.Add(1)
			return view{Snapshot: cached.Snapshot, gates: raw}, nil
		}
	}
	r.data = nil
	generation := t.libraryStamp(true)
	// Validate every miss under the same strand.lock as the snapshot read.
	if err := t.validateContext(); err != nil {
		return view{}, err
	}
	cacheMisses.Add(1)
	start := time.Now()
	v, err := t.read("")
	snapshotRead.observe(start)
	if err != nil {
		return view{}, err
	}
	after := t.libraryStamp(false)
	if after != nil && generation.matches(t.libraryStamp(true)) {
		data, e := json.Marshal(struct {
			Snapshot Snapshot
			Gates    string
		}{v.Snapshot, digest(v.gates)})
		if e == nil && len(data) <= 8<<20 {
			r.data = data
			r.stamp = after
			r.updated = nil
			for _, n := range v.Nodes {
				r.updated = append(r.updated, n.UpdatedAt)
			}
			r.expires = time.Now().Add(15 * time.Second)
		}
	}
	return v, nil
}
