package pairing

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/base698/amythest/internal/strand"
)

func TestPrivateStorage(t *testing.T) {
	st := store(t)
	if load(t, st).Revision != "0" {
		t.Fatal("initial revision")
	}
	if _, err := os.Stat(st.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read created state")
	}
	s := update(t, st, world(), Change{Op: "select", Space: desk, Graph: alpha})
	path := filepath.Join(st.Dir, fileName)
	for _, name := range []string{st.Dir, path, filepath.Join(st.Dir, "pairing.lock")} {
		if stat, err := os.Stat(name); err != nil || stat.Mode().Perm()&0077 != 0 {
			t.Fatal(name, stat, err)
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "{}", "null", string(raw) + "{}", `{"version":2,"revision":"sample","links":[],"places":[]}`, `{"version":1,"revision":"sample","links":[],"places":[],"runs":{}}`, `{"version":1,"revision":"sample","links":[{}],"places":[]}`} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Update(world(), Change{Revision: s.Revision, Space: desk, Op: "select", Graph: beta}); !errors.Is(err, errState) {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != bad {
			t.Fatal("corruption overwritten")
		}
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(); err == nil {
		t.Fatal("loaded public file")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	target := path + ".bak"
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(); err == nil {
		t.Fatal("followed file symlink")
	}
	if err := os.Chmod(st.Dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := st.directory(); err == nil {
		t.Fatal("accepted public directory")
	}
}

func TestConcurrentSelectionChecksRevisionUnderLock(t *testing.T) {
	st, w := store(t), world()
	s := update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha, Bead: &task})
	start := make(chan struct{})
	done := make(chan error, 2)
	for _, g := range []strand.BeadRef{beta, parser} {
		go func() {
			<-start
			_, err := st.Update(w, Change{Revision: s.Revision, Op: "select", Space: desk, Graph: g, Save: &Draft{alpha, task, g.Project}})
			done <- err
		}()
	}
	close(start)
	a, b := <-done, <-done
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrStale) {
		t.Fatalf("got %v and %v", a, b)
	}
	winner := pick(t, load(t, st), w, desk).Current.Graph
	s = update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha})
	if pick(t, s, w, desk).Current.Draft != winner.Project {
		t.Fatal("loser overwrote draft")
	}
}

func TestGuardRefusesPublication(t *testing.T) {
	st, w := store(t), world()
	s := update(t, st, w, Change{Op: "select", Space: desk, Graph: alpha})
	denied := errors.New("revoked")
	c := Change{Revision: s.Revision, Op: "select", Space: desk, Graph: beta, Save: &Draft{alpha, alpha, "denied text"}}
	if _, err := st.UpdateChecked(w, c, func() error { return denied }); !errors.Is(err, denied) {
		t.Fatal(err)
	}
	if next := load(t, st); next.Revision != s.Revision || pick(t, next, w, desk).Current.Draft != "" {
		t.Fatal("guard allowed publication")
	}
	entries, err := os.ReadDir(st.Dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("unexpected temporary files", entries, err)
	}
}
