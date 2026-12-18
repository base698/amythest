package board

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
)

func (s *Store) CreateCard(name string, input CardInput) (Card, error) {
	return s.createCard(name, input, true)
}

// CreateCardOnExistingBoard is the task-import path: it must never create a
// board as a side effect of a stale or invalid selection.
func (s *Store) CreateCardOnExistingBoard(name string, input CardInput) (Card, error) {
	return s.createCard(name, input, false)
}

// TaskMoveBoard holds the selected board lock for the complete source/card
// transaction, preventing edits, moves, archives, or deletes from racing its
// compensating rollback.
type TaskMoveBoard struct {
	create      func(CardInput) (Card, bool, error)
	deleteExact func(Card) (Card, bool, error)
}

func (s *Store) WithTaskMoveBoard(name string, fn func(*TaskMoveBoard) error) error {
	if fn == nil {
		return errors.New("task-move transaction callback is required")
	}
	return s.withBoardLocks([]string{name}, func() error {
		if _, err := readBoard(s.boardPath(name)); err != nil {
			return err
		}
		return fn(NewTaskMoveBoard(func(input CardInput) (Card, bool, error) {
			return s.createCardOnExistingBoardResultUnlocked(name, input)
		}, func(expected Card) (Card, bool, error) {
			return s.deleteTaskMoveCardResultUnlocked(name, expected)
		}))
	})
}

func (tx *TaskMoveBoard) Create(input CardInput) (Card, bool, error) {
	if tx == nil || tx.create == nil {
		return Card{}, false, errNoTaskMove
	}
	return tx.create(input)
}

func (tx *TaskMoveBoard) DeleteExact(expected Card) (Card, bool, error) {
	if tx == nil || tx.deleteExact == nil {
		return Card{}, false, errNoTaskMove
	}
	return tx.deleteExact(expected)
}

// CreateCardOnExistingBoardResult is the task-move transaction path. It
// reports whether the board rename committed even when the following
// directory sync reports an error.
func (s *Store) CreateCardOnExistingBoardResult(name string, input CardInput) (Card, bool, error) {
	var created Card
	committed := false
	err := s.withBoardLocks([]string{name}, func() error {
		var err error
		created, committed, err = s.createCardOnExistingBoardResultUnlocked(name, input)
		return err
	})
	return created, committed, err
}

func (s *Store) createCardOnExistingBoardResultUnlocked(name string, input CardInput) (Card, bool, error) {
	var created Card
	if err := validateInput(input); err != nil {
		return created, false, err
	}
	value, err := readBoard(s.boardPath(name))
	if err != nil {
		return created, false, err
	}
	if value.Archived {
		return created, false, errors.New("cannot create cards on an archived board")
	}
	now := s.now().UTC()
	priority := input.Priority
	if priority == "" {
		priority = P2
	}
	created = Card{
		ID: newID(now), Title: strings.TrimSpace(input.Title), Description: strings.TrimSpace(input.Description),
		DueDate: strings.TrimSpace(input.DueDate), Milestone: strings.ToLower(strings.TrimSpace(input.Milestone)),
		Priority: priority, Status: input.Status, Assignee: strings.TrimSpace(input.Assignee), Agent: strings.TrimSpace(input.Agent), Blocked: input.Blocked, Labels: normalizeLabels(input.Labels),
		Comments: []Comment{}, Attachments: []Attachment{}, CreatedAt: now, UpdatedAt: now,
	}
	if created.Status == "" {
		created.Status = Triage
	}
	value.Cards = append(value.Cards, created)
	committed, err := s.writeResult(s.boardPath(name), renderBoard(value, false, s.now().UTC()))
	if err == nil {
		removeLegacySibling(s.boardPath(name))
	}
	return created, committed, err
}

