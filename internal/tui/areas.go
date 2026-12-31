package tui

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/base698/amythest/internal/apiclient"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/area"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// The terminal pane uses the same counts, schedule and revision as Browse.
type Areas struct {
	cfg                                   apiclient.Config
	data                                  area.View
	byID                                  map[string]*area.Bead
	scope, message, input, prompt, moving string
	pending                               area.Change
	width, height, cursor                 int
	expanded, direct, discarded, busy     bool
}
type areaResult struct {
	data area.View
	err  error
}

func NewAreas(cfg apiclient.Config) *Areas {
	return &Areas{cfg: cfg, width: 80, height: 24}
}
func (a *Areas) Init() tea.Cmd { return a.request(nil) }
func (a *Areas) request(in *area.Change) tea.Cmd {
	a.busy = true
	a.message = "Loading…"
	if in != nil {
		in.Revision = a.data.Revision
		a.message = "Saving…"
	}
	cfg := a.cfg
	return func() tea.Msg {
		call := apiclient.Areas
		if cfg.Strand.Viewer == "local" && cfg.Strand.LocalAreas != "" {
			call = apiclient.LocalAreas
		}
		v, err := call(context.Background(), cfg, in)
		return areaResult{v, err}
	}
}
func (a *Areas) enter(scope string) {
	a.scope, a.cursor, a.moving, a.message = scope, 0, "", ""
	a.expanded, a.direct, a.discarded = false, false, false
}
func (a *Areas) rows() (out []*area.Bead) {
	moving := a.byID[a.moving]
	for _, n := range a.data.Nodes {
		if moving != nil {
			if strand.CanNest(n.Level, moving.Level) && n.ID != moving.Parent && n.Status != "closed" && n.Status != "discarded" {
				out = append(out, n)
			}
			continue
		}
		if n.ID == a.scope || (n.Status == "discarded") != a.discarded || a.direct && (n.Level != "task" || n.Parent != a.scope) {
			continue
		}
		parent := n.Parent
		if a.expanded || a.discarded {
			for parent != "" && parent != a.scope {
				p := a.byID[parent]
				if p == nil || p.Status == "discarded" {
					break
				}
				parent = p.Parent
			}
		}
		if parent == a.scope {
			out = append(out, n)
		}
	}
	return out
}
func (a *Areas) path(n *area.Bead) string {
	parts := []string{}
	for ; n != nil; n = a.byID[n.Parent] {
		parts = append(parts, n.Title)
	}
	slices.Reverse(parts)
	return strings.Join(parts, " / ")
}
func (a *Areas) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = m.Width, m.Height
	case areaResult:
		a.busy = false
		if m.err != nil {
			a.message = m.err.Error() + " · r refresh"
			return a, nil
		}
		a.message = ""
		a.data = m.data
		a.byID = map[string]*area.Bead{}
		for _, n := range a.data.Nodes {
			a.byID[n.ID] = n
		}
		if next := a.data.Aliases[a.scope]; next != "" {
			a.enter(next)
		}
		if n := a.byID[a.data.Changed]; n != nil {
			if a.moving != "" {
				a.enter(n.Parent)
			}
			a.message = "Saved " + n.Title
			for i, row := range a.rows() {
				if row.ID == n.ID {
					a.cursor = i
					break
				}
			}
		}
		a.cursor = max(0, min(a.cursor, len(a.rows())-1))
	case tea.KeyMsg:
		key := m.String()
		if key == "ctrl+c" {
			return a, tea.Quit
		}
		if a.busy {
			return a, nil
		}
		if a.prompt != "" {
			switch key {
			case "esc":
				a.prompt = ""
			case "backspace":
				if v := []rune(a.input); len(v) > 0 {
					a.input = string(v[:len(v)-1])
				}
			case "enter":
				if strings.TrimSpace(a.input) == "" {
					return a, nil
				}
				in := a.pending
				if in.Action == "comment" || in.Action == "decide" {
					in.Text = a.input
				} else {
					in.Title = a.input
				}
				a.prompt = ""
				return a, a.request(&in)
			default:
				if m.Type == tea.KeyRunes || m.Type == tea.KeySpace {
					a.input += string(m.Runes)
				}
			}
			return a, nil
		}
		rows := a.rows()
		switch key {
		case "q":
			return a, tea.Quit
		case "r":
			return a, a.request(nil)
		case "j", "down":
			a.cursor = max(0, min(a.cursor+1, len(rows)-1))
			return a, nil
		case "k", "up":
			a.cursor = max(0, a.cursor-1)
			return a, nil
		case "esc", "backspace", "left":
			if a.moving != "" {
				a.moving = ""
				a.cursor = 0
			} else if p := a.byID[a.scope]; p != nil {
				a.enter(p.Parent)
			} else {
				a.enter("")
			}
			return a, nil
		}
		var n *area.Bead
		if a.cursor < len(rows) {
			n = rows[a.cursor]
		}
		if a.moving != "" {
			if key == "enter" && n != nil {
				return a, a.request(&area.Change{Action: "move", Bead: a.moving, Parent: n.ID})
			}
			return a, nil
		}
		parent := ""
		if p := a.byID[a.scope]; p != nil {
			parent = p.Level
		}
		switch key {
		case "x":
			a.expanded = !a.expanded
			a.direct = false
			a.cursor = 0
		case "f":
			if parent == "project" {
				a.direct = !a.direct
				a.expanded = false
				a.cursor = 0
			}
		case "d":
			a.discarded = !a.discarded
			a.cursor = 0
		case "n", "s":
			level := map[string]string{"": "area", "area": "project", "project": "task", "strand": "task"}[parent]
			if key == "s" {
				level = "strand"
			}
			if strand.CanNest(parent, level) {
				a.pending = area.Change{Action: "new", Level: level, Parent: a.scope}
				a.prompt = "New " + level
				a.input = ""
			}
		default:
			if n == nil {
				return a, nil
			}
			in := area.Change{Bead: n.ID}
			switch key {
			case "enter", "right":
				if n.Level != "task" && n.Status != "discarded" {
					a.enter(n.ID)
				}
				return a, nil
			case "m":
				if n.Level != "area" {
					a.moving = n.ID
					a.cursor = 0
				}
				return a, nil
			case "e", "c":
				in.Action = "edit"
				a.input = n.Title
				a.prompt = "Rename"
				if key == "c" {
					in.Action = "comment"
					a.input = ""
					a.prompt = "Comment"
				}
				a.pending = in
				return a, nil
			case "a":
				if n.Status == "in_progress" {
					in.Action = "release"
				} else if n.Claimable {
					in.Action = "claim"
					if n.Waiting {
						in.Action = "restart"
					}
					in.Session = fmt.Sprintf("amy-%d", os.Getpid())
				} else {
					return a, nil
				}
			case "v", "z", "b", "t", "o":
				in.Action = "status"
				in.Status = map[string]string{"v": "done", "z": "discard", "b": "backlog", "t": "triage", "o": "ready"}[key]
				if key == "v" && n.Status == "review" {
					in.Status = "close"
				}
				if key == "z" && n.Status == "discarded" {
					in.Status = "restore"
				}
			default:
				return a, nil
			}
			return a, a.request(&in)
		}
	}
	return a, nil
}
func (a *Areas) View() string {
	var lines []string
	line := func(s string) {
		safe := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, s)
		lines = append(lines, ansi.Truncate(safe, max(1, a.width-1), "…"))
	}
	heading := "Areas"
	if n := a.byID[a.scope]; n != nil {
		heading += " / " + a.path(n)
		if n.Level == "project" {
			count := 0
			for _, x := range a.data.Nodes {
				if x.Parent == n.ID && x.Level == "task" && x.Column != "discarded" {
					count++
				}
			}
			heading += fmt.Sprintf("   f No strand (%d)", count)
		}
	}
	if a.direct {
		heading += " · Direct tasks"
	}
	if a.expanded {
		heading += " · Expanded"
	}
	if a.discarded {
		heading += " · Discarded"
	}
	if n := a.byID[a.moving]; n != nil {
		heading = "Move " + n.Title + " to…"
	}
	line(heading)
	rows := a.rows()
	size := max(1, a.height-10)
	start := max(0, min(a.cursor-size/2, len(rows)-size))
	for i := start; i < min(len(rows), start+size); i++ {
		n := rows[i]
		mark := "  "
		if i == a.cursor {
			mark = "› "
		}
		name := n.Title
		if a.expanded || a.moving != "" || a.discarded {
			name = a.path(n)
		}
		if n.Level != "task" {
			name += fmt.Sprintf("   %d left", n.Remaining)
		}
		if n.Active+n.Blocked > 0 {
			name += fmt.Sprintf("   %d working · %d blocked", n.Active, n.Blocked)
		}
		status := n.Column
		if status == "open" {
			status = n.Schedule
		}
		if n.Waiting {
			status = "waiting"
		}
		line(fmt.Sprintf("%s%-10s %-8s %s", mark, status, n.Level, name))
	}
	if len(rows) == 0 {
		line("  No matching beads")
	}
	if a.cursor < len(rows) {
		n := rows[a.cursor]
		line(n.ID + "  " + n.Session + "  " + strings.Join(slices.Sorted(maps.Keys(n.Repositories)), ", "))
		line(n.Description)
		line("Notes  " + strings.Join(slices.Concat(n.Notes, n.NoteBacklinks), ", "))
	}
	line(a.message)
	if a.prompt != "" {
		line(a.prompt + " › " + a.input + "▏")
		line("Enter save   Esc cancel")
	} else if a.moving != "" {
		line("Enter move here   Esc cancel")
	} else {
		line("↑↓ select   Enter open   Esc back   x expand   d discarded   r reload   q quit")
		line("n new   s strand   m move   e rename   c comment   a claim / restart / release")
		line("v review / close   t triage   b backlog   o ready   z discard / restore")
	}
	return strings.Join(lines, "\n")
}
