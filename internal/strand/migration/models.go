package migration

import (
	"github.com/base698/amythest/internal/kanban/board"
)

// ReadBoardModels reads copied board files as the models that a new backend
// starts from, in the order of BoardModel: active cards, then done cards. It
// never writes, and returns nothing if the inventory found a blocker. Boards
// don't need notes, so Vault may be empty when Kanban is set.
func ReadBoardModels(src Sources) ([]board.Board, error) {
	if src.Vault == "" {
		src.Vault = src.Kanban
	}
	inv, contents, err := read(src)
	if err != nil {
		return nil, err
	}
	var blockers []string
	for _, i := range inv.Blockers() {
		blockers = append(blockers, i.Subject+": "+i.Detail)
	}
	if err := list("the boards can't be migrated", blockers); err != nil {
		return nil, err
	}
	return boardModel(contents), nil
}
