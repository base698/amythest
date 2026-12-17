package server

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/config"
)

const strandURL = "/kanban/api/strand"

func strandFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path+".new", []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

func strandRequest(t *testing.T, s *Server) func(method, query string) *httptest.ResponseRecorder {
	t.Helper()
	token, session, err := s.kanbanAuth.NewSession(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return func(method, query string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, strandURL+query, nil)
		r.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: token})
		r.Header.Set("X-CSRF-Token", session.CSRF)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
}

func TestStrandViewsPrivateOptIn(t *testing.T) {
	t.Setenv("KANBAN_ROOT", t.TempDir())
	path := filepath.Join(t.TempDir(), "private.jsonl")
	const input = `{"id":"wg-a","title":"Private root","external_ref":"amythest:card:k_1"}
{"id":"wg-b","parent":"wg-a","title":"Private child"}`
	strandFixture(t, path, input)
	t.Setenv("AMYTHEST_STRAND_SNAPSHOT", path)
	for _, raw := range []string{"", "{", `{"wg":"relative.jsonl"}`} {
		t.Setenv("AMYTHEST_STRAND_VIEWS", raw)
		read := strandRequest(t, privateTestServer(t))
		for _, q := range []string{"", "?project=wg", "?card=k_1"} {
			if w := read("GET", q); w.Code != 404 || strings.Contains(w.Body.String(), "Private") {
				t.Fatalf("counts-only source leaked: %d %s", w.Code, w.Body)
			}
		}
	}
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"wg":"`+path+`"}`)
	off := hardenedServer(t, func(c *config.Config) { c.AuthMode = "off" })
	if w := strandRequest(t, off)("GET", "?project=wg"); w.Code != 404 {
		t.Fatal("mounted outside private mode", w.Code)
	}
}

func TestStrandViewsSessionAndProjection(t *testing.T) {
	t.Setenv("KANBAN_ROOT", t.TempDir())
	t.Setenv("AMYTHEST_STRAND_SNAPSHOT", "")
	dir := t.TempDir()
	wg, gt := filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "b.jsonl")
	const data = `{"id":"wg-root","title":"Launch","issue_type":"epic","status":"open","metadata":{"workgraph":{"id":"legacy","controller":{"id":"secret-session"}}}}
{"id":"wg-inner","issue_type":"epic","status":"open","metadata":{"workgraph":{"parentId":"legacy"}}}
{"id":"wg-one","title":"Verify","issue_type":"task","status":"open","external_ref":"amythest:card:k_1","dependencies":[{"type":"parent-child","depends_on_id":"wg-inner"},{"type":"blocks","depends_on_id":"wg-other"},{"type":"discovered-from","depends_on_id":"external:other"}]}
{"id":"wg-other","issue_type":"task","status":"in_progress"}`
	strandFixture(t, wg, data)
	strandFixture(t, gt, `{"id":"hq-one","title":"Gas Town"}`)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"wg":"`+wg+`","gt":"`+gt+`"}`)
	s := privateTestServer(t)
	read := strandRequest(t, s)
	for _, q := range []string{"", "?project=wg", "?card=k_1"} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest("GET", strandURL+q, nil))
		if w.Code != 401 {
			t.Fatal(w.Code, w.Body)
		}
	}
	// An authenticated reader credential does not substitute for a board session.
	token, _, err := s.kanbanAuth.CreateCredential("agent", "reader", time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest("GET", strandURL+"?project=wg", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	s.ServeHTTP(response, request)
	if response.Code != 403 {
		t.Fatalf("bearer accepted: %d", response.Code)
	}
	if w := read("GET", ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `["gt","wg"]` {
		t.Fatal(w.Code, w.Body)
	}
	if w := read("GET", "?project="+gt); w.Code != 404 {
		t.Fatal("accepted filename")
	}
	for _, method := range []string{"POST", "PATCH", "DELETE", "PUT"} {
		if w := read(method, "?project=wg"); w.Code != 405 || w.Header().Get("Allow") != "GET" {
			t.Fatal(method, w.Code)
		}
	}
	if w := read("GET", "?card=k_1"); !strings.Contains(w.Body.String(), `"bead":"wg-one"`) {
		t.Fatal(w.Body)
	}
	strandFixture(t, gt, `{"id":"hq-one","external_ref":"amythest:card:k_1"}`)
	if w := read("GET", "?card=k_1"); strings.TrimSpace(w.Body.String()) != "null" {
		t.Fatal("ambiguous link", w.Body)
	}
	for _, closed := range []bool{false, true} {
		if closed {
			strandFixture(t, wg, strings.Replace(data, "in_progress", "closed", 1))
		}
		w := read("GET", "?project=wg")
		var got strandapi.View
		if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Nodes) != 4 {
			t.Fatal(w.Code, w.Body)
		}
		for _, forbidden := range []string{dir, "secret-session", "external_ref", "k_1", "parent-child", "legacy", "hq-one"} {
			if strings.Contains(w.Body.String(), forbidden) {
				t.Fatal(forbidden, w.Body)
			}
		}
		a, b, c := got.Nodes[0], got.Nodes[1], got.Nodes[2]
		if b.Parent != a.ID || c.Parent != b.ID || a.ChildProgress.Total != 1 || c.Column != "ready" || c.Blocked == closed || len(c.Dependencies) != 2 {
			t.Fatal(got)
		}
	}
	strandFixture(t, wg, data+"\n{")
	if w := read("GET", "?project=wg"); w.Code != 503 || strings.Contains(w.Body.String(), dir) {
		t.Fatal(w.Code, w.Body)
	}
}

// Exercise unmodified bd against throwaway embedded projects only. Publish the
// list as standalone JSONL just as an offline exporter would.
func TestStrandViewsPlainBD(t *testing.T) {
	if testing.Short() {
		t.Skip("requires bd 1.4")
	}
	bd, err := exec.LookPath("bd")
	if err != nil {
		t.Skip("no bd")
	}
	t.Setenv("KANBAN_ROOT", t.TempDir())
	t.Setenv("AMYTHEST_STRAND_SNAPSHOT", "")
	path := filepath.Join(t.TempDir(), "snapshot.jsonl")
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"test":"`+path+`"}`)
	read := strandRequest(t, privateTestServer(t))
	for _, prefix := range []string{"wg", "gt", "hq"} {
		t.Run(prefix, func(t *testing.T) {
			dir, home := t.TempDir(), t.TempDir()
			run := func(args ...string) []byte {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, bd, append([]string{"--sandbox", "--json"}, args...)...)
				cmd.Dir = dir
				cmd.Env = []string{
					"PATH=" + os.Getenv("PATH"), "HOME=" + home, "DOLT_ROOT_PATH=" + home, "XDG_CONFIG_HOME=" + home,
					"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
					"BD_NO_REMOTE_ADOPT=1", "BEADS_NO_AUTO_UPDATE=1", "BD_NO_METRICS=1", "BD_NON_INTERACTIVE=1",
					"DOLT_DISABLE_VERSION_CHECK=1", "DOLT_DISABLE_VERSION_CHECKS=1", "DOLT_DISABLE_EVENT_FLUSH=1",
					"DO_NOT_TRACK=1", "BEADS_ACTOR=strand-test",
				}
				out, err := cmd.Output()
				if err != nil {
					if e, ok := err.(*exec.ExitError); ok {
						t.Fatalf("bd %s: %s", args[0], e.Stderr)
					}
					t.Fatal(err)
				}
				return out
			}
			if !bytes.Contains(run("version"), []byte(`"version": "1.4.`)) {
				t.Skip("requires bd 1.4")
			}
			run("init", "--prefix", prefix, "--skip-hooks", "--skip-agents", "--non-interactive")
			root, child := prefix+"-root", prefix+"-child"
			run("create", "--id="+root, "--type=epic", "--title=Fixture")
			run("create", "--id="+child, "--type=task", "--title=Before")
			run("update", child, "--parent="+root)
			for i, title := range []string{"Before", "After", "After"} {
				if i == 1 {
					run("update", child, "--title=After")
				}
				var rows []json.RawMessage
				if err := json.Unmarshal(run("list", "--all", "--limit=0"), &rows); err != nil {
					t.Fatal(err)
				}
				var buf bytes.Buffer
				for _, row := range rows {
					if err := json.NewEncoder(&buf).Encode(row); err != nil {
						t.Fatal(err)
					}
				}
				strandFixture(t, path, buf.String())
				w := read("GET", "?project=test")
				var got strandapi.View
				if json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Nodes) != 2 || got.Nodes[1].Parent != root || got.Nodes[1].Title != title {
					t.Fatal(w.Body)
				}
			}
		})
	}
}

