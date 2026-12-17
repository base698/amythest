package apiclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand/routing"
)

// The server is trusted for access, but a mismatched or inconsistent response
// must not be shown as a verified selection.
func TestWorkspaceStrandResponse(t *testing.T) {
	const valid = `{"spaces":[{"space":{"machine":"desk","id":"studio"},"online":true},{"space":{"machine":"lab","id":"studio"},"online":false}],
"projects":[{"alias":"view","project_id":"demo"}],
"view":{"revision":"r1","space":{"machine":"desk","id":"studio"},
"graphs":[{"graph":{"project_id":"demo","bead":"wg-1"},"title":"Compiler","available":true,"paired":true,"pinned":false,"launch":false,"recent":1,"stale":false}],
"current":{"graph":{"project_id":"demo","bead":"wg-1"},"bead":{"project_id":"demo","bead":"wg-2"},"draft":"note","beads":[{"ref":{"project_id":"demo","bead":"wg-2"},"title":"Task"}]},
"spaces":[{"space":{"machine":"desk","id":"studio"},"online":true},{"space":{"machine":"lab","id":"studio"},"online":false}]}}`
	body, redirect := valid, false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kanban/api/login":
			http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "test-session", Path: "/"})
			json.NewEncoder(w).Encode(map[string]string{"user": "owner", "csrf": "csrf-token"})
		case "/kanban/api/session":
			json.NewEncoder(w).Encode(map[string]string{"user": "owner"})
		case "/kanban/api/strand":
			w.Write([]byte(`["view"]`))
		case "/kanban/api/strand/picker":
			if r.Method != http.MethodGet || r.Header.Get("X-CSRF-Token") != "csrf-token" || r.Header.Get("Cookie") != sessionCookie+"=test-session" || r.Header.Get("Authorization") != "" {
				t.Error("unexpected picker request", r.Method, r.Header)
			}
			if redirect {
				http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
				return
			}
			w.Write([]byte(body))
		default:
			t.Error("unexpected request", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	t.Setenv("KANBAN_USERNAME", "owner")
	t.Setenv("KANBAN_PASSWORD", "test")
	cfg := Config{Endpoint: server.URL, SessionFile: filepath.Join(t.TempDir(), "session.json"), Strand: StrandConfig{Viewer: "amythest"}}
	desk, lab := routing.Space{Machine: "desk", ID: "studio"}, routing.Space{Machine: "lab", ID: "studio"}
	for _, space := range []*routing.Space{nil, &desk} {
		got, err := ReadWorkspaceStrand(t.Context(), cfg, space)
		graph, bead, ok := got.Selection()
		if err != nil || !ok || graph.Title != "Compiler" || bead.Ref.Bead != "wg-2" || got.View.Current.Draft != "note" ||
			got.Link() != server.URL+"/kanban/_strand?bead=wg-2&project=view&scope=wg-1&view=graph" {
			t.Fatal(got, err)
		}
	}
	reject := func(name string, space *routing.Space) {
		t.Helper()
		if got, err := ReadWorkspaceStrand(t.Context(), cfg, space); err == nil || got.View != nil || strings.Contains(err.Error(), "note") {
			t.Errorf("accepted %s: %v, %v", name, got, err)
		}
	}
	reject("another workspace", &lab)
	reject("an invalid workspace", &routing.Space{Machine: "desk"})
	for name, edit := range map[string][2]string{
		"unlisted alias":      {`"alias":"view"`, `"alias":"other"`},
		"unknown project":     {`"project_id":"demo"}],`, `"project_id":"elsewhere"}],`},
		"no revision":         {`"revision":"r1"`, `"revision":""`},
		"unpaired selection":  {`"paired":true`, `"paired":false`},
		"missing graph":       {`"available":true`, `"available":false`},
		"draft on moved bead": {`"stale":false`, `"stale":true`},
		"repeated child":      {`"beads":[`, `"beads":[{"ref":{"project_id":"demo","bead":"wg-2"},"title":"Duplicate"},`},
		"bead not in graph":   {`"beads":[{"ref":{"project_id":"demo","bead":"wg-2"}`, `"beads":[{"ref":{"project_id":"demo","bead":"wg-3"}`},
		"cross-project bead":  {`"bead":{"project_id":"demo"`, `"bead":{"project_id":"other"`},
		"unknown space":       {`"view":{"revision":"r1","space":{"machine":"desk"`, `"view":{"revision":"r1","space":{"machine":"other"`},
		"repeated space":      {`{"spaces":[{"space":{"machine":"desk"`, `{"spaces":[{"space":{"machine":"lab"`},
		"not JSON":            {`{"spaces"`, `<html>`},
	} {
		if body = strings.Replace(valid, edit[0], edit[1], 1); body == valid {
			t.Fatal("no change for", name)
		}
		reject(name, nil)
	}
	body = `{"spaces":[],"projects":[]}`
	reject("an empty catalog", nil)
	body, redirect = valid, true
	reject("a redirect", nil)
}
