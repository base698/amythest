package board

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type archiveJournal struct {
	BoardImage []byte `json:"board_image"`
	DoneImage  []byte `json:"done_image"`
}

func (s *Store) hasLegacyFiles(name string) bool {
	for _, path := range []string{s.boardPath(name), s.donePath(name)} {
		if _, err := os.Stat(legacySibling(path)); err == nil {
			return true // v3 YAML file awaiting migration
		}
		if hasEmbeddedJSONMarkers(path) {
			return true // v1/v2 markdown-with-JSON awaiting migration
		}
	}
	return false
}

// hasEmbeddedJSONMarkers reports a v1/v2 file: same .md name as the v4
// format, distinguished only by content.
func hasEmbeddedJSONMarkers(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	text := string(data)
	return strings.Contains(text, dataStart) || strings.Contains(text, legacyDataStart)
}

// migrateBoardFiles converts a board's files to the v4 markdown format
// under the board lock. Two sources exist: a v3 YAML sibling (rendered to
// the .md path, then removed) and a v1/v2 markdown file with embedded
// JSON (rewritten in place). Concurrent opens serialize here; whoever
// loses just clears leftovers.
func (s *Store) migrateBoardFiles(name string) error {
	return s.withLock(name, func() error {
		for _, target := range []struct {
			path     string
			doneOnly bool
		}{
			{s.boardPath(name), false},
			{s.donePath(name), true},
		} {
			legacy := legacySibling(target.path)
			_, statErr := os.Stat(legacy)
			hasYAML := statErr == nil
			if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
				return statErr
			}
			markers := hasEmbeddedJSONMarkers(target.path)
			if !hasYAML && !markers {
				continue
			}
			_, mdErr := os.Stat(target.path)
			if markers || errors.Is(mdErr, os.ErrNotExist) {
				// readBoard reads the markers file or falls back to YAML.
				value, err := readBoard(target.path)
				if err != nil {
					return err
				}
				if err := atomicWrite(target.path, renderBoard(value, target.doneOnly, s.now().UTC())); err != nil {
					return err
				}
			} else if mdErr != nil {
				return mdErr
			}
			removeLegacySibling(target.path)
		}
		return nil
	})
}

