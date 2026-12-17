package board

import (
	"errors"
	"io"
	"os"
	"reflect"
)

// Backend is the board storage that the HTTP API, MCP, the notes server, Work
// and task moves share. Store is the Markdown implementation.
//
// Callers match errors, so every implementation has to keep their meaning:
// a missing board, card or attachment is fs.ErrNotExist, a stale
// ExpectedDescription is ErrDescriptionChanged, and the other exported errors
// of this package are used where Store uses them. An operation that a backend
// can't complete must fail without changing anything.
type Backend interface {
	// ListBoards always sets Counts. MCP refuses a summary without it.
	ListBoards() ([]BoardSummary, error)
	// BoardNames must not take a board lock or wait for a writer. Rendering
	// calls it while WithTaskMoveBoard holds one. A slightly old list is fine.
	BoardNames() []string
	Load(name string) (Board, error)
	ReadWithArchive(name string) (Board, error)
	CreateBoardWithInput(input BoardInput) (Board, error)
	PatchBoardSettings(name string, patch BoardSettingsPatch) (Board, error)
	DeleteBoard(name string) error

	CreateCard(name string, input CardInput) (Card, error)
	UpdateCard(name, id string, patch CardPatch) (Card, error)
	DeleteCard(name, id string) (Card, error)
	MoveCard(name, id string, status Status, beforeID string) (Card, error)
	MoveCardToBoard(sourceName, destinationName, id, actor string) (Card, error)
	MoveArchivedCardToBoard(sourceName, destinationName, id, actor string) (Card, error)
	ListArchived(name, query string, limit int) ([]Card, error)
	RestoreCard(name, id string, status Status) (Card, error)
	AddComment(name, id, author, body string) (Card, error)

	ListAttachments(name, cardID string) ([]Attachment, error)
	AddAttachment(name, cardID, filename, contentType string, source io.Reader, size int64) (Attachment, error)
	OpenAttachment(name, cardID, attachmentID string) (*os.File, Attachment, error)
	DeleteAttachment(name, cardID, attachmentID string) error

	// WithTaskMoveBoard keeps other writers off one existing board until fn
	// returns. fn writes the source note and may reindex. See NewTaskMoveBoard.
	WithTaskMoveBoard(name string, fn func(*TaskMoveBoard) error) error
}

var _ Backend = (*Store)(nil)

// Configured reports whether b can be called. A nil *Store held in a Backend
// is not equal to nil, so a plain comparison would let it through.
func Configured(b Backend) bool {
	if b == nil {
		return false
	}
	switch v := reflect.ValueOf(b); v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return !v.IsNil()
	}
	return true
}

var errNoTaskMove = errors.New("task-move transaction is unavailable")

// NewTaskMoveBoard lets a Backend other than Store supply the transaction for
// its own WithTaskMoveBoard. Both functions run while that call holds the
// board. Their bool reports whether the change was committed, which can be
// true even with an error: create adds a card, and deleteExact removes that
// card only if it is still exactly as created.
func NewTaskMoveBoard(create func(CardInput) (Card, bool, error), deleteExact func(Card) (Card, bool, error)) *TaskMoveBoard {
	return &TaskMoveBoard{create: create, deleteExact: deleteExact}
}
