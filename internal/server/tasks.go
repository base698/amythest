package server

import (
	"encoding/base64"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/base698/amythest/internal/server/taskapi"
	"github.com/base698/amythest/internal/tasks"
)

var tasksBlockRe = regexp.MustCompile(`<div class="tasks-block" data-tasks-query="([A-Za-z0-9+/=]*)"></div>`)

// expandDynamicBlocks replaces cached placeholders (tasks queries, base
// views) with freshly computed HTML at serve time.
func (s *Server) expandDynamicBlocks(html template.HTML) template.HTML {
	out := string(html)
	if strings.Contains(out, `class="tasks-block"`) {
		all, err := s.db.AllTasks()
		if err != nil {
			return html
		}
		out = tasksBlockRe.ReplaceAllStringFunc(out, func(m string) string {
			sub := tasksBlockRe.FindStringSubmatch(m)
			raw, err := base64.StdEncoding.DecodeString(sub[1])
			if err != nil {
				return m
			}
			q := tasks.ParseQuery(string(raw))
			if q.Err() != nil {
				return `<div class="callout" data-callout="warning"><div class="callout-title">Tasks query error</div><div class="callout-content"><p>` +
					template.HTMLEscapeString(q.Err().Error()) + `</p></div></div>`
			}
			return tasks.RenderHTML(q.Run(all), s.base())
		})
	}
	out = s.expandBaseBlocks(out)
	return template.HTML(out)
}