func (s *Store) createCard(name string, input CardInput, ensure bool) (Card, error) {
	var created Card
	operation := func() error {
		if ensure {
			if err := s.ensureUnlocked(name); err != nil {
				return err
			}
		}
		if err := validateInput(input); err != nil {
			return err
		}
		board, err := readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		if board.Archived {
			return errors.New("cannot create cards on an archived board")
		}
		now := s.now().UTC()
		priority := input.Priority
		if priority == "" {
			priority = P2
		}
		created = Card{
			ID: newID(now), Title: strings.TrimSpace(input.Title), Description: strings.TrimSpace(input.Description),
			DueDate: strings.TrimSpace(input.DueDate), Milestone: strings.ToLower(strings.TrimSpace(input.Milestone)),
			Priority: priority, Status: input.Status, Assignee: strings.TrimSpace(input.Assignee), Agent: strings.TrimSpace(input.Agent), Blocked: input.Blocked, Labels: normalizeLabels(input.Labels),
			Comments: []Comment{}, Attachments: []Attachment{}, CreatedAt: now, UpdatedAt: now,
		}
		if created.Status == "" {
			created.Status = Triage
		}
		board.Cards = append(board.Cards, created)
		return s.writeActive(name, board)
	}
	var err error
	if ensure {
		err = s.withLock(name, operation)
	} else {
		err = s.withBoardLocks([]string{name}, operation)
	}
	return created, err
}

func (s *Store) UpdateCard(name, id string, patch CardPatch) (Card, error) {
	var updated Card
	err := s.withLock(name, func() error {
		board, err := readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		index := cardIndex(board.Cards, id)
		if index < 0 {
			return os.ErrNotExist
		}
		updated = board.Cards[index]
		if patch.ExpectedDescription != nil && updated.Description != *patch.ExpectedDescription {
			return ErrDescriptionChanged
		}
		if patch.Title != nil {
			updated.Title = strings.TrimSpace(*patch.Title)
		}
		if patch.Description != nil {
			updated.Description = strings.TrimSpace(*patch.Description)
		}
		if patch.DueDate != nil {
			updated.DueDate = strings.TrimSpace(*patch.DueDate)
		}
		if patch.Milestone != nil {
			updated.Milestone = strings.ToLower(strings.TrimSpace(*patch.Milestone))
		}
		if patch.Priority != nil {
			updated.Priority = *patch.Priority
		}
		if patch.Status != nil {
			updated.Status = *patch.Status
		}
		if patch.Assignee != nil {
			updated.Assignee = strings.TrimSpace(*patch.Assignee)
		}
		if patch.Agent != nil {
			updated.Agent = strings.TrimSpace(*patch.Agent)
		}
		if patch.Blocked != nil {
			updated.Blocked = *patch.Blocked
		}
		if patch.Labels != nil {
			updated.Labels = normalizeLabels(*patch.Labels)
		}
		if err := validateCard(updated); err != nil {
			return err
		}
		updated.UpdatedAt = s.now().UTC()
		if updated.Status == Done {
			doneAt := updated.UpdatedAt
			updated.DoneAt = &doneAt
			doneBoard, err := readBoard(s.donePath(name))
			if err != nil {
				return err
			}
			if cardIndex(doneBoard.Cards, updated.ID) < 0 {
				doneBoard.Cards = append([]Card{updated}, doneBoard.Cards...)
			}
			board.Cards = append(board.Cards[:index], board.Cards[index+1:]...)
			if board.FocusCardID == updated.ID {
				board.FocusCardID = ""
			}
			copyBoardMetadata(&doneBoard, board)
			return s.commitArchiveUnlocked(name, archiveJournal{
				BoardImage: renderBoard(board, false, updated.UpdatedAt),
				DoneImage:  renderBoard(doneBoard, true, updated.UpdatedAt),
			})
		} else {
			updated.DoneAt = nil
			board.Cards[index] = updated
		}
		return s.writeActive(name, board)
	})
	return updated, err
}

