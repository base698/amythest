package apiclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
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
	for _, forbidden := range []string{"private", "secret", "unexpected.invalid", "test-session", "csrf-token"} {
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
	for _, base := range []string{"http://example.invalid", "https://user:pass@example.invalid", "https://example.invalid?key=value", "file:///tmp"} {
		cfg.Endpoint = base
		if _, err := StrandViewer(ctx, cfg, ""); err == nil {
			t.Fatal("accepted unsafe endpoint")
		}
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
		case prefix + "/edits":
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
			if project == "stale" {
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
	for _, project := range []string{"board", "enrolled"} {
		got, err := ReadStrandCanvases(t.Context(), cfg, project, "item")
		if err != nil || got.Base != cfg.KanbanBase() || got.Project != project || got.Bead != "item" || len(got.Items) != 1 || got.Items[0].Rev != 4 {
			t.Fatal(got, err)
		}
	}
	for _, project := range []string{"snapshot", "moved", "unrelated", "stale", "malformed"} {
		if _, err := ReadStrandCanvases(t.Context(), cfg, project, "item"); err == nil {
			t.Fatal(project)
		}
	}
}
