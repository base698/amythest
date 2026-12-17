package boardstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

var (
	ErrUnsupported = errors.New("boardstore: unsupported write")
	ErrReadback    = errors.New("boardstore: edit committed but readback failed")
)

// The adapter has no review authority. Keep workgraph and policy-managed
// paths out even when a local store would permit an ordinary text edit.
func plain(n *strand.Node, raw json.RawMessage) bool {
	if n.Workgraph != nil || len(n.Handoffs)+len(n.HandoffWarnings) != 0 {
		return false
	}
	var meta map[string]json.RawMessage
	if json.Unmarshal(raw, &meta) != nil {
		return false
	}
	for key := range meta {
		switch strings.ToLower(key) {
		case "strand", "workgraph", "review", "reviews", "approval", "takeover":
			return false
		}
	}
	return true
}

// UpdateCardIf takes the revision from the displayed view. Only a single
// native field transaction is allowed. No metadata, edge or file write.
func (v *View) UpdateCardIf(ctx context.Context, revision, name, id string, patch board.CardPatch) (board.Card, error) {
	edit, err := textEdit(patch)
	if err != nil {
		return board.Card{}, err
	}
	if revision == "" || revision != v.revision {
		return board.Card{}, store.ErrStale
	}
	loc, ok := v.cards[id]
	if !ok || loc.board != name {
		return board.Card{}, os.ErrNotExist
	}
	if !loc.editable {
		return board.Card{}, fmt.Errorf("%w: requires a plain ready card on an active board", ErrUnsupported)
	}
	before := v.boards[name].Cards[loc.index]
	if patch.ExpectedDescription != nil && *patch.ExpectedDescription != before.Description {
		return board.Card{}, board.ErrDescriptionChanged
	}
	// Store.Update rechecks the project revision under strand.lock, passes
	// --if-revision to bd and reconciles its journal. Never retry on error.
	if err := v.source.project.Update(ctx, revision, loc.ref, edit); err != nil {
		return board.Card{}, err
	}
	next, err := v.source.Read(ctx)
	if err != nil {
		// A post-commit race must not look like a rejected precondition.
		return board.Card{}, fmt.Errorf("%w: %v", ErrReadback, err)
	}
	got, err := next.ResolveCard(id)
	if err != nil || got.Ref != loc.ref || got.Board != name ||
		edit.Title != nil && got.Card.Title != *edit.Title ||
		edit.Description != nil && got.Card.Description != *edit.Description {
		return board.Card{}, ErrReadback
	}
	return got.Card, nil
}

func textEdit(p board.CardPatch) (store.Edit, error) {
	// Compare the entire patch so a future field also fails closed.
	allowed := board.CardPatch{ExpectedDescription: p.ExpectedDescription, Title: p.Title, Description: p.Description}
	if p != allowed || p.Title == nil && p.Description == nil {
		return store.Edit{}, fmt.Errorf("%w: only title and description are supported", ErrUnsupported)
	}
	var edit store.Edit
	if p.Title != nil {
		title := strings.TrimSpace(*p.Title)
		if title == "" || len(title) > 200 || !utf8.ValidString(title) || strings.ContainsAny(title, "\r\n\x00") {
			return store.Edit{}, errors.New("title must be 1-200 bytes on one line")
		}
		edit.Title = &title
	}
	if p.Description != nil {
		description := strings.TrimSpace(*p.Description)
		if len(description) > 10000 || !utf8.ValidString(description) || strings.ContainsRune(description, 0) {
			return store.Edit{}, errors.New("invalid description or more than 10000 bytes")
		}
		edit.Description = &description
	}
	return edit, nil
}