func (s *Store) MoveCard(name, id string, status Status, beforeID string) (Card, error) {
	if !ValidStatus(status) {
		return Card{}, errors.New("invalid move status")
	}
	if status == Done {
		if beforeID != "" {
			return Card{}, errors.New("done moves cannot specify a before card")
		}
		return s.UpdateCard(name, id, CardPatch{Status: &status})
	}
	var moved Card
	err := s.withLock(name, func() error {
		value, err := readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		index := cardIndex(value.Cards, id)
		if index < 0 {
			return os.ErrNotExist
		}
		moved = value.Cards[index]
		if beforeID == id && moved.Status == status {
			return nil
		}
		value.Cards = append(value.Cards[:index], value.Cards[index+1:]...)
		insertAt := len(value.Cards)
		if beforeID != "" {
			insertAt = cardIndex(value.Cards, beforeID)
			if insertAt < 0 {
				return errors.New("before card does not exist")
			}
			if value.Cards[insertAt].Status != status {
				return errors.New("before card is not in destination status")
			}
		} else {
			for i := range value.Cards {
				if value.Cards[i].Status == status {
					insertAt = i + 1
				}
			}
		}
		moved.Status = status
		moved.DoneAt = nil
		moved.UpdatedAt = s.now().UTC()
		value.Cards = append(value.Cards, Card{})
		copy(value.Cards[insertAt+1:], value.Cards[insertAt:])
		value.Cards[insertAt] = moved
		return s.writeActive(name, value)
	})
	return moved, err
}

// MoveCardToBoard transfers a card and its attachment directory while holding
// both board locks. Card identity and content timestamps are preserved; the
// transfer itself is recorded in the card's audit history.
func (s *Store) MoveCardToBoard(sourceName, destinationName, id, actor string) (Card, error) {
	if !validBoardName(sourceName) || !validBoardName(destinationName) {
		return Card{}, errors.New("invalid board name")
	}
	if sourceName == destinationName {
		return Card{}, errors.New("destination board must be different")
	}
	actor = strings.TrimSpace(actor)
	if actor == "" || len(actor) > 80 {
		return Card{}, errors.New("actor must be 1-80 characters")
	}

	var moved Card
	err := s.withBoardLocks([]string{sourceName, destinationName}, func() error {
		source, err := readBoard(s.boardPath(sourceName))
		if err != nil {
			return err
		}
		destination, err := readBoard(s.boardPath(destinationName))
		if err != nil {
			return err
		}
		destinationArchive, err := readBoard(s.donePath(destinationName))
		if err != nil {
			return err
		}
		if destination.Archived {
			return errors.New("cannot move cards to an archived board")
		}
		sourceIndex := cardIndex(source.Cards, id)
		if sourceIndex < 0 {
			return os.ErrNotExist
		}
		if cardIndex(destination.Cards, id) >= 0 || cardIndex(destinationArchive.Cards, id) >= 0 {
			return ErrCardExists
		}

		now := s.now().UTC()
		sourceBefore := renderBoard(source, false, now)
		destinationBefore := renderBoard(destination, false, now)
		moved = source.Cards[sourceIndex]
		moved.Audit = append(moved.Audit, AuditEntry{
			Action: "moved_board", Actor: actor, FromBoard: sourceName,
			ToBoard: destinationName, CreatedAt: now,
		})
		source.Cards = append(source.Cards[:sourceIndex], source.Cards[sourceIndex+1:]...)
		if source.FocusCardID == moved.ID {
			source.FocusCardID = ""
		}
		destination.Cards = append(destination.Cards, moved)

		sourceAfter := renderBoard(source, false, now)
		destinationAfter := renderBoard(destination, false, now)

		return s.commitCrossBoardMoveUnlocked(crossBoardMoveJournal{
			Version: crossBoardMoveVersion, State: moveStateCommit, Kind: moveKindActive,
			Source: sourceName, Destination: destinationName, CardID: id,
			HasAttachments: len(moved.Attachments) > 0,
			SourceBefore:   sourceBefore, SourceAfter: sourceAfter,
			DestinationBefore: destinationBefore, DestinationAfter: destinationAfter,
		})
	})
	return moved, err
}

