package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/kanban/board"
)

func TestDescriptionConflictPreventsStaleChecklistAndPartialSave(t *testing.T) {
	srv, store := testServer(t)
	defer srv.Close()
	c, err := store.CreateCard("proof", board.CardInput{Title: "Design", Status: board.Ready})
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := loginForDelete(t, srv.URL)
	patch := func(fields map[string]string, want int) {
		t.Helper()
		b, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPut, srv.URL+"/api/boards/proof/cards/"+c.ID, bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-CSRF-Token", csrf)
		req.AddCookie(cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("got %v, want %v", resp.Status, want)
		}
	}
	old := "- [ ] Verify\n" + strings.Repeat("&", 9000)
	fresh := old + "\nNew evidence"
	patch(map[string]string{"description": old, "expectedDescription": ""}, http.StatusOK)
	patch(map[string]string{"description": "stale first write", "expectedDescription": ""}, http.StatusConflict)
	patch(map[string]string{"description": fresh, "expectedDescription": old}, http.StatusOK)
	patch(map[string]string{"description": strings.Replace(old, "[ ]", "[x]", 1), "expectedDescription": old, "title": "Stale", "status": "done"}, http.StatusConflict)
	b, err := store.Load("proof")
	if err != nil || len(b.Cards) != 1 || b.Cards[0].Description != fresh || b.Cards[0].Title != "Design" || b.Cards[0].Status != board.Ready {
		t.Fatalf("conflict changed the stored card: %v", err)
	}
	patch(map[string]string{"description": "legacy patch"}, http.StatusOK)
}
