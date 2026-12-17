package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/boardstore"
)

func TestRecoveryCopyAfterMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("uses real bd")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("no bd on PATH")
	}
	f := newFixture(t)
	original := snapshot(t, f.source)
	invoke := func(args ...string) error {
		return run(t.Context(), args, io.Discard, io.Discard, boardstore.Initialize)
	}
	must(0, invoke("-source", f.source, "-out", f.out))(t)
	b := must(boardstore.OpenBackend(f.out, time.Now))(t)
	must(b.AddComment("garden", f.card, "client", "After import"))(t)
	must(b.MoveCard("garden", f.card, board.Done, ""))(t)
	must(b.MoveArchivedCardToBoard("garden", "library", f.card, "client"))(t)
	out := filepath.Join(f.root, "recovered")
	args := []string{"-export", f.out, "-out", out}
	must(0, invoke(args...))(t)
	before := snapshot(t, out)
	if err := invoke(args...); err == nil || snapshot(t, out) != before {
		t.Fatal("existing recovery directory was not protected")
	}
	if err := invoke("-export", f.out, "-out", filepath.Join(f.out, "export")); err == nil {
		t.Fatal("wrote into the store")
	}
	if snapshot(t, f.source) != original {
		t.Fatal("migration touched its source")
	}
	recovered := board.NewStore(out, time.Now)
	archived := must(recovered.ListArchived("library", "", 10))(t)
	if len(archived) != 1 || archived[0].ID != f.card || len(archived[0].Comments) != 1 || archived[0].Comments[0].Body != "After import" || len(archived[0].Attachments) != 1 || len(archived[0].Audit) != 1 {
		t.Fatal("archive did not retain the move, comment and attachment")
	}
	c := must(recovered.RestoreCard("library", f.card, board.Ready))(t)
	payload := must(os.ReadFile(filepath.Join(out, "library", "attachments", c.ID, c.Attachments[0].ID+"-plan.txt")))(t)
	if string(payload) != "rows" {
		t.Fatal("incorrect attachment payload")
	}
}
