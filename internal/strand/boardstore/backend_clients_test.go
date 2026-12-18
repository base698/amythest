package boardstore_test

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/boardstore"
)

// Two independently opened servers must serialize read-modify-write operations
// against the same project, even when both have cached an earlier generation.
func TestBackendConcurrentClients(t *testing.T) {
	if testing.Short() {
		t.Skip("needs real bd")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("no bd on PATH")
	}
	dir := filepath.Join(t.TempDir(), "managed")
	seed := board.NewStore(t.TempDir(), time.Now)
	initial := must(seed.CreateBoard("inbox"))(t)
	if err := boardstore.Initialize(t.Context(), dir, []board.Board{initial}, ""); err != nil {
		t.Fatal(err)
	}
	open := func() board.Backend { return must(boardstore.OpenBackend(dir, time.Now))(t) }
	clients := [2]board.Backend{open(), open()}
	var original board.Card
	err := clients[0].WithTaskMoveBoard("inbox", func(tx *board.TaskMoveBoard) error {
		card, applied, err := tx.Create(board.CardInput{Title: "From note", Description: "Original", Status: board.Ready})
		if err != nil || !applied || card.ID == "" {
			return fmt.Errorf("task move: applied=%t, card=%+v, err=%v", applied, card, err)
		}
		original = card
		// Rendering the edited note looks up names while the writer lock is held.
		names := make(chan []string, 1)
		go func() { names <- clients[0].BoardNames() }()
		select {
		case got := <-names:
			if !slices.Equal(got, []string{"inbox"}) {
				return fmt.Errorf("board names during task move: %v", got)
			}
		case <-time.After(2 * time.Second):
			return errors.New("BoardNames blocked behind the task move")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, client := range clients {
		b := must(client.Load("inbox"))(t)
		if len(b.Cards) != 1 || b.Cards[0].ID != original.ID || b.Cards[0].Description != original.Description {
			t.Fatalf("client did not see task move: %+v", b.Cards)
		}
	}

	concurrently := func(action func(board.Backend, int) error) [2]error {
		var errs [2]error
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, client := range clients {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs[i] = action(client, i)
			}()
		}
		close(start)
		wg.Wait()
		return errs
	}
	edits := [2]string{"First edit", "Second edit"}
	errs := concurrently(func(client board.Backend, i int) error {
		_, err := client.UpdateCard("inbox", original.ID, board.CardPatch{
			ExpectedDescription: &original.Description, Description: &edits[i],
		})
		return err
	})
	winner := 0
	if errs[0] != nil {
		winner = 1
	}
	if errs[winner] != nil || !errors.Is(errs[1-winner], board.ErrDescriptionChanged) {
		t.Fatalf("want one success and one stale edit, got %v", errs)
	}
	errs = concurrently(func(client board.Backend, i int) error {
		_, err := client.AddComment("inbox", original.ID, fmt.Sprintf("author-%d", i), fmt.Sprintf("comment-%d", i))
		return err
	})
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("concurrent comments: %v", errs)
	}

	// A stale rollback must preserve later edits. When writing a different
	// source note fails, compensation may remove only its own unmodified card.
	noteFailed := errors.New("simulated note write failure")
	err = clients[1].WithTaskMoveBoard("inbox", func(tx *board.TaskMoveBoard) error {
		if _, applied, err := tx.DeleteExact(original); err == nil || applied {
			return fmt.Errorf("stale DeleteExact: applied=%t, err=%v", applied, err)
		}
		card, applied, err := tx.Create(board.CardInput{Title: "Rollback task", Status: board.Triage})
		if err != nil || !applied {
			return fmt.Errorf("create for rollback: applied=%t, err=%v", applied, err)
		}
		removed, applied, err := tx.DeleteExact(card)
		if err != nil || !applied || removed.ID != card.ID {
			return fmt.Errorf("exact compensation: applied=%t, removed=%+v, err=%v", applied, removed, err)
		}
		return noteFailed
	})
	if !errors.Is(err, noteFailed) {
		t.Fatalf("task move failure: %v", err)
	}

	for _, client := range []board.Backend{clients[0], clients[1], open()} {
		b := must(client.ReadWithArchive("inbox"))(t)
		if len(b.Cards) != 1 || b.Cards[0].ID != original.ID || b.Cards[0].Description != edits[winner] {
			t.Fatalf("unexpected persisted cards: %+v", b.Cards)
		}
		comments := b.Cards[0].Comments
		if len(comments) != 2 || comments[0].ID == "" || comments[1].ID == "" || comments[0].ID == comments[1].ID {
			t.Fatalf("expected two distinct comments: %+v", comments)
		}
		byAuthor := map[string]string{comments[0].Author: comments[0].Body, comments[1].Author: comments[1].Body}
		if byAuthor["author-0"] != "comment-0" || byAuthor["author-1"] != "comment-1" {
			t.Fatalf("persisted comments: %+v", comments)
		}
	}
}

// Completed cards are still visible in Strand. A reply must persist across
// reopening the actual Beads-backed board, without restoring the card.
func TestBackendCommentOnDoneCard(t *testing.T) {
	if testing.Short() {
		t.Skip("needs real bd")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("no bd on PATH")
	}
	seed := board.NewStore(t.TempDir(), time.Now)
	must(seed.CreateBoard("inbox"))(t)
	c := must(seed.CreateCard("inbox", board.CardInput{Title: "Finished", Status: board.Ready}))(t)
	done := must(seed.MoveCard("inbox", c.ID, board.Done, ""))(t)
	dir := filepath.Join(t.TempDir(), "managed")
	if err := boardstore.Initialize(t.Context(), dir, []board.Board{must(seed.ReadWithArchive("inbox"))(t)}, ""); err != nil {
		t.Fatal(err)
	}
	db := must(boardstore.OpenBackend(dir, time.Now))(t)
	must(db.AddComment("inbox", c.ID, "Reviewer", "Follow-up"))(t)
	reopened := must(boardstore.OpenBackend(dir, time.Now))(t)
	list := must(reopened.ListArchived("inbox", "", 10))(t)
	if len(list) != 1 || list[0].Status != board.Done || !list[0].DoneAt.Equal(*done.DoneAt) || len(list[0].Comments) != 1 || list[0].Comments[0].Body != "Follow-up" {
		t.Fatalf("unexpected archive %+v", list)
	}
}
