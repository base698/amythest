package apiclient

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStrandViewerOptIn(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/notes/kanban/api/login" && r.Method == "POST" {
			http.SetCookie(w, &http.Cookie{Name: "amythest_kanban_session", Value: "test-session", Path: "/"})
			json.NewEncoder(w).Encode(map[string]string{"user": "owner", "csrf": "csrf-token"})
			return
		}
		if r.URL.Path == "/notes/kanban/api/session" && r.Method == "GET" {
			json.NewEncoder(w).Encode(map[string]string{"user": "owner", "csrf": "csrf-token"})
			return
		}
		if r.URL.Path != "/notes/kanban/api/strand" || r.Method != "GET" || r.Header.Get("Cookie") != "amythest_kanban_session=test-session" {
			t.Error("unexpected request")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Query().Get("project") {
		case "":
			w.Write([]byte(`["Build & test"]`))
		case "Build & test":
			w.Write([]byte(`{"base":"https://unexpected.invalid","project":"Build & test","nodes":[{"id":"item","title":"Draft","description":"private","card":{"board":"demo","id":"card","comments":[{"author":"writer","body":"note"}]},"session":"secret","outputs":[{"path":"report.md","target":"file:///private"}]}]}`))
		case "Board":
			base := "http://" + r.Host + "/notes/kanban"
			link := func(id string) string {
				return "[Review](" + base + "/_strand?project=Board&view=graph&bead=" + id + ")"
			}
			required := "**Requires** " + link("a") + " · " + link("other")
			w.Write([]byte(`{"project":"Board","nodes":[
				{"id":"b","description":"` + required + `","card":{"board":"one","id":"two"}},
				{"id":"other","card":{"board":"two","id":"four"}},
				{"id":"a","card":{"board":"one","id":"one"}},
				{"id":"c","description":"` + required + `","card":{"board":"one","id":"three"},"dependencies":[{"type":"blocks","depends_on_id":"b"}]},
				{"id":"native","description":"` + required + `"}]}`))
		case "redirect":
			http.Redirect(w, r, "/should-never-be-requested", http.StatusTemporaryRedirect)
		default:
			w.Write([]byte(`{"project":"other","nodes":[]}`))
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	t.Setenv("AMYTHEST_ENDPOINT", "")
	t.Setenv("KANBAN_USERNAME", "owner")
	t.Setenv("KANBAN_PASSWORD", "test")
	t.Setenv("KANBAN_SESSION_FILE", filepath.Join(dir, "test.json"))
	path := filepath.Join(dir, "cli.yaml")
	load := func(extra string) Config {
		if err := os.WriteFile(path, []byte("endpoint: "+server.URL+"/notes\n"+extra), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig([]string{"-config", path})
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	ctx := context.Background()
	for _, s := range []string{"", "strand:\n  viewer: local\n"} {
		view, err := StrandViewer(ctx, load(s), "")
		if err != nil || view.Viewer != "local" || calls.Load() != 0 {
			t.Fatal("local viewer contacted a service")
		}
	}
	if _, err := StrandViewer(ctx, load("strand:\n  viewer: unknown\n"), ""); err == nil {
		t.Fatal("accepted an invalid viewer")
	}
	cfg := load("strand:\n  viewer: amythest\n")
	first, err := StrandViewer(ctx, cfg, "")
	if err != nil || len(first.Projects) != 1 {
		t.Fatal(err)
	}
	data, err := StrandViewer(ctx, cfg, first.Projects[0])
	if err != nil || data.Base != server.URL+"/notes/kanban" || len(data.Nodes) != 1 || data.Nodes[0].Outputs[0].Path != "report.md" {
		t.Fatal("invalid server read", err)
	}
	buf, _ := json.Marshal(data)
	for _, forbidden := range []string{"private", "secret", "unexpected.invalid", "test-session", "csrf-token", "owner"} {
		if strings.Contains(string(buf), forbidden) {
			t.Fatal("unexpected viewer data")
		}
	}
	detail, err := ReadStrand(ctx, cfg, first.Projects[0], "item")
	if err != nil || detail.Bead == nil || detail.Bead.Description != "private" || detail.Bead.Card == nil ||
		detail.Bead.Card.Board != "demo" || len(detail.Bead.Card.Comments) != 1 || detail.Bead.Card.Comments[0].Body != "note" || len(detail.Nodes) != 0 {
		t.Fatal("invalid detail", err)
	}
	for _, project := range []string{"", "wrong project", first.Projects[0]} {
		if _, err := ReadStrand(ctx, cfg, project, "missing"); err == nil {
			t.Fatal("accepted missing bead")
		}
	}
	for _, val := range []string{"redirect", "wrong project"} {
		if _, err := StrandViewer(ctx, cfg, val); err == nil {
			t.Fatal("accepted unexpected source")
		}
	}
	board, err := StrandViewer(ctx, cfg, "Board")
	if err != nil || len(board.Nodes) != 5 || len(board.Nodes[0].Dependencies) != 1 ||
		board.Nodes[0].Dependencies[0].Target != "a" || board.Nodes[0].Card.ID != "two" ||
		len(board.Nodes[3].Dependencies) != 1 || board.Nodes[3].Dependencies[0].Target != "b" ||
		len(board.Nodes[4].Dependencies) != 0 {
		t.Fatal("unexpected board dependencies", err, board.Nodes)
	}
	detail, err = ReadStrand(ctx, cfg, "Board", "b")
	if err != nil || len(detail.Bead.Dependencies) != 1 || detail.Bead.Dependencies[0].Target != "a" {
		t.Fatal("bead differs from graph", err, detail.Bead)
	}
	for _, base := range []string{"http://example.invalid", "https://user:pass@example.invalid", "https://example.invalid?key=value", "file:///tmp"} {
		cfg.Endpoint = base
		if _, err := StrandViewer(ctx, cfg, ""); err == nil {
			t.Fatal("accepted unsafe endpoint")
		}
	}
}

func TestStrandKeys(t *testing.T) {
	var status, logins atomic.Int32
	var user atomic.Value
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kanban/api/strand":
			if project := r.URL.Query().Get("project"); project != "" {
				json.NewEncoder(w).Encode(map[string]any{"project": project, "nodes": []any{}})
				return
			}
			w.Write([]byte(`["First","Second"]`))
		case "/kanban/api/session":
			// Reject the old session once, as when it expires between reads.
			if code := status.Swap(0); code != 0 {
				w.WriteHeader(int(code))
				return
			}
			json.NewEncoder(w).Encode(map[string]string{"user": user.Load().(string), "csrf": "csrf"})
		case "/kanban/api/login":
			logins.Add(1)
			http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "renewed", Path: "/"})
			json.NewEncoder(w).Encode(map[string]string{"user": "other", "csrf": "csrf"})
		default:
			t.Error("unexpected request")
		}
	})
	first, second := httptest.NewServer(handler), httptest.NewServer(handler)
	defer first.Close()
	defer second.Close()
	t.Setenv("KANBAN_USERNAME", "configured")
	t.Setenv("KANBAN_PASSWORD", "test")
	read := func(srv *httptest.Server, account, project string) map[string]string {
		t.Helper()
		user.Store(account)
		cfg := Config{Endpoint: srv.URL, SessionFile: filepath.Join(t.TempDir(), "session.json"), Strand: StrandConfig{Viewer: "amythest"}}
		if _, err := New(cfg).storeSession(sessionCookie+"=test", "csrf"); err != nil {
			t.Fatal(err)
		}
		view, err := ReadStrand(t.Context(), cfg, project, "")
		if err != nil || (project == "" && len(view.Projects) != 2) || (project != "" && view.Nodes == nil) {
			t.Fatal("missing data", err)
		}
		return view.Keys
	}
	list := read(first, "one", "")
	seen := map[string]bool{}
	for _, keys := range []map[string]string{list, read(first, "two", ""), read(second, "one", "")} {
		for _, project := range []string{"First", "Second"} {
			if key := keys[project]; len(key) != 32 || seen[key] {
				t.Fatal("key does not separate endpoint, account and project")
			}
			seen[keys[project]] = true
		}
	}
	if one := read(first, "one", "Second"); len(one) != 1 || one["Second"] != list["Second"] {
		t.Fatal("project key differs from its list key")
	}
	// The data stays readable, but an unconfirmed account gets no cache key.
	for _, code := range []int32{http.StatusNotFound, http.StatusInternalServerError, http.StatusUnauthorized} {
		for _, project := range []string{"", "First"} {
			status.Store(code)
			if keys := read(first, "one", project); keys != nil {
				t.Fatal("issued a key for an unconfirmed account")
			}
		}
	}
	if logins.Load() != 2 || read(first, "", "") != nil {
		t.Fatal("unexpected sign-in or key")
	}
}

