package tui

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand/area"
)

func TestAreaPane(t *testing.T) {
	raw, err := os.ReadFile("../strand/area/testdata/robotics.json")
	if err != nil {
		t.Fatal(err)
	}
	var v area.View
	if err = json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	a := &Areas{width: 100, height: 25}
	a.Update(areaResult{data: v})
	a.enter("r")
	if !strings.Contains(a.View(), "3 left") || !strings.Contains(a.View(), "1 working · 1 blocked") {
		t.Fatal(a.View())
	}
	check := func(ids ...string) {
		t.Helper()
		var actual []string
		for _, n := range a.rows() {
			actual = append(actual, n.ID)
		}
		if !slices.Equal(ids, actual) {
			t.Fatalf("got %v, want %v", actual, ids)
		}
	}
	a.enter("p")
	check("s", "t", "y")
	a.direct = true
	check("t", "y")
	a.byID["t"].Parent = "s"
	check("y")
	a.enter("s")
	check("t", "x")
	a.byID["t"].Parent = "p"
	a.enter("p")
	a.expanded = true
	check("s", "t", "x", "y")
	a.discarded = true
	check("z")
}
