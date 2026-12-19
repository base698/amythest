package tui

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/base698/amythest/internal/apiclient"
	"github.com/base698/amythest/internal/strand/area"
	"github.com/base698/amythest/internal/tasks"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const deskHelp = `
  1 Focus      2 Vault tasks     3 Browse     4 Notes
  5 Jira       6 Bases           7 Azure      0 Sources

  Tab           Cycle Focus lists. Overview shows up to six rows per group.
  / or Ctrl+F   Find a bead, note or output
  ↑ ↓ Enter     Select and open     Esc   Return
  +             Capture a note task or a bead in this scope
  r             Refresh             w     Open in the browser

  Browse
  x Expand     f No strand     d Discarded     i Details
  n New        s Strand        m Move          c Comment
  a Claim, restart or release     v Review or close
  t Triage     b Backlog       o Ready         z Discard or restore

  Pending decisions
  k or ↑ and j or ↓ scroll. Press y to acknowledge.
  Press p, select a number, then Enter to approve. Press g to request changes.
  Press u for the attached report.
`

type deskRow struct {
	group, title, bead, link string
	task                     *tasks.Task
	rank                     int
}
type deskTasks struct {
	groups []apiclient.TaskGroup
	err    error
}
type deskHits struct {
	query string
	hits  []apiclient.SearchHit
	err   error
}
type browsePos struct {
	scope                       string
	cursor                      int
	expanded, direct, discarded bool
}

var deskFilters = []string{"Overview", "Decision", "Working", "Review", "Ready", "Waiting", "Note task"}

type workDesk struct {
	filter                                                    int
	loaded                                                    bool
	a                                                         *Areas
	client                                                    *apiclient.Client
	mode, previous, detail, query, modal, draft, failedPrompt string
	picked, cursor, scroll, priorCursor                       int
	notes                                                     []apiclient.TaskGroup
	hits                                                      []apiclient.SearchHit
	warning                                                   string
	trail                                                     []browsePos
}