func TestReadStrandCanvases(t *testing.T) {
	const prefix = "/notes/kanban/api/strand"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Cookie") != "amythest_kanban_session=test" {
			t.Error("expected authenticated read")
			http.Error(w, "bad request", 400)
			return
		}
		q := r.URL.Query()
		project := q.Get("project")
		items := []map[string]any{{"id": "abcdefghijkl", "title": "Plan", "rev": 4, "url": "file:///untrusted"}}
		if project == "malformed" {
			items[0]["id"] = "last"
		}
		reply := map[string]any{"project": project}
		switch r.URL.Path {
		case prefix:
			if q.Get("canvases") == "item" {
				reply["items"], reply["board"], reply["card"], reply["bead"] = items, "demo", "c", "item"
				if project == "moved" {
					reply["board"] = "other"
				}
				break
			}
			n := map[string]any{"id": "item"}
			if project == "board" || project == "moved" {
				n["card"] = map[string]string{"board": "demo", "id": "c"}
			}
			reply["nodes"] = []map[string]any{n}
			if project == "library" || project == "library-stale" {
				reply["canvas_project_id"], reply["revision"] = "verified", "r1"
			}
		case prefix + "/edits":
			if strings.HasPrefix(project, "library") {
				t.Error("unexpected edit enrollment request")
			}
			if project == "unavailable" {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			reply["project_id"], reply["revision"], reply["nodes"] = "verified", "r1", []map[string]string{{"id": "item"}}
			if project == "snapshot" {
				http.NotFound(w, r)
				return
			}
		case prefix + "/canvas":
			if q.Get("project_id") != "verified" || q.Get("bead") != "item" {
				t.Error("wrong scope")
			}
			reply["project_id"], reply["revision"], reply["bead"], reply["items"] = "verified", "r1", "item", items
			if project == "stale" || project == "library-stale" {
				reply["revision"] = "r2"
			}
			if project == "unrelated" {
				reply["bead"] = "other"
			}
		default:
			t.Error("unexpected request")
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL + "/notes", SessionFile: filepath.Join(t.TempDir(), "session.json"), Strand: StrandConfig{Viewer: "amythest"}}
	if _, err := New(cfg).storeSession("amythest_kanban_session=test", "csrf"); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{"board", "enrolled", "library"} {
		got, err := ReadStrandCanvases(t.Context(), cfg, project, "item")
		if err != nil || got.Base != cfg.KanbanBase() || got.Project != project || got.Bead != "item" || len(got.Items) != 1 || got.Items[0].Rev != 4 {
			t.Fatal(got, err)
		}
	}
	if got, err := ReadStrandCanvases(t.Context(), cfg, "snapshot", "item"); err != nil || !got.Snapshot ||
		got.Project != "snapshot" || got.Bead != "item" || got.Items == nil || len(got.Items) != 0 {
		t.Fatal(got, err)
	}
	for _, project := range []string{"unavailable", "moved", "unrelated", "stale", "library-stale", "malformed"} {
		if _, err := ReadStrandCanvases(t.Context(), cfg, project, "item"); err == nil {
			t.Fatal(project)
		}
	}
}