func TestStrandViewHandoffsAndWaits(t *testing.T) {
	t.Setenv("KANBAN_ROOT", t.TempDir())
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	strandFixture(t, path, `{"id":"root","issue_type":"epic","status":"open","metadata":{"workgraph":{"id":"private-root","flows":[{"from":"workgraph:private-source","to":"workgraph:private-dest","gate":"approval","entry":"start"},{"from":"private-session","to":"private-next"}]}}}
{"id":"source","issue_type":"epic","status":"open","parent":"root","metadata":{"workgraph":{"id":"private-source"}}}
{"id":"dest","issue_type":"epic","status":"open","parent":"root","metadata":{"workgraph":{"id":"private-dest"}}}
{"id":"start","issue_type":"task","status":"open","parent":"dest","metadata":{"workgraph":{"member":{"id":"private-start"}}}}
{"id":"prior","issue_type":"task","status":"open","parent":"root","metadata":{"workgraph":{"member":{"id":"private-session"}}}}
{"id":"next","issue_type":"task","status":"open","parent":"root","metadata":{"workgraph":{"member":{"id":"private-next"}}},"dependencies":[{"type":"blocks","depends_on_id":"start"}]}`)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"Demo":"`+path+`"}`)
	w := strandRequest(t, privateTestServer(t))("GET", "?project=Demo")
	var v strandapi.View
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || strings.Contains(w.Body.String(), "private-") {
		t.Fatal("unexpected response or exposed metadata", w.Code)
	}
	nodes := map[string]strandapi.ViewNode{}
	for _, n := range v.Nodes {
		nodes[n.ID] = n
	}
	a, b := nodes["start"], nodes["next"]
	if !nodes["root"].Workgraph || !a.Blocked || len(a.Inputs) != 1 || a.Inputs[0] != "source" ||
		len(a.Waiting) != 1 || a.Waiting[0] != (strandapi.Wait{Kind: "approval", Bead: "source"}) {
		t.Fatal(a)
	}
	if !b.Blocked || len(b.Inputs) != 1 || b.Inputs[0] != "prior" || len(b.Waiting) != 2 ||
		b.Waiting[0] != (strandapi.Wait{Kind: "prerequisite", Bead: "start"}) || b.Waiting[1].Kind != "handoff" {
		t.Fatal(b)
	}
}

func TestStrandSessionLabelsOmitIdentities(t *testing.T) {
	t.Setenv("KANBAN_ROOT", t.TempDir())
	path := filepath.Join(t.TempDir(), "sessions.jsonl")
	strandFixture(t, path, `{"id":"wg-root","issue_type":"epic","metadata":{"workgraph":{"id":"demo","controller":{"id":"secret-1","provider":"Codex"}}}}
{"id":"wg-lead","parent":"wg-root","metadata":{"workgraph":{"member":{"id":"secret-1","provider":"Codex"}}}}
{"id":"wg-child","parent":"wg-root","issue_type":"epic","metadata":{"workgraph":{"id":"sub","controller":{"id":"secret-1"}}}}
{"id":"wg-other","parent":"wg-root","issue_type":"epic","metadata":{"workgraph":{"id":"other","controller":{"id":"secret-4"}}}}
{"id":"wg-x","parent":"wg-other","metadata":{"workgraph":{"member":{"id":"secret-4"}}}}
{"id":"wg-y","parent":"wg-other","metadata":{"workgraph":{"member":{"id":"secret-4"}}}}
{"id":"wg-worker","parent":"wg-root","metadata":{"workgraph":{"member":{"id":"secret-2","provider":"Claude","helper":true}}}}
{"id":"wg-custom","parent":"wg-root","metadata":{"workgraph":{"member":{"id":"secret-3","provider":"secret-name"}}}}`)
	t.Setenv("AMYTHEST_STRAND_VIEWS", `{"lab":"`+path+`"}`)
	w := strandRequest(t, privateTestServer(t))("GET", "?project=lab")
	if w.Code != 200 || strings.Contains(w.Body.String(), "secret") {
		t.Fatal("unsafe session projection", w.Code)
	}
	var view strandapi.View
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	byID := map[string]strandapi.ViewNode{}
	for _, n := range view.Nodes {
		byID[n.ID] = n
	}
	if len(view.Nodes) != 8 || byID["wg-lead"].Role != "Controller" || byID["wg-worker"].Role != "Helper" || byID["wg-worker"].Provider != "Claude" {
		t.Fatal("missing session labels")
	}
	if byID["wg-root"].ControllerBead != "wg-lead" || byID["wg-child"].ControllerBead != "wg-lead" ||
		byID["wg-other"].ControllerBead != "" || byID["wg-x"].Role != "" || byID["wg-y"].Role != "" {
		t.Fatal("expected exact controller bead or no match")
	}
}