func (w *workDesk) Title() string   { return "1 Focus   3 Browse   / Find   + Capture" }
func (w *workDesk) Busy() bool      { return w.a.busy }
func (w *workDesk) Capturing() bool { return w.modal != "" || w.a.prompt != "" }
func (w *workDesk) local() bool {
	return w.a.cfg.Strand.Viewer == "local" && w.a.cfg.Strand.LocalAreas != ""
}
func (w *workDesk) changeMode(mode string) {
	w.mode, w.detail, w.modal, w.a.moving = mode, "", "", ""
	w.cursor, w.scroll = 0, 0
}
func (w *workDesk) startFind() {
	if w.mode != "Find" {
		w.previous, w.priorCursor = w.mode, w.cursor
	}
	w.changeMode("Find")
	w.modal, w.draft = "find", w.query
}
func (w *workDesk) tasks() tea.Cmd {
	if w.local() {
		return nil
	}
	c := w.client
	return func() tea.Msg {
		g, err := c.ListTasks(context.Background(), "not done;sort by due")
		return deskTasks{g, err}
	}
}
func (w *workDesk) Init() tea.Cmd {
	if w.mode == "Focus" {
		return tea.Batch(w.a.Init(), w.tasks())
	}
	return w.a.Init()
}
func (w *workDesk) resolve(id string) string {
	if v := w.a.data.Aliases[id]; v != "" {
		return v
	}
	return id
}
func (w *workDesk) search() tea.Cmd {
	w.query, w.hits, w.cursor, w.warning = strings.TrimSpace(w.draft), nil, 0, ""
	if w.query == "" || w.local() {
		return nil
	}
	c, q := w.client, w.query
	return func() tea.Msg { hits, e := c.Search(context.Background(), q, 40); return deskHits{q, hits, e} }
}
func (w *workDesk) rows() []deskRow {
	a := w.a
	var out []deskRow
	find := w.mode == "Find"
	query := strings.ToLower(w.query)
	exact := w.resolve(w.query)
	seen := map[string]bool{}
	for _, b := range a.data.Nodes {
		r := deskRow{bead: b.ID, title: b.Title}
		if find {
			if query == "" {
				continue
			}
			if b.ID != exact && !strings.Contains(strings.ToLower(b.Title+" "+b.ID+" "+b.Description), query) {
				continue
			}
			r.group = b.Level
			if b.ID != exact {
				r.rank = 1
			}
		} else {
			if b.Level != "task" || b.Status == "discarded" || b.Column == "done" {
				continue
			}
			switch req := b.LatestRequest(); {
			case req != nil && req.State == "pending":
				r.group, r.title = "Decision", req.Question+" · "+b.Title
			case b.Status == "in_progress":
				r.group, r.rank = "Working", 1
			case b.Column == "review":
				r.group, r.rank = "Review", 2
			case b.Column == "blocked" || b.Waiting:
				r.group, r.rank = "Waiting", 5
			case b.Claimable:
				r.group, r.rank = "Ready", 4
			default:
				continue
			}
		}
		out = append(out, r)
		seen[b.ID] = true
	}
	if find {
		for _, h := range w.hits {
			id := w.resolve(h.Bead)
			if id == "" {
				id = w.resolve(h.Card)
			}
			if id == "" && h.Kind == "bead" {
				id = w.resolve(h.ID)
			}
			if a.byID[id] != nil {
				if !seen[id] {
					out = append(out, deskRow{group: "bead", title: a.byID[id].Title, bead: id, rank: 1})
					seen[id] = true
				}
				continue
			}
			if h.URL != "" && !strings.ContainsAny(h.URL, "\\\r\n") && !strings.Contains(h.URL, "://") && !strings.Contains(h.URL, "..") {
				out = append(out, deskRow{group: h.Kind, title: h.Title, link: w.client.Endpoint() + "/" + strings.TrimLeft(h.URL, "/"), rank: 2})
			}
		}
	} else {
		for _, g := range w.notes {
			for i := range g.Tasks {
				t := &g.Tasks[i]
				if strings.HasPrefix(t.Path, "kanban/") || strings.Contains("/"+strings.ToLower(t.Slug)+"/", "/archive/") || t.Status == "done" || t.Status == "cancelled" {
					continue
				}
				out = append(out, deskRow{title: t.Text, task: t, group: "Note task", rank: 3})
			}
		}
	}
	slices.SortStableFunc(out, func(x, y deskRow) int {
		if x.rank != y.rank {
			return x.rank - y.rank
		}
		if !find && x.bead != "" && y.bead != "" {
			return a.byID[x.bead].Priority - a.byID[y.bead].Priority
		}
		return 0
	})
	if !find {
		counts := map[string]int{}
		out = slices.DeleteFunc(out, func(r deskRow) bool {
			if w.filter != 0 {
				return r.group != deskFilters[w.filter]
			}
			counts[r.group]++
			return r.group != "Decision" && counts[r.group] > 6
		})
	}
	return out
}

