package main

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/base698/amythest/internal/apiclient"
	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/server"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/routing"
	"github.com/base698/amythest/internal/strand/store"
)

// This fixture is the whole private server on a loopback listener, with
// generated enrolled projects and a fake, read-only bd. The web requests use
// the same routes as the browser and the command uses its ordinary sign-in.
type pickerFixture struct {
	t       *testing.T
	url     string
	config  string
	session string
	private string // the server's pairing directory
	repos   []string

	mu      sync.Mutex
	handler http.Handler
	seen    []string
}

func writePrivate(t *testing.T, path string, v any) {
	t.Helper()
	b, ok := v.(string)
	if !ok {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		b = string(raw)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b), 0600); err != nil {
		t.Fatal(err)
	}
}

var (
	deskSpace = routing.Space{Machine: "desk", ID: "studio"}
	labSpace  = routing.Space{Machine: "lab", ID: "studio"}
)

func (f *pickerFixture) catalog(aliases ...string) {
	projects := []map[string]string{}
	for _, id := range aliases {
		projects = append(projects, map[string]string{"alias": "view-" + id, "project_id": id})
	}
	writePrivate(f.t, filepath.Join(f.private, "catalog.json"), map[string]any{"owners": []any{map[string]any{
		"user": "writer", "projects": projects,
		"spaces": []pairing.Destination{{Space: deskSpace, Online: true}, {Space: labSpace}},
	}}})
}

// Each start is a fresh process as far as the picker's stored state goes.
func (f *pickerFixture) start() {
	f.t.Helper()
	s, err := server.New(config.Config{
		Vault: f.t.TempDir(), DataDir: f.t.TempDir(), AuthMode: "private", AuthAllowHTTP: true, Listen: "127.0.0.1:0",
	})
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { s.Close() })
	f.mu.Lock()
	f.handler = s
	f.mu.Unlock()
}

