package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
)

func must[T any](v T, err error) func(*testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// fixture is a private folder with a copy of two synthetic boards.
type fixture struct{ root, source, out, card string }

func newFixture(t *testing.T) fixture {
	t.Helper()
	t.Setenv("KANBAN_ROOT", "")
	t.Setenv("AMYTHEST_VAULT", "")
	root := must(filepath.EvalSymlinks(t.TempDir()))(t) // /var is a symlink on macOS
	f := fixture{root: root, source: filepath.Join(root, "copy"), out: filepath.Join(root, "boards")}
	must(0, os.Mkdir(f.source, 0o700))(t)
	now := time.Date(2026, 8, 1, 10, 0, 0, 0, time.UTC)
	s := board.NewStore(f.source, func() time.Time { now = now.Add(time.Minute); return now })
	must(s.CreateBoard("garden"))(t)
	must(s.CreateBoard("library"))(t)
	f.card = must(s.CreateCard("garden", board.CardInput{Title: "Plant beans", Status: board.Ready}))(t).ID
	must(s.AddAttachment("garden", f.card, "plan.txt", "text/plain", strings.NewReader("rows"), 4))(t)
	must(s.CreateCard("library", board.CardInput{Title: "Sort shelves", Status: board.Backlog}))(t)
	must(0, filepath.WalkDir(f.source, func(path string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(d.Name(), ".lock") {
			return os.Remove(path)
		}
		return err
	}))(t)
	return f
}

// snapshot covers names, modes, times and contents, so that any write shows.
func snapshot(t *testing.T, root string) string {
	t.Helper()
	var out strings.Builder
	must(0, filepath.Walk(root, func(path string, info fs.FileInfo, err error) error {
		if err != nil {
			return err
		}
		out.WriteString(path + info.Mode().String() + info.ModTime().String())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			out.Write(data)
			return err
		}
		return nil
	}))(t)
	return out.String()
}

func TestCreatesTheStoreFromTheCopy(t *testing.T) {
	f := newFixture(t)
	must(0, os.WriteFile(filepath.Join(f.source, "garden", "stray.txt"), []byte("x"), 0o600))(t)
	before := snapshot(t, f.source)
	calls := 0
	var stdout, stderr bytes.Buffer
	err := run(t.Context(), []string{"--source", f.source + "/", "--out", f.out}, &stdout, &stderr,
		func(_ context.Context, dir string, boards []board.Board, files string) error {
			calls++
			if dir != f.out || files != f.source || len(boards) != 2 || boards[0].Name != "garden" || len(boards[0].Cards) != 1 {
				t.Errorf("%s %s %+v", dir, files, boards)
			} else if c := boards[0].Cards[0]; c.ID != f.card || c.Title != "Plant beans" || len(c.Attachments) != 1 {
				t.Errorf("%+v", c)
			}
			return os.Mkdir(dir, 0o700)
		})
	if err != nil || calls != 1 || stdout.String() != "Created "+f.out+" with 2 boards and 2 cards.\n" {
		t.Fatalf("%v, %d calls: %s", err, calls, stdout.String())
	}
	if !strings.Contains(stderr.String(), "warning: kanban/garden/stray.txt: no board or card refers to this file\n") || strings.Contains(stderr.String(), "notes/") {
		t.Fatal(stderr.String())
	}
	if snapshot(t, f.source) != before {
		t.Fatal("the copy changed")
	}
}

func TestAnEmptyFolderStartsEmpty(t *testing.T) {
	f := newFixture(t)
	empty := filepath.Join(f.root, "empty")
	must(0, os.Mkdir(empty, 0o700))(t)
	called := false
	var stdout bytes.Buffer
	if err := run(t.Context(), []string{"-source", empty, "-out", f.out}, &stdout, &stdout, func(_ context.Context, _ string, boards []board.Board, _ string) error {
		called = boards != nil && len(boards) == 0
		return nil
	}); err != nil || !called || !strings.Contains(stdout.String(), "0 boards and 0 cards") {
		t.Fatal(err, called, stdout.String())
	}
}

