// Command strand-boards creates the Beads board store from a private copy of
// the Markdown boards. It never writes to the copy, and nothing uses the new
// store until a server is started with AMYTHEST_STRAND_BOARDS.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/boardstore"
	"github.com/base698/amythest/internal/strand/migration"
)

type initializer func(ctx context.Context, dir string, boards []board.Board, filesRoot string) error

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr, boardstore.Initialize); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "strand-boards:", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, initialize initializer) error {
	flags := flag.NewFlagSet("strand-boards", flag.ContinueOnError)
	flags.SetOutput(stderr)
	source := flags.String("source", "", "absolute path of a private copy of the kanban folder, never the one in use (required)")
	out := flags.String("out", "", "absolute path of a new destination directory (required)")
	export := flags.String("export", "", "absolute path of a managed store to export to a new Markdown recovery copy")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if *export != "" {
		if *source != "" || *out == "" {
			return errors.New("-export requires -out and cannot be combined with -source")
		}
		from, to := filepath.Clean(*export), filepath.Clean(*out)
		if err := direct(from); err != nil {
			return err
		}
		if err := checkOut(from, to); err != nil {
			return err
		}
		if err := boardstore.ExportMarkdown(ctx, from, to); err != nil {
			return err
		}
		_, err := fmt.Fprintf(stdout, "Verified recovery copy in %s.\n", to)
		return err
	}
	if *source == "" || *out == "" {
		return errors.New("both -source and -out are required")
	}
	from, to := filepath.Clean(*source), filepath.Clean(*out)
	if err := checkSource(from); err != nil {
		return err
	}
	if err := checkOut(from, to); err != nil {
		return err
	}

	src := migration.Sources{Vault: from, Kanban: from}
	inv, err := migration.Take(src)
	if err != nil {
		return err
	}
	boards, err := migration.ReadBoardModels(src)
	if err != nil {
		return err
	}
	if len(boards) == 0 && len(inv.Files) > 0 {
		return fmt.Errorf("%s has files but no boards; pass the kanban folder itself", from)
	}
	// Say what no board carries, since the new store won't have it.
	for _, i := range inv.Issues {
		if !strings.HasPrefix(i.Subject, "notes/") { // the same files, read as notes
			fmt.Fprintf(stderr, "warning: %s: %s\n", i.Subject, i.Detail)
		}
	}
	if err := initialize(ctx, to, boards, from); err != nil {
		if _, e := os.Lstat(to); e == nil {
			err = fmt.Errorf("%w\n%s is incomplete; inspect and remove it before trying again", err, to)
		}
		return err
	}
	cards := 0
	for _, b := range boards {
		cards += len(b.Cards)
	}
	_, err = fmt.Fprintf(stdout, "Created %s with %d boards and %d cards.\n", to, len(boards), cards)
	return err
}

// direct refuses any path that a symlink could point somewhere else.
func direct(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%s is not an absolute path", path)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if real != path {
		return fmt.Errorf("%s goes through a symlink; use %s", path, real)
	}
	return nil
}

func checkSource(source string) error {
	if err := direct(source); err != nil {
		return err
	}
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", source)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s is open to other users; run chmod 700 on the copy", source)
	}
	for _, name := range []string{"KANBAN_ROOT", "AMYTHEST_VAULT"} {
		live := os.Getenv(name)
		if live == "" {
			continue
		}
		for _, pair := range [][2]string{{source, live}, {live, source}} {
			if found, err := inside(pair[0], pair[1]); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			} else if found {
				return fmt.Errorf("%s overlaps %s, which a server uses; make a copy elsewhere", source, name)
			}
		}
	}
	// A server leaves these wherever it has opened a board.
	return filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
		if err == nil && (d.Name() == ".lock" || d.Name() == ".favorites.lock") {
			return fmt.Errorf("%s may be in use: it has %s. Make a copy and delete the lock files there", source, path)
		}
		return err
	})
}

func checkOut(source, out string) error {
	if !filepath.IsAbs(out) {
		return fmt.Errorf("%s is not an absolute path", out)
	}
	if _, err := os.Lstat(out); err == nil {
		return fmt.Errorf("%s already exists", out)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(out)
	if err := direct(parent); err != nil {
		return err
	}
	if found, err := inside(parent, source); err != nil {
		return err
	} else if found {
		return fmt.Errorf("%s must be outside %s", out, source)
	}
	return nil
}

// inside compares the directories themselves, because macOS usually treats
// names that differ only in case as the same one.
func inside(path, root string) (bool, error) {
	want, err := os.Stat(root)
	if err != nil {
		return false, err
	}
	for {
		info, err := os.Stat(path)
		if err != nil {
			return false, err
		}
		if os.SameFile(info, want) {
			return true, nil
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false, nil
		}
		path = parent
	}
}
