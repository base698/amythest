package board

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// Materialize makes a disposable, single-owner workspace for one operation
// through the existing board rules. The caller supplies an empty private
// directory, copies any needed attachment payloads separately and discards
// the workspace after ExportModel or any error. Never point it at the vault.
func Materialize(root string, boards []Board, now func() time.Time) (*Store, error) {
	if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	entries, err := projectionEntries(root)
	if err != nil {
		return nil, err
	}
	if len(entries) != 0 {
		return nil, errors.New("board workspace must be empty")
	}
	s := NewStore(root, now)
	seen := map[string]bool{}
	for _, b := range boards {
		if !validBoardName(b.Name) {
			return nil, errors.New("invalid board name")
		}
		if err := os.Mkdir(filepath.Join(root, b.Name), 0700); err != nil {
			return nil, err
		}
		active, archive := b, b
		active.Cards, archive.Cards = []Card{}, []Card{}
		for _, c := range b.Cards {
			if !validObjectID(c.ID) || seen[c.ID] || !ValidStatus(c.Status) {
				return nil, fmt.Errorf("invalid or repeated card on board %q", b.Name)
			}
			seen[c.ID] = true
			if c.Status == Done {
				archive.Cards = append(archive.Cards, c)
			} else {
				active.Cards = append(active.Cards, c)
			}
		}
		// Keep the order within each column, including the archive. The
		// renderer emits the five active columns in their canonical order.
		slices.SortStableFunc(active.Cards, func(a, b Card) int {
			return slices.Index(ActiveStatuses, a.Status) - slices.Index(ActiveStatuses, b.Status)
		})
		if err := writeProjection(s.boardPath(b.Name), active, false); err != nil {
			return nil, err
		}
		if err := writeProjection(s.donePath(b.Name), archive, true); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func projectionEntries(root string) ([]os.DirEntry, error) {
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("board workspace must be a directory")
	}
	return os.ReadDir(root)
}

// Never turn a lossy Markdown representation into the basis for a write.
// Compare the normalized wire data so empty collections, optional audit
// slices and the location pointer on timestamps have wire semantics.
func writeProjection(path string, b Board, done bool) error {
	b, err := normalizeBoard(b, path)
	if err != nil {
		return err
	}
	raw := renderBoard(b, done, time.Time{})
	got, err := parseBoard(raw, path)
	if err != nil {
		return err
	}
	before, err := json.Marshal(b)
	if err != nil {
		return err
	}
	after, err := json.Marshal(got)
	if err != nil {
		return err
	}
	if !bytes.Equal(before, after) {
		return fmt.Errorf("board %q changes during projection", b.Name)
	}
	return os.WriteFile(path, raw, 0600)
}

// ExportModel reads a quiescent workspace after the operation has returned.
// Unlike the compatibility reader, it must never interpret a missing file as
// an empty archive, recover a journal or silently skip a damaged board.
func (s *Store) ExportModel() ([]Board, error) {
	entries, err := projectionEntries(s.root)
	if err != nil {
		return nil, err
	}
	out := make([]Board, 0, len(entries))
	seen := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if name == ".favorites.lock" && e.Type().IsRegular() {
			continue
		}
		if !e.IsDir() || !validBoardName(name) {
			return nil, fmt.Errorf("unexpected entry %q in board workspace", name)
		}
		if _, err := os.Lstat(s.journalPath(name)); !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("cannot verify archive transaction for %q", name)
		}
		active, err := readProjection(s.boardPath(name), name, false, seen)
		if err != nil {
			return nil, err
		}
		archive, err := readProjection(s.donePath(name), name, true, seen)
		if err != nil {
			return nil, err
		}
		// Archive metadata can predate the last change to the active board.
		active.Cards = append(active.Cards, archive.Cards...)
		out = append(out, active)
	}
	return out, nil
}

func readProjection(path, name string, done bool, seen map[string]bool) (Board, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Board{}, err
	}
	if !info.Mode().IsRegular() {
		return Board{}, fmt.Errorf("invalid board image for %q", name)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Board{}, err
	}
	b, err := parseBoard(raw, path)
	if err != nil {
		return Board{}, err
	}
	if b.Name != name || validateBoardMetadata(b) != nil || !bytes.Equal(raw, renderBoard(b, done, time.Time{})) {
		return Board{}, fmt.Errorf("inconsistent board image for %q", name)
	}
	for _, c := range b.Cards {
		if (c.Status == Done) != done || !validObjectID(c.ID) || seen[c.ID] {
			return Board{}, fmt.Errorf("misplaced or repeated card on board %q", name)
		}
		seen[c.ID] = true
	}
	return b, nil
}
