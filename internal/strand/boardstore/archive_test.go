package boardstore

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/base698/amythest/internal/kanban/board"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/store"
)

func TestTransitionGuards(t *testing.T) {
	for _, name := range []string{"eligible", "focus", "dispatch", "archived", "linked", "has prerequisite", "policy", "hidden focus", "position", "unblocked sibling"} {
		t.Run(name, func(t *testing.T) {
			yes := true
			root := &strand.Node{ID: "root", Type: "epic", Status: "open", ExternalRef: "amythest:board:books", BDReady: &yes}
			item := &strand.Node{ID: "task", Parent: "root", Type: "task", Status: "open", ExternalRef: "amythest:card:a", BDReady: &yes,
				Dependencies: []strand.Dependency{{Target: "root", Type: "parent-child"}}}
			nodes := []*strand.Node{root, item}
			metadata := map[string]json.RawMessage{"root": []byte(`{}`), "task": []byte(`{"amythest":{"position":0,"card":{"status":"ready"}}}`)}
			b := board.Board{Name: "books", Cards: []board.Card{{ID: "a", Status: board.Ready}}}
			switch name {
			case "focus":
				b.FocusCardID = "a"
			case "dispatch":
				b.DispatchEnabled = true
			case "archived":
				b.Archived = true
			case "linked":
				nodes = append(nodes, &strand.Node{ID: "other", Type: "task", Status: "open", Dependencies: []strand.Dependency{{Type: "blocks", Target: "task"}}})
			case "has prerequisite":
				item.Dependencies = append(item.Dependencies, strand.Dependency{Type: "blocks", Target: "other"})
			case "policy":
				metadata["root"] = []byte(`{"review":true}`)
			case "hidden focus":
				b.FocusCardID = "a"
				b.Cards[0].Status = board.Done
				item.Status = "closed"
			case "position", "unblocked sibling":
				b.Cards[0].Status = board.Done
				item.Status = "closed"
				b.Cards = append([]board.Card{{ID: "b", Status: board.Ready}}, b.Cards...)
				second := *item
				second.ID, second.ExternalRef, second.Status = "second", "amythest:card:b", "open"
				nodes = append(nodes, &second)
				metadata["second"] = []byte(`{"amythest":{"position":1,"card":{"status":"ready"}}}`)
				if name == "unblocked sibling" {
					// A native unblock moves the sibling after every original position.
					metadata["task"] = []byte(`{"amythest":{"position":1,"card":{"status":"ready"}}}`)
					metadata["second"] = []byte(`{"amythest":{"position":0,"card":{"status":"ready","blocked":true}}}`)
				}
			}
			v, err := (&Store{}).index([]board.Board{b}, store.Snapshot{Revision: "version", Graph: strand.Graph{Nodes: nodes}, Metadata: metadata})
			if err != nil {
				t.Fatal(err)
			}
			if name == "eligible" {
				if !v.cards["a"].independent || !v.cards["a"].editable {
					t.Fatal("expected eligible item")
				}
				return
			}
			if item.Status == "closed" {
				if v.boards["books"].FocusCardID != "" {
					t.Fatal("stale focus visible")
				}
				_, err = v.RestoreCardIf(t.Context(), v.Revision(), "books", "a", board.Ready)
			} else {
				_, err = v.ArchiveCardIf(t.Context(), v.Revision(), "books", "a")
			}
			if !errors.Is(err, ErrUnsupported) {
				t.Fatalf("unexpected guard result %v", err)
			}
		})
	}
}
