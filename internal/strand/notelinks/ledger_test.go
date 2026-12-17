package notelinks

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestLedgerCommitGuardAndCorruption(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	path := filepath.Join(dir, "attachments.json")
	s, g := fixture()
	add := func(a *Attachments, _ string) error {
		s.Attachments = a
		c, err := New(s)
		if err != nil {
			return err
		}
		return c.Attach(g, "user:alice", chat, issue)
	}
	guard := func() error { return nil }
	if err := WithAttachments(dir, true, add, func() error { return ErrForbidden }); err != ErrForbidden {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("guard failed open", err)
	}
	check(t, WithAttachments(dir, true, add, guard))
	check(t, os.Chmod(path, 0644))
	if err := WithAttachments(dir, true, add, guard); err == nil {
		t.Fatal("exposed file accepted")
	}
	check(t, os.Chmod(path, 0600))
	check(t, os.WriteFile(path, []byte("broken"), 0600))
	if err := WithAttachments(dir, true, add, guard); err == nil {
		t.Fatal("corrupt file accepted")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "broken" {
		t.Fatal("corrupt ledger overwritten")
	}
	check(t, os.Rename(path, path+".bad"))
	check(t, os.Symlink(path+".bad", path))
	if err := WithAttachments(dir, true, add, guard); err == nil {
		t.Fatal("symlink followed")
	}
}

func TestConcurrentLedgerWriters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	guard := func() error { return nil }
	var wg sync.WaitGroup
	for _, r := range []Ref{chat, inbox} {
		wg.Go(func() {
			err := WithAttachments(dir, true, func(a *Attachments, _ string) error {
				s, g := fixture()
				s.Attachments = a
				c, err := New(s)
				if err != nil {
					return err
				}
				return c.Attach(g, "user:alice", r, issue)
			}, guard)
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	check(t, WithAttachments(dir, false, func(a *Attachments, _ string) error {
		if len(a.by) != 2 {
			t.Fatal("lost update")
		}
		return nil
	}, guard))
}

func TestScopedSourceRequiresItsOwnProjectAndTarget(t *testing.T) {
	s, g := fixture()
	c, err := New(s)
	check(t, err)
	g.Owners = map[Ref]string{chat: other.Project}
	if _, err := c.Page(g, chat); err != ErrMissing {
		t.Fatal("source alone granted read")
	}
	g.Projects[other.Project] = g.Projects[issue.Project]
	if err := c.Attach(g, "user:alice", chat, issue); err != ErrForbidden {
		t.Fatal("cross-project write", err)
	}
	if err := c.Attach(g, "client:agent", chat, other); err != ErrForbidden {
		t.Fatal("non-browser ledger author", err)
	}
	check(t, c.Attach(g, "user:alice", chat, other))
	if got := page(t, c, g, Bead(other)); len(got.Backlinks) != 1 {
		t.Fatal(got)
	}
	g.Owners[chat] = issue.Project
	if got := page(t, c, g, Bead(other)); len(got.Backlinks) != 0 {
		t.Fatal("prior owner exposed", got)
	}
}
