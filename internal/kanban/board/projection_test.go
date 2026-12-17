package board

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProjectionRoundTrip(t *testing.T) {
	b := richBoard()
	b.Cards[1].DoneAt = nil
	b.Cards[1].Comments[0].CreatedAt = fixedClock().Add(123456789 * time.Nanosecond)
	card := func(id string, status Status) Card {
		c := b.Cards[0]
		c.ID, c.Status = id, status
		if status == Done {
			at := fixedClock().Add(100 * time.Nanosecond)
			c.DoneAt = &at
		}
		return c
	}
	first, last := card("z", Ready), card("a", Ready)
	old, older := card("was-done", Done), card("also-done", Done)
	old.Comments = []Comment{{ID: "original", Author: "other", CreatedAt: fixedClock(), Body: "First\nsecond"}}
	src := b
	src.Cards = []Card{old, first, b.Cards[0], older, b.Cards[1], last}
	archive := Board{Version: 4, Name: "archive", DisplayName: "Archive", Archived: true, Cards: []Card{card("historic", Done)}}
	input := []Board{src, archive}
	s, err := Materialize(t.TempDir(), input, fixedClock)
	if err != nil {
		t.Fatal(err)
	}
	if src.Cards[0].ID != old.ID || input[0].Name != b.Name {
		t.Fatal("projection modified input")
	}
	b.Cards = []Card{b.Cards[0], first, last, b.Cards[1], old, older}
	model, err := s.ExportModel()
	if err != nil || !reflect.DeepEqual(model, []Board{archive, b}) {
		t.Fatalf("projected %#v, %v", model, err)
	}
	if got, err := s.ReadWithArchive(b.Name); err != nil || !reflect.DeepEqual(got, b) {
		t.Fatalf("original reader differs: %#v, %v", got, err)
	}
}

func TestProjectionMutations(t *testing.T) {
	s, err := Materialize(filepath.Join(t.TempDir(), "scratch"), []Board{richBoard()}, fixedClock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBoard("target"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddComment("rich", "card0002", "tester", "First\nsecond"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddAttachment("rich", "card0002", "data.txt", "text/plain", strings.NewReader("test"), 4); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"card0002", "card0001"} {
		if _, err := s.MoveCard("rich", id, Done, ""); err != nil {
			t.Fatal(err)
		}
	}
	model, err := s.ExportModel()
	if err != nil || len(model) != 2 || len(model[0].Cards) != 2 || model[0].Cards[0].ID != "card0001" || model[0].FocusCardID != "" {
		t.Fatalf("archive changed order or kept focus: %#v, %v", model, err)
	}
	if _, err := s.MoveArchivedCardToBoard("rich", "target", "card0002", "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RestoreCard("target", "card0002", Ready); err != nil {
		t.Fatal(err)
	}
	model, err = s.ExportModel()
	if err != nil || len(model) != 2 || len(model[0].Cards) != 1 || len(model[1].Cards) != 1 {
		t.Fatalf("bad model after restore: %#v, %v", model, err)
	}
	c := model[1].Cards[0]
	if c.Status != Ready || c.DoneAt != nil || len(c.Attachments) != 1 || len(c.Comments) != 1 || c.Comments[0].Body != "First\nsecond" || len(c.Audit) != 1 || c.Audit[0].Actor != "operator" {
		t.Fatalf("lost history or metadata: %#v", c)
	}
	if _, err := s.MoveCardToBoard("target", "rich", c.ID, "operator"); err != nil {
		t.Fatal(err)
	}
	model, err = s.ExportModel()
	if err != nil || len(model) != 2 || len(model[0].Cards) != 2 || len(model[1].Cards) != 0 || len(model[0].Cards[0].Audit) != 2 {
		t.Fatalf("bad model after active move: %#v, %v", model, err)
	}
}

func TestProjectionBoardLifecycle(t *testing.T) {
	s, err := Materialize(t.TempDir(), nil, fixedClock)
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.CreateBoard("new")
	if err != nil {
		t.Fatal(err)
	}
	check := func(want []Board) {
		t.Helper()
		got, err := s.ExportModel()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("got %#v, %v, want %#v", got, err, want)
		}
	}
	check([]Board{created})
	for _, archived := range []bool{true, false} {
		_, err := s.PatchBoardSettings("new", BoardSettingsPatch{Archived: &archived})
		if err != nil {
			t.Fatal(err)
		}
		created.Archived = archived
		check([]Board{created})
	}
	if err := s.DeleteBoard("new"); err != nil {
		t.Fatal(err)
	}
	check([]Board{})
}

func TestProjectionRejectsIncompleteData(t *testing.T) {
	b := richBoard()
	bad := b
	bad.Name = "../unsafe"
	duplicate := b
	duplicate.Cards = append(slices.Clone(b.Cards), b.Cards[0])
	lossy := b
	lossy.Cards = slices.Clone(b.Cards)
	lossy.Cards[0].Description = "## Cannot survive v4"
	for _, input := range [][]Board{{bad}, {b, b}, {duplicate}, {lossy}} {
		if _, err := Materialize(t.TempDir(), input, nil); err == nil {
			t.Fatal("accepted invalid input")
		}
	}
	for _, failure := range []string{"missing", "truncated", "symlink", "pending"} {
		t.Run(failure, func(t *testing.T) {
			s, err := Materialize(t.TempDir(), []Board{b}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Materialize(s.root, nil, nil); err == nil {
				t.Fatal("accepted nonempty workspace")
			}
			switch failure {
			case "missing":
				err = os.Remove(s.donePath(b.Name))
			case "truncated":
				err = os.WriteFile(s.boardPath(b.Name), []byte("---\nkanban: 4\nname: rich\ndisplayName: Rich\n---\n"), 0600)
			case "symlink":
				err = os.Symlink(t.TempDir(), filepath.Join(s.root, "other"))
			case "pending":
				err = os.WriteFile(s.journalPath(b.Name), nil, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := s.ExportModel(); err == nil || got != nil {
				t.Fatalf("returned partial data %#v, %v", got, err)
			}
		})
	}
}
