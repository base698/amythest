package apiclient

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestCanvasLinkChecksAccountTargetAndRevision(t *testing.T) {
	const id = "abcdefghijkl"
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "amythest_kanban_session=test" {
			t.Error("missing cookie")
		}
		project := r.URL.Query().Get("project")
		reply := map[string]any{"project": project}
		if r.Method == "POST" {
			if r.Header.Get("X-CSRF-Token") != "csrf" {
				t.Error("missing CSRF")
			}
			writes.Add(1)
		}
		switch r.URL.Path {
		case "/kanban/api/session":
			reply["user"] = "tester"
		case canvasPath(id, "/meta"):
			reply["id"], reply["rev"] = "abcdefghijkl", 4
		case "/kanban/api/strand":
			n := map[string]any{"id": "x", "column": "in_progress"}
			if project == "closed" {
				n["column"] = "done"
			}
			if project == "board" {
				n["card"] = map[string]string{"id": "card", "board": "desk"}
			}
			reply["nodes"] = []any{n}
			reply["canvas_project_id"], reply["revision"] = "library", "r1"
		case "/kanban/api/strand/canvas":
			if r.URL.Query().Get("project_id") != "library" || r.URL.Query().Get("bead") != "x" {
				t.Error("wrong binding")
			}
			reply["project_id"], reply["bead"], reply["revision"], reply["canEdit"] = "library", "x", "r1", project != "denied"
			if project == "stale" {
				reply["revision"] = "r2"
			}
			if project == "linked" {
				reply["items"] = []any{map[string]any{"id": id, "attached": true}}
			}
			if r.Method == "POST" {
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 4 || body["action"] != "link" || body["rev"] != float64(4) || body["revision"] != "r1" || body["id"] != id {
					t.Error(body)
				}
				reply["id"], reply["rev"] = id, 4
				if project == "wrong" {
					reply["bead"] = "different"
				}
			}
		case canvasPath(id, "/link"):
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["board"] != "desk" || body["card"] != "card" || body["expected"] == nil {
				t.Error(body)
			}
			reply["id"], reply["board"], reply["card"] = id, "desk", "card"
		default:
			t.Error("unexpected path", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(reply)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL, SessionFile: filepath.Join(t.TempDir(), "session.json"), Strand: StrandConfig{Viewer: "amythest"}}
	c := New(cfg)
	if _, err := c.storeSession("amythest_kanban_session=test", "csrf"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		project        string
		rev            int64
		success, write bool
	}{
		{"active", 4, true, true}, {"board", 4, true, true}, {"linked", 4, true, false}, {"closed", 4, false, false}, {"denied", 4, false, false},
		{"stale", 4, false, false}, {"account", 4, false, false}, {"active", 3, false, false}, {"wrong", 4, false, true},
	} {
		if _, err := c.ensureSession(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		key := strandKeys(t.Context(), c, tc.project)[tc.project]
		if tc.project == "account" {
			key += "!"
		}
		before := writes.Load()
		err := LinkCanvasToBead(t.Context(), cfg, key, tc.project, "x", id, tc.rev)
		if (err == nil) != tc.success || writes.Load() != before+map[bool]int32{true: 1}[tc.write] {
			t.Errorf("%+v: err %v writes %v", tc, err, writes.Load()-before)
		}
	}
}
