package store

import (
	"context"
	"errors"
	"github.com/base698/amythest/internal/strand/access"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// locked polls Done after its first unsuccessful flock. Change the project
// while the original owner still holds the lock, without timing sleeps.
type libraryWaitContext struct {
	context.Context
	onWait func()
}

func (c *libraryWaitContext) Done() <-chan struct{} {
	if c.onWait != nil {
		fn := c.onWait
		c.onWait = nil
		fn()
	}
	return c.Context.Done()
}

func TestLibraryRechecksProjectAfterLockWait(t *testing.T) {
	for _, name := range []string{"redirect", ".env", "http_target.json", "routes.jsonl", "proxied_server_client_info.json", "metadata.json"} {
		t.Run(name, func(t *testing.T) {
			s := &Store{dir: t.TempDir()}
			if err := os.MkdirAll(s.path("embeddeddolt/lib/.dolt"), 0700); err != nil {
				t.Fatal(err)
			}
			write := func(path, id string) {
				data := `{"project_id":"` + id + `","backend":"dolt","dolt_mode":"embedded","dolt_database":"lib"}`
				if err := os.WriteFile(s.path(path), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write("metadata.json", "original")
			var err error
			s.project, err = s.check()
			if err != nil {
				t.Fatal(err)
			}
			err = s.locked(t.Context(), func(owner *transaction) error {
				ctx := &libraryWaitContext{Context: t.Context(), onWait: func() {
					write(name, "replacement")
					if err := syscall.Flock(int(owner.lock.Fd()), syscall.LOCK_UN); err != nil {
						t.Fatal(err)
					}
				}}
				return s.locked(ctx, func(*transaction) error {
					t.Error("entered callback after project changed during lock wait")
					return nil
				})
			})
			if !errors.Is(err, ErrProject) {
				t.Fatalf("expected ErrProject, got %v", err)
			}
		})
	}
}

func TestLibraryStampPreservedMtime(t *testing.T) {
	s := &Store{dir: t.TempDir(), project: project{Database: "lib"}}
	s.bd = filepath.Join(s.dir, "bd")
	tx := &transaction{Store: s}
	dir := s.path(filepath.Join("embeddeddolt", "lib", ".dolt", "noms"))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(dir, "manifest")
	journal := filepath.Join(dir, "vvvvvvvvvvvvvvvvvvvvvvvvvvvvvvvv")
	for _, path := range []string{manifest, journal, s.path("metadata.json"), s.path("config.yaml"), s.bd} {
		if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{journal, filepath.Join(dir, "journal.idx"), s.path("metadata.json"), s.path("config.yaml"), s.bd} {
		t.Run("in-place/"+filepath.Base(path), func(t *testing.T) {
			// Change only the first byte, outside the old 64 KiB tail check.
			data := make([]byte, 65537)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			hit, stable := tx.libraryStamp(false), tx.libraryStamp(true)
			if !hit.matches(tx.libraryStamp(false)) || !stable.matches(tx.libraryStamp(true)) {
				t.Fatal("expected reusable stamps")
			}
			data[0] = 1
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			after, err := os.Stat(path)
			if err != nil || !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
				t.Fatalf("rewrite did not preserve inode, size and mtime: %v", err)
			}
			if hit.matches(tx.libraryStamp(false)) {
				t.Error("cache hit accepted in-place rewrite")
			}
			if stable.matches(tx.libraryStamp(true)) {
				t.Error("stable comparison missed in-place rewrite")
			}
			if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, path := range []string{manifest, journal, s.path("config.yaml")} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			before := tx.libraryStamp(false)
			if !before.matches(tx.libraryStamp(false)) {
				t.Fatal("expected a reusable stamp")
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			// Rewrite the manifest in place to isolate content checks from identity.
			dst := path
			if path != manifest {
				dst += ".new"
			}
			if err := os.WriteFile(dst, []byte("new"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(dst, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if dst != path {
				if err := os.Rename(dst, path); err != nil {
					t.Fatal(err)
				}
			}
			if before.matches(tx.libraryStamp(false)) {
				t.Fatal("cache accepted changed file with preserved size and mtime")
			}
		})
	}
	t.Run("symlinked-noms", func(t *testing.T) {
		if err := os.Rename(dir, dir+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dir+".real", dir); err != nil {
			t.Fatal(err)
		}
		for _, stable := range []bool{false, true} {
			if tx.libraryStamp(stable) != nil {
				t.Errorf("followed symlinked noms (stable=%t)", stable)
			}
		}
	})
}

func TestLibrarySharedRead(t *testing.T) {
	f := generate(t, "lib")
	f.run("create", "--id=lib-root", "--type=epic", "--title=Root")
	s := f.open()
	ctx := t.Context()
	a := testAuthority()
	p := access.Proof{Cookie: "reviewer", CSRF: "csrf"}
	if err := s.ForRequest(a, p).EnableGates(ctx, read(t, s).Revision, nil); err != nil {
		t.Fatal(err)
	}
	proxy := intercept(t, s, `
if [ "$6" = context ] && grep -q '^# redirected' .beads/config.yaml; then
    "$real" "$@" | sed 's/"project_id": *"/"project_id": "other-/'
    exit
fi`)
	t.Setenv("PATH", filepath.Dir(proxy.bd)+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := NewLibraryReader(f.dir)
	hits := 0
	load := func(ctx context.Context, p access.Proof) (Snapshot, error) {
		v, _, err := r.Read(ctx, a, p)
		hits = r.hits
		return v, err
	}
	one, err := load(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	one.Nodes[0].Title = "changed by caller"
	two, err := load(ctx, p)
	if err != nil || two.Nodes[0].Title != "Root" || hits != 1 {
		t.Fatalf("expected isolated shared snapshot, hits=%d err=%v", hits, err)
	}
	if _, err := load(ctx, access.Proof{Cookie: "invalid"}); err == nil {
		t.Fatal("unauthorized cache read")
	}
	f.run("update", "lib-root", "--title=New")
	three, err := load(ctx, p)
	if err != nil || three.Revision == two.Revision || three.Nodes[0].Title != "New" {
		t.Fatalf("stale result %v", err)
	}
	config := s.path("config.yaml")
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	checkColdMiss := func(change string) func() {
		t.Helper()
		db, err := Open(ctx, f.dir)
		if err != nil {
			t.Fatal(err)
		}
		return func() {
			t.Helper()
			cold := NewLibraryReader(f.dir)
			_, _, err := db.ForRequest(a, p).reviewed(ctx, cold)
			if !errors.Is(err, ErrProject) || cold.data != nil || cold.stamp != nil {
				t.Errorf("cold miss after %s change: err=%v cached=%t", change, err, cold.data != nil)
			}
		}
	}
	checkConfig := checkColdMiss("config")
	if err := os.WriteFile(config, append(raw, "\n# redirected\n"...), 0600); err != nil {
		t.Fatal(err)
	}
	checkConfig()
	if _, err := load(ctx, p); !errors.Is(err, ErrProject) || r.data != nil {
		t.Errorf("warm miss accepted another project: %v", err)
	}
	if err := os.WriteFile(config, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(ctx, p); err != nil {
		t.Fatal(err)
	}
	old := intercept(t, s, `
if [ "$6" = context ]; then
    "$real" "$@" | sed 's/"bd_version": *"1.4./"bd_version": "1.3./'
    exit
fi`)
	checkBD := checkColdMiss("bd")
	if err := os.Rename(old.bd, proxy.bd); err != nil {
		t.Fatal(err)
	}
	checkBD()
	if _, err := load(ctx, p); !errors.Is(err, ErrProject) || r.data != nil {
		t.Errorf("warm miss accepted unsupported bd: %v", err)
	}
}
