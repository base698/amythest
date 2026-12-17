package migration

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/base698/amythest/internal/kanban/board"
)

// ErrNotEmpty means the project already holds something, so a complete set of
// boards can't be written to it.
var ErrNotEmpty = errors.New("the project is not empty")

// ImportModel writes a complete set of boards, active and Done cards together,
// into a fresh project made only for them. It returns the number of beads
// created: one for each board and card. No boards is a valid set.
//
// BoardModel then returns the same boards, sorted by name with their cards in
// column order, as a board file holds them. Each column keeps its own order.
// ImportModel checks that before it returns, under the same lock.
//
// It never adds to or repairs a project. bd commits large imports in batches, so
// after an error the copy may hold some of the boards: discard it and start again
// from the empty template.
func (p *Project) ImportModel(ctx context.Context, boards []board.Board) (created int, err error) {
	contents, want := fromModel(boards)
	input, err := p.importable(contents, want)
	if err != nil {
		return 0, fmt.Errorf("nothing was imported: %w", err)
	}
	err = p.locked(ctx, func(lock *os.File) error {
		// bd import overwrites rows that look older, so check first. Unlike
		// rows, this also counts memories.
		held, err := p.bd(ctx, lock, nil, "--readonly", "export", "--all")
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(held)) != 0 {
			return ErrNotEmpty
		}
		if len(input) == 0 {
			return nil
		}
		if _, err := p.bd(ctx, lock, input, "import", "-"); err != nil {
			return fmt.Errorf("discard this project: %w", err)
		}
		// bd's own counts call a skipped row created. Read everything instead.
		rows, err := p.rows(ctx, lock)
		if err == nil {
			err = p.holds(rows, contents, want)
		}
		if err != nil {
			return fmt.Errorf("discard this project: bd import finished, but the result is wrong: %w", err)
		}
		created = len(rows)
		return nil
	})
	return created, err
}

// importable returns the input for bd import. Most things Beads can't hold show
// when that is read back, so they are refused before bd starts.
func (p *Project) importable(contents []content, want []board.Board) ([]byte, error) {
	rows, err := p.encode(contents)
	if err != nil {
		return nil, err
	}
	var input bytes.Buffer
	enc := json.NewEncoder(&input)
	for _, row := range rows {
		if strings.TrimSpace(row.Title) == "" {
			return nil, fmt.Errorf("%s has no title", row.ExternalRef)
		}
		// bd import keeps only one of these, whatever their IDs are.
		said := map[[3]string]bool{}
		for _, m := range row.Comments {
			key := [3]string{m.Author, m.Text, m.CreatedAt.String()}
			if said[key] {
				return nil, fmt.Errorf("%s has the same comment twice in one second", row.ExternalRef)
			}
			said[key] = true
		}
		if err := enc.Encode(row); err != nil {
			return nil, err
		}
	}
	if rows, err = parseRows(input.Bytes()); err != nil {
		return nil, err
	}
	return input.Bytes(), p.holds(rows, contents, want)
}

// fromModel copies the boards into the importer's form, and into the form that
// BoardModel must return. Neither shares memory with the caller.
func fromModel(boards []board.Board) ([]content, []board.Board) {
	rank := map[board.Status]int{board.Done: len(board.ActiveStatuses)}
	for i, status := range board.ActiveStatuses {
		rank[status] = i
	}
	contents := make([]content, 0, len(boards))
	want := make([]board.Board, 0, len(boards))
	for _, b := range boards {
		cards := make([]board.Card, 0, len(b.Cards))
		for _, c := range b.Cards {
			cards = append(cards, canonical(c))
		}
		slices.SortStableFunc(cards, func(x, y board.Card) int { return cmp.Compare(rank[x.Status], rank[y.Status]) })
		b.Cards = cards
		want = append(want, b)

		out := content{settings: b}
		out.settings.Cards = nil
		position := map[board.Status]int{}
		for _, c := range cards {
			file := activeFile
			if c.Status == board.Done {
				file = doneFile
			}
			out.cards = append(out.cards, placed{File: file, Position: position[c.Status], Card: c})
			position[c.Status]++
		}
		contents = append(contents, out)
	}
	slices.SortStableFunc(want, func(x, y board.Board) int { return cmp.Compare(x.Name, y.Name) })
	return contents, want
}

// holds checks that the beads are exactly these boards and nothing else. Errors
// name cards and fields, never their text.
func (p *Project) holds(rows []bead, contents []content, want []board.Board) error {
	var problems []string
	ids := map[string]bool{}
	for _, r := range rows {
		if ids[r.ID] {
			problems = append(problems, fmt.Sprintf("bead ID %s is needed twice", r.ID))
		}
		ids[r.ID] = true
	}
	if err := list("the boards can't be told apart", problems); err != nil {
		return err
	}
	have, err := p.decode(rows)
	if err != nil {
		return err
	}
	source, target := flatten(contents), flatten(have)
	for ref, fields := range source {
		now, ok := target[ref]
		if !ok {
			problems = append(problems, ref+" is missing")
		} else if fields := changed(fields, now); len(fields) > 0 {
			problems = append(problems, fmt.Sprintf("%s has a different %s", ref, strings.Join(fields, ", ")))
		}
	}
	if err := list("Beads can't hold these boards exactly", problems); err != nil {
		return err
	}
	if len(rows) != len(source) {
		return fmt.Errorf("the project holds %d beads for %d boards and cards", len(rows), len(source))
	}
	// The gate is the exact model a reader gets, including the order of cards.
	got, err := json.Marshal(boardModel(have))
	if err != nil {
		return err
	}
	wire, err := json.Marshal(want)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, wire) {
		return errors.New("the boards read back in a different order or form")
	}
	return nil
}
