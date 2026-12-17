package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand/migration"
)

func TestRestoredReader(t *testing.T) {
	if testing.Short() {
		t.Skip("uses real bd")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("bd missing")
	}
	vault, out := t.TempDir(), filepath.Join(t.TempDir(), "test")
	s := board.NewStore(filepath.Join(vault, "kanban"), nil)
	if _, err := s.CreateBoard("library"); err != nil {
		t.Fatal(err)
	}
	card, err := s.CreateCard("library", board.CardInput{Title: "Read a book", Status: board.Ready})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.AddComment("library", card.ID, "reader", "Which chapter?"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.MoveCard("library", card.ID, board.Done, ""); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run([]string{"-beads", "-out", out, "-vault", vault}, &stdout, &stderr); err != nil {
		t.Fatalf("%v %s %s", err, stdout.String(), stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(out, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var report migration.Report
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stdout.Bytes(), data) || len(report.Checks) == 0 || !report.Checks[len(report.Checks)-1].OK {
		t.Fatal("missing reader check")
	}
	boards := filepath.Join(out, "live", "kanban")
	if _, err := board.NewStore(boards, nil).CreateCard("library", board.CardInput{Title: "Private title", Status: board.Backlog}); err != nil {
		t.Fatal(err)
	}
	check := checkReader(t.Context(), filepath.Join(out, "beads-restored"), boards, migration.Inventory{Boards: []migration.Board{{ID: "library"}}})
	if check.OK || check.Name != report.Checks[len(report.Checks)-1].Name || check.Detail != "board summaries" {
		t.Fatalf("missed changed card or leaked content: %+v", check)
	}
}
