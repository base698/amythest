package board

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

const (
	crossBoardMoveVersion = 1
	moveStateCommit       = "commit"
	moveStateRollback     = "rollback"
	moveKindActive        = "active"
	moveKindArchive       = "archive"
)

type crossBoardMoveJournal struct {
	Version           int    `json:"version"`
	State             string `json:"state"`
	Kind              string `json:"kind"`
	Source            string `json:"source"`
	Destination       string `json:"destination"`
	CardID            string `json:"card_id"`
	HasAttachments    bool   `json:"has_attachments"`
	SourceBefore      []byte `json:"source_before"`
	SourceAfter       []byte `json:"source_after"`
	DestinationBefore []byte `json:"destination_before"`
	DestinationAfter  []byte `json:"destination_after"`
}

type crossBoardMoveDescriptor struct {
	path   string
	first  string
	second string
}

func (s *Store) commitCrossBoardMoveUnlocked(journal crossBoardMoveJournal) error {
	if err := s.validateCrossBoardMoveJournal(journal); err != nil {
		return err
	}
	if err := s.validateMoveAttachmentPreconditions(journal); err != nil {
		return err
	}
	path := s.crossBoardMoveJournalPath(journal.Source, journal.Destination)
	if _, err := os.Lstat(path); err == nil {
		return errors.New("cross-board move journal already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := s.writeCrossBoardMoveJournal(path, journal); err != nil {
		return err
	}
	if s.moveCheckpoint != nil {
		s.moveCheckpoint("journal_written")
	}
	if err := s.applyCrossBoardMoveJournalUnlocked(journal, s.writeFile, true); err != nil {
		originalErr := err
		journal.State = moveStateRollback
		if journalErr := s.writeCrossBoardMoveJournal(path, journal); journalErr != nil {
			return fmt.Errorf("apply cross-board move: %v; persist rollback decision: %w", originalErr, journalErr)
		}
		if rollbackErr := s.applyCrossBoardMoveJournalUnlocked(journal, atomicWrite, false); rollbackErr != nil {
			return fmt.Errorf("apply cross-board move: %v; rollback: %w", originalErr, rollbackErr)
		}
		if cleanupErr := s.removeCrossBoardMoveJournal(path); cleanupErr != nil {
			return fmt.Errorf("apply cross-board move: %v; clean rollback journal: %w", originalErr, cleanupErr)
		}
		return originalErr
	}
	return s.removeCrossBoardMoveJournal(path)
}

func (s *Store) recoverCrossBoardMoveUnlocked(descriptor crossBoardMoveDescriptor) error {
	payload, err := os.ReadFile(descriptor.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var journal crossBoardMoveJournal
	if err := json.Unmarshal(payload, &journal); err != nil {
		return fmt.Errorf("parse cross-board move journal %s: %w", descriptor.path, err)
	}
	if err := s.validateCrossBoardMoveJournal(journal); err != nil {
		return fmt.Errorf("invalid cross-board move journal %s: %w", descriptor.path, err)
	}
	first, second := sortedBoardPair(journal.Source, journal.Destination)
	if descriptor.first != first || descriptor.second != second || descriptor.path != s.crossBoardMoveJournalPath(first, second) {
		return fmt.Errorf("cross-board move journal pair does not match filename")
	}
	if err := s.applyCrossBoardMoveJournalUnlocked(journal, atomicWrite, false); err != nil {
		return err
	}
	return s.removeCrossBoardMoveJournal(descriptor.path)
}

func (s *Store) applyCrossBoardMoveJournalUnlocked(journal crossBoardMoveJournal, writer func(string, []byte) error, checkpoints bool) error {
	commit := journal.State == moveStateCommit
	if journal.HasAttachments {
		if err := s.placeMoveAttachmentsUnlocked(journal, commit); err != nil {
			return err
		}
	}
	if checkpoints && s.moveCheckpoint != nil {
		s.moveCheckpoint("attachments_moved")
	}
	destinationImage, sourceImage := journal.DestinationAfter, journal.SourceAfter
	if !commit {
		destinationImage, sourceImage = journal.DestinationBefore, journal.SourceBefore
	}
	if err := writer(s.crossBoardMoveDataPath(journal.Destination, journal.Kind), destinationImage); err != nil {
		return err
	}
	removeLegacySibling(s.crossBoardMoveDataPath(journal.Destination, journal.Kind))
	if checkpoints && s.moveCheckpoint != nil {
		s.moveCheckpoint("destination_written")
	}
	if err := writer(s.crossBoardMoveDataPath(journal.Source, journal.Kind), sourceImage); err != nil {
		return err
	}
	removeLegacySibling(s.crossBoardMoveDataPath(journal.Source, journal.Kind))
	if checkpoints && s.moveCheckpoint != nil {
		s.moveCheckpoint("source_written")
	}
	return nil
}

func (s *Store) validateCrossBoardMoveJournal(journal crossBoardMoveJournal) error {
	if journal.Version != crossBoardMoveVersion || (journal.State != moveStateCommit && journal.State != moveStateRollback) {
		return errors.New("unsupported cross-board move journal")
	}
	if journal.Kind != moveKindActive && journal.Kind != moveKindArchive {
		return errors.New("invalid cross-board move kind")
	}
	if !validBoardName(journal.Source) || !validBoardName(journal.Destination) || journal.Source == journal.Destination || !validObjectID(journal.CardID) {
		return errors.New("invalid cross-board move identity")
	}
	if len(journal.SourceBefore) == 0 || len(journal.SourceAfter) == 0 || len(journal.DestinationBefore) == 0 || len(journal.DestinationAfter) == 0 {
		return errors.New("incomplete cross-board move images")
	}
	return nil
}

func (s *Store) validateMoveAttachmentPreconditions(journal crossBoardMoveJournal) error {
	if !journal.HasAttachments {
		return nil
	}
	sourceRoot := filepath.Join(s.root, journal.Source, "attachments")
	sourceCard := filepath.Join(sourceRoot, journal.CardID)
	if exists, err := safeDirectoryExists(sourceRoot); err != nil || !exists {
		if err != nil {
			return err
		}
		return errors.New("source attachment directory is missing")
	}
	if exists, err := safeDirectoryExists(sourceCard); err != nil || !exists {
		if err != nil {
			return err
		}
		return errors.New("source card attachment directory is missing")
	}
	destinationRoot := filepath.Join(s.root, journal.Destination, "attachments")
	if _, err := safeDirectoryExists(destinationRoot); err != nil {
		return err
	}
	if exists, err := safeDirectoryExists(filepath.Join(destinationRoot, journal.CardID)); err != nil {
		return err
	} else if exists {
		return ErrCardExists
	}
	return nil
}

func (s *Store) placeMoveAttachmentsUnlocked(journal crossBoardMoveJournal, atDestination bool) error {
	sourceRoot := filepath.Join(s.root, journal.Source, "attachments")
	destinationRoot := filepath.Join(s.root, journal.Destination, "attachments")
	if atDestination {
		exists, err := safeDirectoryExists(destinationRoot)
		if err != nil {
			return err
		}
		if !exists {
			if err := os.Mkdir(destinationRoot, 0o750); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			if err := syncDir(filepath.Dir(destinationRoot)); err != nil {
				return err
			}
		}
	}
	if _, err := safeDirectoryExists(sourceRoot); err != nil {
		return err
	}
	if _, err := safeDirectoryExists(destinationRoot); err != nil {
		return err
	}
	sourceCard := filepath.Join(sourceRoot, journal.CardID)
	destinationCard := filepath.Join(destinationRoot, journal.CardID)
	sourceExists, err := safeDirectoryExists(sourceCard)
	if err != nil {
		return err
	}
	destinationExists, err := safeDirectoryExists(destinationCard)
	if err != nil {
		return err
	}
	if sourceExists && destinationExists {
		return errors.New("attachment directory exists on both boards")
	}
	if !sourceExists && !destinationExists {
		return errors.New("attachment directory is missing from both boards")
	}
	if atDestination && sourceExists {
		if err := os.Rename(sourceCard, destinationCard); err != nil {
			return err
		}
		return syncMoveAttachmentParents(sourceRoot, destinationRoot)
	}
	if !atDestination && destinationExists {
		if err := os.Rename(destinationCard, sourceCard); err != nil {
			return err
		}
		return syncMoveAttachmentParents(sourceRoot, destinationRoot)
	}
	return nil
}

func safeDirectoryExists(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, errors.New("attachment directory is unsafe")
	}
	return true, nil
}

func syncMoveAttachmentParents(sourceRoot, destinationRoot string) error {
	if err := syncDir(sourceRoot); err != nil {
		return err
	}
	return syncDir(destinationRoot)
}

func (s *Store) writeCrossBoardMoveJournal(path string, journal crossBoardMoveJournal) error {
	payload, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	return atomicWrite(path, payload)
}

func (s *Store) removeCrossBoardMoveJournal(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDir(s.root)
}

func (s *Store) crossBoardMoveDataPath(name, kind string) string {
	if kind == moveKindArchive {
		return s.donePath(name)
	}
	return s.boardPath(name)
}

func sortedBoardPair(first, second string) (string, string) {
	if second < first {
		return second, first
	}
	return first, second
}

func (s *Store) crossBoardMoveJournalPath(first, second string) string {
	first, second = sortedBoardPair(first, second)
	return filepath.Join(s.root, ".cross-board-move-"+hex.EncodeToString([]byte(first))+"."+hex.EncodeToString([]byte(second))+".wal")
}

func (s *Store) withLock(name string, fn func() error) error {
	return s.withLockMode(name, true, fn)
}

// withReadLock is the read-path variant: it never creates the board
// directory, so probing arbitrary names (GET /api/boards/...) leaves no
// directories or lock files behind.
func (s *Store) withReadLock(name string, fn func() error) error {
	return s.withLockMode(name, false, fn)
}

func (s *Store) withLockMode(name string, create bool, fn func() error) error {
	if !validBoardName(name) {
		return errors.New("invalid board name")
	}
	createNames := map[string]bool{}
	if create {
		createNames[name] = true
	}
	return s.withBoardLocksMode([]string{name}, createNames, fn)
}

func (s *Store) withBoardLocks(names []string, fn func() error) error {
	return s.withBoardLocksMode(names, nil, fn)
}

func (s *Store) withBoardLocksMode(names []string, createNames map[string]bool, fn func() error) error {
	names = uniqueSortedBoardNames(names)
	if len(names) == 0 {
		return errors.New("at least one board lock is required")
	}
	for _, name := range names {
		if !validBoardName(name) {
			return errors.New("invalid board name")
		}
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	for _, name := range names {
		dir := filepath.Join(s.root, name)
		if createNames[name] {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return err
			}
		} else if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return os.ErrNotExist
		}
	}

	lockNames := append([]string(nil), names...)
	for {
		descriptors, err := s.crossBoardMoveDescriptors()
		if err != nil {
			return err
		}
		lockNames = moveJournalLockClosure(lockNames, descriptors)
		locks, err := s.acquireBoardLocks(lockNames)
		if err != nil {
			return err
		}
		latest, err := s.crossBoardMoveDescriptors()
		if err != nil {
			releaseBoardLocks(locks)
			return err
		}
		required := moveJournalLockClosure(names, latest)
		if !boardNamesSubset(required, lockNames) {
			releaseBoardLocks(locks)
			lockNames = required
			continue
		}
		defer releaseBoardLocks(locks)
		for _, name := range lockNames {
			if err := s.recoverArchiveUnlocked(name); err != nil {
				return err
			}
		}
		for _, descriptor := range latest {
			if boardNameInSorted(required, descriptor.first) && boardNameInSorted(required, descriptor.second) {
				if err := s.recoverCrossBoardMoveUnlocked(descriptor); err != nil {
					return err
				}
			}
		}
		return fn()
	}
}