func (w *workDesk) Update(msg tea.Msg) (view, tea.Cmd) {
	a := w.a
	switch m := msg.(type) {
	case areaResult:
		a.Update(m)
		if m.err != nil {
			var api *apiclient.APIError
			if errors.As(m.err, &api) && api.Status == 404 {
				a.message = "Areas unavailable · amy legacy opens the older client"
			}
			if w.failedPrompt != "" {
				a.prompt = w.failedPrompt
				a.message = "Save unconfirmed · Ctrl+R refresh, check before resubmitting"
			}
			w.failedPrompt = ""
			return w, nil
		}
		w.failedPrompt = ""
		if !w.loaded {
			w.loaded = true
			if data, err := os.ReadFile(w.placeFile()); err == nil {
				if b := a.byID[w.resolve(string(data))]; b != nil && b.Level != "task" && b.Status != "discarded" {
					a.enter(b.ID)
				}
			}
		}
		w.detail = w.resolve(w.detail)
		if a.pending.Bead != "" {
			a.pending.Bead = w.resolve(a.pending.Bead)
		}
		if a.pending.Parent != "" {
			a.pending.Parent = w.resolve(a.pending.Parent)
		}
		if w.modal == "approve" {
			w.modal = ""
		}
		if w.detail != "" && a.byID[w.detail] == nil {
			w.detail = ""
		}
		if a.prompt != "" {
			a.message = "Refreshed · check your draft before saving"
		}
		return w, nil
	case deskTasks:
		w.notes = m.groups
		if m.err != nil {
			w.warning = "Vault tasks unavailable · r retry"
		} else {
			w.warning = ""
		}
	case deskHits:
		if m.query == w.query {
			w.hits = m.hits
			if m.err != nil {
				w.warning = "Server search unavailable · showing matching beads"
			}
		}
	case taskAddedMsg, taskToggledMsg:
		return w, w.tasks()
	case tea.KeyMsg:
		key := m.String()
		if a.busy {
			return w, nil
		}
		if a.prompt != "" {
			if key == "ctrl+r" {
				return w, a.request(nil)
			}
			prior := a.prompt
			_, cmd := a.Update(m)
			if key == "enter" && cmd != nil {
				w.failedPrompt = prior
			}
			return w, cmd
		}
		if w.modal != "" {
			return w, w.dialog(m)
		}
		if key == "r" {
			return w, w.Init()
		}
		if key == "/" {
			w.startFind()
			return w, nil
		}
		if key == "+" {
			w.modal = "capture"
			return w, nil
		}
		if a.moving != "" {
			_, cmd := a.Update(m)
			return w, cmd
		}
		if n := a.byID[w.detail]; n != nil {
			return w, w.inspect(m, n)
		}
		if w.mode == "Browse" {
			if key == "enter" || key == "right" || key == "esc" || key == "left" || key == "backspace" {
				defer w.remember()
			}
			rows := a.rows()
			if (key == "esc" || key == "backspace" || key == "left") && len(w.trail) > 0 {
				i := len(w.trail) - 1
				p := w.trail[i]
				w.trail = w.trail[:i]
				a.scope, a.cursor, a.expanded, a.direct, a.discarded = w.resolve(p.scope), p.cursor, p.expanded, p.direct, p.discarded
				a.cursor = max(0, min(a.cursor, len(a.rows())-1))
				return w, nil
			}
			if a.cursor < len(rows) {
				n := rows[a.cursor]
				if key == "w" {
					return w, w.web(n)
				}
				if key == "i" || key == "enter" || key == "right" {
					if key == "i" || n.Level == "task" || n.Status == "discarded" {
						w.detail, w.scroll = n.ID, 0
						return w, nil
					}
					w.trail = append(w.trail, browsePos{a.scope, a.cursor, a.expanded, a.direct, a.discarded})
				}
			}
			_, cmd := a.Update(m)
			return w, cmd
		}
		if key == "tab" && w.mode == "Focus" {
			w.filter = (w.filter + 1) % len(deskFilters)
			w.cursor = 0
			return w, nil
		}
		rows := w.rows()
		w.cursor = max(0, min(w.cursor, len(rows)-1))
		switch key {
		case "esc", "left", "backspace":
			if w.mode == "Find" {
				w.changeMode(w.previous)
				w.cursor = w.priorCursor
			}
		case "up", "k":
			w.cursor = max(w.cursor-1, 0)
		case "down", "j":
			w.cursor = max(0, min(w.cursor+1, len(rows)-1))
		case "enter", "right", "w", " ":
			if len(rows) == 0 {
				return w, nil
			}
			r := rows[w.cursor]
			if t := r.task; t != nil {
				if key == " " {
					return w, toggleTaskCmd(w.client, *t, true)
				}
				path := strings.Split(t.Slug, "/")
				for i, s := range path {
					path[i] = url.PathEscape(s)
				}
				return w, openURLCmd(fmt.Sprintf("%s/%s#task-line-%d", w.client.Endpoint(), strings.Join(path, "/"), t.Line))
			}
			if key == " " {
				return w, nil
			}
			if r.link != "" {
				return w, openURLCmd(r.link)
			}
			if key == "w" {
				return w, w.web(a.byID[r.bead])
			}
			w.detail, w.scroll = r.bead, 0
		}
	}
	return w, nil
}

