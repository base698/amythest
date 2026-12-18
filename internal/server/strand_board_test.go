package server

import (
	"encoding/json"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/canvas"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
)

func TestStrandBoardProjection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KANBAN_ROOT", dir)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"Studio":"board:studio"}`)
	store := board.NewStore(dir, time.Now)
	if _, err := store.CreateBoard("studio"); err != nil {
		t.Fatal(err)
	}
	a, err := store.CreateCard("studio", board.CardInput{Title: "Open", Status: board.Ready, Priority: board.P1})
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.CreateCard("studio", board.CardInput{Title: "Past", Status: board.Ready})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.AddComment("studio", b.ID, "Alex", "Keep this"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.MoveCard("studio", b.ID, board.Done, ""); err != nil {
		t.Fatal(err)
	}
	s := privateTestServer(t)
	read := strandRequest(t, s)
	if w := read("GET", "?bindings"); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"Studio":"studio"}` {
		t.Fatal("board catalog should only contain configured aliases")
	}
	const query = "?project=Studio"
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", strandURL+query, nil))
	if w.Code != 401 || strings.Contains(w.Body.String(), "Keep this") {
		t.Fatal(w.Code)
	}
	file := filepath.Join(dir, "studio", "board.md")
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	load := func() strandapi.View {
		t.Helper()
		got := read("GET", query)
		var v strandapi.View
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &v) != nil || len(v.Nodes) != 3 {
			t.Fatal(got.Code, got.Body.String())
		}
		return v
	}
	v := load()
	if v.Nodes[0].ChildProgress.Completed != 1 || v.Nodes[1].ID != "am-"+a.ID || v.Nodes[1].Priority != 1 || v.Nodes[2].Column != strand.ColumnDone || v.Nodes[2].Card.Comments[0].Body != "Keep this" {
		t.Fatal(v)
	}
	if w := read("GET", "?card="+a.ID); !strings.Contains(w.Body.String(), "am-"+a.ID) {
		t.Fatal(w.Body.String())
	}
	if w := read("POST", query); w.Code != 405 {
		t.Fatal(w.Code)
	}
	if w := read("GET", "?project=studio"); w.Code != 404 {
		t.Fatal(w.Code)
	}
	after, err := os.ReadFile(file)
	if err != nil || string(original) != string(after) {
		t.Fatal("reading a projection rewrote the board")
	}
	if _, err = store.AddComment("studio", a.ID, "Sam", "Live"); err != nil {
		t.Fatal(err)
	}
	if got := load().Nodes[1].Card.Comments; len(got) != 1 || got[0].Body != "Live" {
		t.Fatal(got)
	}
	desc := "**Requires** [Previous](https://notes.example.com/kanban/_strand?project=Studio&view=graph&bead=" + v.Nodes[2].ID + ")"
	if _, err := store.UpdateCard("studio", a.ID, board.CardPatch{Description: &desc}); err != nil {
		t.Fatal(err)
	}
	linked := load().Nodes[1]
	if len(linked.Dependencies) != 1 || linked.Dependencies[0].Target != v.Nodes[2].ID ||
		linked.Dependencies[0].Type != "blocks" || linked.Blocked || linked.Card.ID != a.ID {
		t.Fatal("a card link should only affect graph dependencies", linked)
	}
}

func TestStrandBoardLinks(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KANBAN_ROOT", dir)
	store := board.NewStore(dir, time.Now)
	if _, err := store.CreateBoard("sample"); err != nil {
		t.Fatal(err)
	}
	c, err := store.CreateCard("sample", board.CardInput{Title: "Checklist", Status: board.Ready})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "graph.jsonl")
	strandFixture(t, path, `{"id":"w-item","title":"Check","status":"closed","issue_type":"task"}`)
	m := strandapi.Match{Board: "Board", Card: c.ID, Project: "Work", Bead: "w-item", Note: "Independent check"}
	missing := m
	missing.Card = "no-such-card"
	links := filepath.Join(t.TempDir(), "links.json")
	data, err := json.Marshal([]strandapi.Match{m, m, missing})
	if err != nil {
		t.Fatal(err)
	}
	strandFixture(t, links, string(data))
	t.Setenv("AMYTHEST_STRAND_LINKS", links)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"Board":"board:sample","Work":"`+path+`"}`)
	read := strandRequest(t, privateTestServer(t))
	node := func(project string) strandapi.ViewNode {
		t.Helper()
		var v strandapi.View
		w := read("GET", "?project="+project)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || len(v.Nodes) == 0 {
			t.Fatal(w.Code, w.Body.String())
		}
		return v.Nodes[len(v.Nodes)-1]
	}
	if x := node("Board"); x.Column != strand.ColumnReady || len(x.Related) != 1 || x.Related[0].State != "closed" {
		t.Fatal(x)
	}
	if x := node("Work"); len(x.Related) != 1 || x.Related[0].Bead != "am-"+c.ID {
		t.Fatal(x)
	}
	strandFixture(t, path, `{"id":"other","title":"Check","issue_type":"task"}`)
	if x := node("Board"); len(x.Related) != 0 {
		t.Fatal("link rebound by title")
	}
}

func TestStrandBoardCanvasMoves(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KANBAN_ROOT", dir)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"Draft":"board:draft","Published":"board:published"}`)
	store := board.NewStore(dir, time.Now)
	for _, b := range []string{"draft", "published"} {
		if _, err := store.CreateBoard(b); err != nil {
			t.Fatal(err)
		}
	}
	card, err := store.CreateCard("draft", board.CardInput{Title: "A drawing", Status: board.Ready})
	if err != nil {
		t.Fatal(err)
	}
	s := privateTestServer(t)
	s.canvases, err = canvas.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	attached, err := s.canvases.Create("Attached", canvas.Placement{Board: "draft", Card: card.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []canvas.Placement{{Board: "draft"}, {Board: "unknown", Card: card.ID}, {Board: "draft", Card: "another"}} {
		if _, err := s.canvases.Create("Unrelated", at); err != nil {
			t.Fatal(err)
		}
	}
	read := strandRequest(t, s)
	q := "&canvases=am-" + card.ID
	check := func(project, b string) {
		t.Helper()
		w := read("GET", "?project="+project+q)
		var reply struct {
			Project, Board, Card, Bead string
			Items                      []strandapi.CanvasItem
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Project != project || reply.Board != b ||
			reply.Card != card.ID || reply.Bead != "am-"+card.ID || len(reply.Items) != 1 || reply.Items[0].ID != attached.ID ||
			strings.Contains(w.Body.String(), "Unrelated") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	check("Draft", "draft")
	if _, err := store.MoveCardToBoard("draft", "published", card.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	check("Published", "published")
	if _, err := store.MoveCard("published", card.ID, board.Done, ""); err != nil {
		t.Fatal(err)
	}
	check("Published", "published")
	for _, query := range []string{"?project=Draft" + q, "?project=Published" + q + q, "?project=Published&canvases=am-board-published", "?project=outside" + q} {
		if got := read("GET", query); got.Code != 404 || strings.Contains(got.Body.String(), attached.Title) {
			t.Fatal(got.Code)
		}
	}
	if _, err := store.MoveArchivedCardToBoard("published", "draft", card.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	check("Draft", "draft")
	if m, err := s.canvases.Meta(attached.ID); err != nil || m != attached {
		t.Fatal("mutated placement", err)
	}
}
