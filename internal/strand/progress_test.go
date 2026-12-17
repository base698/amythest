package strand

import (
	"reflect"
	"testing"
)

func TestChildProgressCountsContainmentOnly(t *testing.T) {
	leaf := &Node{ID: "leaf", Type: "bug", Status: "closed", Dependencies: []Dependency{
		{"parent", "parent-child"}, {"parent", "parent-child"}, {"other", "blocks"},
	}}
	rows := []*Node{
		{ID: "root", Type: "epic", Workgraph: &Workgraph{ID: "graph"}},
		{ID: "nested", Type: "epic", Workgraph: &Workgraph{ParentID: "graph"}},
		{ID: "parent", Type: "task", Parent: "nested", Status: "in_progress"}, leaf,
		{ID: "other", Parent: "root", Status: "closed", ChildProgress: &Progress{7, 9}},
		{ID: "guard", Parent: "root", Type: "gate", Status: "closed"},
		{ID: "removed", Parent: "root", Workgraph: &Workgraph{Archived: true}},
		{ID: "hidden", Parent: "removed", Status: "closed"},
		{ID: "archived", Parent: "root", Status: "archived"},
		{ID: "empty", Type: "epic"},
	}
	check := func(want map[string]Progress) {
		t.Helper()
		g, err := Project(rows)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]Progress{}
		for _, n := range g.Nodes {
			if n.ChildProgress != nil {
				got[n.ID] = *n.ChildProgress
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, expected %v", got, want)
		}
	}
	check(map[string]Progress{"root": {2, 3}, "nested": {1, 2}, "parent": {1, 1}})
	if rows[0].ChildProgress != nil || rows[4].ChildProgress.Total != 9 {
		t.Fatal("projection mutated the input")
	}
	leaf.Title, leaf.Dependencies, leaf.Parent = "Renamed", nil, "empty"
	check(map[string]Progress{"root": {1, 2}, "nested": {0, 1}, "empty": {1, 1}})
}
