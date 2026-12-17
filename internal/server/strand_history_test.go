package server

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/config"
)

const historyQuery = "/history?project=desk&bead=wg-7"
const historySnapshot = `{"id":"wg-1","issue_type":"epic","metadata":{"workgraph":{"controller":{"id":"forged-session"}}}}
{"id":"wg-7","external_ref":"amythest:card:k_unrelated","metadata":{"workgraph":{"member":{"id":"forged-member","review":"https://example.invalid/secret"}}}}
{"id":"other"}
{"id":"view-only","external_ref":"amythest:card:wg-7"}`

const historyData = `{
 "project_id":"verified-id", "snapshot_sha256":"DIGEST",
 "beads":[
  {"id":"wg-1","graph_id":"root","controller":{"id":"codex:current","provider":"Codex","terminalKey":"private-pane","review":"private-review"},
   "prior_controllers":[{"id":"claude:prev","provider":"Claude"}]},
  {"id":"wg-7","parent":"wg-1","member":{"id":"claude:prev","provider":"Claude"}},
  {"id":"other"}
 ],
 "sessions":[{"session_id":"first","collector":"lab","agent":"claude","provider_ref":"prev","project":"Initial"},
             {"session_id":"resumed","collector":"lab","agent":"claude","provider_ref":"prev"}],
 "bindings":[
  {"id":"b","session_id":"first","version":1,"bead":{"project_id":"verified-id","bead":"wg-7"},"by":"owner"},
  {"id":"c","session_id":"first","version":2,"bead":{"project_id":"verified-id","bead":"other"},"by":"owner"},
  {"id":"d","session_id":"resumed","version":1,"bead":{"project_id":"verified-id","bead":"wg-7"},"by":"codex:current"}
 ],
 "runs":[
  {"run_id":"paused","session_id":"first","binding_id":"b","started_at":"2026-01-01T00:00:00Z",
   "route":{"session_id":"first","bead":{"project_id":"verified-id","bead":"wg-7"},"strand":{"project_id":"verified-id","bead":"wg-old"},
     "space":{"machine":"lab","id":"space-a"},"rule":"session"}},
  {"run_id":"paused","session_id":"first","binding_id":"b","finished_at":"2026-01-01T00:01:05Z","outcome":"interrupted"},
  {"run_id":"foreign-run","session_id":"first","binding_id":"c","outcome":"success"},
  {"run_id":"done","session_id":"resumed","binding_id":"d","outcome":"success"}
 ],
 "assignments":[{"session_id":"first","version":1,"project":"Changed"}],
 "evidence":[{"kind":"review","id":"3","run_id":"paused"},{"kind":"message","id":"hidden-other","run_id":"foreign-run"}],
 "suggested":[{"kind":"commit","id":"patch","run_id":"paused"}],
 "filings":[{"kind":"commit","id":"patch","run_id":"paused","by":"owner","version":1,"bead":{"project_id":"verified-id","bead":"wg-7"}}]
}`

func historyFixture(t *testing.T, snapshot, export string) (string, strandapi.HistorySource) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("KANBAN_ROOT", t.TempDir())
	view, source := filepath.Join(dir, "snapshot.jsonl"), filepath.Join(dir, "history.json")
	export = strings.ReplaceAll(export, "DIGEST", fmt.Sprintf("%x", sha256.Sum256([]byte(snapshot))))
	strandFixture(t, view, snapshot)
	strandFixture(t, source, export)
	src := strandapi.HistorySource{ProjectID: "verified-id", Path: source, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(export)))}
	t.Setenv("AMYTHEST_STRAND_SNAPSHOT", view)
	t.Setenv("AMYTHEST_STRAND_VIEWS", fmt.Sprintf(`{"desk":%q,"second":%q}`, view, view))
	configureHistory(t, src)
	return view, src
}

func configureHistory(t *testing.T, src strandapi.HistorySource) {
	t.Helper()
	b, err := json.Marshal(map[string]strandapi.HistorySource{"desk": src})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AMYTHEST_STRAND_HISTORY", string(b))
}