// handleTasksPage renders the /tasks board: the sectioned dashboard by
// default, or a flat filtered/sorted list when board controls are used.
// Everything is plain links (GET params), so it works in any browser and
// the underlying tasks stay ordinary markdown any other app can read.
func (s *Server) handleTasksPage(w http.ResponseWriter, r *http.Request) {
	// Lists (notes with `tasks: list`, such as a reading list) stay out of the
	// page unless the Lists chip is on.
	withLists := r.URL.Query().Get("lists") == "1"
	all, err := s.db.TasksWithLists(withLists)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The dashboard keeps its sections to real work and shows lists in a section
	// of their own; otherwise a long list fills or is cut from "No due date".
	work, lists := all, []tasks.Task(nil)
	if withLists {
		if work, err = s.db.AllTasks(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		inWork := make(map[string]bool, len(work))
		for _, t := range work {
			inWork[t.Slug+"\x00"+itoa(t.Line)] = true
		}
		for _, t := range all {
			if !inWork[t.Slug+"\x00"+itoa(t.Line)] {
				lists = append(lists, t)
			}
		}
	}
	boardNames := s.boardNames()

	statusFilter := r.URL.Query().Get("status") // "", open, done, all
	sortKey := r.URL.Query().Get("sort")        // "", due, priority, path, description, done
	groupKey := r.URL.Query().Get("group")      // "", note, folder, priority, status

	var b strings.Builder
	b.WriteString(s.tasksToolbar(statusFilter, sortKey, groupKey, withLists))
	// Selection is an explicit mode: without it every row would show a second
	// checkbox next to the completion toggle, which reads as a duplicate.
	b.WriteString(`<div class="tasks-bulkbar" data-task-bulkbar>` +
		`<button type="button" data-task-select-mode>Select</button>` +
		`<span class="muted selecting-only" data-task-selcount></span>` +
		`<button type="button" class="selecting-only" data-task-bulk-cancel>Cancel selected</button>` +
		`<button type="button" class="danger selecting-only" data-task-bulk-purge>Purge selected</button>` +
		`<button type="button" class="selecting-only" data-task-select-none>Clear</button>` +
		`</div>`)

	if statusFilter == "" && sortKey == "" && groupKey == "" {
		section := func(title, query string, from []tasks.Task) {
			q := tasks.ParseQuery(query)
			groups := q.Run(from)
			n := 0
			for _, g := range groups {
				n += len(g.Tasks)
			}
			if n == 0 {
				return
			}
			b.WriteString(`<h2>` + template.HTMLEscapeString(title) + `</h2>`)
			b.WriteString(tasks.RenderHTMLWithOptions(groups, s.base(), tasks.RenderOptions{Boards: boardNames, Selectable: true}))
		}
		section("Overdue", "not done\ndue before today\nsort by due, priority", work)
		section("Today", "not done\ndue on today\nsort by priority", work)
		section("Upcoming", "not done\ndue after today\nsort by due, priority\nlimit 30", work)
		section("No due date", "not done\nno due date\nsort by path\nlimit 100", work)
		section("Lists", "not done\ngroup by note", lists)
		section("Recently completed", "done\nsort by done\nlimit 15", work)
	} else {
		var lines []string
		switch statusFilter {
		case "done":
			lines = append(lines, "done")
		case "all", "":
		default: // "open" and anything unrecognized show only open tasks
			lines = append(lines, "not done")
		}
		switch sortKey {
		case "due", "priority", "path", "description", "done", "scheduled":
			lines = append(lines, "sort by "+sortKey)
		}
		switch groupKey {
		case "due", "path", "priority", "status", "folder", "note", "file":
			lines = append(lines, "group by "+groupKey)
		}
		q := tasks.ParseQuery(strings.Join(lines, "\n"))
		if q.Err() != nil {
			http.Error(w, q.Err().Error(), http.StatusBadRequest)
			return
		}
		groups := q.Run(all)
		total := 0
		for _, g := range groups {
			total += len(g.Tasks)
		}
		b.WriteString(`<p class="muted">` + itoa(total) + ` tasks</p>`)
		b.WriteString(tasks.RenderHTMLWithOptions(groups, s.base(), tasks.RenderOptions{Boards: boardNames, Selectable: true}))
	}

	s.renderPage(w, pageData{
		SiteName:    s.cfg.SiteName,
		Base:        s.base(),
		Title:       "Tasks",
		HTML:        template.HTML(b.String()),
		Breadcrumbs: []crumb{{Name: "Home", URL: s.base()}},
		Tree:        s.tree.Load(),
		Slug:        "tasks",
	})
}

func (s *Server) handleTasksTriagePage(w http.ResponseWriter, r *http.Request) {
	all, err := s.db.AllTasks()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	showAll := r.URL.Query().Get("scope") == "all"
	opts := taskapi.TriageOptions{IncludeBacklog: showAll, IncludeIgnored: showAll}
	candidates := taskapi.TriageCandidates(all, opts)
	selectedPath := taskapi.SelectedTriagePath(candidates, r.URL.Query().Get("path"))
	opts.Contexts, opts.Versions = taskapi.LoadTriageContexts(s.cfg.Vault, candidates, selectedPath)
	html := taskapi.RenderTriage(all, selectedPath, opts, s.base())
	s.renderPage(w, pageData{
		SiteName:    s.cfg.SiteName,
		Base:        s.base(),
		Title:       "Task triage",
		HTML:        template.HTML(html),
		Breadcrumbs: []crumb{{Name: "Home", URL: s.base()}, {Name: "Tasks", URL: s.base() + "tasks"}},
		Tree:        s.tree.Load(),
		Slug:        "tasks/triage",
	})
}

// boardNames lists kanban boards for the move-to-board controls, empty when
// kanban is disabled. It must stay lock-free: the renderer calls it during
// reindex, which can run while a board lock is already held (see
// board.Backend.BoardNames).
func (s *Server) boardNames() []string {
	if s.kanban == nil {
		return nil
	}
	return s.kanban.BoardNames()
}

// tasksToolbar renders the status/sort/group controls as plain links. An
// active chip links to the same view with its own dimension cleared, so
// clicking it again toggles that filter off.
func (s *Server) tasksToolbar(status, sortKey, group string, withLists bool) string {
	var b strings.Builder
	link := func(label, st, so, gr string, active bool) {
		s.toolbarChip(&b, label, st, so, gr, withLists, active)
	}
	toggle := func(current, k string) string {
		if current == k {
			return ""
		}
		return k
	}
	b.WriteString(`<div class="tasks-toolbar"><span class="eyebrow">Show</span>`)
	link("Dashboard", "", "", "", status == "" && sortKey == "" && group == "")
	link("Open", toggle(status, "open"), sortKey, group, status == "open")
	link("Done", toggle(status, "done"), sortKey, group, status == "done")
	link("All", toggle(status, "all"), sortKey, group, status == "all")
	s.toolbarChip(&b, "Lists", status, sortKey, group, !withLists, withLists)
	b.WriteString(`<a class="chip triage-chip" href="` + template.HTMLEscapeString(s.base()+"tasks/triage") + `">Triage no dates</a>`)
	b.WriteString(`<span class="eyebrow">Sort</span>`)
	for _, k := range []string{"due", "priority", "path", "description"} {
		st := status
		if st == "" {
			st = "open"
		}
		link(k, st, toggle(sortKey, k), group, sortKey == k)
	}
	b.WriteString(`<span class="eyebrow">Group</span>`)
	for _, k := range []string{"note", "folder", "priority", "status"} {
		st := status
		if st == "" {
			st = "open"
		}
		link(k, st, sortKey, toggle(group, k), group == k)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// toolbarChip writes one toolbar link for the given view. Every chip carries the
// Lists setting, so turning lists on survives changes of status, sort and group.
func (s *Server) toolbarChip(b *strings.Builder, label, st, so, gr string, withLists, active bool) {
	cls := "chip"
	if active {
		cls = "chip active"
	}
	params := []string{}
	if st != "" {
		params = append(params, "status="+st)
	}
	if so != "" {
		params = append(params, "sort="+so)
	}
	if gr != "" {
		params = append(params, "group="+gr)
	}
	if withLists {
		params = append(params, "lists=1")
	}
	href := s.base() + "tasks"
	if len(params) > 0 {
		href += "?" + strings.Join(params, "&")
	}
	title := ""
	if label == "Lists" {
		title = ` title="Show checkboxes from notes marked tasks: list, such as reading lists and watchlists"`
	}
	b.WriteString(`<a class="` + cls + `" href="` + template.HTMLEscapeString(href) + `"` + title + `>` +
		template.HTMLEscapeString(label) + `</a>`)
}

// handleTasksAPI executes a tasks query (newline- or semicolon-separated
// instructions) and returns grouped JSON.
func (s *Server) handleTasksAPI(w http.ResponseWriter, r *http.Request) {
	// Go's query parser drops parameters containing raw semicolons, which
	// are natural in "a;b;c" instruction lists — parse around that.
	rawQuery := strings.ReplaceAll(r.URL.RawQuery, ";", "%3B")
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	queryText := strings.ReplaceAll(values.Get("query"), ";", "\n")
	q := tasks.ParseQuery(queryText)
	if q.Err() != nil {
		http.Error(w, q.Err().Error(), http.StatusBadRequest)
		return
	}
	all, err := s.db.AllTasks()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.writeJSON(w, q.Run(all))
}
