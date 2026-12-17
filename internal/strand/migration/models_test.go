package migration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/kanban/board"
)

func TestReadBoardModels(t *testing.T) {
	f := generate(t)
	before := tree(t, f.root)
	boards := must(ReadBoardModels(Sources{Kanban: f.kanban()}))(t)
	if tree(t, f.root) != before {
		t.Fatal("reading the models wrote to the source")
	}
	if len(boards) != 3 || boards[0].Name != "catalog" || boards[0].DisplayName != "Library" || !boards[2].Archived {
		t.Fatalf("%+v", boards)
	}
	var order []string
	for _, c := range boards[0].Cards {
		order = append(order, c.ID)
	}
	// Done cards come last. People's own order within a column is kept.
	want := []string{f.ids["moved"], f.ids["third"], f.ids["first"], f.ids["second"], f.ids["shipped"]}
	if strings.Join(order, " ") != strings.Join(want, " ") {
		t.Fatalf("got %v want %v", order, want)
	}
	first, shipped := boards[0].Cards[2], boards[0].Cards[4]
	if len(first.Comments) != 2 || first.Comments[0].Body != "Looks good\n\nto ship" || len(first.Attachments) != 1 ||
		shipped.Status != board.Done || shipped.DoneAt == nil || len(boards[0].Cards[0].Audit) == 0 {
		t.Fatalf("%+v\n%+v", first, shipped)
	}
	// Notes can be given too and change nothing.
	if same := must(ReadBoardModels(f.src))(t); string(must(json.Marshal(same))(t)) != string(must(json.Marshal(boards))(t)) {
		t.Fatal("the vault changed the models")
	}
}

func TestReadBoardModelsRefusals(t *testing.T) {
	empty := must(ReadBoardModels(Sources{Kanban: t.TempDir()}))(t)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("an empty folder gave %#v", empty)
	}
	if _, err := ReadBoardModels(Sources{}); err == nil {
		t.Fatal("read without a source")
	}
	if _, err := ReadBoardModels(Sources{Kanban: filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("read a missing folder")
	}
	for want, damage := range map[string]func(*testing.T, fixture){
		"is used 2 times": func(t *testing.T, f fixture) {
			data := string(must(os.ReadFile(f.kanban("catalog", "board.md")))(t))
			write(t, f.kanban("catalog", "board.md"), strings.ReplaceAll(data, "^"+f.ids["second"], "^"+f.ids["first"]))
		},
		"interrupted write": func(t *testing.T, f fixture) { write(t, f.kanban("catalog", ".done-archive.wal"), "x") },
		"not a regular file": func(t *testing.T, f fixture) {
			must(0, os.Symlink(f.kanban("sandbox", "board.md"), f.kanban("catalog", "linked.md")))(t)
		},
		"missing from disk": func(t *testing.T, f fixture) { must(0, os.RemoveAll(f.kanban("catalog", "attachments")))(t) },
	} {
		t.Run(want, func(t *testing.T) {
			f := generate(t)
			damage(t, f)
			boards, err := ReadBoardModels(Sources{Kanban: f.kanban()})
			if err == nil || boards != nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("%v, %d boards", err, len(boards))
			}
		})
	}
}

// The files and a migrated project have to look the same to the new backend.
func TestReadBoardModelsMatchesBeads(t *testing.T) {
	needBD(t)
	f := generate(t)
	_, contents, err := read(f.src)
	must(0, err)(t)
	p := newProject(t)
	must(p.Import(t.Context(), contents))(t)
	files, beads := must(ReadBoardModels(f.src))(t), must(p.BoardModel(t.Context()))(t)
	if a, b := must(json.Marshal(files))(t), must(json.Marshal(beads))(t); string(a) != string(b) {
		t.Fatalf("files %s\nbeads %s", a, b)
	}
}
