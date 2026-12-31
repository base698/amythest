package server

import (
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/tasks"
)

func TestRenderPageStatusBuffersTemplateBeforeWriting(t *testing.T) {
	tmpl := template.Must(template.New("base.html").Parse(`{{define "base.html"}}{{.Title}}{{end}}`))
	s := &Server{tmpl: tmpl}
	rec := httptest.NewRecorder()

	s.renderPageStatus(rec, http.StatusNotFound, pageData{Title: "missing"})

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if got := rec.Body.String(); got != "missing" {
		t.Fatalf("body = %q, want %q", got, "missing")
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
}

func TestHandleNoteRendersReadOnlyFrontmatterSafely(t *testing.T) {
	root := t.TempDir()
	content := []byte("---\nstatus: active\ntasks: false\ncaption: '<script>alert(1)</script>'\n---\n# Project\n")
	if err := os.WriteFile(filepath.Join(root, "Project.md"), content, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := New(config.Config{Vault: root, DataDir: t.TempDir(), BaseURL: "/"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	rec := httptest.NewRecorder()
	s.handleNote(rec, httptest.NewRequest(http.MethodGet, "/Project", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `class="note-properties"`) {
		t.Fatalf("frontmatter block missing: status=%d body=%s", rec.Code, body)
	}
	if !strings.Contains(body, ">tasks<") || !strings.Contains(body, ">false<") {
		t.Fatalf("typed false property missing: %s", body)
	}
	if strings.Contains(body, "<script>alert(1)</script>") || !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("property value was not HTML-escaped: %s", body)
	}
	if strings.Index(body, ">caption<") > strings.Index(body, ">status<") {
		t.Fatalf("properties are not in deterministic key order: %s", body)
	}
}

func TestHandleNoteWithoutFrontmatterRendersNoPropertiesBlock(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Plain.md"), []byte("# Plain\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := New(config.Config{Vault: root, DataDir: t.TempDir(), BaseURL: "/"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rec := httptest.NewRecorder()
	s.handleNote(rec, httptest.NewRequest(http.MethodGet, "/Plain", nil))
	if strings.Contains(rec.Body.String(), `class="note-properties"`) {
		t.Fatalf("plain note rendered a properties affordance: %s", rec.Body.String())
	}
}

func TestHandleNoteRefreshesAfterOutOfBandEdit(t *testing.T) {
	root := t.TempDir()
	notePath := filepath.Join(root, "Project.md")
	orig := []byte("# Project\n\n- [ ] Ship release\n")
	if err := os.WriteFile(notePath, orig, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := New(config.Config{Vault: root, DataDir: t.TempDir(), BaseURL: "/notes/"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	get := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.handleNote(rec, httptest.NewRequest(http.MethodGet, "/Project", nil))
		return rec
	}
	if rec := get(); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tasks.FileVersion(orig)) {
		t.Fatalf("initial page: status=%d, missing version %s", rec.Code, tasks.FileVersion(orig))
	}

	// An out-of-band edit (git pull, iCloud sync) must be visible on the next
	// request — the embedded task version is what mutations validate against.
	edited := []byte("# Project\n\n- [ ] Ship release now\n")
	if err := os.WriteFile(notePath, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := get(); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tasks.FileVersion(edited)) {
		t.Fatalf("page after out-of-band edit: status=%d, still serving stale task version", rec.Code)
	}

	if err := os.Remove(notePath); err != nil {
		t.Fatal(err)
	}
	if rec := get(); rec.Code != http.StatusNotFound {
		t.Fatalf("deleted note: status=%d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestRenderPageStatusReturnsCleanTemplateError(t *testing.T) {
	tmpl := template.Must(template.New("base.html").Funcs(template.FuncMap{
		"fail": func() (string, error) { return "", errors.New("boom") },
	}).Parse(`{{define "base.html"}}prefix{{fail}}{{end}}`))
	s := &Server{tmpl: tmpl}
	rec := httptest.NewRecorder()

	s.renderPageStatus(rec, http.StatusNotFound, pageData{})

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if got := rec.Body.String(); got == "prefix" {
		t.Fatalf("partial template output leaked: %q", got)
	}
}

func TestBuildTreeGroupsDailyNotesByMonth(t *testing.T) {
	root := t.TempDir()
	daily := filepath.Join(root, "Daily Notes")
	if err := os.MkdirAll(daily, 0o755); err != nil {
		t.Fatal(err)
	}
	// 15 day-notes across two months plus one non-dated note.
	for day := 1; day <= 10; day++ {
		os.WriteFile(filepath.Join(daily, fmt.Sprintf("2026-08-%02d.md", day)), []byte("x"), 0o644)
	}
	for day := 1; day <= 5; day++ {
		os.WriteFile(filepath.Join(daily, fmt.Sprintf("2026-07-%02d.md", day)), []byte("x"), 0o644)
	}
	os.WriteFile(filepath.Join(daily, "Template.md"), []byte("x"), 0o644)

	s, err := New(config.Config{Vault: root, DataDir: t.TempDir(), BaseURL: "/"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tree := s.tree.Load()
	var dailyNode *treeNode
	for _, c := range tree.Children {
		if c.Name == "Daily Notes" {
			dailyNode = c
		}
	}
	if dailyNode == nil {
		t.Fatal("Daily Notes folder missing")
	}
	// Template stays flat; months are dirs, newest first; days newest first.
	var names []string
	for _, c := range dailyNode.Children {
		names = append(names, c.Name)
	}
	if len(names) != 3 || names[0] != "Template" || names[1] != "2026-08" || names[2] != "2026-07" {
		t.Fatalf("children = %v", names)
	}
	aug := dailyNode.Children[1]
	if !aug.IsDir || len(aug.Children) != 10 || aug.Children[0].Name != "2026-08-10" {
		t.Fatalf("august = %+v first=%v", len(aug.Children), aug.Children[0].Name)
	}
}

func TestNotesStrandNavigation(t *testing.T) {
	for _, name := range []string{"KANBAN_USERNAME", "KANBAN_PASSWORD", "KANBAN_SESSION_SECRET", "AMYTHEST_USERNAME", "AMYTHEST_PASSWORD", "AMYTHEST_SESSION_SECRET", "AMYTHEST_STRAND_VIEWS", "AMYTHEST_STRAND_BOARDS"} {
		t.Setenv(name, "")
	}
	for _, base := range []string{"/", "/notes/"} {
		t.Run(base, func(t *testing.T) {
			t.Setenv("AMYTHEST_USERNAME", "owner")
			t.Setenv("AMYTHEST_PASSWORD", "test password")
			t.Setenv("AMYTHEST_SESSION_SECRET", "01234567890123456789012345678901")
			s := hardenedServer(t, func(c *config.Config) {
				c.BaseURL = base
				c.AuthMode = "private"
				c.AuthPublicURL = "https://example.test" + base
			})
			token, _, err := s.kanbanAuth.NewSession(time.Now())
			if err != nil {
				t.Fatal(err)
			}
			get := func(path string) string {
				t.Helper()
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: token})
				w := httptest.NewRecorder()
				s.ServeHTTP(w, req)
				if w.Code != 200 {
					t.Fatalf("%s: status %d", path, w.Code)
				}
				return w.Body.String()
			}
			note := get("/Note")
			if !strings.Contains(get("/notes"), `class="note-content"`) {
				t.Error("missing Notes landing page")
			}
			for _, want := range []string{
				`href="` + base + `">Now</a>`, `href="` + base + `?tab=browse">Browse</a>`,
				`href="` + base + `?tab=agents">Agents</a>`,
				`href="` + base + `strand/focus">Focus</a>`, `href="` + base + `notes" aria-current="page">Notes</a>`,
				`href="` + base + `canvas/">Canvas</a>`, `popovertarget="amy-menu"`,
				`href="` + base + `settings/access">Access</a>`, `id="search-open"`,
				`id="theme-mode"`, `id="theme-select"`, `<option value="omarchy">`,
			} {
				if strings.Count(note, want) != 1 {
					t.Errorf("expected one %s", want)
				}
			}
			_, rest, _ := strings.Cut(note, `aria-label="Sections">`)
			local, _, _ := strings.Cut(rest, "</nav>")
			if strings.Count(local, "<a ") != 3 || !strings.Contains(local, ">Tasks<") || !strings.Contains(local, ">Bases<") || !strings.Contains(local, ">Share<") || strings.Contains(note, ">Data</a>") || strings.Contains(note, ">Strand</a>") {
				t.Errorf("unexpected Notes navigation %s", local)
			}
			for _, path := range []string{"/", "/strand", "/strand/", "/strand/?project=Demo&view=graph", "/strand/boards/demo/task", "/strand/focus"} {
				body := get(path)
				if !strings.Contains(body, "<title>Strand — Amythest</title>") || !strings.Contains(body, `src="`+base+`kanban/main.js"`) {
					t.Errorf("missing Strand shell or wrong bundle path at %s", path)
				}
			}
			if !strings.Contains(get("/kanban/demo"), "<title>Strand — Amythest</title>") {
				t.Error("legacy board bookmark lost")
			}
			w := httptest.NewRecorder()
			s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/strand/", nil))
			if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), base+"login?") {
				t.Errorf("missing private login redirect, got %d", w.Code)
			}
		})
	}
	s := hardenedServer(t, nil)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/Note", nil))
	menu, _, _ := strings.Cut(w.Body.String(), "</header>")
	if !strings.Contains(menu, `id="theme-select"`) || strings.Contains(menu, "settings/access") {
		t.Error("public Notes must have theme settings without account controls")
	}
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), ">Strand</a>") || strings.Contains(w.Body.String(), ">Kanban</a>") {
		t.Error("wrong navigation while boards are disabled")
	}
}
