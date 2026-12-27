package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/mcp"
	"github.com/base698/amythest/internal/search"
	"github.com/base698/amythest/internal/strand/area"
)

func TestAreaSessionsAndRevisions(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := area.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{areas: c}
	sign := withSessionCSRF(t, s)
	check := func(method, body string, code int, modify func(*http.Request)) {
		t.Helper()
		req := sign(httptest.NewRequest(method, areaPath, strings.NewReader(body)))
		req.Header.Set("Content-Type", "application/json")
		if modify != nil {
			modify(req)
		}
		w := httptest.NewRecorder()
		s.handleAreas(w, req)
		if w.Code != code {
			t.Errorf("%s %d, want %d: %s", method, w.Code, code, w.Body.String())
		}
	}
	check("GET", "", 200, nil)
	check("GET", "", 404, func(r *http.Request) { r.URL.RawQuery = "watch=missing" })
	check("GET", "", 403, func(r *http.Request) { r.Header.Set("Authorization", "Bearer fake") })
	check("POST", "{}", 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	check("POST", "{}", 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") })
	check("POST", "{}", 428, nil)
	check("POST", `{"action":"new","action":"edit"}`, 400, nil)
	check("POST", `{"action":"new","revision":"old"}`, 409, nil)
	if mcp.AreaHandler(c, "agent:test") == nil {
		t.Fatal("missing MCP handler")
	}
}

func importedAreaCard(t *testing.T) (*area.Catalog, *area.Legacy, board.Card, board.BeadSource) {
	t.Helper()
	if testing.Short() {
		t.Skip("real bd")
	}
	if _, err := exec.LookPath("bd"); err != nil {
		t.Skip("requires bd")
	}
	source := t.TempDir()
	old := board.NewStore(source, time.Now)
	if _, err := old.CreateBoard("demo"); err != nil {
		t.Fatal(err)
	}
	card, err := old.CreateCard("demo", board.CardInput{
		Title: "Imported", DueDate: "2026-12-25", Status: board.Triage, Priority: board.P1, Description: "Keep this", Labels: []string{"original"},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c, err := area.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Import(t.Context(), source, area.Home{}, nil, func(string) {}); err != nil {
		t.Fatal(err)
	}
	boards, err := c.Legacy()
	if err != nil {
		t.Fatal(err)
	}
	b, err := boards.Load("demo")
	if err != nil {
		t.Fatal(err)
	}
	src := b.Cards[0].Bead
	if src.ID == "" || src.ID == card.ID || src.Revision == "" || src.Content == "" || src.Discussion == "" {
		t.Fatal("missing source or precondition", src)
	}
	return c, boards, card, src
}

func TestAreaIDSearch(t *testing.T) {
	c, _, card, src := importedAreaCard(t)
	s := &Server{areas: c, owner: "test"}
	s.cfg.AuthMode = "private"
	ctx := withVerifiedSession(t.Context(), auth.Session{User: s.owner})
	for _, tc := range []struct {
		query string
		want  bool
	}{
		{src.ID, true}, {strings.ToUpper(src.ID), true}, {"type:bead " + card.ID, true}, {"am-" + card.ID, true},
		{"type:note " + src.ID, false}, {"project:elsewhere " + src.ID, false}, {src.ID + "0", false},
	} {
		req := httptest.NewRequestWithContext(ctx, "GET", "/api/search?q="+url.QueryEscape(tc.query), nil)
		rec := httptest.NewRecorder()
		s.handleSearch(rec, req)
		var hits []search.Hit
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &hits) != nil || (len(hits) > 0) != tc.want {
			t.Fatalf("%s: %d %s", tc.query, rec.Code, rec.Body.String())
		}
		if !tc.want {
			continue
		}
		h := hits[0]
		u, err := url.Parse(h.URL)
		if err != nil || h.Bead != src.ID || h.Match != "id" || h.Kind != "bead" || h.Title != card.Title ||
			u.Query().Get("tab") != "browse" || u.Query().Get("bead") != src.ID || u.Query().Get("area") == "" {
			t.Fatalf("%s: %+v", tc.query, h)
		}
	}
	for _, other := range []context.Context{t.Context(), withReaderCredential(t.Context())} {
		rec := httptest.NewRecorder()
		s.handleSearch(rec, httptest.NewRequestWithContext(other, "GET", "/api/search?q="+src.ID, nil))
		if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
			t.Fatalf("released area bead without a login: %s", rec.Body.String())
		}
	}
}

func TestEditImportedDueDate(t *testing.T) {
	c, boards, card, src := importedAreaCard(t)
	for _, due := range []string{"2027-01-03", ""} {
		v, err := c.Apply(t.Context(), "test", area.Change{Action: "edit", Revision: src.Revision, Expected: src.Content, Bead: src.ID, DueDate: &due})
		if err != nil {
			t.Fatal(err)
		}
		n := v.Find(card.ID)
		if n.Card.DueDate != due || n.Versions.Content == src.Content || n.Title != card.Title || n.Status != "triage" {
			t.Fatalf("stale date or changed unrelated field: %+v", n)
		}
		b, err := boards.Load("demo")
		if err != nil || len(b.Cards) != 1 || b.Cards[0].DueDate != due || b.Cards[0].ID != card.ID {
			t.Fatal("wrong date after reload", b, err)
		}
		src = b.Cards[0].Bead
	}
}

func TestFocusPriorityOnImportedCard(t *testing.T) {
	c, boards, card, src := importedAreaCard(t)
	s := &Server{areas: c}
	sign := withSessionCSRF(t, s)
	save := func(change area.Change, status int) board.Card {
		t.Helper()
		data, err := json.Marshal(change)
		if err != nil {
			t.Fatal(err)
		}
		req := sign(httptest.NewRequest("POST", areaPath+"?response=card", bytes.NewReader(data)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.handleAreas(w, req)
		if w.Code != status {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var got board.Card
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
		}
		return got
	}
	priority := 3
	change := area.Change{Action: "edit", Revision: src.Revision, Expected: src.Content, Bead: src.ID, Priority: &priority}
	saved := save(change, 200)
	if saved.ID != card.ID || saved.Status != board.Triage || saved.DueDate != card.DueDate || saved.Priority != board.P3 || saved.Description != card.Description ||
		len(saved.Labels) != 1 || saved.Labels[0] != "original" || saved.Bead.Content == src.Content || saved.Bead.Discussion != src.Discussion {
		t.Fatal("wrong saved projection", saved)
	}
	save(change, 409)
	commented := save(area.Change{Action: "comment", Revision: saved.Bead.Revision, Expected: saved.Bead.Discussion, Bead: src.ID, Text: "Update"}, 200)
	if len(commented.Comments) != 1 || commented.Bead.Discussion == src.Discussion || commented.Bead.Content != saved.Bead.Content {
		t.Fatal("incorrect discussion version", commented)
	}
	fresh, err := boards.Load("demo")
	if err != nil || fresh.Cards[0].Priority != board.P3 || fresh.Cards[0].Bead != commented.Bead {
		t.Fatal("board did not reflect the committed bead", err)
	}
}