func TestStrandHistoryPrivateAndReadOnly(t *testing.T) {
	historyFixture(t, historySnapshot, historyData)
	s := privateTestServer(t)
	read := strandRequest(t, s)
	url := strandURL + historyQuery
	for _, kind := range []string{"", "reader", "collector"} {
		r := httptest.NewRequest("GET", url, nil)
		want := 401
		if kind != "" {
			token, _, err := s.kanbanAuth.CreateCredential("fixture", kind, time.Now(), time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			r.Header.Set("Authorization", "Bearer "+token)
			want = 403
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), "paused") {
			t.Fatalf("credential %q: %d %s", kind, w.Code, w.Body)
		}
	}
	for _, method := range []string{"HEAD", "POST", "PUT", "DELETE", "PATCH"} {
		w := read(method, historyQuery)
		if w.Code != 405 || w.Header().Get("Allow") != "GET" {
			t.Fatal(method, w.Code, w.Body)
		}
	}
	for _, query := range []string{
		"/history", "/history?project=desk", "/history?project=second&bead=wg-7", "/history?project=verified-id&bead=wg-7",
		"/history?project=desk&bead=view-only", "/history?project=desk&bead=root", "/history?project=desk&bead=unknown",
		historyQuery + "&project=second", historyQuery + "&bead=other", historyQuery + "&file=/tmp/secret", historyQuery + "&bad=%",
	} {
		if w := read("GET", query); w.Code != 404 || strings.Contains(w.Body.String(), "paused") {
			t.Fatal(query, w.Code, w.Body)
		}
	}
	w := read("GET", historyQuery)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(w.Code, w.Body, w.Header())
	}
	for _, forbidden := range []string{"forged", "unrelated", "private-", "secret", "foreign-run", "hidden-other", "https:", "media_hash", "sha256", "snapshot.jsonl", "work_links"} {
		if strings.Contains(w.Body.String(), forbidden) {
			t.Fatal(forbidden, w.Body)
		}
	}
	var got strandapi.HistoryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	v := got.History
	if got.Project != "desk" || got.ProjectID != "verified-id" || v.Bead.Project != got.ProjectID || v.Bead.Bead != "wg-7" ||
		len(v.Sessions) != 2 || !v.Sessions[0].CurrentController || !v.Sessions[1].FormerController || len(v.Sessions[1].Members) != 1 {
		t.Fatal(w.Body)
	}
	work := v.Sessions[1].Work
	if len(work) != 2 || work[0].ID != "first" || work[0].Project != "Initial" || work[0].CurrentProject != "Changed" || len(work[0].Runs) != 1 {
		t.Fatal(work)
	}
	r := work[0].Runs[0]
	if r.Outcome != "interrupted" || r.Route == nil || r.Route.Strand.Bead != "wg-old" || r.DurationMS == nil || *r.DurationMS != 65000 ||
		len(r.Evidence) != 2 || r.Evidence[1].Source != "suggested" || r.Evidence[1].FiledBy != "owner" {
		t.Fatal(r)
	}
	if w := read("GET", "?project=desk"); w.Code != 200 || strings.Contains(w.Body.String(), "claude:prev") {
		t.Fatal(w.Body)
	}
}

func TestStrandHistoryOptInAndPins(t *testing.T) {
	view, src := historyFixture(t, historySnapshot, historyData)
	for _, raw := range []string{"", "{", `{"desk":{"path":"local.json"}}`, `{"desk":"file"}`} {
		t.Setenv("AMYTHEST_STRAND_HISTORY", raw)
		if w := strandRequest(t, privateTestServer(t))("GET", historyQuery); w.Code != 404 {
			t.Fatal(raw, w.Code, w.Body)
		}
	}
	configureHistory(t, src)
	off := hardenedServer(t, func(c *config.Config) { c.AuthMode = "off" })
	if w := strandRequest(t, off)("GET", historyQuery); w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	views := os.Getenv("AMYTHEST_STRAND_VIEWS")
	t.Setenv("AMYTHEST_STRAND_VIEWS", "")
	if w := strandRequest(t, privateTestServer(t))("GET", historyQuery); w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	t.Setenv("AMYTHEST_STRAND_VIEWS", views)
	read := strandRequest(t, privateTestServer(t))
	if w := read("GET", historyQuery); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	// A different project can reuse every issue ID.
	strandFixture(t, view, historySnapshot+"\n")
	checkUnavailable(t, read("GET", historyQuery))
	strandFixture(t, view, historySnapshot)
	export, err := os.ReadFile(src.Path)
	if err != nil {
		t.Fatal(err)
	}
	strandFixture(t, src.Path, strings.Replace(string(export), "Initial", "untrusted", 1))
	checkUnavailable(t, read("GET", historyQuery))
	// Even a replacement symlink to matching bytes must not be followed.
	strandFixture(t, src.Path+".original", string(export))
	if err := os.Symlink(src.Path+".original", src.Path+".link"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(src.Path+".link", src.Path); err != nil {
		t.Fatal(err)
	}
	checkUnavailable(t, read("GET", historyQuery))
}

func checkUnavailable(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != 503 || w.Body.String() != "Strand history unavailable\n" {
		t.Fatal(w.Code, w.Body)
	}
}

func TestStrandHistoryRejectsInconsistentSources(t *testing.T) {
	for name, change := range map[string][2]string{
		"project":          {`"project_id":"verified-id"`, `"project_id":"other"`},
		"missing bead":     {`"id":"wg-7"`, `"id":"absent"`},
		"binding":          {`"bead":{"project_id":"verified-id"`, `"bead":{"project_id":"wrong"`},
		"route":            {`"strand":{"project_id":"verified-id"`, `"strand":{"project_id":"wrong"`},
		"session":          {`"route":{"session_id":"first"`, `"route":{"session_id":"resumed"`},
		"extra field":      {`"id":"patch"`, `"id":"patch","href":"https://example.invalid"`},
		"work opt-in":      {`"beads":[`, `"work_links":true,"beads":[`},
		"conflicting time": {`"finished_at"`, `"started_at":"2026-01-01T00:01:00Z","finished_at"`},
		"malformed":        {`"project_id"`, `"broken"`},
	} {
		t.Run(name, func(t *testing.T) {
			historyFixture(t, historySnapshot, strings.Replace(historyData, change[0], change[1], 1))
			checkUnavailable(t, strandRequest(t, privateTestServer(t))("GET", historyQuery))
		})
	}
}