func (s *Store) crossBoardMoveDescriptors() ([]crossBoardMoveDescriptor, error) {
	entries, err := os.ReadDir(s.root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	const prefix = ".cross-board-move-"
	const suffix = ".wal"
	descriptors := make([]crossBoardMoveDescriptor, 0)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}
		encoded := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
		parts := strings.Split(encoded, ".")
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid cross-board move journal filename %q", name)
		}
		firstBytes, firstErr := hex.DecodeString(parts[0])
		secondBytes, secondErr := hex.DecodeString(parts[1])
		first, second := string(firstBytes), string(secondBytes)
		if firstErr != nil || secondErr != nil || !validBoardName(first) || !validBoardName(second) || first >= second {
			return nil, fmt.Errorf("invalid cross-board move journal filename %q", name)
		}
		descriptors = append(descriptors, crossBoardMoveDescriptor{
			path: filepath.Join(s.root, name), first: first, second: second,
		})
	}
	sort.Slice(descriptors, func(i, j int) bool { return descriptors[i].path < descriptors[j].path })
	return descriptors, nil
}

func moveJournalLockClosure(names []string, descriptors []crossBoardMoveDescriptor) []string {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	changed := true
	for changed {
		changed = false
		for _, descriptor := range descriptors {
			if !set[descriptor.first] && !set[descriptor.second] {
				continue
			}
			if !set[descriptor.first] {
				set[descriptor.first] = true
				changed = true
			}
			if !set[descriptor.second] {
				set[descriptor.second] = true
				changed = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func uniqueSortedBoardNames(names []string) []string {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (s *Store) acquireBoardLocks(names []string) ([]*os.File, error) {
	locks := make([]*os.File, 0, len(names))
	for _, name := range names {
		dir := filepath.Join(s.root, name)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			releaseBoardLocks(locks)
			if err != nil {
				return nil, err
			}
			return nil, errors.New("board path is not a directory")
		}
		lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			releaseBoardLocks(locks)
			return nil, err
		}
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
			_ = lock.Close()
			releaseBoardLocks(locks)
			return nil, err
		}
		locks = append(locks, lock)
	}
	return locks, nil
}

func releaseBoardLocks(locks []*os.File) {
	for i := len(locks) - 1; i >= 0; i-- {
		_ = syscall.Flock(int(locks[i].Fd()), syscall.LOCK_UN)
		_ = locks[i].Close()
	}
}

func boardNamesSubset(subset, superset []string) bool {
	for _, name := range subset {
		if !boardNameInSorted(superset, name) {
			return false
		}
	}
	return true
}

func boardNameInSorted(names []string, name string) bool {
	index := sort.SearchStrings(names, name)
	return index < len(names) && names[index] == name
}