func TestRemoteOnlyStrand(t *testing.T) {
	ctx := context.Background()
	cfg := Config{Strand: StrandConfig{RemoteOnly: true}}
	if _, err := ReadStrand(ctx, cfg, "", ""); err == nil {
		t.Fatal("fell back to local")
	}
	t.Setenv("KANBAN_USERNAME", "owner")
	t.Setenv("KANBAN_PASSWORD", "fixture")
	cfg.SessionFile = filepath.Join(t.TempDir(), "session")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kanban/api/login":
			http.SetCookie(w, &http.Cookie{Name: "amythest_kanban_session", Value: "fixture", Path: "/"})
			io.WriteString(w, `{"user":"owner","csrf":"example"}`)
		case "/kanban/api/session":
			io.WriteString(w, `{"user":"owner"}`)
		case "/kanban/api/strand":
			io.WriteString(w, `["A & B"]`)
		case "/kanban/api/strand/routes":
			if r.Method != "GET" || r.URL.Query().Get("project") != "A & B" {
				t.Error("wrong project or method")
			}
			io.WriteString(w, `{"project":"A & B","routes":[],"revision":"1","other":"private"}`)
		default:
			t.Error("unexpected route")
		}
	}))
	defer server.Close()
	cfg.Endpoint = server.URL
	cfg.Strand.Viewer = "amythest"
	cfg.Timeout = 3 * time.Second
	if v, err := ReadStrand(ctx, cfg, "", ""); err != nil || !v.RemoteOnly {
		t.Fatal(v, err)
	}
	if v, err := ReadStrandRoutes(ctx, cfg, "A & B"); err != nil || v.Project != "A & B" {
		t.Fatal(v, err)
	}
}

