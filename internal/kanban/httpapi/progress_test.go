package httpapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/kanban/board"
)

func TestCardProgressIsResponseOnly(t *testing.T) {
	b := board.Board{Name: "sample", Cards: []board.Card{{ID: "one"}, {ID: "two"}}}
	s := &server{}
	encode := func(v any) string {
		t.Helper()
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if encode(s.boardResponse(b)) != encode(b) {
		t.Fatal("disabled projection changed the board")
	}
	calls := 0
	s.config.Progress = func() map[string]*ChildProgress {
		calls++
		return map[string]*ChildProgress{"two": {1, 2}}
	}
	body := encode(s.boardResponse(b))
	if calls != 1 || strings.Count(body, `"childProgress":{"completed":1,"total":2}`) != 1 {
		t.Fatalf("want one coherent board projection: %s", body)
	}
	if strings.Contains(encode(b), "childProgress") || strings.Contains(encode(s.cardResponse(b.Cards[0])), "childProgress") {
		t.Fatal("modified canonical data or showed unrelated progress")
	}
	if !strings.Contains(encode(s.cardResponse(b.Cards[1])), "childProgress") {
		t.Fatal("single card response lost counts")
	}
}
