package strandapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStrandProgressSnapshot(t *testing.T) {
	const base = "https://example.test/notes"
	if Progress("", base) != nil {
		t.Fatal("progress enabled without an explicit export")
	}
	path := filepath.Join(t.TempDir(), "export.jsonl")
	read := Progress(path, base+"/")
	replace := func(body string) {
		t.Helper()
		if err := os.WriteFile(path+".new", []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".new", path); err != nil {
			t.Fatal(err)
		}
	}
	if read() != nil {
		t.Fatal("missing snapshot")
	}
	const data = `{"id":"one","external_ref":"amythest:card:k_1","issue_type":"epic"}
{"id":"two","parent":"one","status":"open","external_ref":"https://example.test/notes/kanban/old-board#card-k_2"}
{"id":"three","parent":"two","status":"closed","title":"A private title"}
{"id":"foreign","external_ref":"https://other.test/notes/kanban/old-board#card-k_3"}
{"id":"four","parent":"foreign","status":"closed"}`
	replace(data)
	got := read()
	if len(got) != 2 || got["k_1"] == nil || got["k_1"].Total != 2 || got["k_1"].Completed != 1 || got["k_2"] == nil || got["k_2"].Completed != 1 {
		t.Fatal(got)
	}
	replace(strings.Replace(data, "open", "closed", 1))
	if read()["k_1"].Completed != 2 || got["k_1"].Completed != 1 {
		t.Fatal("a replaced file should produce a new immutable result")
	}
	replace(data + "\n" + `{"id":"duplicate","external_ref":"amythest:card:k_1"}`)
	if got := read(); got["k_1"] != nil || got["k_2"] == nil {
		t.Fatal("ambiguous association", got)
	}
	replace("{")
	if read() != nil || read() != nil {
		t.Fatal("broken snapshot retained stale progress")
	}
}

func TestPriorCardMount(t *testing.T) {
	for _, base := range []string{"https://example.org/amythest", "https://example.org/notes", "https://example.net/notes", "https://example.org/notes-other"} {
		board, id := cardLink(base+"/kanban/demo#card-k_demo", "https://example.org/amythest", "https://example.org/notes")
		want := base == "https://example.org/amythest" || base == "https://example.org/notes"
		if (board == "demo" && id == "k_demo") != want {
			t.Errorf("unexpected link from %s to %s %s", base, board, id)
		}
	}
}
