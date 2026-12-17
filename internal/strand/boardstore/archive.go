package boardstore

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/store"
)

// A native status write cannot change the migration's original position.
// Predict the same ordering as migration.decodeCard and placementOrder so
// a restore never inserts a card before others in its destination.
type placement struct {
	Position *int
	Card     struct {
		Status  board.Status
		Blocked bool
	}
}

func originalPlacement(raw json.RawMessage) placement {
	var meta struct{ Amythest placement }
	if json.Unmarshal(raw, &meta) != nil {
		return placement{}
	}
	return meta.Amythest
}

func (p placement) positionIn(status board.Status, blocked bool) int {
	if p.Position == nil || *p.Position < 0 || !board.ValidStatus(p.Card.Status) {
		return -1
	}
	if p.Card.Status != status || p.Card.Blocked != blocked {
		return math.MaxInt32
	}
	return *p.Position
}

// ArchiveCardIf closes an independent Ready task. The legacy writer prepends
// Done cards, so a status-only write requires an empty archive.
func (v *View) ArchiveCardIf(ctx context.Context, revision, name, id string) (board.Card, error) {
	return v.transition(ctx, revision, name, id, board.Done)
}

// RestoreCardIf returns an independent Done card to the end of Ready.
func (v *View) RestoreCardIf(ctx context.Context, revision, name, id string, status board.Status) (board.Card, error) {
	if status != board.Ready {
		return board.Card{}, ErrUnsupported
	}
	return v.transition(ctx, revision, name, id, status)
}

func (v *View) transition(ctx context.Context, revision, name, id string, dest board.Status) (board.Card, error) {
	if revision == "" || revision != v.revision {
		return board.Card{}, store.ErrStale
	}
	loc, ok := v.cards[id]
	if !ok || loc.board != name {
		return board.Card{}, os.ErrNotExist
	}
	b := v.boards[name]
	before := b.Cards[loc.index]
	pos := loc.placement.positionIn(dest, false)
	if !loc.independent || pos < 0 || loc.placement.Card.Blocked {
		return board.Card{}, fmt.Errorf("%w: needs an independent, unfocused card without dispatch", ErrUnsupported)
	}
	status := "open"
	if dest == board.Done {
		if !loc.editable || loc.placement.Card.Status == board.Done {
			return board.Card{}, ErrUnsupported
		}
		status = "closed"
	} else if before.Status != board.Done || loc.node.Status != "closed" {
		return board.Card{}, ErrUnsupported
	}
	for _, other := range b.Cards {
		if other.Status != dest {
			continue
		}
		previous := v.cards[other.ID].placement.positionIn(dest, other.Blocked)
		if dest == board.Done || previous < 0 || previous > pos || previous == pos && other.ID >= id {
			return board.Card{}, fmt.Errorf("%w: preserving card order needs a placement write", ErrUnsupported)
		}
	}
	got, err := v.apply(ctx, loc, id, store.Edit{Status: &status})
	if err != nil {
		return board.Card{}, err
	}
	// Verify the entire record, including audit, authorship and attachments.
	before.Status, before.DoneAt, before.UpdatedAt = dest, got.DoneAt, got.UpdatedAt
	if (got.DoneAt != nil) != (dest == board.Done) || !reflect.DeepEqual(before, got) {
		return board.Card{}, ErrReadback
	}
	return got, nil
}
