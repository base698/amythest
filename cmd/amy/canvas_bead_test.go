package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCanvasContextRequiresOneLiveIdentity(t *testing.T) {
	dir := t.TempDir()
	put := func(sessions string) {
		if err := os.WriteFile(filepath.Join(dir, "hub.json"), []byte(`{"Sessions":{`+sessions+`}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const first = `"a":{"Pane":{"ID":"t1","Status":"working","Agent":"codex","Provider":"hc:t1@42","Project":"A","Bead":"x"}}`
	const second = `"b":{"Pane":{"ID":"t1","Status":"idle","Agent":"claude","Provider":"uuid","Project":"B","Bead":"y"}}`
	put(first)
	if got := canvasContext(dir, "t1", 42, ""); got["bead"] != "x" || got["project"] != "A" {
		t.Fatal(got)
	}
	if got := canvasContext(dir, "t1", 43, ""); got != nil {
		t.Fatal("reused terminal", got)
	}
	put(second)
	if got := canvasContext(dir, "t1", 42, "uuid"); got["bead"] != "y" {
		t.Fatal(got)
	}
	put(first + "," + second)
	if got := canvasContext(dir, "t1", 42, "uuid"); got != nil {
		t.Fatal("ambiguous", got)
	}
}