func TestRefusesUnsafePaths(t *testing.T) {
	for name, tc := range map[string]struct {
		want  string
		setup func(*testing.T, *fixture) []string // nil uses the fixture's paths
	}{
		"no source":   {"required", func(_ *testing.T, f *fixture) []string { return []string{"-out", f.out} }},
		"no out":      {"required", func(_ *testing.T, f *fixture) []string { return []string{"-source", f.source} }},
		"extra words": {"unexpected argument", func(_ *testing.T, f *fixture) []string { return []string{"-source", f.source, "-out", f.out, "x"} }},
		"relative source": {"not an absolute path", func(t *testing.T, f *fixture) []string {
			t.Chdir(f.root)
			f.source = "copy"
			return nil
		}},
		"relative out":   {"not an absolute path", func(_ *testing.T, f *fixture) []string { f.out = "boards"; return nil }},
		"missing source": {"no such file", func(_ *testing.T, f *fixture) []string { f.source += "-missing"; return nil }},
		"source is a file": {"not a directory", func(t *testing.T, f *fixture) []string {
			f.source = filepath.Join(f.source, "garden", "board.md")
			return nil
		}},
		"source is a symlink": {"goes through a symlink", func(t *testing.T, f *fixture) []string {
			link := filepath.Join(f.root, "link")
			must(0, os.Symlink(f.source, link))(t)
			f.source = link
			return nil
		}},
		"symlink above the source": {"goes through a symlink", func(t *testing.T, f *fixture) []string {
			link := filepath.Join(f.root, "link")
			must(0, os.Symlink(f.root, link))(t)
			f.source = filepath.Join(link, "copy")
			return nil
		}},
		"symlink in the source": {"not a regular file", func(t *testing.T, f *fixture) []string {
			must(0, os.Symlink(filepath.Join(f.source, "library"), filepath.Join(f.source, "garden", "link")))(t)
			return nil
		}},
		"source open to others": {"open to other users", func(t *testing.T, f *fixture) []string {
			must(0, os.Chmod(f.source, 0o755))(t)
			return nil
		}},
		"source in use": {"may be in use", func(t *testing.T, f *fixture) []string {
			must(0, os.WriteFile(filepath.Join(f.source, "garden", ".lock"), nil, 0o600))(t)
			return nil
		}},
		"the server's boards": {"overlaps KANBAN_ROOT", func(t *testing.T, f *fixture) []string {
			t.Setenv("KANBAN_ROOT", f.source)
			return nil
		}},
		"inside the server's vault": {"overlaps AMYTHEST_VAULT", func(t *testing.T, f *fixture) []string {
			t.Setenv("AMYTHEST_VAULT", f.root)
			return nil
		}},
		"around the server's boards": {"overlaps KANBAN_ROOT", func(t *testing.T, f *fixture) []string {
			t.Setenv("KANBAN_ROOT", filepath.Join(f.source, "garden"))
			return nil
		}},
		"out exists": {"already exists", func(t *testing.T, f *fixture) []string { must(0, os.Mkdir(f.out, 0o700))(t); return nil }},
		"out is a dangling symlink": {"already exists", func(t *testing.T, f *fixture) []string {
			must(0, os.Symlink(filepath.Join(f.root, "nowhere"), f.out))(t)
			return nil
		}},
		"out through a symlink": {"goes through a symlink", func(t *testing.T, f *fixture) []string {
			link := filepath.Join(f.root, "link")
			must(0, os.Symlink(f.root, link))(t)
			f.out = filepath.Join(link, "boards")
			return nil
		}},
		"out has no parent": {"no such file", func(_ *testing.T, f *fixture) []string { f.out = filepath.Join(f.out, "deeper"); return nil }},
		"out in the source": {"must be outside", func(_ *testing.T, f *fixture) []string {
			f.out = filepath.Join(f.source, "garden", "boards")
			return nil
		}},
		"out is the source": {"already exists", func(_ *testing.T, f *fixture) []string { f.out = f.source; return nil }},
		"not a kanban folder": {"has files but no boards", func(t *testing.T, f *fixture) []string {
			f.source = filepath.Join(f.source, "garden")
			must(0, os.Chmod(f.source, 0o700))(t)
			return nil
		}},
		"a blocked board": {"can't be migrated", func(t *testing.T, f *fixture) []string {
			must(0, os.RemoveAll(filepath.Join(f.source, "garden", "attachments")))(t)
			return nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			args := tc.setup(t, &f)
			if args == nil {
				args = []string{"-source", f.source, "-out", f.out}
			}
			before := snapshot(t, f.root)
			var stdout, stderr bytes.Buffer
			err := run(t.Context(), args, &stdout, &stderr, func(context.Context, string, []board.Board, string) error {
				t.Error("initialized anyway")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || stdout.Len() != 0 {
				t.Fatalf("%v\n%s", err, stdout.String())
			}
			if snapshot(t, f.root) != before {
				t.Fatal("a refused run changed something")
			}
		})
	}
}

func TestOutputInsideTheSourceByAnotherCase(t *testing.T) {
	f := newFixture(t)
	upper := filepath.Join(f.root, "COPY")
	if _, err := os.Stat(upper); err != nil {
		t.Skip("this volume distinguishes case")
	}
	if err := checkOut(f.source, filepath.Join(upper, "boards")); err == nil || !strings.Contains(err.Error(), "must be outside") {
		t.Fatal(err)
	}
}

func TestAFailureLeavesThePartialStoreForInspection(t *testing.T) {
	f := newFixture(t)
	failed := errors.New("synthetic failure")
	for _, started := range []bool{false, true} {
		var stdout bytes.Buffer
		err := run(t.Context(), []string{"-source", f.source, "-out", f.out}, &stdout, &stdout, func(_ context.Context, dir string, _ []board.Board, _ string) error {
			if started {
				must(0, os.Mkdir(dir, 0o700))(t)
			}
			return failed
		})
		if !errors.Is(err, failed) || strings.Contains(err.Error(), "is incomplete") != started || strings.Contains(stdout.String(), "Created") {
			t.Fatal(err, stdout.String())
		}
	}
	if _, err := os.Stat(f.out); err != nil {
		t.Fatal("the partial store was removed")
	}
}