func newPickerFixture(t *testing.T) *pickerFixture {
	t.Helper()
	home := t.TempDir()
	f := &pickerFixture{t: t, config: filepath.Join(home, "cli.yaml"), session: filepath.Join(home, "session.json"),
		private: filepath.Join(t.TempDir(), "picker")}
	for _, key := range []string{
		"AMYTHEST_USERNAME", "AMYTHEST_PASSWORD", "AMYTHEST_SESSION_SECRET", "AMYTHEST_ENDPOINT", "AMYTHEST_MCP_TOKEN",
		"AMYTHEST_STRAND_SNAPSHOT", "AMYTHEST_STRAND_HISTORY", "AMYTHEST_STRAND_NOTES", "AMYTHEST_STRAND_ARTIFACTS",
		"AMYTHEST_STRAND_LINKS", "HERDR_WORKSPACE_ID", "HC_TERMINAL_ID",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("KANBAN_ROOT", t.TempDir())
	t.Setenv("KANBAN_USERNAME", "writer")
	t.Setenv("KANBAN_PASSWORD", "fixture-password")
	t.Setenv("KANBAN_SESSION_SECRET", strings.Repeat("s", 32))
	t.Setenv("KANBAN_SESSION_FILE", f.session)
	t.Setenv("KANBAN_ENV_FILE", filepath.Join(home, "missing"))

	bin := t.TempDir()
	const bd = `#!/bin/sh
[ "$1 $2 $3 $5" = "--sandbox --json --db --readonly" ] || exit 1
case "$6" in
context) /bin/cat context.json ;;
list) /bin/cat issues.json ;;
ready) echo '[]' ;;
*) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "bd"), []byte(bd), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	verifier, err := auth.NewManager("writer", "fixture-password", bytes.Repeat([]byte("s"), 32), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	views, edits := map[string]string{}, map[string]any{}
	for _, id := range []string{"alpha", "beta"} {
		repo, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		f.repos = append(f.repos, repo)
		beads := filepath.Join(repo, ".beads")
		if err := os.MkdirAll(filepath.Join(beads, "embeddeddolt", "demo", ".dolt"), 0700); err != nil {
			t.Fatal(err)
		}
		writePrivate(t, filepath.Join(beads, "metadata.json"), map[string]string{
			"project_id": id, "dolt_database": "demo", "backend": "dolt", "dolt_mode": "embedded"})
		writePrivate(t, filepath.Join(repo, "context.json"), map[string]string{
			"project_id": id, "database": "demo", "backend": "dolt", "dolt_mode": "embedded", "bd_version": "1.4.0", "beads_dir": beads})
		// Both projects use the same titles and issue IDs.
		writePrivate(t, filepath.Join(repo, "issues.json"), `[{"id":"wg-1","title":"Compiler","issue_type":"epic","status":"open"},
			{"id":"wg-2","title":"Precedence","issue_type":"task","parent":"wg-1","status":"open"}]`)
		grants := map[access.Identity][]access.Capability{access.User("writer"): {access.Read}}
		base, err := store.Open(t.Context(), repo)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := base.Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		authority := gates.Authority{Key: [32]byte(bytes.Repeat([]byte{0x71}, 32)), Verifier: verifier,
			Grants: func(string) map[access.Identity][]access.Capability { return grants }}
		if err := base.ForRequest(authority, access.Proof{}).EnableGates(t.Context(), snap.Revision, nil); err != nil {
			t.Fatal(err)
		}
		views["view-"+id] = filepath.Join(t.TempDir(), "unverified.jsonl")
		edits["view-"+id] = map[string]any{"repo": repo, "project_id": id, "gate_key_hex": strings.Repeat("71", 32), "grants": grants}
	}
	for key, v := range map[string]any{"AMYTHEST_STRAND_VIEWS": views, "AMYTHEST_STRAND_EDITS": edits} {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv(key, string(raw))
	}
	t.Setenv("AMYTHEST_STRAND_PAIRING", f.private)
	f.catalog("alpha", "beta")
	f.start()
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		h := f.handler
		f.seen = append(f.seen, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(listener.Close)
	f.url = listener.URL
	writePrivate(t, f.config, "endpoint: "+f.url+"\nstrand:\n  viewer: amythest\n")
	return f
}

// requests returns what a step sent, so a read can prove it only read.
func (f *pickerFixture) requests(step func()) []string {
	f.mu.Lock()
	f.seen = nil
	f.mu.Unlock()
	step()
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seen
}

func (f *pickerFixture) web(method, query string, body any) apiclient.WorkspaceStrand {
	f.t.Helper()
	raw, err := os.ReadFile(f.session)
	if err != nil {
		f.t.Fatal(err)
	}
	var s struct{ Cookie, CSRF string }
	var payload io.Reader
	if err := json.Unmarshal(raw, &s); err != nil {
		f.t.Fatal(err)
	}
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		payload = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, f.url+"/kanban/api/strand/picker"+query, payload)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Header.Set("Cookie", s.Cookie)
	req.Header.Set("X-CSRF-Token", s.CSRF)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer res.Body.Close()
	out := apiclient.WorkspaceStrand{Base: f.url + "/kanban"}
	if b, _ := io.ReadAll(res.Body); res.StatusCode != 200 || json.Unmarshal(b, &out) != nil {
		f.t.Fatalf("web %s: %d %s", method, res.StatusCode, b)
	}
	return out
}

func (f *pickerFixture) amy(args ...string) (string, error) {
	var out bytes.Buffer
	err := runWorkspaceStrand(append([]string{"-config", f.config}, args...), &out)
	return out.String(), err
}

func (f *pickerFixture) text(args ...string) string {
	f.t.Helper()
	out, err := f.amy(args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// same reads the selection through both clients and requires one answer.
func (f *pickerFixture) same(query string, args ...string) *pairing.View {
	f.t.Helper()
	var got apiclient.WorkspaceStrand
	if err := json.Unmarshal([]byte(f.text(append(args, "-json")...)), &got); err != nil {
		f.t.Fatal(err)
	}
	if want := f.web("GET", query, nil); !reflect.DeepEqual(got, want) {
		f.t.Fatalf("amy and web differ\n%+v\n%+v", got, want)
	}
	return got.View
}

func contents(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := os.ReadFile(path)
			files[path] = string(b)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func wantText(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in\n%s", want, got)
		}
	}
}

const onDesk, onLab = "?machine=desk&space=studio", "?machine=lab&space=studio"

func TestWorkspaceStrandMatchesPicker(t *testing.T) {
	f := newPickerFixture(t)
	wantText(t, f.text(), "No workspace is selected", "studio on desk\n", "studio on lab (offline)")
	if f.same("") != nil {
		t.Fatal("chose a workspace without a selection")
	}
	v := f.same(onDesk, "-machine", "desk", "-space", "studio")
	if v.Current != nil || len(v.Graphs) != 2 {
		t.Fatal(v)
	}
	a, b := strand.BeadRef{Project: "alpha", Bead: "wg-1"}, strand.BeadRef{Project: "beta", Bead: "wg-1"}
	child := strand.BeadRef{Project: "alpha", Bead: "wg-2"}
	change := func(op string, graph strand.BeadRef, bead *strand.BeadRef, save *pairing.Draft) {
		t.Helper()
		// Keep the displayed revision, as a browser tab does.
		v = f.web("PATCH", "", pairing.Change{Revision: v.Revision, Space: deskSpace, Op: op, Graph: graph, Bead: bead, Save: save}).View
	}

	change("select", a, &child, nil)
	change("pin", a, nil, nil)
	change("prefer", a, nil, nil)
	change("select", b, nil, &pairing.Draft{Graph: a, Bead: child, Text: "private α draft"})
	if v = f.same(""); v.Current.Graph != b || v.Current.Draft != "" {
		t.Fatal(v.Current)
	}
	// Preferences stay on alpha while beta is selected.
	wantText(t, f.text(), "Strand     Compiler  beta / wg-1", "Draft      None",
		"* Compiler  beta / wg-1\n  Compiler  alpha / wg-1  (default for new sessions here, launches prefer this workspace)")

	// Returning to the first Strand restores its exact bead and draft, also
	// after the server restarts.
	change("select", a, nil, nil)
	f.start()
	if v = f.same(""); v.Current.Graph != a || v.Current.Bead != child || v.Current.Draft != "private α draft" {
		t.Fatal(v.Current)
	}
	text := f.text("-all")
	wantText(t, text, "Workspace  studio on desk\n", "Strand     Compiler  alpha / wg-1", "Bead       Precedence  alpha / wg-2",
		"Draft      Saved, 15 characters", "Open       "+f.url+"/kanban/_strand?bead=wg-2&project=view-alpha&scope=wg-1&view=graph",
		"\nRecent\n* Compiler  alpha / wg-1", "\nPinned\n* Compiler  alpha / wg-1", "\nAll graphs\n* Compiler  alpha / wg-1")
	if strings.Contains(text, "private") {
		t.Fatal("printed a private draft without -json")
	}
	list := f.text("-panel")
	wantText(t, list, `"last":{"machine":"desk","id":"studio"}`)
	if strings.Contains(list, "private") || strings.Contains(list, "pairing") || strings.Contains(list, "Precedence") {
		t.Fatal("workspace list disclosed the selection")
	}
	panel := f.text("-panel", "-machine", "desk", "-space", "studio")
	wantText(t, panel, `"state":"selected"`, `"project":"view-alpha"`, `"bead":{"id":"wg-2","title":"Precedence"}`, `"draft":true`)
	if strings.Contains(panel, "private") || strings.Contains(panel, "view-beta") {
		t.Fatal("panel disclosed private text or another graph")
	}
	wantText(t, f.text("-panel", "-machine", "lab", "-space", "studio"), `"state":"none"`)
	// The same space ID on another machine is a different workspace.
	if other := f.same(onLab, "-machine", "lab", "-space", "studio"); other.Current != nil || other.Graphs[0].Paired {
		t.Fatal(other)
	}
	wantText(t, f.text("-machine", "lab", "-space", "studio"), "studio on lab (offline)", "None selected", "Graphs you can choose: 2")

	// Unpair clears the selection, then pairing again restores the visit.
	change("unpair", a, nil, nil)
	if v = f.same(onDesk, "-machine", "desk", "-space", "studio"); v.Current != nil {
		t.Fatal("unpair selected another graph")
	}
	wantText(t, f.text("-machine", "desk", "-space", "studio"), "None selected", "\nRecent\n  Compiler  beta / wg-1")
	if f.same("") != nil {
		t.Fatal("fell through to another workspace")
	}
	change("select", a, nil, nil)
	if v = f.same(""); v.Current.Bead != child || v.Current.Draft != "private α draft" {
		t.Fatal(v.Current)
	}

	// If the bead leaves the graph, don't substitute the root or show its draft.
	writePrivate(t, filepath.Join(f.repos[0], "issues.json"), `[{"id":"wg-1","title":"Compiler","issue_type":"epic","status":"open"},
		{"id":"wg-2","title":"Precedence","issue_type":"task","status":"open"}]`)
	if v = f.same(""); !v.Graphs[0].Stale || v.Current.Draft != "" {
		t.Fatal(v)
	}
	wantText(t, f.text(), "wg-2 is no longer in this graph", "saved bead moved")
	wantText(t, f.text("-panel", "-machine", "desk", "-space", "studio"), `"state":"moved"`, `"draft":false`)
}

func TestWorkspaceStrandOnlyReads(t *testing.T) {
	f := newPickerFixture(t)
	f.text()
	v := f.same(onDesk, "-machine", "desk", "-space", "studio")
	f.web("PATCH", "", pairing.Change{Revision: v.Revision, Space: deskSpace, Op: "select", Graph: v.Graphs[0].Graph})
	dirs := append([]string{f.private, os.Getenv("KANBAN_ROOT")}, f.repos...)
	before := contents(t, dirs...)
	reads := [][]string{nil, {"-json"}, {"-all"}, {"-machine", "lab", "-space", "studio"}}
	for _, sent := range f.requests(func() {
		for _, args := range reads {
			f.text(args...)
		}
	}) {
		if !strings.HasPrefix(sent, "GET ") {
			t.Fatal("sent", sent)
		}
	}
	if !reflect.DeepEqual(before, contents(t, dirs...)) {
		t.Fatal("a read changed stored state")
	}

	// Only an expired session signs in again. A denial is final, so it can't
	// use up the server's sign-in limit.
	logins := func(step func()) (n int) {
		for _, sent := range f.requests(step) {
			if sent == "POST /kanban/api/login" {
				n++
			}
		}
		return n
	}
	denied := func(want string, args ...string) func() {
		return func() {
			t.Helper()
			out, err := f.amy(args...)
			if err == nil || out != "" || !strings.Contains(err.Error(), want) {
				t.Fatalf("got %q, %v", out, err)
			}
			for _, secret := range []string{"alpha", "beta", "writer", f.private, f.url} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("error leaked %q", secret)
				}
			}
		}
	}
	if n := logins(denied("not available to this sign-in", "-machine", "desk", "-space", "elsewhere")); n != 0 {
		t.Fatal("signed in again after a denial")
	}
	f.catalog("beta")
	if text := f.text("-machine", "desk", "-space", "studio", "-all"); strings.Contains(text, "alpha") {
		t.Fatal("showed a revoked project", text)
	}
	writePrivate(t, filepath.Join(f.private, "catalog.json"), `{"owners":[]}`)
	if n := logins(denied("not available to this sign-in")); n != 0 {
		t.Fatal("signed in again after a revocation")
	}
	f.catalog("alpha", "beta")
	f.start() // a new auth database, so the cached session is unknown
	if n := logins(func() { f.text() }); n != 1 {
		t.Fatal("expected one new sign-in, got", n)
	}
	t.Setenv("AMYTHEST_STRAND_PAIRING", "")
	f.start()
	denied("not enabled on this server")()
}

func TestWorkspaceStrandArguments(t *testing.T) {
	f := newPickerFixture(t)
	for _, args := range [][]string{
		{"-panel", "-json"}, {"-panel", "-all"},
		{"-machine", "desk"}, {"-space", "studio"}, {"-machine", " desk", "-space", "studio"}, {"studio"}, {"-workspace", "studio"},
		{"select"}, {"-config", filepath.Join(t.TempDir(), "missing.yaml")},
	} {
		if sent := f.requests(func() {
			if out, err := f.amy(args...); err == nil || out != "" {
				t.Fatalf("accepted %q: %s", args, out)
			}
		}); len(sent) != 0 {
			t.Fatalf("%q sent %q", args, sent)
		}
	}
	// The default viewer stays local and contacts nothing.
	writePrivate(t, f.config, "endpoint: "+f.url+"\n")
	if sent := f.requests(func() {
		if _, err := f.amy(); err == nil || !strings.Contains(err.Error(), "strand.viewer") {
			t.Fatal(err)
		}
	}); len(sent) != 0 {
		t.Fatal(sent)
	}
	if help := f.text("-h"); help != workspaceStrandUsage {
		t.Fatal(help)
	}
}

func TestWorkspaceStrandTextIsPlain(t *testing.T) {
	graph := strand.BeadRef{Project: "demo", Bead: "wg-1"}
	title := "Build\x1b[2J\nWorkspace  fake\u202e"
	text := workspaceStrandText(apiclient.WorkspaceStrand{Base: "https://fixture.invalid/kanban",
		Projects: []apiclient.WorkspaceProject{{Alias: "view", ID: "demo"}},
		View: &pairing.View{Space: deskSpace, Spaces: []pairing.Destination{{Space: deskSpace, Online: true}},
			Graphs:  []pairing.Entry{{Graph: graph, Title: title, Available: true, Paired: true, Recent: 1}},
			Current: &pairing.Editor{Graph: graph, Bead: graph, Beads: []pairing.Bead{{Ref: graph, Title: title}}}},
	}, true)
	if strings.ContainsAny(text, "\x1b\u202e") || strings.Count(text, "\nWorkspace") != 0 {
		t.Fatalf("%q", text)
	}
}