func (w *workDesk) web(n *area.Bead) tea.Cmd {
	if w.local() || n == nil {
		return flash("No web page for local work")
	}
	return openURLCmd(w.client.Endpoint() + "/?tab=browse&area=" + url.QueryEscape(n.Parent) + "&bead=" + url.QueryEscape(n.ID))
}

func (w *workDesk) destination() *area.Bead {
	n := w.a.byID[w.detail]
	if n == nil {
		n = w.a.byID[w.a.scope]
	}
	if n != nil && n.Level == "task" {
		n = w.a.byID[n.Parent]
	}
	if n == nil || (n.Level != "project" && n.Level != "strand") || n.Status == "discarded" || n.Status == "closed" {
		return nil
	}
	return n
}
func (w *workDesk) dialog(m tea.KeyMsg) tea.Cmd {
	key := m.String()
	a := w.a
	if key == "esc" {
		if w.modal == "find" && w.query == "" {
			w.changeMode(w.previous)
			w.cursor = w.priorCursor
		}
		w.modal = ""
		return nil
	}
	switch w.modal {
	case "capture":
		if key == "n" && !w.local() {
			w.modal = ""
			return pushView(newAddTaskView(w.client))
		}
		if key == "b" {
			w.modal = ""
			if dest := w.destination(); dest != nil {
				a.prompt, a.input = "Task in "+dest.Title, ""
				a.pending = area.Change{Action: "new", Parent: dest.ID, Level: "task"}
			} else {
				w.changeMode("Browse")
				a.message = "Choose a project or strand, then press n"
			}
		}
		return nil
	case "approve":
		n := a.byID[w.detail]
		if n == nil || n.LatestRequest() == nil {
			w.modal = ""
			return nil
		}
		q := n.LatestRequest()
		if len(key) == 1 && key[0] >= '1' && int(key[0]-'0') <= len(q.Options) {
			w.picked = int(key[0] - '0')
		}
		if key == "enter" && w.picked > 0 {
			w.modal = ""
			return a.request(&area.Change{Action: "decide", Bead: n.ID, Request: q.ID, Choice: w.picked, Kind: "approve"})
		}
	case "find":
		switch key {
		case "enter":
			w.modal = ""
			return w.search()
		case "backspace":
			if v := []rune(w.draft); len(v) > 0 {
				w.draft = string(v[:len(v)-1])
			}
		case "ctrl+u":
			w.draft = ""
		default:
			if m.Type == tea.KeyRunes || m.Type == tea.KeySpace {
				w.draft += string(m.Runes)
			}
		}
	}
	return nil
}

func (w *workDesk) inspect(m tea.KeyMsg, n *area.Bead) tea.Cmd {
	a, key := w.a, m.String()
	switch key {
	case "esc", "backspace", "left":
		w.detail = ""
		w.scroll = 0
		return nil
	case "j", "down":
		w.scroll++
		return nil
	case "k", "up":
		w.scroll = max(0, w.scroll-1)
		return nil
	case "pgdown":
		w.scroll += max(a.height-9, 1)
		return nil
	case "pgup":
		w.scroll = max(0, w.scroll-max(a.height-9, 1))
		return nil
	case "w":
		return w.web(n)
	case "enter", "right":
		if n.Level != "task" {
			w.changeMode("Browse")
			a.enter(n.ID)
			w.remember()
			w.trail = nil
		}
		return nil
	case "c":
		a.input, a.prompt = "", "Comment"
		a.pending = area.Change{Action: "comment", Bead: n.ID}
		return nil
	}
	if q := n.LatestRequest(); q != nil {
		if key == "u" && q.Report != "" && !w.local() {
			return openURLCmd(a.cfg.KanbanBase() + "/_report/" + q.Report + ".html")
		}
		if q.State == "pending" {
			switch key {
			case "y":
				if q.SeenAt == "" {
					return a.request(&area.Change{Action: "ack", Bead: n.ID, Request: q.ID})
				}
			case "p":
				w.modal, w.picked = "approve", 0
				w.scroll = 0
			case "g":
				a.input, a.prompt = "", "Changes needed"
				a.pending = area.Change{Action: "decide", Bead: n.ID, Request: q.ID, Kind: "changes"}
			}
			return nil
		}
	}
	switch key {
	case "a", "v", "m", "e", "z", "t", "o", "b":
		// Reuse the same move picker and revision-checked actions as Browse.
		old := *a
		a.enter(n.Parent)
		a.discarded = n.Status == "discarded"
		for i, b := range a.rows() {
			if b.ID == n.ID {
				a.cursor = i
				_, cmd := a.Update(m)
				if a.moving != "" {
					w.mode = "Browse"
					w.detail = ""
					w.trail = nil
					return cmd
				}
				a.scope, a.cursor, a.expanded, a.direct, a.discarded = old.scope, old.cursor, old.expanded, old.direct, old.discarded
				return cmd
			}
		}
		*a = old
	}
	return nil
}

