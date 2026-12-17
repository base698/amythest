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
// paths out even when a local store would permit an ordinary field edit.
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
	edit, err := fieldEdit(patch)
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
	return v.apply(ctx, loc, id, edit)
}

func (v *View) apply(ctx context.Context, loc location, id string, edit store.Edit) (board.Card, error) {
	// Store.Update rechecks the project revision under strand.lock, passes
	// --if-revision to bd and reconciles its journal. Never retry on error.
	if err := v.source.project.Update(ctx, v.revision, loc.ref, edit); err != nil {
		return board.Card{}, err
	}
	next, err := v.source.Read(ctx)
	if err != nil {
		// A post-commit race must not look like a rejected precondition.
		return board.Card{}, fmt.Errorf("%w: %v", ErrReadback, err)
	}
	got, err := next.ResolveCard(id)
	if err != nil || got.Ref != loc.ref || got.Board != loc.board ||
		edit.Status != nil && next.cards[id].node.Status != *edit.Status ||
		edit.Title != nil && got.Card.Title != *edit.Title ||
		edit.Description != nil && got.Card.Description != *edit.Description ||
		edit.Assignee != nil && got.Card.Assignee != *edit.Assignee ||
		edit.Priority != nil && next.cards[id].node.Priority != *edit.Priority {
		return board.Card{}, ErrReadback
	}
	return got.Card, nil
}

func fieldEdit(p board.CardPatch) (store.Edit, error) {
	// Compare the entire patch so a future field also fails closed.
	allowed := board.CardPatch{
		ExpectedDescription: p.ExpectedDescription, Title: p.Title, Description: p.Description,
		Assignee: p.Assignee, Priority: p.Priority,
	}
	if p != allowed || p.Title == nil && p.Description == nil && p.Assignee == nil && p.Priority == nil {
		return store.Edit{}, fmt.Errorf("%w: only title, description, assignee and priority are supported", ErrUnsupported)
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
	if p.Assignee != nil {
		name := strings.TrimSpace(*p.Assignee)
		if len(name) > 80 || !utf8.ValidString(name) || strings.ContainsAny(name, "\r\n\x00") {
			return store.Edit{}, errors.New("assignee must fit on one line in 80 bytes")
		}
		edit.Assignee = &name // Explicit blank clears the assignee without claiming the task.
	}
	if p.Priority != nil {
		if !board.ValidPriority(*p.Priority) {
			return store.Edit{}, errors.New("invalid card priority")
		}
		priority := int((*p.Priority)[1] - '0') // p0 through p3
		edit.Priority = &priority
	}
	return edit, nil
}
