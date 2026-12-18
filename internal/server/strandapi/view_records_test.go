package strandapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestViewRecordsHideLibraryDescriptions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	s := &Handler{
		viewSources: map[string]string{
			"Desk": write("desk.jsonl", `{"id":"wg-1","title":"Field review","description":"gait timing notes"}`+"\n"),
			"Lab":  write("lab.jsonl", `{"id":"wg-2","title":"Lab bead","description":"private prompt"}`+"\n"),
			"Bad":  write("bad.jsonl", "not json\n"),
		},
		viewLive: map[string]bool{"Lab": true},
	}
	got := map[string]string{}
	for _, r := range s.ViewRecords() {
		got[r.ID] = r.Title + "|" + r.Text + "|" + r.URL
	}
	if len(got) != 2 {
		t.Fatalf("records: %v", got)
	}
	if !strings.Contains(got["wg-1"], "gait timing") || !strings.Contains(got["wg-1"], "kanban/_strand?bead=wg-1&project=Desk&view=board") {
		t.Fatalf("snapshot bead: %q", got["wg-1"])
	}
	if strings.Contains(got["wg-2"], "private prompt") || !strings.HasPrefix(got["wg-2"], "Lab bead|") {
		t.Fatalf("library bead must expose only its title: %q", got["wg-2"])
	}
}