func deskText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
func (w *workDesk) description(n *area.Bead, width int) []string {
	var lines []string
	add := func(s string) {
		for _, part := range strings.Split(s, "\n") {
			if part == "" {
				continue
			}
			lines = append(lines, strings.Split(ansi.Hardwrap(deskText(part), max(width-3, 1), false), "\n")...)
		}
	}
	if q := n.LatestRequest(); q != nil {
		add("Decision · " + q.Session + " · " + q.State)
		add(q.Question)
		for i, s := range q.Options {
			mark := "  "
			if i+1 == q.Choice || w.modal == "approve" && i+1 == w.picked {
				mark = "› "
			}
			add(fmt.Sprintf("%s%d  %s", mark, i+1, s))
		}
		if q.Report != "" {
			add("u  Open full report ↗")
		}
		if q.SeenBy != "" {
			add("Acknowledged by " + q.SeenBy + " · " + q.SeenAt)
		}
		if q.By != "" {
			add(q.State + " · " + q.By + " · " + q.At)
			add(q.Note)
			if q.ReceivedAt != "" {
				add("Received · " + q.ReceivedAt)
			} else if q.State != "withdrawn" {
				add("Awaiting delivery")
			}
		}
	}
	add(w.a.path(n))
	add(n.ID + " · " + n.Column + " " + n.Schedule)
	if n.Session != "" {
		add("Session · " + n.Session)
	}
	for _, h := range n.Holds {
		if h.Kind == "decision" {
			continue
		}
		source := h.Source
		if b := w.a.byID[w.resolve(source)]; b != nil {
			source = b.Title
		}
		add("Hold · " + string(h.Kind) + " " + source + " " + h.Detail)
	}
	add(n.Description)
	add(n.Acceptance)
	for _, d := range n.Dependencies {
		if d.Type == "parent-child" {
			continue
		}
		name := d.Target
		if b := w.a.byID[w.resolve(name)]; b != nil {
			name = b.Title + " · " + b.ID
		}
		add(map[string]string{"blocks": "Requires", "related": "Related"}[d.Type] + " · " + name)
	}
	for _, note := range append(slices.Clone(n.Notes), n.NoteBacklinks...) {
		add("Note · " + note)
	}
	if n.Card != nil {
		for _, file := range n.Card.Attachments {
			add("Attachment · " + file.Filename)
		}
		for _, c := range n.Card.Comments {
			add(c.Author + " · " + c.Body)
		}
	}
	for _, c := range n.Comments {
		add(c.Author + " · " + c.Text)
	}
	return lines
}

