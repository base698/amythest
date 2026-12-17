package main

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/boardstore"
	"github.com/base698/amythest/internal/strand/migration"
)

// Compare what clients actually read, including null vs empty arrays and
// ordering. Do not include card content, IDs or file paths in diagnostics.
func sameJSON(a, b any) bool {
	x, err := json.Marshal(a)
	y, other := json.Marshal(b)
	return err == nil && other == nil && bytes.Equal(x, y)
}

func checkReader(ctx context.Context, repo, boards string, inv migration.Inventory) migration.Check {
	result := migration.Check{Name: "Beads: restored board API reads match the original cards, archives and attachments"}
	fail := func(detail string) migration.Check { result.Detail = detail; return result }
	files, err := boardstore.NewAttachments(boards, inv)
	if err != nil {
		return fail("attachment inventory")
	}
	store, err := boardstore.Open(ctx, repo, files)
	if err != nil {
		return fail("project open")
	}
	view, err := store.Read(ctx)
	if err != nil {
		return fail("native snapshot")
	}
	original := board.NewStore(boards, nil)
	names := original.BoardNames()
	if len(names) != len(inv.Boards) || !slices.Equal(names, view.BoardNames()) {
		return fail("board names")
	}
	want, err := original.ListBoards()
	got, other := view.ListBoards()
	if err != nil || other != nil || !sameJSON(want, got) {
		return fail("board summaries")
	}
	for _, name := range names {
		active, err := original.Load(name)
		current, other := view.Load(name)
		if err != nil || other != nil || !sameJSON(active, current) {
			return fail("active board data or order")
		}
		all, err := original.ReadWithArchive(name)
		restored, other := view.ReadWithArchive(name)
		if err != nil || other != nil || !sameJSON(all, restored) {
			return fail("archived board data or order")
		}
		recent, err := original.ListArchived(name, "", 100)
		archive, other := view.ListArchived(name, "", 100)
		if err != nil || other != nil || !sameJSON(recent, archive) {
			return fail("archive listing")
		}
		for _, card := range all.Cards {
			link, err := view.ResolveCard(card.ID)
			if err != nil || link.Board != name || link.Ref.Bead == "" || !sameJSON(card, link.Card) {
				return fail("card lookup")
			}
			// Done payloads are checked by inventory. Only active cards
			// support downloads through the board API.
			if card.Status == board.Done {
				continue
			}
			for _, file := range card.Attachments {
				f, meta, err := view.OpenAttachment(name, card.ID, file.ID)
				if err != nil {
					return fail("attachment checksum or location")
				}
				if f.Close() != nil || !sameJSON(file, meta) {
					return fail("attachment metadata")
				}
			}
		}
	}
	result.OK = true
	return result
}
