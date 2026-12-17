package boardstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/migration"
)

// ExportMarkdown writes a new, verified recovery copy. Hold one generation
// throughout, including the payload reads and independent inventory pass.
// Never overlay a live directory or replace an earlier backup.
func ExportMarkdown(ctx context.Context, dir, dest string) error {
	for _, p := range []string{dir, filepath.Dir(dest)} {
		full, err := filepath.EvalSymlinks(p)
		if err != nil || full != p || !filepath.IsAbs(p) {
			return errInvalid
		}
	}
	if filepath.Clean(dest) != dest || strings.HasPrefix(dest, dir+string(filepath.Separator)) {
		return errInvalid
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errInvalid
	}
	b := &Backend{dir: dir, now: time.Now}
	return b.lock(false, func() error {
		g, err := b.load(ctx, true)
		if err != nil {
			return err
		}
		if err = os.Mkdir(dest, 0700); err != nil {
			return err
		}
		complete := false
		defer func() {
			if !complete {
				os.RemoveAll(dest)
			}
		}()
		if _, err = board.Materialize(dest, g.model, time.Now); err != nil {
			return err
		}
		if _, err = payloads(g.model, "", dest, g.files); err != nil {
			return err
		}
		copied, err := migration.ReadBoardModels(migration.Sources{Kanban: dest})
		if err != nil {
			return err
		}
		hash, err := hashGeneration(g.head, copied)
		if err != nil || hash != g.Hash {
			return errors.New("recovery copy differs from current Beads generation")
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = syncTree(dest); err != nil {
			return err
		}
		if err = syncPath(filepath.Dir(dest)); err != nil {
			return err
		}
		complete = true
		return nil
	})
}