// MoveArchivedCardToBoard transfers a completed card between board archives
// while preserving its completion and content timestamps. The transfer is
// recorded in audit history and attachments move with the stable card ID.
func (s *Store) MoveArchivedCardToBoard(sourceName, destinationName, id, actor string) (Card, error) {
	if !validBoardName(sourceName) || !validBoardName(destinationName) {
		return Card{}, errors.New("invalid board name")
	}
	if sourceName == destinationName {
		return Card{}, errors.New("destination board must be different")
	}
	actor = strings.TrimSpace(actor)
	if actor == "" || len(actor) > 80 {
		return Card{}, errors.New("actor must be 1-80 characters")
	}

	var moved Card
	err := s.withBoardLocks([]string{sourceName, destinationName}, func() error {
		sourceActive, err := readBoard(s.boardPath(sourceName))
		if err != nil {
			return err
		}
		source, err := readBoard(s.donePath(sourceName))
		if err != nil {
			return err
		}
		destination, err := readBoard(s.donePath(destinationName))
		if err != nil {
			return err
		}
		destinationActive, err := readBoard(s.boardPath(destinationName))
		if err != nil {
			return err
		}
		if destinationActive.Archived {
			return errors.New("cannot move cards to an archived board")
		}
		sourceIndex := cardIndex(source.Cards, id)
		if sourceIndex < 0 {
			return os.ErrNotExist
		}
		if cardIndex(destination.Cards, id) >= 0 || cardIndex(destinationActive.Cards, id) >= 0 {
			return ErrCardExists
		}

		now := s.now().UTC()
		sourceBefore := renderBoard(source, true, now)
		destinationBefore := renderBoard(destination, true, now)
		moved = source.Cards[sourceIndex]
		moved.Audit = append(moved.Audit, AuditEntry{
			Action: "moved_archived_board", Actor: actor, FromBoard: sourceName,
			ToBoard: destinationName, CreatedAt: now,
		})
		source.Cards = append(source.Cards[:sourceIndex], source.Cards[sourceIndex+1:]...)
		destination.Cards = append([]Card{moved}, destination.Cards...)
		copyBoardMetadata(&source, sourceActive)
		copyBoardMetadata(&destination, destinationActive)
		return s.commitCrossBoardMoveUnlocked(crossBoardMoveJournal{
			Version: crossBoardMoveVersion, State: moveStateCommit, Kind: moveKindArchive,
			Source: sourceName, Destination: destinationName, CardID: id,
			HasAttachments: len(moved.Attachments) > 0,
			SourceBefore:   sourceBefore, SourceAfter: renderBoard(source, true, now),
			DestinationBefore: destinationBefore, DestinationAfter: renderBoard(destination, true, now),
		})
	})
	return moved, err
}

// DeleteCard permanently removes a card from the active board or, when it is
// not there, from the done archive.
func (s *Store) DeleteCard(name, id string) (Card, error) {
	var deleted Card
	err := s.withLock(name, func() error {
		value, err := readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		index := cardIndex(value.Cards, id)
		if index < 0 {
			return s.deleteArchivedCardUnlocked(name, id, value, &deleted)
		}
		deleted = value.Cards[index]
		var attachmentDir, quarantine string
		if len(deleted.Attachments) > 0 {
			attachmentDir, err = s.attachmentDirUnlocked(name, id, false)
			if err != nil {
				return err
			}
			quarantine = filepath.Join(filepath.Dir(attachmentDir), ".deleting-card-"+id)
			if err := os.Rename(attachmentDir, quarantine); err != nil {
				return err
			}
		}
		value.Cards = append(value.Cards[:index], value.Cards[index+1:]...)
		if value.FocusCardID == deleted.ID {
			value.FocusCardID = ""
		}
		if err := s.writeActive(name, value); err != nil {
			if quarantine != "" {
				_ = os.Rename(quarantine, attachmentDir)
			}
			return err
		}
		if quarantine != "" {
			return os.RemoveAll(quarantine)
		}
		return nil
	})
	return deleted, err
}

