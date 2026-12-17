package server

import (
	"encoding/json"
	"github.com/base698/amythest/internal/server/strandapi"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/base698/amythest/internal/canvas"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/boardstore"
)

func TestStrandCanvasMigratedBoards(t *testing.T) {
	if testing.Short() {
		t.Skip("needs real bd")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("no bd on PATH")
	}
	legacy := t.TempDir()
	dir := filepath.Join(t.TempDir(), "managed")
	seed := board.NewStore(legacy, time.Now)
	names := []string{"draft", "published", "history"}
	for _, name := range names {
		if _, err := seed.CreateBoard(name); err != nil {
			t.Fatal(err)
		}
	}
	card, err := seed.CreateCard("draft", board.CardInput{Title: "Fixture", Status: board.Ready})
	if err != nil {
		t.Fatal(err)
	}
	model, err := seed.ExportModel()
	if err != nil {
		t.Fatal(err)
	}
	if err := boardstore.Initialize(t.Context(), dir, model, legacy); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KANBAN_ROOT", legacy)
	t.Setenv("AMYTHEST_STRAND_BOARDS", dir)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"Draft":"board:draft","Published":"board:published","History":"board:history"}`)
	s := privateTestServer(t)
	s.canvases, err = canvas.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	create := func(name, id string) canvas.Meta {
		t.Helper()
		m, err := s.canvases.Create("Drawing", canvas.Placement{Board: name, Card: id})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	read := strandRequest(t, s)
	check := func(alias string, m canvas.Meta) {
		t.Helper()
		w := read("GET", "?project="+alias+"&canvases=am-"+m.Card)
		var reply struct {
			Items []strandapi.CanvasItem
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || len(reply.Items) != 1 || reply.Items[0].ID != m.ID {
			t.Fatalf("%s drawings: %d %s", alias, w.Code, w.Body)
		}
	}
	drawing := create("draft", card.ID)
	create("unrelated", card.ID)
	// The original Markdown still lists this card in Draft throughout.
	if _, err := s.kanban.MoveCardToBoard("draft", "published", card.ID, "tester"); err != nil {
		t.Fatal(err)
	}
	check("Published", drawing)
	if _, err := s.kanban.MoveCard("published", card.ID, board.Done, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.kanban.MoveArchivedCardToBoard("published", "history", card.ID, "tester"); err != nil {
		t.Fatal(err)
	}
	check("History", drawing)
	if w := read("GET", "?project=Draft&canvases=am-"+card.ID); w.Code != 404 {
		t.Fatal("retired placement still resolves", w.Code)
	}
	fresh, err := s.kanban.CreateCard("draft", board.CardInput{Title: "New", Status: board.Ready})
	if err != nil {
		t.Fatal(err)
	}
	check("Draft", create("draft", fresh.ID))

	// Enrolled projects resolve a historical card link with the same rules.
	n := &strand.Node{ID: "wg-a", ExternalRef: "amythest:card:" + card.ID}
	g := strand.Graph{ProjectID: "verified", Nodes: []*strand.Node{n}}
	resolve := func() strandapi.CanvasCard {
		return s.strand().ResolveCanvasCard(t.Context(), nil, "", access.Proof{}, g, n)
	}
	if got := resolve(); got.Current != "history" || !got.Contains(drawing) {
		t.Fatalf("lost enrolled card: %+v", got)
	}
	if err := os.Remove(filepath.Join(dir, "CURRENT")); err != nil {
		t.Fatal(err)
	}
	if got := resolve(); got.Card != "" {
		t.Fatal("used retired board after storage failure")
	}
}

func TestStrandCanvasRejectsBrokenHistory(t *testing.T) {
	card := board.Card{ID: "k_test", Audit: []board.AuditEntry{
		{Action: "moved_board", FromBoard: "outside", ToBoard: "other"},
		{Action: "moved_archived_board", FromBoard: "first", ToBoard: "last"},
	}}
	if got := strandapi.CanvasCardHistory("last", card); got.Card != "" {
		t.Fatal("accepted a discontinuous move history")
	}
}