func (w *workDesk) View(width, height int) string {
	a := w.a
	a.width, a.height = width, height
	if a.moving != "" || w.mode == "Browse" && w.detail == "" && w.modal == "" {
		return a.View()
	}
	var lines []string
	fit := func(s string) string { return ansi.Truncate(deskText(s), max(1, width-2), "…") }
	line := func(s string) { lines = append(lines, " "+fit(s)) }
	head := func(s string) { lines = append(lines, " "+groupHeaderStyle.Render(fit(s))) }
	help := "↑↓ select   Enter open   w web   r refresh   Esc back"
	size := max(1, height-7)
	if n := a.byID[w.detail]; n != nil {
		head(n.Title)
		body := w.description(n, width)
		w.scroll = max(0, min(w.scroll, len(body)-size))
		for _, s := range body[w.scroll:min(len(body), w.scroll+size)] {
			line(s)
		}
		if len(body) > size {
			line(fmt.Sprintf("%d–%d of %d  ·  ↑↓ scroll", w.scroll+1, w.scroll+size, len(body)))
		}
		help = "Esc back · w web · c comment · m move · a claim/release · v review/close"
		if q := n.LatestRequest(); q != nil && q.State == "pending" {
			help = "p choose   g request changes   w web   Esc back"
			if q.SeenAt == "" {
				help = "y acknowledge   " + help
			}
		}
	} else {
		rows := w.rows()
		heading := fmt.Sprintf("%s  ·  %d", w.mode, len(rows))
		if w.mode == "Focus" {
			heading = fmt.Sprintf("%s  ·  %d shown   Tab filter   2 all vault tasks", deskFilters[w.filter], len(rows))
		}
		if w.mode == "Find" {
			heading += "  " + w.query
		}
		head(heading)
		w.cursor = max(0, min(w.cursor, len(rows)-1))
		start := max(0, min(w.cursor-size/2, len(rows)-size))
		for i := start; i < min(len(rows), start+size); i++ {
			r := rows[i]
			s := fmt.Sprintf("%-10s %s", r.group, r.title)
			if i == w.cursor {
				lines = append(lines, cursorStyle.Render(ansi.Truncate("› "+deskText(s), max(1, width-1), "…")))
			} else {
				line(" " + s)
			}
		}
		if len(rows) == 0 && !a.busy {
			line("No matching work")
		}
		if len(rows) > 0 {
			r := rows[w.cursor]
			if b := a.byID[r.bead]; b != nil {
				line(a.path(b))
			} else if r.task != nil {
				line(r.task.Slug + "  ·  Space complete")
			} else {
				line(r.link)
			}
		}
	}
	if w.warning != "" {
		line(w.warning)
	}
	line(a.message)
	switch {
	case a.prompt != "":
		line(a.prompt + " › " + a.input + "▏")
		help = "Enter submit   Esc cancel"
	case w.modal == "find":
		line("Find › " + w.draft + "▏")
		help = "Enter search   Ctrl+U clear   Esc cancel"
	case w.modal == "capture":
		dest := "choose project or strand"
		if n := w.destination(); n != nil {
			dest = n.Title
		}
		if !w.local() {
			line("n  Note task · daily note or choose a note")
		}
		line("b  Bead · " + dest)
		help = "Esc cancel"
	case w.modal == "approve":
		help = "Choose a number   Esc cancel"
		if w.picked > 0 {
			line(fmt.Sprintf("Selected %d · %s", w.picked, a.byID[w.detail].LatestRequest().Options[w.picked-1]))
			help = "Enter approve this choice   Esc cancel"
		}
	}
	line(help)
	return strings.Join(lines, "\n")
}

// Persist only the last scope ID. A different endpoint or local catalog
// gets an independent position, and a removed scope falls back to Areas.
func (w *workDesk) placeFile() string {
	cfg := w.a.cfg
	dir, err := os.UserCacheDir()
	if err != nil || cfg.Endpoint == "" {
		return ""
	}
	key := sha256.Sum256([]byte(cfg.Endpoint + "\n" + cfg.File + "\n" + cfg.Strand.LocalAreas))
	return filepath.Join(dir, "amythest", fmt.Sprintf("browse-%x", key[:12]))
}
func (w *workDesk) remember() {
	name := w.placeFile()
	if name == "" {
		return
	}
	if os.MkdirAll(filepath.Dir(name), 0700) == nil {
		_ = os.WriteFile(name, []byte(w.a.scope), 0600)
	}
}
