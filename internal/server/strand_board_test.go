package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	load := func() strandView {
		t.Helper()
		got := read("GET", query)
		var v strandView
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
	m := strandMatch{Board: "Board", Card: c.ID, Project: "Work", Bead: "w-item", Note: "Independent check"}
	missing := m
	missing.Card = "no-such-card"
	links := filepath.Join(t.TempDir(), "links.json")
	data, err := json.Marshal([]strandMatch{m, m, missing})
	if err != nil {
		t.Fatal(err)
	}
	strandFixture(t, links, string(data))
	t.Setenv("AMYTHEST_STRAND_LINKS", links)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"Board":"board:sample","Work":"`+path+`"}`)
	read := strandRequest(t, privateTestServer(t))
	node := func(project string) strandViewNode {
		t.Helper()
		var v strandView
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
