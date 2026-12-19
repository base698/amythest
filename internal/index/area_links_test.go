package index_test

import (
	"slices"
	"testing"
)

func TestComputedAreaBacklinks(t *testing.T) {
	root := t.TempDir()
	writeNote(t, root, "Plans/Gait.md", `[Walk](/notes/kanban/_strand?project=Area+%C2%B7+Robotics&view=board&bead=task-1)
[Walk again](/notes/?tab=browse&area=strand-1&bead=task-1)
[Previous card](https://example.invalid/notes/kanban/robotics#card-k_old)
[Other site](https://other.invalid/notes/kanban/_strand?bead=wrong)

    [Code](/notes/kanban/_strand?bead=example)
`)
	db := openReconciled(t, root)
	links, err := db.AreaLinks(t.Context(), "/notes", "https://example.invalid/notes")
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 2 || !slices.Equal(links["task-1"], []string{"Plans/Gait"}) || !slices.Equal(links["k_old"], links["task-1"]) {
		t.Fatalf("unexpected backlinks: %v", links)
	}
}
