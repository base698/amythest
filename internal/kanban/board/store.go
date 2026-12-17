package board

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// Boards are stored as regular markdown notes (format v4, see
	// markdown.go): columns are H1 headings, cards are H2 headings with
	// `key:: value` fields and free-form markdown bodies, and the machine
	// bookkeeping hides in frontmatter. One typed struct serializes the
	// JSON wire format and parses/renders this file.
	boardFile = "board.md"
	doneFile  = "done.md"

	// Read-only compatibility with older formats, migrated to v4 the
	// first time a board is opened or written:
	//   v3 — whole-file YAML documents (board.yaml/done.yaml)
	//   v2 — markdown with an embedded JSON blob between AMYTHEST markers
	//   v1 — the legacy board markers
	yamlBoardFile   = "board.yaml"
	yamlDoneFile    = "done.yaml"
	dataStart       = "<!-- AMYTHEST_KANBAN_DATA_START -->\n```json\n"
	dataEnd         = "\n```\n<!-- AMYTHEST_KANBAN_DATA_END -->"
	legacyDataStart = "<!-- NETEXPLORE_KANBAN_DATA_START -->\n```json\n"
	legacyDataEnd   = "\n```\n<!-- NETEXPLORE_KANBAN_DATA_END -->"

	MaxAttachmentsPerCard       = 10
	MaxAttachmentSize     int64 = 10 << 20
)

var boardNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
var boardColorPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

var ErrBoardExists = errors.New("board already exists")
var ErrCardExists = errors.New("card already exists on destination board")
var ErrDescriptionChanged = errors.New("the description changed in another session. Reopen the card to see the latest version before editing")
var ErrFavoriteLimit = errors.New("at most three active boards may be favorites")
var ErrFavoriteInspection = errors.New("favorite board inspection failed")

const MaxFavoriteBoards = 3

type Store struct {
	root            string
	now             func() time.Time
	mutex           sync.Mutex
	cleanBoards     sync.Map // board name -> struct{} once verified free of legacy v1/v2/v3 files
	boardFileExists func(string) (bool, error)
	writeFile       func(string, []byte) error
	writeResult     func(string, []byte) (bool, error)
	moveCheckpoint  func(string)
}

func NewStore(root string, clock func() time.Time) *Store {
	if clock == nil {
		clock = time.Now
	}
	return &Store{
		root: root, now: clock, boardFileExists: boardFileExists,
		writeFile: atomicWrite, writeResult: atomicWriteResult,
	}
}

func (s *Store) EnsureBoard(name string) error {
	return s.withLock(name, func() error { return s.ensureUnlocked(name) })
}

// CreateBoard creates both canonical notes while holding the board lock. Unlike
// EnsureBoard, it never adopts or overwrites an existing board.
func (s *Store) CreateBoard(name string) (Board, error) {
	return s.CreateBoardWithInput(BoardInput{Name: name})
}

func (s *Store) CreateBoardWithInput(input BoardInput) (Board, error) {
	created, err := boardFromInput(input)
	if err != nil {
		return Board{}, err
	}
	name := created.Name
	err = s.withLock(name, func() error {
		unlock, err := s.lockFavorites()
		if err != nil {
			return err
		}
		defer unlock()
		for _, file := range []string{s.boardPath(name), s.donePath(name)} {
			exists, err := boardFileExists(file)
			if err != nil {
				return err
			}
			if exists {
				return ErrBoardExists
			}
		}
		if err := s.validateFavoriteLimit(created, name); err != nil {
			return err
		}
		now := s.now().UTC()
		if err := atomicWrite(s.donePath(name), renderBoard(created, true, now)); err != nil {
			return err
		}
		if err := atomicWrite(s.boardPath(name), renderBoard(created, false, now)); err != nil {
			_ = os.Remove(s.donePath(name))
			return err
		}
		return nil
	})
	return created, err
}

// BoardNames lists board names without taking the store mutex or any board
// lock. It exists for callers that can run *inside* a board's critical
// section: moving a task to a board holds that board's lock across the
// reindex, and the reindex fingerprints the board set — going through
// ListBoards there would re-enter the non-reentrant mutex and deadlock.
//
// Directory names are the board names, so no file needs to be parsed; a
// name list that is a moment stale is harmless to its callers.
func (s *Store) BoardNames() []string {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() || !validBoardName(entry.Name()) {
			continue
		}
		if exists, err := s.boardFileExists(s.boardPath(entry.Name())); err != nil || !exists {
			continue // a directory without a board file is not a board yet
		}
		out = append(out, entry.Name())
	}
	sort.Strings(out)
	return out
}

