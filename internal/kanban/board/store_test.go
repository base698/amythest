package board

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func fixedClock() time.Time { return time.Date(2026, 7, 24, 14, 0, 0, 0, time.UTC) }

func TestCreateBoardCreatesNoteBackedBoardAndRejectsDuplicateOrInvalidNames(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)

	created, err := store.CreateBoard("new-project")
	if err != nil {
		t.Fatal(err)
	}
	if created.Name != "new-project" || created.Version != 4 || !created.Pinned || created.DispatchEnabled || len(created.Cards) != 0 {
		t.Fatalf("created board = %#v", created)
	}
	for _, name := range []string{"board.md", "done.md"} {
		payload, err := os.ReadFile(filepath.Join(root, "new-project", name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(payload), "kanban: 4") || !strings.Contains(string(payload), "name: new-project") {
			t.Fatalf("%s does not follow board note conventions:\n%s", name, payload)
		}
	}
	if _, err := store.CreateBoard("new-project"); !errors.Is(err, ErrBoardExists) {
		t.Fatalf("duplicate create error = %v, want ErrBoardExists", err)
	}
	if _, err := store.CreateBoard("../escape"); err == nil {
		t.Fatal("invalid board name was accepted")
	}
}

func TestCreateCardOnExistingBoardReportsCommittedWriteError(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	if err := store.EnsureBoard("project"); err != nil {
		t.Fatal(err)
	}
	store.writeResult = func(path string, data []byte) (bool, error) {
		if err := atomicWrite(path, data); err != nil {
			return false, err
		}
		return true, errors.New("directory sync failed")
	}
	card, committed, err := store.CreateCardOnExistingBoardResult("project", CardInput{Title: "Committed card", Status: Triage})
	if err == nil || !committed || card.ID == "" {
		t.Fatalf("card=%#v committed=%v err=%v", card, committed, err)
	}
	loaded, loadErr := store.Load("project")
	if loadErr != nil || cardIndex(loaded.Cards, card.ID) < 0 {
		t.Fatalf("committed card missing: board=%#v err=%v", loaded, loadErr)
	}
}

