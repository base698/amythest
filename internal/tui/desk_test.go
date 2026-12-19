package tui

import (
	"encoding/json"
	"errors"
	"github.com/base698/amythest/internal/apiclient"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
	"github.com/base698/amythest/internal/tasks"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"os"
	"strings"
	"testing"
)

func deskFixture(t *testing.T) (*workDesk, area.View) {
	t.Helper()
	data, err := os.ReadFile("../strand/area/testdata/robotics.json")
	if err != nil {
		t.Fatal(err)
	}
	var v area.View
	if err = json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	v.Aliases = map[string]string{"old": "t"}
	w := &workDesk{client: apiclient.New(apiclient.Config{}), a: NewAreas(apiclient.Config{}), mode: "Focus"}
	w.Update(areaResult{data: v})
	return w, v
}
func pressDesk(w *workDesk, k string) tea.Cmd {
	codes := map[string]tea.KeyType{"enter": tea.KeyEnter, "esc": tea.KeyEsc, "tab": tea.KeyTab, "ctrl+r": tea.KeyCtrlR}
	m := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
	if code, ok := codes[k]; ok {
		m = tea.KeyMsg{Type: code}
	}
	_, cmd := w.Update(m)
	return cmd
}
func TestDeskDecisionAndDraft(t *testing.T) {
	w, v := deskFixture(t)
	b := w.a.byID["t"]
	b.Requests = []strand.AreaRequest{{ID: "q", Question: "Where?", Options: []string{"lab", "other"}, State: "pending", Session: "sample"}}
	if w.rows()[0].bead != "t" || w.rows()[0].group != "Decision" {
		t.Fatal(w.rows())
	}
	pressDesk(w, "enter")
	if !strings.Contains(w.View(52, 20), "Where?") {
		t.Fatal(w.View(52, 20))
	}
	pressDesk(w, "p")
	if pressDesk(w, "enter") != nil || pressDesk(w, "2") != nil {
		t.Fatal("premature approval")
	}
	if !strings.Contains(w.View(50, 21), "Selected 2") {
		t.Fatal(w.View(50, 21))
	}
	pressDesk(w, "esc")
	if w.a.busy {
		t.Fatal("cancel submitted a decision")
	}
	pressDesk(w, "c")
	pressDesk(w, "Keep me")
	if pressDesk(w, "enter") == nil {
		t.Fatal("no write")
	}
	w.Update(areaResult{err: errors.New("stale")})
	if w.a.prompt != "Comment" || w.a.input != "Keep me" {
		t.Fatal("lost comment")
	}
	pressDesk(w, "ctrl+r")
	w.Update(areaResult{data: v})
	if w.a.prompt != "Comment" || w.a.input != "Keep me" {
		t.Fatal("refresh lost comment")
	}
}
func TestDeskBrowseFindAndCapture(t *testing.T) {
	w, _ := deskFixture(t)
	w.changeMode("Browse")
	pressDesk(w, "enter")
	pressDesk(w, "enter")
	pressDesk(w, "f")
	if !w.a.direct || w.a.scope != "p" {
		t.Fatal(w.a)
	}
	pressDesk(w, "+")
	pressDesk(w, "b")
	if w.a.pending.Parent != "p" || w.a.pending.Level != "task" {
		t.Fatal(w.a.pending)
	}
	pressDesk(w, "esc")
	pressDesk(w, "/")
	pressDesk(w, "old")
	pressDesk(w, "enter")
	if len(w.rows()) < 1 || w.rows()[0].bead != "t" {
		t.Fatal(w.rows())
	}
	pressDesk(w, "enter")
	if w.detail != "t" {
		t.Fatal("did not resolve alias")
	}
	pressDesk(w, "esc")
	pressDesk(w, "esc")
	if w.mode != "Browse" || !w.a.direct || w.a.scope != "p" {
		t.Fatal("lost position")
	}
	for _, width := range []int{32, 60, 120} {
		for _, line := range strings.Split(w.View(width, 22), "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatal(line)
			}
		}
	}
}
func TestDeskOverview(t *testing.T) {
	w, _ := deskFixture(t)
	g := apiclient.TaskGroup{Tasks: []tasks.Task{{Slug: "Notes/Archive/hidden"}, {Path: "kanban/cards"}}}
	for range 12 {
		g.Tasks = append(g.Tasks, tasks.Task{Slug: "Daily", Text: "note"})
	}
	w.Update(deskTasks{groups: []apiclient.TaskGroup{g}})
	count := 0
	for _, r := range w.rows() {
		if r.task != nil {
			count++
		}
	}
	if count != 6 {
		t.Fatal(count)
	}
	w.filter = 6
	if len(w.rows()) != 12 {
		t.Fatal(w.rows())
	}
}