func TestStrandAreas(t *testing.T) {
	var homeStatus atomic.Int32
	var homeCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/kanban/api/strand":
			io.WriteString(w, `["Board","Child","Unsorted"]`)
		case "/kanban/api/session":
			io.WriteString(w, `{"user":"owner"}`)
		case "/kanban/api/strand/home":
			homeCalls.Add(1)
			if status := homeStatus.Load(); status != 0 && r.Header.Get("Cookie") == sessionCookie+"=initial" {
				w.WriteHeader(int(status))
				return
			}
			io.WriteString(w, `{"pins":["x"],"areas":[
				{"name":"Library","items":[{"key":"n","title":"Read","placement":"followup","links":[{"note":"secret"},{"project":"Board"}]}]},
				{"name":"Build","board":"demo","items":[{"key":"x","title":"Launch","summary":"secret","workspace":"secret","links":[{"project":"Child"},{"project":"Child"},{"project":"secret"},{"url":"https://secret"}]}]}
			]}`)
		case "/kanban/api/strand?bindings":
			io.WriteString(w, `{"Board":"demo"}`)
		case "/kanban/api/login":
			http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "different"})
			io.WriteString(w, `{"user":"different","csrf":"csrf"}`)
		default:
			t.Error("unexpected request", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("KANBAN_USERNAME", "owner")
	t.Setenv("KANBAN_PASSWORD", "test")
	cfg := Config{Endpoint: server.URL, SessionFile: filepath.Join(t.TempDir(), "session.json"), Strand: StrandConfig{Viewer: "amythest"}}
	if _, err := New(cfg).storeSession(sessionCookie+"=initial", "csrf"); err != nil {
		t.Fatal(err)
	}
	if v, err := StrandViewer(t.Context(), cfg, ""); err != nil || len(v.Areas) != 0 || homeCalls.Load() != 0 {
		t.Fatal("ordinary catalog fetched private preferences", err)
	}
	v, err := ReadStrandAreas(t.Context(), cfg)
	if err != nil || len(v.Areas) != 2 {
		t.Fatal(v, err)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "secret") || len(v.Areas[0].Projects) != 0 || v.Areas[0].Items[0].Placement != "followup" ||
		strings.Join(v.Areas[1].Projects, ",") != "Board,Child" || !v.Areas[1].Items[0].Pinned || len(v.Projects) != 3 {
		t.Fatal(string(raw))
	}
	for _, code := range []int32{404, 401} {
		homeStatus.Store(code)
		if v, err := ReadStrandAreas(t.Context(), cfg); err != nil || len(v.Areas) != 0 || len(v.Projects) != 3 {
			t.Fatal("expected only the original catalog after missing home or changed session", v, err)
		}
	}
}
