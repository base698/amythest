package boardstore

import (
	"os"

	"github.com/base698/amythest/internal/kanban/board"
)

// LookupCard resolves the current board and move history in a single
// generation. Include archives and unpinned boards when ruling out duplicates.
func (b *Backend) LookupCard(id string) (string, board.Card, error) {
	var name string
	var card board.Card
	err := b.read(func(g *generation) error {
		for _, value := range g.model {
			for i := range value.Cards {
				if value.Cards[i].ID != id {
					continue
				}
				if name != "" {
					return errInvalid
				}
				name, card = value.Name, cloneCard(value.Cards[i])
			}
		}
		if name == "" {
			return os.ErrNotExist
		}
		return nil
	})
	if err != nil {
		return "", board.Card{}, err
	}
	return name, card, nil
}