func (s *Store) ListArchived(name, query string, limit int) ([]Card, error) {
	if limit < 1 || limit > 100 {
		return nil, errors.New("archive limit must be 1-100")
	}
	query = strings.TrimSpace(strings.ToLower(query))
	if len(query) > 200 {
		return nil, errors.New("archive query must be at most 200 characters")
	}
	cards := []Card{}
	err := s.withReadLock(name, func() error {
		value, err := readBoard(s.donePath(name))
		if err != nil {
			return err
		}
		for _, card := range value.Cards {
			if query == "" || fuzzyArchiveMatch(card, query) {
				cards = append(cards, card)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(cards, func(i, j int) bool {
		left, right := cards[i].UpdatedAt, cards[j].UpdatedAt
		if cards[i].DoneAt != nil {
			left = *cards[i].DoneAt
		}
		if cards[j].DoneAt != nil {
			right = *cards[j].DoneAt
		}
		return left.After(right)
	})
	if len(cards) > limit {
		cards = cards[:limit]
	}
	return cards, nil
}

func fuzzyArchiveMatch(card Card, query string) bool {
	haystack := strings.ToLower(strings.Join(append([]string{card.Title, card.Description, card.Assignee}, card.Labels...), " "))
	words := strings.FieldsFunc(haystack, func(r rune) bool { return r < '0' || (r > '9' && r < 'a') || r > 'z' })
	for _, token := range strings.Fields(query) {
		if strings.Contains(haystack, token) {
			continue
		}
		matched := false
		for _, word := range words {
			position := 0
			for _, char := range word {
				if position < len(token) && byte(char) == token[position] {
					position++
				}
			}
			if position == len(token) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// RestoreCard moves an archived card back to an active status using the same
// crash-recoverable two-file transaction as Done archival.
func (s *Store) RestoreCard(name, id string, status Status) (Card, error) {
	if status == Done || !ValidStatus(status) {
		return Card{}, errors.New("restore status must be active")
	}
	var restored Card
	err := s.withLock(name, func() error {
		active, err := readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		if active.Archived {
			return errors.New("cannot restore cards to an archived board")
		}
		archived, err := readBoard(s.donePath(name))
		if err != nil {
			return err
		}
		index := cardIndex(archived.Cards, id)
		if index < 0 {
			return os.ErrNotExist
		}
		if cardIndex(active.Cards, id) >= 0 {
			return ErrCardExists
		}
		restored = archived.Cards[index]
		restored.Status = status
		restored.DoneAt = nil
		restored.UpdatedAt = s.now().UTC()
		if err := validateCard(restored); err != nil {
			return err
		}
		archived.Cards = append(archived.Cards[:index], archived.Cards[index+1:]...)
		active.Cards = append(active.Cards, restored)
		copyBoardMetadata(&archived, active)
		return s.commitArchiveUnlocked(name, archiveJournal{
			BoardImage: renderBoard(active, false, restored.UpdatedAt),
			DoneImage:  renderBoard(archived, true, restored.UpdatedAt),
		})
	})
	return restored, err
}

// legacySibling maps a markdown board path to its v3 YAML-era file.
func legacySibling(path string) string {
	switch filepath.Base(path) {
	case boardFile:
		return filepath.Join(filepath.Dir(path), yamlBoardFile)
	case doneFile:
		return filepath.Join(filepath.Dir(path), yamlDoneFile)
	default:
		return ""
	}
}

// removeLegacySibling clears the stale markdown file after a successful
// YAML write so a board never exists in both formats.
func removeLegacySibling(path string) {
	legacy := legacySibling(path)
	if legacy == "" {
		return
	}
	if err := os.Remove(legacy); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("kanban: stale legacy board file not removed", "path", legacy, "err", err)
	}
}

func (s *Store) journalPath(name string) string {
	return filepath.Join(s.root, name, ".done-archive.wal")
}

func (s *Store) commitArchiveUnlocked(name string, journal archiveJournal) error {
	payload, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	if err := atomicWrite(s.journalPath(name), payload); err != nil {
		return err
	}
	return s.applyArchiveJournalUnlocked(name, journal)
}

func (s *Store) recoverArchiveUnlocked(name string) error {
	payload, err := os.ReadFile(s.journalPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var journal archiveJournal
	if err := json.Unmarshal(payload, &journal); err != nil {
		return s.quarantineArchiveJournalUnlocked(name, fmt.Errorf("parse archive journal: %w", err))
	}
	if len(journal.BoardImage) == 0 || len(journal.DoneImage) == 0 {
		return s.quarantineArchiveJournalUnlocked(name, errors.New("archive journal is incomplete"))
	}
	return s.applyArchiveJournalUnlocked(name, journal)
}

// quarantineArchiveJournalUnlocked sidelines a corrupt WAL so it stops
// blocking every operation on the board; the last committed board/done
// images stay authoritative and the renamed file is kept for forensics.
func (s *Store) quarantineArchiveJournalUnlocked(name string, cause error) error {
	quarantined := fmt.Sprintf("%s.corrupt-%d", s.journalPath(name), s.now().UTC().Unix())
	if err := os.Rename(s.journalPath(name), quarantined); err != nil {
		return fmt.Errorf("quarantine corrupt archive journal (%v): %w", cause, err)
	}
	slog.Warn("kanban archive journal corrupt; quarantined",
		"board", name, "quarantined", quarantined, "err", cause)
	return syncDir(filepath.Dir(s.journalPath(name)))
}

func (s *Store) applyArchiveJournalUnlocked(name string, journal archiveJournal) error {
	if err := atomicWrite(s.donePath(name), journal.DoneImage); err != nil {
		return err
	}
	if err := atomicWrite(s.boardPath(name), journal.BoardImage); err != nil {
		return err
	}
	removeLegacySibling(s.donePath(name))
	removeLegacySibling(s.boardPath(name))
	if err := os.Remove(s.journalPath(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDir(filepath.Dir(s.journalPath(name)))
}

// DryRunConvert parses a board file in whatever format it is in, renders
// the current on-disk representation, and re-parses that — returning both
// images so migration tooling can verify equivalence without writing
// anything. The original is returned in canonical card order (the v4 file
// groups cards by status section, which canonicalizes cross-column array
// order) so the two images compare fairly.
func DryRunConvert(path string) (original, roundTrip Board, err error) {
	original, err = readBoard(path)
	if err != nil {
		return Board{}, Board{}, err
	}
	rendered := renderBoard(original, false, time.Time{})
	parsed, err := parseBoard(rendered, path)
	if err != nil {
		return Board{}, Board{}, err
	}
	roundTrip, err = normalizeBoard(parsed, path)
	if err != nil {
		return Board{}, Board{}, err
	}
	rank := map[Status]int{}
	for i, status := range append(append([]Status{}, ActiveStatuses...), Done) {
		rank[status] = i
	}
	sort.SliceStable(original.Cards, func(i, j int) bool {
		return rank[original.Cards[i].Status] < rank[original.Cards[j].Status]
	})
	// v4 reserves H1/H2 for columns/cards (migration demotes description
	// headings to H3 once) and trims trailing whitespace per line in
	// descriptions and comment bodies. Apply the same normalization to the
	// original so the images compare on content, not on those documented
	// shifts.
	for i := range original.Cards {
		card := &original.Cards[i]
		card.Description = strings.TrimSpace(sanitizeDescription(cleanMarkdownText(card.Description)))
		for j := range card.Comments {
			card.Comments[j].Body = cleanMarkdownText(card.Comments[j].Body)
		}
	}
	return original, roundTrip, nil
}