// strictBoardNames is the fail-closed counterpart to BoardNames for invariant
// checks. An inspection error makes the board set incomplete, so callers must
// reject the mutation rather than treating the partial list as authoritative.
func (s *Store) strictBoardNames() ([]string, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() || !validBoardName(entry.Name()) {
			continue
		}
		exists, err := s.boardFileExists(s.boardPath(entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("inspect board %q: %w", entry.Name(), err)
		}
		if exists {
			out = append(out, entry.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

func (s *Store) ListBoards() ([]BoardSummary, error) {
	// A failed create can leave a lock directory without a board file.
	names, err := s.strictBoardNames()
	if errors.Is(err, os.ErrNotExist) {
		return []BoardSummary{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]BoardSummary, 0, len(names))
	for _, name := range names {
		board, err := s.Load(name)
		if err != nil {
			return nil, err
		}
		counts := map[Status]int{}
		for _, card := range board.Cards {
			counts[card.Status]++
		}
		out = append(out, BoardSummary{
			Name: board.Name, DisplayName: board.DisplayName, Description: board.Description, Workspace: board.Workspace,
			Icon: board.Icon, Color: board.Color, SortOrder: board.SortOrder, Pinned: board.Pinned,
			Archived: board.Archived, FocusCardID: board.FocusCardID,
			DispatchEnabled: board.DispatchEnabled, Counts: counts,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		if out[i].DisplayName != out[j].DisplayName {
			return strings.ToLower(out[i].DisplayName) < strings.ToLower(out[j].DisplayName)
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (s *Store) Load(name string) (Board, error) {
	if !validBoardName(name) {
		return Board{}, errors.New("invalid board name")
	}
	var loaded Board
	err := s.withReadLock(name, func() error {
		var err error
		loaded, err = readBoard(s.boardPath(name))
		return err
	})
	if err == nil {
		if _, clean := s.cleanBoards.Load(name); !clean {
			if s.hasLegacyFiles(name) {
				// Opening a legacy board migrates it to YAML in place; the data
				// just served is identical, so a migration failure only logs —
				// the next open retries.
				if migrateErr := s.migrateBoardFiles(name); migrateErr != nil {
					slog.Warn("kanban: board migration to YAML failed", "board", name, "err", migrateErr)
				} else {
					s.cleanBoards.Store(name, struct{}{})
				}
			} else {
				s.cleanBoards.Store(name, struct{}{})
			}
		}
	}
	return loaded, err
}

// ReadWithArchive reads both halves of the board under the same lock. A
// concurrent move to Done cannot duplicate or hide a card in the result.
func (s *Store) ReadWithArchive(name string) (Board, error) {
	var active Board
	err := s.withReadLock(name, func() error {
		var err error
		active, err = readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		done, err := readBoard(s.donePath(name))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if done.Name != name {
			return errors.New("archive belongs to a different board")
		}
		active.Cards = append(active.Cards, done.Cards...)
		return nil
	})
	return active, err
}

func (s *Store) UpdateBoardSettings(name string, dispatchEnabled bool) (Board, error) {
	return s.PatchBoardSettings(name, BoardSettingsPatch{DispatchEnabled: &dispatchEnabled})
}

func (s *Store) PatchBoardSettings(name string, patch BoardSettingsPatch) (Board, error) {
	var updated Board
	err := s.withLock(name, func() error {
		unlock, err := s.lockFavorites()
		if err != nil {
			return err
		}
		defer unlock()
		updated, err = readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		wasActiveFavorite := updated.Pinned && !updated.Archived
		if err := applyBoardSettingsPatch(&updated, patch); err != nil {
			return err
		}
		// Legacy/imported boards may already exceed the favorite limit. Enforce
		// it when adding a favorite, without blocking unrelated settings edits.
		if !wasActiveFavorite {
			if err := s.validateFavoriteLimit(updated, name); err != nil {
				return err
			}
		}
		if updated.FocusCardID != "" && cardIndex(updated.Cards, updated.FocusCardID) < 0 {
			return errors.New("focus card must be active on this board")
		}
		done, err := readBoard(s.donePath(name))
		if err != nil {
			return err
		}
		copyBoardMetadata(&done, updated)
		now := s.now().UTC()
		return s.commitArchiveUnlocked(name, archiveJournal{
			BoardImage: renderBoard(updated, false, now),
			DoneImage:  renderBoard(done, true, now),
		})
	})
	return updated, err
}

func (s *Store) lockFavorites() (func(), error) {
	if err := os.MkdirAll(s.root, 0o750); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(s.root, ".favorites.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		_ = file.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		_ = file.Close()
	}, nil
}

func (s *Store) validateFavoriteLimit(candidate Board, candidateName string) error {
	if !candidate.Pinned || candidate.Archived {
		return nil
	}
	names, err := s.strictBoardNames()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFavoriteInspection, err)
	}
	count := 0
	for _, name := range names {
		if name == candidateName {
			continue
		}
		value, err := readBoard(s.boardPath(name))
		if err != nil {
			return fmt.Errorf("%w: %w", ErrFavoriteInspection, err)
		}
		if value.Pinned && !value.Archived {
			count++
		}
	}
	if count >= MaxFavoriteBoards {
		return ErrFavoriteLimit
	}
	return nil
}

func (s *Store) ensureUnlocked(name string) error {
	if err := os.MkdirAll(filepath.Join(s.root, name), 0o750); err != nil {
		return err
	}
	pinned := false
	created, err := boardFromInput(BoardInput{Name: name, Pinned: &pinned})
	if err != nil {
		return err
	}
	now := s.now().UTC()
	if exists, err := boardFileExists(s.boardPath(name)); err != nil {
		return err
	} else if !exists {
		if err := atomicWrite(s.boardPath(name), renderBoard(created, false, now)); err != nil {
			return err
		}
	}
	if exists, err := boardFileExists(s.donePath(name)); err != nil {
		return err
	} else if !exists {
		return atomicWrite(s.donePath(name), renderBoard(created, true, now))
	}
	return nil
}

func (s *Store) writeActive(name string, board Board) error {
	if err := s.writeFile(s.boardPath(name), renderBoard(board, false, s.now().UTC())); err != nil {
		return err
	}
	removeLegacySibling(s.boardPath(name))
	return nil
}
func (s *Store) boardPath(name string) string { return filepath.Join(s.root, name, boardFile) }
func (s *Store) donePath(name string) string  { return filepath.Join(s.root, name, doneFile) }
