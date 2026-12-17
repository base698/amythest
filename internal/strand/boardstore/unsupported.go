package boardstore

import (
	"io"

	"github.com/base698/amythest/internal/kanban/board"
)

// These client methods have no safe transaction here yet. Never delegate
// them to a file store, consume an upload, or silently drop part of a patch.
func (*View) CreateBoardWithInput(board.BoardInput) (board.Board, error) {
	return board.Board{}, ErrUnsupported
}
func (*View) PatchBoardSettings(string, board.BoardSettingsPatch) (board.Board, error) {
	return board.Board{}, ErrUnsupported
}
func (*View) DeleteBoard(string) error { return ErrUnsupported }
func (*View) CreateCard(string, board.CardInput) (board.Card, error) {
	return board.Card{}, ErrUnsupported
}
func (*View) UpdateCard(string, string, board.CardPatch) (board.Card, error) {
	return board.Card{}, ErrUnsupported
}
func (*View) DeleteCard(string, string) (board.Card, error) {
	return board.Card{}, ErrUnsupported
}
func (*View) MoveCard(string, string, board.Status, string) (board.Card, error) {
	return board.Card{}, ErrUnsupported
}
func (*View) MoveCardToBoard(string, string, string, string) (board.Card, error) {
	return board.Card{}, ErrUnsupported
}
func (*View) MoveArchivedCardToBoard(string, string, string, string) (board.Card, error) {
	return board.Card{}, ErrUnsupported
}
func (*View) RestoreCard(string, string, board.Status) (board.Card, error) {
	return board.Card{}, ErrUnsupported
}
func (*View) AddComment(string, string, string, string) (board.Card, error) {
	return board.Card{}, ErrUnsupported
}
func (*View) AddAttachment(string, string, string, string, io.Reader, int64) (board.Attachment, error) {
	return board.Attachment{}, ErrUnsupported
}
func (*View) DeleteAttachment(string, string, string) error { return ErrUnsupported }
func (*View) WithTaskMoveBoard(string, func(*board.TaskMoveBoard) error) error {
	return ErrUnsupported
}