func TestDeleteTaskMoveCardReportsCommittedWriteError(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	if err := store.EnsureBoard("project"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCardOnExistingBoard("project", CardInput{Title: "Delete me", Status: Triage})
	if err != nil {
		t.Fatal(err)
	}
	store.writeResult = func(path string, data []byte) (bool, error) {
		if err := atomicWrite(path, data); err != nil {
			return false, err
		}
		return true, errors.New("directory sync failed")
	}
	deleted, committed, err := store.DeleteTaskMoveCardResult("project", card)
	if err == nil || !committed || deleted.ID != card.ID {
		t.Fatalf("deleted=%#v committed=%v err=%v", deleted, committed, err)
	}
	loaded, loadErr := store.Load("project")
	if loadErr != nil || cardIndex(loaded.Cards, card.ID) >= 0 {
		t.Fatalf("committed deletion not visible: board=%#v err=%v", loaded, loadErr)
	}
}

func TestWithTaskMoveBoardHoldsBoardLockAcrossSourceTransaction(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	if err := store.EnsureBoard("project"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCardOnExistingBoard("project", CardInput{Title: "Original", Status: Triage})
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	txDone := make(chan error, 1)
	go func() {
		txDone <- store.WithTaskMoveBoard("project", func(*TaskMoveBoard) error {
			close(entered)
			<-release
			return nil
		})
	}()
	<-entered
	updateDone := make(chan error, 1)
	changed := "Changed"
	go func() {
		_, err := store.UpdateCard("project", card.ID, CardPatch{Title: &changed})
		updateDone <- err
	}()
	select {
	case err := <-updateDone:
		t.Fatalf("board update escaped task transaction lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-txDone; err != nil {
		t.Fatal(err)
	}
	if err := <-updateDone; err != nil {
		t.Fatal(err)
	}
}

func TestDeleteTaskMoveCardRefusesModifiedSnapshot(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	if err := store.EnsureBoard("project"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCardOnExistingBoard("project", CardInput{Title: "Original", Status: Triage})
	if err != nil {
		t.Fatal(err)
	}
	changed := "Changed by user"
	if _, err := store.UpdateCard("project", card.ID, CardPatch{Title: &changed}); err != nil {
		t.Fatal(err)
	}
	if _, committed, err := store.DeleteTaskMoveCardResult("project", card); err == nil || committed {
		t.Fatalf("modified card deletion committed=%v err=%v", committed, err)
	}
	loaded, err := store.Load("project")
	if err != nil || cardIndex(loaded.Cards, card.ID) < 0 {
		t.Fatalf("modified card was deleted: board=%#v err=%v", loaded, err)
	}
}

func TestCreateCardOnExistingBoardRejectsMissingBoardWithoutCreatingFiles(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, time.Now)
	if _, err := store.CreateCardOnExistingBoard("missing", CardInput{Title: "Must not create", Status: Triage}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing board directory was created: %v", err)
	}
}

func TestRenderBoardExposesStableCardIDBlockLink(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, time.Now)
	if _, err := store.CreateBoard("project"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCardOnExistingBoard("project", CardInput{Title: "Title with ] and |", Status: Triage})
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(root, "project", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "^"+card.ID) {
		t.Fatalf("board note lacks stable block ID for card %q:\n%s", card.ID, content)
	}
}

func TestCardDueDatePersistsInStructuredAndReadableBoardAndCanBeCleared(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	if err := store.EnsureBoard("personal"); err != nil {
		t.Fatal(err)
	}

	card, err := store.CreateCard("personal", CardInput{
		Title:   "Draft LinkedIn post",
		Status:  Backlog,
		DueDate: "2026-08-04",
	})
	if err != nil {
		t.Fatal(err)
	}
	if card.DueDate != "2026-08-04" {
		t.Fatalf("created due date = %q", card.DueDate)
	}
	loaded, err := store.Load("personal")
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.Cards[0].DueDate; got != "2026-08-04" {
		t.Fatalf("loaded due date = %q", got)
	}
	raw, err := os.ReadFile(filepath.Join(root, "personal", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "due:: 2026-08-04") {
		t.Fatalf("readable board missing due date:\n%s", raw)
	}

	cleared := ""
	updated, err := store.UpdateCard("personal", card.ID, CardPatch{DueDate: &cleared})
	if err != nil {
		t.Fatal(err)
	}
	if updated.DueDate != "" {
		t.Fatalf("cleared due date = %q", updated.DueDate)
	}
	for _, invalid := range []string{"2026-8-4", "2026-02-30", "next Tuesday"} {
		if _, err := store.CreateCard("personal", CardInput{Title: "Invalid due date", Status: Backlog, DueDate: invalid}); err == nil {
			t.Fatalf("invalid due date %q was accepted", invalid)
		}
	}
}

func TestCardMilestonePersistsInStructuredAndReadableBoardAndCanBeCleared(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	if err := store.EnsureBoard("project"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCard("project", CardInput{Title: "Release gate", Status: Backlog, Milestone: "1.2"})
	if err != nil {
		t.Fatal(err)
	}
	if card.Milestone != "1.2" {
		t.Fatalf("created milestone = %q", card.Milestone)
	}
	raw, err := os.ReadFile(filepath.Join(root, "project", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "milestone:: 1.2") {
		t.Fatalf("readable board missing milestone:\n%s", raw)
	}
	cleared := ""
	updated, err := store.UpdateCard("project", card.ID, CardPatch{Milestone: &cleared})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Milestone != "" {
		t.Fatalf("cleared milestone = %q", updated.Milestone)
	}
	for _, invalid := range []string{"release `oops`", "line\nbreak", strings.Repeat("x", 33)} {
		if _, err := store.CreateCard("project", CardInput{Title: "Invalid milestone", Status: Backlog, Milestone: invalid}); err == nil {
			t.Fatalf("invalid milestone %q was accepted", invalid)
		}
	}
}

func TestDispatchSettingDefaultsFalseAndSurvivesCardAndArchiveWrites(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	if err := store.EnsureBoard("proof"); err != nil {
		t.Fatal(err)
	}
	value, err := store.Load("proof")
	if err != nil {
		t.Fatal(err)
	}
	if value.DispatchEnabled {
		t.Fatal("new board dispatch must default false")
	}
	if _, err := store.UpdateBoardSettings("proof", true); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCard("proof", CardInput{Title: "Dispatch me", Status: Ready, Assignee: "Hermes"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateCard("proof", card.ID, CardPatch{Status: ptrStatus(Done)}); err != nil {
		t.Fatal(err)
	}
	value, err = store.Load("proof")
	if err != nil {
		t.Fatal(err)
	}
	if !value.DispatchEnabled {
		t.Fatal("card/archive write lost dispatch setting")
	}
	raw, err := os.ReadFile(filepath.Join(root, "proof", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "dispatchEnabled: true") {
		t.Fatal("readable frontmatter missing dispatch setting")
	}
}

func TestStoreCreatesReadableBoardAndArchivesDoneCard(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	if err := store.EnsureBoard("catalog"); err != nil {
		t.Fatal(err)
	}

	card, err := store.CreateCard("catalog", CardInput{
		Title:       "Publish the sample catalog",
		Description: "Deploy the private production service with authentication.",
		Status:      Ready,
		Assignee:    "Operator",
		Labels:      []string{"catalog", "deployment", "1.0"},
	})
	if err != nil {
		t.Fatal(err)
	}

	active, err := store.Load("catalog")
	if err != nil {
		t.Fatal(err)
	}
	if len(active.Cards) != 1 || active.Cards[0].ID != card.ID {
		t.Fatalf("active cards = %#v", active.Cards)
	}

	boardMD, err := os.ReadFile(filepath.Join(root, "catalog", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(boardMD)
	for _, want := range []string{"name: catalog", "# Ready", "## Publish the sample catalog", "assignee:: Operator"} {
		if !strings.Contains(text, want) {
			t.Errorf("board.md missing %q", want)
		}
	}

	done, err := store.UpdateCard("catalog", card.ID, CardPatch{Status: ptrStatus(Done)})
	if err != nil {
		t.Fatal(err)
	}
	if done.DoneAt == nil {
		t.Fatal("done timestamp was not recorded")
	}

	active, err = store.Load("catalog")
	if err != nil {
		t.Fatal(err)
	}
	if len(active.Cards) != 0 {
		t.Fatalf("done card remained active: %#v", active.Cards)
	}

	doneMD, err := os.ReadFile(filepath.Join(root, "catalog", "done.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(doneMD), card.ID) || !strings.Contains(string(doneMD), "Publish the sample catalog") {
		t.Fatalf("done.md missing archived card:\n%s", doneMD)
	}
}

func TestMoveCardInsertsBeforeCardAndPersistsOrder(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	if err := store.EnsureBoard("operations"); err != nil {
		t.Fatal(err)
	}
	first, err := store.CreateCard("operations", CardInput{Title: "First", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateCard("operations", CardInput{Title: "Second", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	third, err := store.CreateCard("operations", CardInput{Title: "Third", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}

	moved, err := store.MoveCard("operations", third.ID, Ready, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if moved.ID != third.ID || moved.Status != Ready {
		t.Fatalf("moved card = %#v", moved)
	}
	renamed := "Third renamed"
	if _, err := store.UpdateCard("operations", third.ID, CardPatch{Title: &renamed}); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load("operations")
	if err != nil {
		t.Fatal(err)
	}
	if got := []string{loaded.Cards[0].ID, loaded.Cards[1].ID, loaded.Cards[2].ID}; got[0] != first.ID || got[1] != third.ID || got[2] != second.ID {
		t.Fatalf("persisted order = %#v", got)
	}
	payload, err := os.ReadFile(filepath.Join(root, "operations", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(payload)
	if !(strings.Index(text, "## First") < strings.Index(text, "## Third") && strings.Index(text, "## Third") < strings.Index(text, "## Second")) {
		t.Fatalf("readable board did not preserve order:\n%s", text)
	}
}

func TestMoveCardAcrossColumnsInsertsBeforeOrAppendsAndOrdinaryEditsPreserveOrder(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	if err := store.EnsureBoard("operations"); err != nil {
		t.Fatal(err)
	}
	first, err := store.CreateCard("operations", CardInput{Title: "First ready", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreateCard("operations", CardInput{Title: "Second ready", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	backlog, err := store.CreateCard("operations", CardInput{Title: "Existing backlog", Status: Backlog})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := store.MoveCard("operations", first.ID, Backlog, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveCard("operations", second.ID, Backlog, backlog.ID); err != nil {
		t.Fatal(err)
	}
	newTitle := "Renamed moved card"
	if _, err := store.UpdateCard("operations", second.ID, CardPatch{Title: &newTitle}); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load("operations")
	if err != nil {
		t.Fatal(err)
	}
	if got := cardsWithStatus(loaded.Cards, Backlog); len(got) != 3 || got[0] != second.ID || got[1] != backlog.ID || got[2] != first.ID {
		t.Fatalf("backlog order after before-card and append moves = %#v", got)
	}
}

func TestMoveCardArchivesWhenStatusIsDone(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	if err := store.EnsureBoard("operations"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCard("operations", CardInput{Title: "Archive from selector", Status: Verify})
	if err != nil {
		t.Fatal(err)
	}

	moved, err := store.MoveCard("operations", card.ID, Done, "")
	if err != nil {
		t.Fatal(err)
	}
	if moved.Status != Done || moved.DoneAt == nil {
		t.Fatalf("moved card = %#v", moved)
	}
	active, err := store.Load("operations")
	if err != nil {
		t.Fatal(err)
	}
	if len(active.Cards) != 0 {
		t.Fatalf("archived card remained active: %#v", active.Cards)
	}
	archived, err := store.ListArchived("operations", "Archive from selector", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(archived) != 1 || archived[0].ID != card.ID {
		t.Fatalf("archive = %#v", archived)
	}
}

func TestMoveCardToBoardPreservesCardDataAttachmentsAndRecordsAudit(t *testing.T) {
	root := t.TempDir()
	current := fixedClock()
	store := NewStore(root, func() time.Time { return current })
	for _, name := range []string{"source", "destination"} {
		if err := store.EnsureBoard(name); err != nil {
			t.Fatal(err)
		}
	}
	card, err := store.CreateCard("source", CardInput{
		Title: "Keep everything", Description: "Full description", Status: Ready,
		Assignee: "Operator", Labels: []string{"important", "move"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddComment("source", card.ID, "Operator", "Preserve this comment"); err != nil {
		t.Fatal(err)
	}
	payload := []byte("attachment contents")
	attachment, err := store.AddAttachment("source", card.ID, "proof.txt", "text/plain; charset=utf-8", bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.Load("source")
	if err != nil {
		t.Fatal(err)
	}
	original := before.Cards[0]
	current = current.Add(time.Hour)

	moved, err := store.MoveCardToBoard("source", "destination", card.ID, "Operator")
	if err != nil {
		t.Fatal(err)
	}
	if moved.ID != original.ID || moved.Title != original.Title || moved.Description != original.Description ||
		moved.Status != original.Status || moved.Assignee != original.Assignee ||
		!moved.CreatedAt.Equal(original.CreatedAt) || !moved.UpdatedAt.Equal(original.UpdatedAt) {
		t.Fatalf("moved card lost identity/content/timestamps:\noriginal=%#v\nmoved=%#v", original, moved)
	}
	if len(moved.Labels) != 2 || len(moved.Comments) != 1 || len(moved.Attachments) != 1 || moved.Attachments[0].ID != attachment.ID {
		t.Fatalf("moved card lost related data: %#v", moved)
	}
	if len(moved.Audit) != 1 || moved.Audit[0].Action != "moved_board" || moved.Audit[0].Actor != "Operator" ||
		moved.Audit[0].FromBoard != "source" || moved.Audit[0].ToBoard != "destination" {
		t.Fatalf("move audit = %#v", moved.Audit)
	}
	source, err := store.Load("source")
	if err != nil {
		t.Fatal(err)
	}
	destination, err := store.Load("destination")
	if err != nil {
		t.Fatal(err)
	}
	if len(source.Cards) != 0 || len(destination.Cards) != 1 || destination.Cards[0].ID != card.ID {
		t.Fatalf("source=%#v destination=%#v", source.Cards, destination.Cards)
	}
	file, found, err := store.OpenAttachment("destination", card.ID, attachment.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	got, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if found.ID != attachment.ID || !bytes.Equal(got, payload) {
		t.Fatalf("moved attachment = %#v %q", found, got)
	}
}

func TestMoveCardToBoardRollsBackBothBoardsAndAttachmentsWhenSourceWriteFails(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	for _, name := range []string{"source", "destination"} {
		if err := store.EnsureBoard(name); err != nil {
			t.Fatal(err)
		}
	}
	card, err := store.CreateCard("source", CardInput{Title: "Rollback me", Status: Backlog})
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("rollback attachment")
	attachment, err := store.AddAttachment("source", card.ID, "rollback.txt", "text/plain", bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		t.Fatal(err)
	}
	writes := 0
	store.writeFile = func(path string, data []byte) error {
		writes++
		if writes == 2 {
			return errors.New("injected source write failure")
		}
		return atomicWrite(path, data)
	}
	if _, err := store.MoveCardToBoard("source", "destination", card.ID, "Operator"); err == nil {
		t.Fatal("move unexpectedly succeeded")
	}
	store.writeFile = atomicWrite
	source, err := store.Load("source")
	if err != nil {
		t.Fatal(err)
	}
	destination, err := store.Load("destination")
	if err != nil {
		t.Fatal(err)
	}
	if len(source.Cards) != 1 || source.Cards[0].ID != card.ID || len(destination.Cards) != 0 {
		t.Fatalf("rollback source=%#v destination=%#v", source.Cards, destination.Cards)
	}
	file, _, err := store.OpenAttachment("source", card.ID, attachment.ID)
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
}

func cardsWithStatus(cards []Card, status Status) []string {
	ids := []string{}
	for _, card := range cards {
		if card.Status == status {
			ids = append(ids, card.ID)
		}
	}
	return ids
}

func TestStorePersistsCommentsLabelsAndValidatesInput(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	if err := store.EnsureBoard("operations"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCard("operations", CardInput{Title: "Observe processes", Status: Backlog})
	if err != nil {
		t.Fatal(err)
	}

	updated, err := store.UpdateCard("operations", card.ID, CardPatch{Labels: &[]string{"prometheus", "operations"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Labels) != 2 {
		t.Fatalf("labels = %#v", updated.Labels)
	}

	updated, err = store.AddComment("operations", card.ID, "Hermes", "Compare process-exporter with node_exporter textfile collectors.")
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Comments) != 1 || updated.Comments[0].Author != "Hermes" {
		t.Fatalf("comments = %#v", updated.Comments)
	}

	if _, err := store.CreateCard("../escape", CardInput{Title: "bad", Status: Ready}); err == nil {
		t.Fatal("expected invalid board name error")
	}
	if _, err := store.CreateCard("operations", CardInput{Title: "", Status: Ready}); err == nil {
		t.Fatal("expected empty title error")
	}
}

func TestLoadRecoversInterruptedDoneArchiveFromJournal(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	if err := store.EnsureBoard("proof"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCard("proof", CardInput{Title: "Recover me", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	active, err := readBoard(store.boardPath("proof"))
	if err != nil {
		t.Fatal(err)
	}
	done, err := readBoard(store.donePath("proof"))
	if err != nil {
		t.Fatal(err)
	}
	doneCard := active.Cards[0]
	doneCard.Status = Done
	doneAt := fixedClock()
	doneCard.DoneAt = &doneAt
	done.Cards = append([]Card{doneCard}, done.Cards...)
	active.Cards = active.Cards[:0]
	journal := archiveJournal{BoardImage: renderBoard(active, false, fixedClock()), DoneImage: renderBoard(done, true, fixedClock())}
	raw, err := json.Marshal(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.journalPath("proof"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(store.donePath("proof"), journal.DoneImage); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.Load("proof")
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered.Cards) != 0 {
		t.Fatalf("active board was not recovered: %#v", recovered.Cards)
	}
	archived, err := readBoard(store.donePath("proof"))
	if err != nil {
		t.Fatal(err)
	}
	if cardIndex(archived.Cards, card.ID) < 0 {
		t.Fatalf("done archive missing %s: %#v", card.ID, archived.Cards)
	}
	if _, err := os.Stat(store.journalPath("proof")); !os.IsNotExist(err) {
		t.Fatalf("journal was not removed after recovery: %v", err)
	}
}

func TestLoadNonexistentBoardLeavesNoDirectoryBehind(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	if _, err := store.Load("nonexistent"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("load error = %v, want os.ErrNotExist", err)
	}
	if _, err := os.Stat(filepath.Join(root, "nonexistent")); !os.IsNotExist(err) {
		t.Fatalf("read of a nonexistent board created its directory: %v", err)
	}
	if _, err := store.ListArchived("nonexistent", "", 10); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive list error = %v, want os.ErrNotExist", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("read-only probes left artifacts behind: %v", entries)
	}
}

func TestLoadQuarantinesCorruptDoneArchiveJournal(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	if err := store.EnsureBoard("proof"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCard("proof", CardInput{Title: "Survive corruption", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.journalPath("proof"), []byte("{truncated garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load("proof")
	if err != nil {
		t.Fatalf("corrupt journal blocked reads: %v", err)
	}
	if cardIndex(loaded.Cards, card.ID) < 0 {
		t.Fatalf("board content lost: %#v", loaded.Cards)
	}
	if _, err := os.Stat(store.journalPath("proof")); !os.IsNotExist(err) {
		t.Fatalf("corrupt journal was not moved aside: %v", err)
	}
	quarantined := fmt.Sprintf("%s.corrupt-%d", store.journalPath("proof"), fixedClock().UTC().Unix())
	if payload, err := os.ReadFile(quarantined); err != nil || string(payload) != "{truncated garbage" {
		t.Fatalf("quarantined journal payload=%q err=%v", payload, err)
	}
}

func TestRestoreCardMovesDoneCardBackToActiveBoard(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	if err := store.EnsureBoard("demo"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCard("demo", CardInput{Title: "Review the demo checklist", Status: Triage, Assignee: "Operator"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.UpdateCard("demo", card.ID, CardPatch{Status: ptrStatus(Done)}); err != nil {
		t.Fatal(err)
	}
	restored, err := store.RestoreCard("demo", card.ID, Triage)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Status != Triage || restored.DoneAt != nil || restored.Assignee != "Operator" {
		t.Fatalf("restored card = %#v", restored)
	}
	active, err := store.Load("demo")
	if err != nil || cardIndex(active.Cards, card.ID) < 0 {
		t.Fatalf("active board missing restored card: %#v err=%v", active.Cards, err)
	}
	archived, err := readBoard(store.donePath("demo"))
	if err != nil || cardIndex(archived.Cards, card.ID) >= 0 {
		t.Fatalf("done archive retained restored card: %#v err=%v", archived.Cards, err)
	}
}

func TestDeleteCardRemovesOnlyRequestedActiveCard(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	if err := store.EnsureBoard("operations"); err != nil {
		t.Fatal(err)
	}
	remove, err := store.CreateCard("operations", CardInput{Title: "Misplaced card", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	keep, err := store.CreateCard("operations", CardInput{Title: "Keep card", Status: Backlog})
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := store.DeleteCard("operations", remove.ID)
	if err != nil {
		t.Fatal(err)
	}
	if deleted.ID != remove.ID {
		t.Fatalf("deleted id = %q, want %q", deleted.ID, remove.ID)
	}
	value, err := store.Load("operations")
	if err != nil {
		t.Fatal(err)
	}
	if len(value.Cards) != 1 || value.Cards[0].ID != keep.ID {
		t.Fatalf("remaining cards = %#v", value.Cards)
	}
	if _, err := store.DeleteCard("operations", remove.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("second delete error = %v, want os.ErrNotExist", err)
	}
	payload, err := os.ReadFile(filepath.Join(store.root, "operations", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), remove.ID) || strings.Contains(string(payload), remove.Title) {
		t.Fatal("deleted card remains in canonical board Markdown")
	}
}

func TestListArchivedFuzzyMatchesAndSortsNewestFirst(t *testing.T) {
	now := fixedClock()
	store := NewStore(t.TempDir(), func() time.Time { return now })
	if err := store.EnsureBoard("operations"); err != nil {
		t.Fatal(err)
	}
	family, err := store.CreateCard("operations", CardInput{Title: "Family Photo Builder", Description: "movie catalog", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateCard("operations", family.ID, CardPatch{Status: ptrStatus(Done)}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	prometheus, err := store.CreateCard("operations", CardInput{Title: "Prometheus exporter", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateCard("operations", prometheus.ID, CardPatch{Status: ptrStatus(Done)}); err != nil {
		t.Fatal(err)
	}
	all, err := store.ListArchived("operations", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ID != prometheus.ID || all[1].ID != family.ID {
		t.Fatalf("archive order = %#v", all)
	}
	if all[0].DoneAt == nil || all[0].CreatedAt.IsZero() || all[0].UpdatedAt.IsZero() {
		t.Fatalf("archive timestamps missing: %#v", all[0])
	}
	matched, err := store.ListArchived("operations", "fam pho", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(matched) != 1 || matched[0].ID != family.ID {
		t.Fatalf("fuzzy archive match = %#v", matched)
	}
	empty, err := store.ListArchived("operations", "does not exist", 100)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(empty)
	if err != nil || string(raw) != "[]" {
		t.Fatalf("empty archive JSON = %s err=%v", raw, err)
	}
}

func TestAddAttachmentStoresFileAndPersistsMetadataOnCard(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	if err := store.EnsureBoard("operations"); err != nil {
		t.Fatal(err)
	}
	card, err := store.CreateCard("operations", CardInput{Title: "Attach evidence", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}

	attachment, err := store.AddAttachment("operations", card.ID, "../Quarterly report.pdf", "application/pdf", bytes.NewReader([]byte("report bytes")), int64(len("report bytes")))
	if err != nil {
		t.Fatal(err)
	}
	if attachment.ID == "" || attachment.Filename != "Quarterly report.pdf" || attachment.Size != int64(len("report bytes")) {
		t.Fatalf("attachment = %#v", attachment)
	}
	loaded, err := store.Load("operations")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Cards[0].Attachments) != 1 || loaded.Cards[0].Attachments[0] != attachment {
		t.Fatalf("persisted attachments = %#v", loaded.Cards[0].Attachments)
	}
	file, metadata, err := store.OpenAttachment("operations", card.ID, attachment.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if metadata != attachment {
		t.Fatalf("opened metadata = %#v", metadata)
	}
	got := make([]byte, len("report bytes"))
	if _, err := file.Read(got); err != nil {
		t.Fatal(err)
	}
	if string(got) != "report bytes" {
		t.Fatalf("file contents = %q", got)
	}
}

func TestListAndDeleteAttachmentUpdateMetadataAndRemoveOnlyRequestedFile(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	_ = store.EnsureBoard("operations")
	card, _ := store.CreateCard("operations", CardInput{Title: "Evidence", Status: Ready})
	first, err := store.AddAttachment("operations", card.ID, "one.txt", "text/plain; charset=utf-8", bytes.NewReader([]byte("one")), 3)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.AddAttachment("operations", card.ID, "two.txt", "text/plain; charset=utf-8", bytes.NewReader([]byte("two")), 3)
	if err != nil {
		t.Fatal(err)
	}

	listed, err := store.ListAttachments("operations", card.ID)
	if err != nil || len(listed) != 2 || listed[0].ID != first.ID || listed[1].ID != second.ID {
		t.Fatalf("listed = %#v err=%v", listed, err)
	}
	if err := store.DeleteAttachment("operations", card.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	listed, err = store.ListAttachments("operations", card.ID)
	if err != nil || len(listed) != 1 || listed[0].ID != second.ID {
		t.Fatalf("after delete = %#v err=%v", listed, err)
	}
	if _, _, err := store.OpenAttachment("operations", card.ID, first.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted attachment open error = %v", err)
	}
	file, _, err := store.OpenAttachment("operations", card.ID, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
}

func TestAddAttachmentCleansUpFileWhenAtomicMetadataWriteFails(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	_ = store.EnsureBoard("operations")
	card, _ := store.CreateCard("operations", CardInput{Title: "Evidence", Status: Ready})
	store.writeFile = func(string, []byte) error { return errors.New("simulated metadata failure") }

	if _, err := store.AddAttachment("operations", card.ID, "proof.txt", "text/plain", bytes.NewReader([]byte("proof")), 5); err == nil {
		t.Fatal("upload succeeded despite metadata write failure")
	}
	entries, err := os.ReadDir(filepath.Join(root, "operations", "attachments", card.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("orphaned files = %#v", entries)
	}
	persisted, err := readBoard(store.boardPath("operations"))
	if err != nil || len(persisted.Cards[0].Attachments) != 0 {
		t.Fatalf("metadata changed = %#v err=%v", persisted.Cards[0].Attachments, err)
	}
}

func TestAttachmentLimitsAndSymlinkConfinement(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	_ = store.EnsureBoard("operations")
	card, _ := store.CreateCard("operations", CardInput{Title: "Evidence", Status: Ready})
	if _, err := store.AddAttachment("operations", card.ID, "huge.bin", "application/octet-stream", bytes.NewReader(nil), MaxAttachmentSize+1); err == nil {
		t.Fatal("oversized attachment was accepted")
	}
	for i := 0; i < MaxAttachmentsPerCard; i++ {
		name := fmt.Sprintf("%d.txt", i)
		if _, err := store.AddAttachment("operations", card.ID, name, "text/plain", bytes.NewReader([]byte("x")), 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.AddAttachment("operations", card.ID, "extra.txt", "text/plain", bytes.NewReader([]byte("x")), 1); err == nil {
		t.Fatal("attachment count limit was not enforced")
	}

	other, _ := store.CreateCard("operations", CardInput{Title: "Unsafe", Status: Ready})
	attachmentsRoot := filepath.Join(root, "operations", "attachments")
	if err := os.Symlink(t.TempDir(), filepath.Join(attachmentsRoot, other.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddAttachment("operations", other.ID, "escape.txt", "text/plain", bytes.NewReader([]byte("x")), 1); err == nil {
		t.Fatal("symlink attachment directory was accepted")
	}
}

func TestDeleteCardRemovesItsAttachmentDirectory(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	_ = store.EnsureBoard("operations")
	card, _ := store.CreateCard("operations", CardInput{Title: "Evidence", Status: Ready})
	if _, err := store.AddAttachment("operations", card.ID, "proof.txt", "text/plain", bytes.NewReader([]byte("x")), 1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteCard("operations", card.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "operations", "attachments", card.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("attachment directory remains after card deletion: %v", err)
	}
}

func ptrStatus(s Status) *Status { return &s }

func TestBlockedFlagPersistsAndClearsThroughTheStore(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, func() time.Time { return time.Date(2026, 7, 26, 9, 0, 0, 0, time.UTC) })
	if err := store.EnsureBoard("proof"); err != nil {
		t.Fatal(err)
	}
	created, err := store.CreateCard("proof", CardInput{Title: "Waiting on review", Status: Ready, Blocked: true})
	if err != nil {
		t.Fatal(err)
	}
	if !created.Blocked {
		t.Fatal("blocked was not applied at creation")
	}
	reloaded, err := store.Load("proof")
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Cards[0].Blocked {
		t.Fatal("blocked did not survive a reload")
	}
	// The human-readable half of the note should say so too.
	raw, err := os.ReadFile(filepath.Join(root, "proof", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "blocked:: yes") {
		t.Fatalf("board.md does not record the blocked flag:\n%s", raw)
	}

	unblocked := false
	patched, err := store.UpdateCard("proof", created.ID, CardPatch{Blocked: &unblocked})
	if err != nil {
		t.Fatal(err)
	}
	if patched.Blocked {
		t.Fatal("blocked was not cleared")
	}
	// A patch that does not mention blocked must leave it alone.
	title := "Still waiting"
	blockAgain := true
	if _, err := store.UpdateCard("proof", created.ID, CardPatch{Blocked: &blockAgain}); err != nil {
		t.Fatal(err)
	}
	after, err := store.UpdateCard("proof", created.ID, CardPatch{Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	if !after.Blocked {
		t.Fatal("an unrelated patch cleared the blocked flag")
	}
	raw, err = os.ReadFile(filepath.Join(root, "proof", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), "blocked:: yes") != 1 {
		t.Fatalf("blocked flag rendered %d times", strings.Count(string(raw), "blocked:: yes"))
	}
}

func TestLegacyBoardLoadsWithMetadataAndPriorityDefaults(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "research")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	legacy := `# Research Kanban

## Kanban data

<!-- AMYTHEST_KANBAN_DATA_START -->
` + "```json\n" + `{
  "version": 1,
  "name": "research",
  "dispatchEnabled": false,
  "cards": [{
    "id": "k_legacy",
    "title": "Legacy card",
    "description": "",
    "status": "ready",
    "labels": [],
    "comments": [],
    "attachments": [],
    "createdAt": "2026-08-01T12:00:00Z",
    "updatedAt": "2026-08-01T12:00:00Z"
  }]
}` + "\n```\n" + `<!-- AMYTHEST_KANBAN_DATA_END -->
`
	for _, name := range []string{"board.md", "done.md"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(legacy), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := NewStore(root, fixedClock).Load("research")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DisplayName != "Research" || !loaded.Pinned || loaded.Archived {
		t.Fatalf("legacy metadata defaults = %#v", loaded)
	}
	if got := loaded.Cards[0].Priority; got != P2 {
		t.Fatalf("legacy priority = %q, want %q", got, P2)
	}
}

func TestBoardMetadataCanBeCreatedAndPatchedWithoutErasingOmittedFields(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	pinned := true
	created, err := store.CreateBoardWithInput(BoardInput{
		Name: "research", DisplayName: "Research Lab", Description: "Experiments and evidence",
		Icon: "flask", Color: "#336699", SortOrder: 30, Pinned: &pinned,
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Version != 4 || created.DisplayName != "Research Lab" || !created.Pinned || created.DispatchEnabled {
		t.Fatalf("created board = %#v", created)
	}
	nextName := "Research"
	archived := true
	dispatchOn := true
	updated, err := store.PatchBoardSettings("research", BoardSettingsPatch{DisplayName: &nextName, Archived: &archived, DispatchEnabled: &dispatchOn})
	if err != nil {
		t.Fatal(err)
	}
	if updated.DisplayName != "Research" || updated.Description != created.Description || updated.Icon != created.Icon || updated.Color != created.Color || updated.SortOrder != 30 || !updated.Pinned || !updated.Archived || updated.DispatchEnabled || updated.FocusCardID != "" {
		t.Fatalf("patched board erased metadata: %#v", updated)
	}
	raw, err := os.ReadFile(filepath.Join(store.root, "research", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "displayName: Research") || !strings.Contains(string(raw), "Experiments and evidence") {
		t.Fatalf("board metadata is not human readable:\n%s", raw)
	}
}

func TestCardPriorityDefaultsValidatesPersistsAndRenders(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	if _, err := store.CreateBoard("research"); err != nil {
		t.Fatal(err)
	}
	created, err := store.CreateCard("research", CardInput{Title: "Critical evidence", Status: Ready, Priority: P0})
	if err != nil {
		t.Fatal(err)
	}
	if created.Priority != P0 {
		t.Fatalf("priority = %q", created.Priority)
	}
	defaulted, err := store.CreateCard("research", CardInput{Title: "Normal evidence", Status: Ready})
	if err != nil || defaulted.Priority != P2 {
		t.Fatalf("default card = %#v err=%v", defaulted, err)
	}
	if _, err := store.CreateCard("research", CardInput{Title: "Bad", Status: Ready, Priority: Priority("urgent")}); err == nil {
		t.Fatal("invalid priority was accepted")
	}
	raw, err := os.ReadFile(filepath.Join(root, "research", "board.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "priority:: p0") {
		t.Fatalf("priority missing from board:\n%s", raw)
	}
}

func TestBoardFocusRequiresActiveCardAndClearsOnArchiveDeleteAndCrossBoardMove(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	for _, name := range []string{"alpha", "beta"} {
		if _, err := store.CreateBoard(name); err != nil {
			t.Fatal(err)
		}
	}
	card, err := store.CreateCard("alpha", CardInput{Title: "Focus", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	focus := card.ID
	if _, err := store.PatchBoardSettings("alpha", BoardSettingsPatch{FocusCardID: &focus}); err != nil {
		t.Fatal(err)
	}
	missing := "k_missing"
	if _, err := store.PatchBoardSettings("alpha", BoardSettingsPatch{FocusCardID: &missing}); err == nil {
		t.Fatal("missing focus card was accepted")
	}
	if _, err := store.MoveCard("alpha", card.ID, Done, ""); err != nil {
		t.Fatal(err)
	}
	loaded, _ := store.Load("alpha")
	if loaded.FocusCardID != "" {
		t.Fatalf("focus survived archive: %q", loaded.FocusCardID)
	}
	restored, err := store.RestoreCard("alpha", card.ID, Ready)
	if err != nil {
		t.Fatal(err)
	}
	focus = restored.ID
	_, _ = store.PatchBoardSettings("alpha", BoardSettingsPatch{FocusCardID: &focus})
	if _, err := store.MoveCardToBoard("alpha", "beta", restored.ID, "tester"); err != nil {
		t.Fatal(err)
	}
	loaded, _ = store.Load("alpha")
	if loaded.FocusCardID != "" {
		t.Fatalf("focus survived board move: %q", loaded.FocusCardID)
	}
	if _, err := store.PatchBoardSettings("beta", BoardSettingsPatch{FocusCardID: &focus}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteCard("beta", restored.ID); err != nil {
		t.Fatal(err)
	}
	loaded, _ = store.Load("beta")
	if loaded.FocusCardID != "" {
		t.Fatalf("focus survived delete: %q", loaded.FocusCardID)
	}
}

func TestMoveArchivedCardToBoardPreservesCardAndAttachmentState(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	for _, name := range []string{"alpha", "beta"} {
		if _, err := store.CreateBoard(name); err != nil {
			t.Fatal(err)
		}
	}
	card, err := store.CreateCard("alpha", CardInput{
		Title: "Completed evidence", Description: "Keep every field", DueDate: "2026-08-08",
		Milestone: "release-1", Priority: P1, Status: Ready, Assignee: "Reviewer", Agent: "worker",
		Blocked: true, Labels: []string{"research"},
	})
	if err != nil {
		t.Fatal(err)
	}
	card, err = store.AddComment("alpha", card.ID, "Reviewer", "Preserve this comment")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddAttachment("alpha", card.ID, "evidence.txt", "text/plain", bytes.NewReader([]byte("proof")), 5); err != nil {
		t.Fatal(err)
	}
	card, err = store.MoveCard("alpha", card.ID, Done, "")
	if err != nil {
		t.Fatal(err)
	}
	originalUpdated, originalDone := card.UpdatedAt, *card.DoneAt

	moved, err := store.MoveArchivedCardToBoard("alpha", "beta", card.ID, "tester")
	if err != nil {
		t.Fatal(err)
	}
	if moved.ID != card.ID || moved.Priority != P1 || moved.Status != Done || moved.UpdatedAt != originalUpdated || moved.DoneAt == nil || *moved.DoneAt != originalDone || len(moved.Comments) != 1 || len(moved.Attachments) != 1 {
		t.Fatalf("moved archived card lost state: %#v", moved)
	}
	if len(moved.Audit) != 1 || moved.Audit[0].Action != "moved_archived_board" || moved.Audit[0].FromBoard != "alpha" || moved.Audit[0].ToBoard != "beta" {
		t.Fatalf("archive move audit = %#v", moved.Audit)
	}
	from, err := store.ListArchived("alpha", "", 100)
	if err != nil || len(from) != 0 {
		t.Fatalf("source archive = %#v err=%v", from, err)
	}
	to, err := store.ListArchived("beta", "", 100)
	if err != nil || len(to) != 1 || to[0].ID != card.ID {
		t.Fatalf("destination archive = %#v err=%v", to, err)
	}
	if _, err := os.Stat(filepath.Join(root, "beta", "attachments", card.ID)); err != nil {
		t.Fatalf("destination attachment directory missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "alpha", "attachments", card.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source attachment directory remains: %v", err)
	}
}

func TestArchivedBoardRejectsNewAndIncomingWork(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	for _, name := range []string{"active", "archived"} {
		if _, err := store.CreateBoard(name); err != nil {
			t.Fatal(err)
		}
	}
	archived := true
	if _, err := store.PatchBoardSettings("archived", BoardSettingsPatch{Archived: &archived}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateCard("archived", CardInput{Title: "No new work", Status: Ready}); err == nil {
		t.Fatal("created a card on an archived board")
	}
	card, err := store.CreateCard("active", CardInput{Title: "Do not move", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveCardToBoard("active", "archived", card.ID, "tester"); err == nil {
		t.Fatal("moved a card to an archived board")
	}
}

func TestCrossBoardActiveMoveRecoversFromEveryCrashCheckpoint(t *testing.T) {
	for _, checkpoint := range []string{"journal_written", "attachments_moved", "destination_written", "source_written"} {
		t.Run(checkpoint, func(t *testing.T) {
			root := t.TempDir()
			store := NewStore(root, fixedClock)
			for _, name := range []string{"z-source", "a-destination"} {
				if _, err := store.CreateBoard(name); err != nil {
					t.Fatal(err)
				}
			}
			card, err := store.CreateCard("z-source", CardInput{Title: "Crash-safe", Status: Ready})
			if err != nil {
				t.Fatal(err)
			}
			attachment, err := store.AddAttachment("z-source", card.ID, "identity.txt", "text/plain", bytes.NewReader([]byte("same bytes")), 10)
			if err != nil {
				t.Fatal(err)
			}
			store.moveCheckpoint = func(got string) {
				if got == checkpoint {
					panic("simulated process crash")
				}
			}
			func() {
				defer func() {
					if recover() == nil {
						t.Fatal("move did not reach injected crash")
					}
				}()
				_, _ = store.MoveCardToBoard("z-source", "a-destination", card.ID, "tester")
			}()

			journals, err := filepath.Glob(filepath.Join(root, ".cross-board-move-*.wal"))
			if err != nil || len(journals) != 1 {
				t.Fatalf("durable move WALs = %v err=%v", journals, err)
			}
			recovered := NewStore(root, fixedClock)
			// Loading either participant must recover under the same sorted pair
			// locks, including when lexical order opposes move direction.
			if _, err := recovered.Load("z-source"); err != nil {
				t.Fatal(err)
			}
			source, err := recovered.Load("z-source")
			if err != nil {
				t.Fatal(err)
			}
			destination, err := recovered.Load("a-destination")
			if err != nil {
				t.Fatal(err)
			}
			if cardIndex(source.Cards, card.ID) >= 0 || cardIndex(destination.Cards, card.ID) < 0 {
				t.Fatalf("recovered source=%#v destination=%#v", source.Cards, destination.Cards)
			}
			moved := destination.Cards[cardIndex(destination.Cards, card.ID)]
			if moved.ID != card.ID || len(moved.Attachments) != 1 || moved.Attachments[0].ID != attachment.ID || len(moved.Audit) != 1 {
				t.Fatalf("identity was not preserved: %#v", moved)
			}
			file, found, err := recovered.OpenAttachment("a-destination", card.ID, attachment.ID)
			if err != nil {
				t.Fatal(err)
			}
			payload, readErr := io.ReadAll(file)
			_ = file.Close()
			if readErr != nil || found.ID != attachment.ID || string(payload) != "same bytes" {
				t.Fatalf("attachment=%#v payload=%q err=%v", found, payload, readErr)
			}
			if _, err := recovered.Load("a-destination"); err != nil {
				t.Fatalf("idempotent second recovery failed: %v", err)
			}
			journals, _ = filepath.Glob(filepath.Join(root, ".cross-board-move-*.wal"))
			if len(journals) != 0 {
				t.Fatalf("move WAL was not safely cleaned up: %v", journals)
			}
		})
	}
}

func TestCrossBoardArchivedMoveRecoversMetadataAndAttachmentAfterCrash(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	for _, name := range []string{"alpha", "beta"} {
		if _, err := store.CreateBoard(name); err != nil {
			t.Fatal(err)
		}
	}
	card, err := store.CreateCard("alpha", CardInput{Title: "Archived crash", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	attachment, err := store.AddAttachment("alpha", card.ID, "proof.txt", "text/plain", bytes.NewReader([]byte("proof")), 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveCard("alpha", card.ID, Done, ""); err != nil {
		t.Fatal(err)
	}
	setDivergentDoneMetadata(t, store, "alpha", "Stale alpha")
	setDivergentDoneMetadata(t, store, "beta", "Stale beta")
	store.moveCheckpoint = func(checkpoint string) {
		if checkpoint == "destination_written" {
			panic("simulated process crash")
		}
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("archived move did not reach injected crash")
			}
		}()
		_, _ = store.MoveArchivedCardToBoard("alpha", "beta", card.ID, "tester")
	}()

	recovered := NewStore(root, fixedClock)
	cards, err := recovered.ListArchived("beta", "", 100)
	if err != nil || len(cards) != 1 || cards[0].ID != card.ID || cards[0].Attachments[0].ID != attachment.ID {
		t.Fatalf("recovered archive=%#v err=%v", cards, err)
	}
	assertDoneMetadataMatchesActive(t, recovered, "alpha")
	assertDoneMetadataMatchesActive(t, recovered, "beta")
	payload, err := os.ReadFile(filepath.Join(root, "beta", "attachments", card.ID, attachmentDiskName(attachment)))
	if err != nil || string(payload) != "proof" {
		t.Fatalf("recovered attachment payload=%q err=%v", payload, err)
	}
}

func TestArchivedMovesAndRestoresSynchronizeDoneMetadata(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	for _, name := range []string{"alpha", "beta"} {
		if _, err := store.CreateBoardWithInput(BoardInput{Name: name, DisplayName: strings.ToUpper(name), Description: "active " + name}); err != nil {
			t.Fatal(err)
		}
	}
	card, err := store.CreateCard("alpha", CardInput{Title: "Metadata", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveCard("alpha", card.ID, Done, ""); err != nil {
		t.Fatal(err)
	}
	setDivergentDoneMetadata(t, store, "alpha", "stale source")
	setDivergentDoneMetadata(t, store, "beta", "stale destination")
	if _, err := store.MoveArchivedCardToBoard("alpha", "beta", card.ID, "tester"); err != nil {
		t.Fatal(err)
	}
	assertDoneMetadataMatchesActive(t, store, "alpha")
	assertDoneMetadataMatchesActive(t, store, "beta")

	setDivergentDoneMetadata(t, store, "beta", "stale restore")
	if _, err := store.RestoreCard("beta", card.ID, Ready); err != nil {
		t.Fatal(err)
	}
	assertDoneMetadataMatchesActive(t, store, "beta")
}

func TestArchivedDestinationsRejectArchivedMovesAndRestores(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	for _, name := range []string{"source", "destination"} {
		if _, err := store.CreateBoard(name); err != nil {
			t.Fatal(err)
		}
	}
	card, err := store.CreateCard("source", CardInput{Title: "Done", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveCard("source", card.ID, Done, ""); err != nil {
		t.Fatal(err)
	}
	archived := true
	if _, err := store.PatchBoardSettings("destination", BoardSettingsPatch{Archived: &archived}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MoveArchivedCardToBoard("source", "destination", card.ID, "tester"); err == nil {
		t.Fatal("archived transfer entered archived destination board")
	}
	if _, err := store.PatchBoardSettings("source", BoardSettingsPatch{Archived: &archived}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RestoreCard("source", card.ID, Ready); err == nil {
		t.Fatal("restored work onto archived board")
	}
}

func TestCrossBoardMovesRejectDestinationIDCollisionInEitherFile(t *testing.T) {
	for _, moveKind := range []string{"active", "archive"} {
		for _, collisionFile := range []string{"active", "archive"} {
			t.Run(moveKind+"_to_"+collisionFile, func(t *testing.T) {
				store := NewStore(t.TempDir(), fixedClock)
				for _, name := range []string{"source", "destination"} {
					if _, err := store.CreateBoard(name); err != nil {
						t.Fatal(err)
					}
				}
				card, err := store.CreateCard("source", CardInput{Title: "Original", Status: Ready})
				if err != nil {
					t.Fatal(err)
				}
				if moveKind == "archive" {
					if _, err := store.MoveCard("source", card.ID, Done, ""); err != nil {
						t.Fatal(err)
					}
				}
				path := store.boardPath("destination")
				doneOnly := false
				if collisionFile == "archive" {
					path = store.donePath("destination")
					doneOnly = true
				}
				collision, err := readBoard(path)
				if err != nil {
					t.Fatal(err)
				}
				duplicate := card
				if doneOnly {
					duplicate.Status = Done
					doneAt := fixedClock()
					duplicate.DoneAt = &doneAt
				}
				collision.Cards = append(collision.Cards, duplicate)
				if err := atomicWrite(path, renderBoard(collision, doneOnly, fixedClock())); err != nil {
					t.Fatal(err)
				}
				if moveKind == "active" {
					_, err = store.MoveCardToBoard("source", "destination", card.ID, "tester")
				} else {
					_, err = store.MoveArchivedCardToBoard("source", "destination", card.ID, "tester")
				}
				if !errors.Is(err, ErrCardExists) {
					t.Fatalf("collision error = %v, want ErrCardExists", err)
				}
			})
		}
	}
}

func TestCreateBoardRejectsFourthActiveFavorite(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	pinned := true
	for _, name := range []string{"one", "two", "three"} {
		if _, err := store.CreateBoardWithInput(BoardInput{Name: name, Pinned: &pinned}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CreateBoardWithInput(BoardInput{Name: "four", Pinned: &pinned}); !errors.Is(err, ErrFavoriteLimit) {
		t.Fatalf("fourth favorite create error = %v, want ErrFavoriteLimit", err)
	}
	if _, err := os.Stat(store.boardPath("four")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected board was created: %v", err)
	}
	if boards, err := store.ListBoards(); err != nil || len(boards) != 3 {
		t.Fatalf("listing after failed creation: got %d boards, %v", len(boards), err)
	}
}

func TestEnsureBoardCreatesImplicitFourthBoardUnpinned(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	pinned := true
	for _, name := range []string{"one", "two", "three"} {
		if _, err := store.CreateBoardWithInput(BoardInput{Name: name, Pinned: &pinned}); err != nil {
			t.Fatal(err)
		}
	}

	if err := store.EnsureBoard("four"); err != nil {
		t.Fatal(err)
	}
	created, err := store.Load("four")
	if err != nil {
		t.Fatal(err)
	}
	if created.Pinned {
		t.Fatal("implicitly ensured fourth board is pinned")
	}
}

func TestConcurrentCreateCardImplicitBoardsAreUnpinnedAcrossStoreInstances(t *testing.T) {
	root := t.TempDir()
	setup := NewStore(root, fixedClock)
	pinned := true
	for _, name := range []string{"one", "two", "three"} {
		if _, err := setup.CreateBoardWithInput(BoardInput{Name: name, Pinned: &pinned}); err != nil {
			t.Fatal(err)
		}
	}

	start := make(chan struct{})
	type result struct {
		name string
		card Card
		err  error
	}
	results := make(chan result, 2)
	for index, name := range []string{"four", "five"} {
		store := []*Store{setup, NewStore(root, fixedClock)}[index]
		go func(store *Store, name string) {
			<-start
			card, err := store.CreateCard(name, CardInput{Title: "Implicit " + name, Status: Triage})
			results <- result{name: name, card: card, err: err}
		}(store, name)
	}
	close(start)

	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatalf("CreateCard(%q): %v", result.name, result.err)
		}
		created, err := setup.Load(result.name)
		if err != nil {
			t.Fatal(err)
		}
		if created.Pinned || len(created.Cards) != 1 || created.Cards[0].ID != result.card.ID {
			t.Fatalf("implicit board %q = %#v, card = %#v", result.name, created, result.card)
		}
	}
}

func TestPatchBoardSettingsRejectsFourthActiveFavorite(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	pinned := true
	for _, name := range []string{"one", "two", "three"} {
		if _, err := store.CreateBoardWithInput(BoardInput{Name: name, Pinned: &pinned}); err != nil {
			t.Fatal(err)
		}
	}
	unpinned := false
	if _, err := store.CreateBoardWithInput(BoardInput{Name: "four", Pinned: &unpinned}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PatchBoardSettings("four", BoardSettingsPatch{Pinned: &pinned}); !errors.Is(err, ErrFavoriteLimit) {
		t.Fatalf("fourth favorite patch error = %v, want ErrFavoriteLimit", err)
	}
	loaded, err := store.Load("four")
	if err != nil || loaded.Pinned {
		t.Fatalf("rejected patch persisted: pinned=%t err=%v", loaded.Pinned, err)
	}
}

func TestCreateFavoriteRejectsWhenExistingBoardCannotBeInspected(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	pinned := true
	if _, err := store.CreateBoardWithInput(BoardInput{Name: "existing", Pinned: &pinned}); err != nil {
		t.Fatal(err)
	}
	inspectionErr := errors.New("injected board inspection failure")
	store.boardFileExists = func(path string) (bool, error) {
		if path == store.boardPath("existing") {
			return false, inspectionErr
		}
		return boardFileExists(path)
	}
	if names := store.BoardNames(); len(names) != 0 {
		t.Fatalf("permissive board names = %v, want unreadable board omitted", names)
	}

	if _, err := store.CreateBoardWithInput(BoardInput{Name: "candidate", Pinned: &pinned}); !errors.Is(err, inspectionErr) || !errors.Is(err, ErrFavoriteInspection) {
		t.Fatalf("favorite create error = %v, want inspection classification and cause", err)
	}
	if _, err := os.Stat(store.boardPath("candidate")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected board was created: %v", err)
	}
}

func TestFavoriteSettingsRejectWhenExistingBoardCannotBeInspected(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	pinned, unpinned := true, false
	if _, err := store.CreateBoardWithInput(BoardInput{Name: "existing", Pinned: &pinned}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateBoardWithInput(BoardInput{Name: "candidate", Pinned: &unpinned}); err != nil {
		t.Fatal(err)
	}
	inspectionErr := errors.New("injected board inspection failure")
	store.boardFileExists = func(path string) (bool, error) {
		if path == store.boardPath("existing") {
			return false, inspectionErr
		}
		return boardFileExists(path)
	}

	if _, err := store.PatchBoardSettings("candidate", BoardSettingsPatch{Pinned: &pinned}); !errors.Is(err, inspectionErr) || !errors.Is(err, ErrFavoriteInspection) {
		t.Fatalf("favorite settings error = %v, want inspection classification and cause", err)
	}
	loaded, err := store.Load("candidate")
	if err != nil || loaded.Pinned {
		t.Fatalf("rejected patch persisted: pinned=%t err=%v", loaded.Pinned, err)
	}
}

func TestConcurrentFavoritePatchesCannotExceedLimit(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	pinned := true
	for _, name := range []string{"one", "two"} {
		if _, err := store.CreateBoardWithInput(BoardInput{Name: name, Pinned: &pinned}); err != nil {
			t.Fatal(err)
		}
	}
	unpinned := false
	for _, name := range []string{"three", "four"} {
		if _, err := store.CreateBoardWithInput(BoardInput{Name: name, Pinned: &unpinned}); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	for index, name := range []string{"three", "four"} {
		concurrentStore := []*Store{store, NewStore(root, fixedClock)}[index]
		go func(store *Store, name string) {
			<-start
			_, err := store.PatchBoardSettings(name, BoardSettingsPatch{Pinned: &pinned})
			errs <- err
		}(concurrentStore, name)
	}
	close(start)
	var succeeded, rejected int
	for range 2 {
		if err := <-errs; err == nil {
			succeeded++
		} else if errors.Is(err, ErrFavoriteLimit) {
			rejected++
		} else {
			t.Fatalf("unexpected concurrent patch error: %v", err)
		}
	}
	if succeeded != 1 || rejected != 1 {
		t.Fatalf("concurrent results: succeeded=%d rejected=%d", succeeded, rejected)
	}
}

func TestConcurrentFavoriteCreatesCannotExceedLimit(t *testing.T) {
	root := t.TempDir()
	store := NewStore(root, fixedClock)
	pinned := true
	for _, name := range []string{"one", "two"} {
		if _, err := store.CreateBoardWithInput(BoardInput{Name: name, Pinned: &pinned}); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	errs := make(chan error, 2)
	for index, name := range []string{"three", "four"} {
		concurrentStore := []*Store{store, NewStore(root, fixedClock)}[index]
		go func(store *Store, name string) {
			<-start
			_, err := store.CreateBoardWithInput(BoardInput{Name: name, Pinned: &pinned})
			errs <- err
		}(concurrentStore, name)
	}
	close(start)
	var succeeded, rejected int
	for range 2 {
		if err := <-errs; err == nil {
			succeeded++
		} else if errors.Is(err, ErrFavoriteLimit) {
			rejected++
		} else {
			t.Fatalf("unexpected concurrent create error: %v", err)
		}
	}
	if succeeded != 1 || rejected != 1 {
		t.Fatalf("concurrent results: succeeded=%d rejected=%d", succeeded, rejected)
	}
}

func TestRestoringPinnedArchivedBoardRejectsFourthActiveFavorite(t *testing.T) {
	store := NewStore(t.TempDir(), fixedClock)
	pinned := true
	if _, err := store.CreateBoardWithInput(BoardInput{Name: "archived", Pinned: &pinned}); err != nil {
		t.Fatal(err)
	}
	archived := true
	if _, err := store.PatchBoardSettings("archived", BoardSettingsPatch{Archived: &archived}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"one", "two", "three"} {
		if _, err := store.CreateBoardWithInput(BoardInput{Name: name, Pinned: &pinned}); err != nil {
			t.Fatal(err)
		}
	}
	restore := false
	if _, err := store.PatchBoardSettings("archived", BoardSettingsPatch{Archived: &restore}); !errors.Is(err, ErrFavoriteLimit) {
		t.Fatalf("restore error = %v, want ErrFavoriteLimit", err)
	}
	loaded, err := store.Load("archived")
	if err != nil || !loaded.Archived || !loaded.Pinned {
		t.Fatalf("rejected restore changed board: archived=%t pinned=%t err=%v", loaded.Archived, loaded.Pinned, err)
	}
}

func setDivergentDoneMetadata(t *testing.T, store *Store, name, displayName string) {
	t.Helper()
	done, err := readBoard(store.donePath(name))
	if err != nil {
		t.Fatal(err)
	}
	done.DisplayName = displayName
	done.Description = "stale metadata"
	if err := atomicWrite(store.donePath(name), renderBoard(done, true, fixedClock())); err != nil {
		t.Fatal(err)
	}
}

func assertDoneMetadataMatchesActive(t *testing.T, store *Store, name string) {
	t.Helper()
	active, err := readBoard(store.boardPath(name))
	if err != nil {
		t.Fatal(err)
	}
	done, err := readBoard(store.donePath(name))
	if err != nil {
		t.Fatal(err)
	}
	done.Cards = active.Cards
	if !reflect.DeepEqual(done, active) {
		t.Fatalf("%s done metadata does not match active:\nactive=%#v\ndone=%#v", name, active, done)
	}
}

func TestCommentOnCompletedCard(t *testing.T) {
	s := NewStore(t.TempDir(), fixedClock)
	if err := s.EnsureBoard("proof"); err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateCard("proof", CardInput{Title: "Finished", Status: Ready})
	if err != nil {
		t.Fatal(err)
	}
	done, err := s.MoveCard("proof", c.ID, Done, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddComment("proof", c.ID, "Operator", "Follow-up"); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListArchived("proof", "", 10)
	if err != nil || len(list) != 1 || list[0].Status != Done || !list[0].DoneAt.Equal(*done.DoneAt) || len(list[0].Comments) != 1 || list[0].Comments[0].Body != "Follow-up" {
		t.Fatalf("archive: %+v, %v", list, err)
	}
	active, err := s.Load("proof")
	if err != nil || len(active.Cards) != 0 {
		t.Fatalf("unexpected active card: %+v, %v", active, err)
	}
	restored, err := s.RestoreCard("proof", c.ID, Ready)
	if err != nil || len(restored.Comments) != 1 {
		t.Fatalf("missing comment on restore: %+v, %v", restored, err)
	}
}