// deleteArchivedCardUnlocked removes a card from the done file, using the
// same journaled two-file commit as restore so a crash can't lose either
// board image. Caller holds the board lock; active is the current board file.
func (s *Store) deleteArchivedCardUnlocked(name, id string, active Board, deleted *Card) error {
	archived, err := readBoard(s.donePath(name))
	if err != nil {
		return err
	}
	index := cardIndex(archived.Cards, id)
	if index < 0 {
		return os.ErrNotExist
	}
	*deleted = archived.Cards[index]
	var attachmentDir, quarantine string
	if len(deleted.Attachments) > 0 {
		attachmentDir, err = s.attachmentDirUnlocked(name, id, false)
		if err != nil {
			return err
		}
		quarantine = filepath.Join(filepath.Dir(attachmentDir), ".deleting-card-"+id)
		if err := os.Rename(attachmentDir, quarantine); err != nil {
			return err
		}
	}
	archived.Cards = append(archived.Cards[:index], archived.Cards[index+1:]...)
	copyBoardMetadata(&archived, active)
	now := s.now().UTC()
	if err := s.commitArchiveUnlocked(name, archiveJournal{
		BoardImage: renderBoard(active, false, now),
		DoneImage:  renderBoard(archived, true, now),
	}); err != nil {
		if quarantine != "" {
			_ = os.Rename(quarantine, attachmentDir)
		}
		return err
	}
	if quarantine != "" {
		return os.RemoveAll(quarantine)
	}
	return nil
}

// DeleteTaskMoveCardResult removes a newly-created task card while reporting
// whether the board rename committed. Task-import cards have no attachments;
// if one gained attachments concurrently, retain it and let the source
// reference be reapplied rather than deleting user data.
func (s *Store) DeleteTaskMoveCardResult(name string, expected Card) (Card, bool, error) {
	var deleted Card
	committed := false
	err := s.withLock(name, func() error {
		var err error
		deleted, committed, err = s.deleteTaskMoveCardResultUnlocked(name, expected)
		return err
	})
	return deleted, committed, err
}

func (s *Store) deleteTaskMoveCardResultUnlocked(name string, expected Card) (Card, bool, error) {
	var deleted Card
	value, err := readBoard(s.boardPath(name))
	if err != nil {
		return deleted, false, err
	}
	index := cardIndex(value.Cards, expected.ID)
	if index < 0 {
		return deleted, false, os.ErrNotExist
	}
	deleted = value.Cards[index]
	if !reflect.DeepEqual(deleted, expected) {
		return deleted, false, errors.New("task-move card changed; refusing rollback deletion")
	}
	value.Cards = append(value.Cards[:index], value.Cards[index+1:]...)
	committed, err := s.writeResult(s.boardPath(name), renderBoard(value, false, s.now().UTC()))
	if err == nil {
		removeLegacySibling(s.boardPath(name))
	}
	return deleted, committed, err
}

func (s *Store) AddComment(name, id, author, body string) (Card, error) {
	var updated Card
	err := s.withLock(name, func() error {
		author = strings.TrimSpace(author)
		body = strings.TrimSpace(body)
		if author == "" || len(author) > 80 {
			return errors.New("comment author must be 1-80 characters")
		}
		if body == "" || len(body) > 2000 {
			return errors.New("comment must be 1-2000 characters")
		}
		board, err := readBoard(s.boardPath(name))
		if err != nil {
			return err
		}
		// A follow-up on completed work stays in the archive. Do not move
		// the card, reset its completion date or change the active board.
		target := &board
		index := cardIndex(board.Cards, id)
		if index < 0 {
			archived, err := readBoard(s.donePath(name))
			if err != nil {
				return err
			}
			target = &archived
			index = cardIndex(target.Cards, id)
			if index < 0 {
				return os.ErrNotExist
			}
		}
		now := s.now().UTC()
		comment := Comment{ID: newID(now), Author: author, Body: body, CreatedAt: now}
		card := &target.Cards[index]
		card.Comments = append(card.Comments, comment)
		card.UpdatedAt = now
		updated = *card
		if target != &board {
			copyBoardMetadata(target, board)
			if err := s.writeFile(s.donePath(name), renderBoard(*target, true, now)); err != nil {
				return err
			}
			removeLegacySibling(s.donePath(name))
			return nil
		}
		return s.writeActive(name, board)
	})
	return updated, err
}
