package boardstore

import (
	"context"
	"io"
	"os"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
)

var _ board.Backend = (*Backend)(nil)

func (b *Backend) BoardNames() []string {
	// Task-to-card transactions can re-enter this from note rendering.
	if g := b.cached.Load(); g != nil {
		return g.view.BoardNames()
	}
	return nil
}
func readBoard[T any](b *Backend, fn func(*View) (T, error)) (v T, err error) {
	err = b.read(func(g *generation) error { var e error; v, e = fn(g.view); return e })
	return
}
func (b *Backend) ListBoards() ([]board.BoardSummary, error) { return readBoard(b, (*View).ListBoards) }
func (b *Backend) Load(name string) (board.Board, error) {
	return readBoard(b, func(v *View) (board.Board, error) { return v.Load(name) })
}
func (b *Backend) ReadWithArchive(name string) (board.Board, error) {
	return readBoard(b, func(v *View) (board.Board, error) { return v.ReadWithArchive(name) })
}
func (b *Backend) ListArchived(name, query string, limit int) ([]board.Card, error) {
	return readBoard(b, func(v *View) ([]board.Card, error) { return v.ListArchived(name, query, limit) })
}
func attachments(v *View, name, id string) ([]board.Attachment, error) {
	for _, c := range v.boards[name].Cards {
		if c.ID == id && c.Status != board.Done {
			return append([]board.Attachment{}, c.Attachments...), nil
		}
	}
	return nil, os.ErrNotExist
}
func (b *Backend) ListAttachments(name, id string) ([]board.Attachment, error) {
	return readBoard(b, func(v *View) ([]board.Attachment, error) { return attachments(v, name, id) })
}
func (b *Backend) OpenAttachment(name, id, attachment string) (file *os.File, meta board.Attachment, err error) {
	err = b.read(func(g *generation) error {
		aa, err := attachments(g.view, name, id)
		if err != nil {
			return err
		}
		for _, a := range aa {
			if a.ID == attachment {
				meta = a
				file, err = g.files.open(id, a)
				return err
			}
		}
		return os.ErrNotExist
	})
	return
}
func writeBoard[T any](b *Backend, fn func(*board.Store) (T, error)) (T, error) {
	var out T
	err := b.write(func(s *board.Store) error { var e error; out, e = fn(s); return e })
	if err != nil {
		var zero T
		return zero, err
	}
	return out, nil
}
func (b *Backend) CreateBoardWithInput(in board.BoardInput) (board.Board, error) {
	return writeBoard(b, func(s *board.Store) (board.Board, error) { return s.CreateBoardWithInput(in) })
}
func (b *Backend) PatchBoardSettings(name string, patch board.BoardSettingsPatch) (board.Board, error) {
	return writeBoard(b, func(s *board.Store) (board.Board, error) { return s.PatchBoardSettings(name, patch) })
}
func (b *Backend) DeleteBoard(name string) error {
	return b.write(func(s *board.Store) error { return s.DeleteBoard(name) })
}
func (b *Backend) CreateCard(name string, in board.CardInput) (board.Card, error) {
	return writeBoard(b, func(s *board.Store) (board.Card, error) { return s.CreateCard(name, in) })
}
func (b *Backend) UpdateCard(name, id string, patch board.CardPatch) (board.Card, error) {
	return writeBoard(b, func(s *board.Store) (board.Card, error) { return s.UpdateCard(name, id, patch) })
}
func (b *Backend) DeleteCard(name, id string) (board.Card, error) {
	return writeBoard(b, func(s *board.Store) (board.Card, error) { return s.DeleteCard(name, id) })
}
func (b *Backend) MoveCard(name, id string, status board.Status, before string) (board.Card, error) {
	return writeBoard(b, func(s *board.Store) (board.Card, error) { return s.MoveCard(name, id, status, before) })
}
func (b *Backend) MoveCardToBoard(src, dst, id, actor string) (board.Card, error) {
	return writeBoard(b, func(s *board.Store) (board.Card, error) { return s.MoveCardToBoard(src, dst, id, actor) })
}
func (b *Backend) MoveArchivedCardToBoard(src, dst, id, actor string) (board.Card, error) {
	return writeBoard(b, func(s *board.Store) (board.Card, error) { return s.MoveArchivedCardToBoard(src, dst, id, actor) })
}
func (b *Backend) RestoreCard(name, id string, status board.Status) (board.Card, error) {
	return writeBoard(b, func(s *board.Store) (board.Card, error) { return s.RestoreCard(name, id, status) })
}
func (b *Backend) AddComment(name, id, author, body string) (board.Card, error) {
	return writeBoard(b, func(s *board.Store) (board.Card, error) { return s.AddComment(name, id, author, body) })
}
func (b *Backend) AddAttachment(name, id, filename, contentType string, source io.Reader, size int64) (board.Attachment, error) {
	return writeBoard(b, func(s *board.Store) (board.Attachment, error) {
		return s.AddAttachment(name, id, filename, contentType, source, size)
	})
}
func (b *Backend) DeleteAttachment(name, id, attachmentID string) error {
	return b.write(func(s *board.Store) error { return s.DeleteAttachment(name, id, attachmentID) })
}

// The note is written after the card commits. Report the actual rename
// result so compensation only removes the exact card this operation created.
func (b *Backend) WithTaskMoveBoard(name string, fn func(*board.TaskMoveBoard) error) error {
	if fn == nil {
		return os.ErrInvalid
	}
	return b.lock(true, func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		g, err := b.current(ctx)
		if err != nil {
			return err
		}
		if _, ok := g.view.boards[name]; !ok {
			return os.ErrNotExist
		}
		return fn(board.NewTaskMoveBoard(func(in board.CardInput) (c board.Card, applied bool, err error) {
			applied, err = b.mutate(func(s *board.Store) error {
				var e error
				c, _, e = s.CreateCardOnExistingBoardResult(name, in)
				return e
			})
			return
		}, func(expected board.Card) (c board.Card, applied bool, err error) {
			applied, err = b.mutate(func(s *board.Store) error {
				var e error
				c, _, e = s.DeleteTaskMoveCardResult(name, expected)
				return e
			})
			return
		}))
	})
}
