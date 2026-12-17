package migration

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/board"
)

func TestOlderBoardMetadataAndNativeChanges(t *testing.T) {
	p := &Project{prefix: "test"}
	c := board.Card{ID: "k_old", Title: "Older import", DueDate: "2027-10-12", Status: board.Ready, Priority: board.P2,
		Comments: []board.Comment{{ID: "saved", Author: "lin", Body: "original"}}}
	r := placed{File: activeFile, Position: 5, Card: c}
	rows := must(p.encode([]content{{settings: board.Board{Version: 4, Name: "old"}, cards: []placed{r}}}))(t)
	row := &rows[1]
	if row.DueAt == nil || row.DueAt.Format(time.DateOnly) != c.DueDate {
		t.Fatal("new import has no native due date")
	}
	// Model an earlier migration with date only in metadata and no native
	// due_at. Old comment text must never supersede a native edit/deletion.
	row.DueAt = nil
	row.Metadata[metadataKey] = must(json.Marshal(r))(t)
	row.Comments[0].Text = "revised"
	back := must(p.decode(rows))(t)[0].cards[0]
	if back.Position != 5 || back.Card.DueDate != c.DueDate || back.Card.Comments[0].ID != "saved" || back.Card.Comments[0].Body != "revised" {
		t.Fatalf("older import: %+v", back)
	}
	row.Comments = nil
	due := time.Date(2028, 1, 2, 12, 30, 0, 0, time.UTC)
	row.DueAt = &due
	row.Status = "deferred"
	back = must(p.decode(rows))(t)[0].cards[0]
	if back.Card.DueDate != "2028-01-02" || len(back.Card.Comments) != 0 || back.Card.Status != board.Backlog || !back.Card.Blocked {
		t.Fatalf("native changes: %+v", back)
	}
	rows[0].Metadata["workgraph"] = json.RawMessage(`{"archived":true}`)
	b := must(p.decode(rows))(t)[0]
	if !b.settings.Archived || b.cards[0].Card.Status != board.Ready || b.cards[0].Card.Blocked {
		t.Fatalf("archive hold: %+v", b)
	}
}

func TestBoardModelRejectsAmbiguousPlacementAndIDs(t *testing.T) {
	p := &Project{prefix: "test"}
	for name, change := range map[string]func(*bead){
		"two parents":          func(r *bead) { r.Dependencies = append(r.Dependencies, beadLink{To: "other", Type: "parent-child"}) },
		"only related":         func(r *bead) { r.Dependencies[0].Type = "related" },
		"metadata ID mismatch": func(r *bead) { r.ExternalRef = Ref("card", "k_renamed") },
		"conflicting comments": func(r *bead) { r.Comments = append(r.Comments, beadComment{ID: "old", Bead: r.ID}) },
		"misfiled comment":     func(r *bead) { r.Comments[0].Bead = "another-card" },
		"two attachments": func(r *bead) {
			r.Metadata[metadataKey] = json.RawMessage(`{"file":"board.md","position":1,"card":{"id":"k_a","status":"ready","attachments":[{"id":"x"},{"id":"x"}]}}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := board.Card{ID: "k_a", Title: "Test", Status: board.Ready, Priority: board.P1, Comments: []board.Comment{{ID: "old"}}}
			rows := must(p.encode([]content{{settings: board.Board{Name: "one", Version: 4}, cards: []placed{{File: activeFile, Card: c}}}}))(t)
			change(&rows[1])
			if _, err := p.decode(rows); err == nil {
				t.Fatal("ambiguous export accepted")
			}
		})
	}
}
