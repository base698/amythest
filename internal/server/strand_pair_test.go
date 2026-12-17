package server

import (
	"encoding/json"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/pairing"
	"github.com/base698/amythest/internal/strand/routing"
	"github.com/base698/amythest/internal/strand/store"
)

type pairFixture struct {
	editFixture
	root  string
	owner strandapi.PairOwner
	src   map[string]strandapi.EditSource
	views map[string]string
}

func pairJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f pairFixture) catalog(t *testing.T, owners ...strandapi.PairOwner) {
	t.Helper()
	strandFixture(t, filepath.Join(f.root, "catalog.json"), pairJSON(t, strandapi.PairCatalog{Owners: owners}))
}

func (f pairFixture) mount(t *testing.T) {
	t.Helper()
	t.Setenv("AMYTHEST_STRAND_EDITS", pairJSON(t, f.src))
	s := f.server
	s.mux = http.NewServeMux()
	s.strand().MountViews(pairJSON(t, f.views))
	s.handler = s.privateGuard(s.mux)
}

func makePairFixture(t *testing.T) pairFixture {
	t.Helper()
	f := pairFixture{editFixture: newEditFixture(t), root: filepath.Join(t.TempDir(), "picker"), src: map[string]strandapi.EditSource{}, views: map[string]string{}}
	if err := os.Mkdir(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AMYTHEST_STRAND_PAIRING", f.root)
	t.Setenv("AMYTHEST_STRAND_HISTORY", "")
	t.Setenv("AMYTHEST_STRAND_NOTES", "")
	t.Setenv("KANBAN_ROOT", t.TempDir())
	f.server.cfg.Vault = t.TempDir()
	// Isolate PATH. Only the three read-only bd queries used by the real
	// enrolled store are available, with generated responses per repository.
	bin := t.TempDir()
	const script = `#!/bin/sh
[ "$1 $2 $3 $5" = "--sandbox --json --db --readonly" ] || exit 1
case "$6" in
context) /bin/cat context.json ;;
list) /bin/cat issues.json ;;
ready) echo '[]' ;;
*) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "bd"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	f.owner = strandapi.PairOwner{User: "writer", Spaces: []pairing.Destination{
		{Space: routing.Space{Machine: "desk", ID: "studio"}, Online: true},
		{Space: routing.Space{Machine: "lab", ID: "studio"}, Online: true},
	}}
	for _, id := range []string{"alpha", "beta"} {
		alias := "view-" + id
		repo, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		private := filepath.Join(repo, ".beads")
		if err := os.MkdirAll(filepath.Join(private, "embeddeddolt", "demo", ".dolt"), 0700); err != nil {
			t.Fatal(err)
		}
		strandFixture(t, filepath.Join(private, "metadata.json"), `{"project_id":"`+id+`","dolt_database":"demo","backend":"dolt","dolt_mode":"embedded"}`)
		strandFixture(t, filepath.Join(repo, "context.json"), `{"project_id":"`+id+`","database":"demo","backend":"dolt","dolt_mode":"embedded","bd_version":"1.4.0","beads_dir":"`+private+`"}`)
		strandFixture(t, filepath.Join(repo, "issues.json"), `[{"id":"wg-1","title":"Compiler","issue_type":"epic","status":"open","description":"secret-metadata"},{"id":"wg-2","issue_type":"task","title":"Precedence","parent":"wg-1","status":"open"}]`)
		src := editSource(repo, id)
		src.Grants = map[access.Identity][]access.Capability{access.User("writer"): {access.Read}, access.User("other"): {access.Read}}
		f.src[alias] = src
		f.views[alias] = filepath.Join(t.TempDir(), "unverified.jsonl")
		f.owner.Projects = append(f.owner.Projects, strandapi.PairProject{Alias: alias, ID: id})
	}
	f.catalog(t, f.owner)
	f.mount(t)
	projects := f.server.strand().EditProjects(pairJSON(t, f.src), f.views)
	for alias, src := range f.src {
		base, err := store.Open(t.Context(), src.Repo)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := base.Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err := base.ForRequest(projects[alias].Authority, access.Proof{}).EnableGates(t.Context(), snap.Revision, nil); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f pairFixture) send(t *testing.T, method, path, body string, want int, opts ...func(*http.Request)) string {
	t.Helper()
	r := httptest.NewRequest(method, strandapi.PairPath+path, strings.NewReader(body))
	r.AddCookie(f.cookie)
	r.Header.Set("X-CSRF-Token", f.csrf)
	r.Header.Set("Content-Type", "application/json")
	for _, set := range opts {
		set(r)
	}
	w := httptest.NewRecorder()
	f.server.handler.ServeHTTP(w, r)
	if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("%s %s got %d want %d: %s", method, path, w.Code, want, w.Body)
	}
	for _, secret := range []string{f.root, f.csrf, f.cookie.Value, "gate_key_hex", "secret-metadata", "writer", "catalog.json"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("response leaked %q", secret)
		}
	}
	return w.Body.String()
}

const pairDesk = "?machine=desk&space=studio"

func (f pairFixture) viewOf(t *testing.T, path string, c *pairing.Change) *pairing.View {
	t.Helper()
	method, body := "GET", ""
	if c != nil {
		method, body = "PATCH", pairJSON(t, c)
	}
	var result strandapi.PairResponse
	if err := json.Unmarshal([]byte(f.send(t, method, path, body, 200)), &result); err != nil {
		t.Fatal(err)
	}
	return result.View
}

func TestStrandPairSelectionAndRevocation(t *testing.T) {
	f := makePairFixture(t)
	if f.viewOf(t, "", nil) != nil {
		t.Fatal("picked a space implicitly")
	}
	v := f.viewOf(t, pairDesk, nil)
	if v.Current != nil || len(v.Graphs) != 2 || v.Graphs[0].Title != v.Graphs[1].Title {
		t.Fatal(v)
	}
	a, b := v.Graphs[0].Graph, v.Graphs[1].Graph
	child := strand.BeadRef{Project: a.Project, Bead: "wg-2"}
	first := pairing.Change{Revision: v.Revision, Op: "select", Space: v.Space, Graph: a, Bead: &child}
	v = f.viewOf(t, "", &first)
	f.send(t, "PATCH", "", pairJSON(t, first), 409)
	edit := pairing.Change{Revision: v.Revision, Op: "select", Space: v.Space, Graph: b, Save: &pairing.Draft{Graph: a, Bead: child, Text: "private draft"}}
	v = f.viewOf(t, "", &edit)
	if v.Current.Graph != b || v.Current.Draft != "" {
		t.Fatal(v)
	}
	f.mount(t)
	v = f.viewOf(t, "", nil)
	if v.Current.Graph != b {
		t.Fatal("restart lost selection")
	}
	v = f.viewOf(t, "", &pairing.Change{Revision: v.Revision, Op: "select", Space: v.Space, Graph: a})
	if v.Current.Bead != child || v.Current.Draft != "private draft" {
		t.Fatal(v)
	}
	if other := f.viewOf(t, "?machine=lab&space=studio", nil); other.Current != nil || other.Graphs[0].Paired {
		t.Fatal("workspace crossed machines")
	}
	once := f.owner.Spaces[1].Space
	intent := pairing.Intent{Selection: pairing.Selection{Space: v.Space, Graph: a, Bead: child, Revision: v.Revision}, Override: &once}
	for _, want := range []routing.Space{once, v.Space} {
		var preview pairing.Preview
		if err := json.Unmarshal([]byte(f.send(t, "POST", "/preview", pairJSON(t, intent), 200)), &preview); err != nil || preview.Route.Space != want || preview.Revision != v.Revision {
			t.Fatal(preview, err)
		}
		intent.Override = nil
	}
	revoked := f.owner
	revoked.Projects = revoked.Projects[1:]
	f.catalog(t, revoked)
	body := f.send(t, "GET", pairDesk, "", 200)
	if strings.Contains(body, "alpha") || strings.Contains(body, "private draft") {
		t.Fatal(body)
	}
	f.send(t, "PATCH", "", pairJSON(t, edit), 403)
	f.send(t, "POST", "/preview", pairJSON(t, intent), 403)
	revoked.Spaces = revoked.Spaces[1:]
	f.catalog(t, revoked)
	f.send(t, "GET", pairDesk, "", 403)
	f.catalog(t, f.owner)
	v = f.viewOf(t, "", &pairing.Change{Revision: v.Revision, Space: v.Space, Op: "unpair", Graph: a})
	if v.Current != nil || v.Graphs[0].Paired || !v.Graphs[1].Paired || f.viewOf(t, "", nil) != nil {
		t.Fatal(v)
	}
	v = f.viewOf(t, "", &pairing.Change{Revision: v.Revision, Space: v.Space, Op: "select", Graph: a})
	if v.Current.Draft != "private draft" || v.Current.Bead != child {
		t.Fatal(v)
	}
	f.catalog(t)
	f.send(t, "GET", "", "", 403)
}

func TestStrandPairGuards(t *testing.T) {
	f := makePairFixture(t)
	f.send(t, "GET", "", "", 401, func(r *http.Request) { r.Header.Del("Cookie") })
	f.send(t, "GET", "", "", 403, func(r *http.Request) { r.AddCookie(f.cookie) })
	f.send(t, "GET", "", "", 401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer invalid") })
	for _, method := range []string{"GET", "PATCH", "POST"} {
		path := ""
		if method == "POST" {
			path = "/preview"
		}
		f.send(t, method, path, "", 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
		f.send(t, method, path, "", 403, func(r *http.Request) { r.Header.Add("X-CSRF-Token", f.csrf) })
		f.send(t, method, path, "", 403, func(r *http.Request) { r.Header.Set("Origin", "https://different.invalid") })
	}
	f.send(t, "GET", pairDesk+"&space=other", "", 400)
	f.send(t, "GET", "?machine=other&space=studio", "", 403)
	f.send(t, "POST", "", "{}", 405)
	f.send(t, "PATCH", "", "{}", 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	v := f.viewOf(t, pairDesk, nil)
	c := pairing.Change{Revision: v.Revision, Space: v.Space, Graph: v.Graphs[0].Graph, Op: "select"}
	valid := pairJSON(t, c)
	for _, bad := range []string{
		strings.Replace(valid, `"op"`, `"op":"select","op"`, 1),
		strings.Replace(valid, `"project_id"`, `"Project_ID"`, 1),
		strings.Replace(valid, `"machine"`, `"machine":"desk","Machine"`, 1),
		strings.Replace(valid, `"op"`, `"owner":"other","op"`, 1),
		strings.Replace(valid, `"op"`, `"command":"launch","op"`, 1),
		strings.Replace(valid, `"op"`, `"bead":null,"op"`, 1),
		valid + "{}", strings.Repeat("x", 129<<10),
	} {
		f.send(t, "PATCH", "", bad, 400)
	}
	c.Op = "launch"
	f.send(t, "PATCH", "", pairJSON(t, c), 400)
	c.Op = "select"
	c.Space = f.owner.Spaces[1].Space
	f.send(t, "PATCH", "", pairJSON(t, c), 409)
	c.Graph.Project = "untrusted"
	f.send(t, "PATCH", "", pairJSON(t, c), 403)
	src := f.src["view-alpha"]
	src.Grants[access.User("writer")] = []access.Capability{access.Edit}
	f.mount(t)
	if body := f.send(t, "GET", pairDesk, "", 200); strings.Contains(body, "alpha") {
		t.Fatal(body)
	}
	src.Grants[access.User("writer")] = []access.Capability{access.Read}
	src.KeyHex = strings.Repeat("66", 32)
	f.src["view-alpha"] = src
	f.mount(t)
	f.send(t, "GET", "", "", 403)
	if err := f.server.kanbanAuth.RevokeSession(f.cookie.Value); err != nil {
		t.Fatal(err)
	}
	f.send(t, "GET", "", "", 401)
}

func TestStrandPairOwnerIsolation(t *testing.T) {
	f := makePairFixture(t)
	other := f.owner
	other.User = "other"
	f.catalog(t, f.owner, other)
	v := f.viewOf(t, pairDesk, nil)
	f.viewOf(t, "", &pairing.Change{Revision: v.Revision, Space: v.Space, Graph: v.Graphs[0].Graph, Op: "select"})
	manager, err := auth.OpenManager(filepath.Join(t.TempDir(), "other.db"), "other", "fixture-pass", []byte(strings.Repeat("b", 32)), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	token, session, err := manager.NewSession(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	f.cookie = &http.Cookie{Name: kanbanSessionCookie, Value: token}
	f.csrf = session.CSRF
	f.server.kanbanAuth = manager
	f.mount(t)
	if f.viewOf(t, "", nil) != nil {
		t.Fatal("other owner inherited a selection")
	}
	if next := f.viewOf(t, pairDesk, nil); next.Graphs[0].Paired || next.Revision == v.Revision {
		t.Fatal(next)
	}
}

func TestStrandPairOptIn(t *testing.T) {
	f := makePairFixture(t)
	checkOff := func() {
		t.Helper()
		f.mount(t)
		f.send(t, "GET", "", "", 404)
		f.send(t, "POST", "/preview", "{}", 404)
	}
	t.Setenv("AMYTHEST_STRAND_PAIRING", "")
	checkOff()
	t.Setenv("AMYTHEST_STRAND_PAIRING", f.root)
	if err := os.Chmod(f.root, 0755); err != nil {
		t.Fatal(err)
	}
	checkOff()
	if err := os.Chmod(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	f.server.cfg.AuthMode = "off"
	checkOff()
	f.server.cfg.AuthMode = "private"
	f.server.cfg.Vault = f.root
	checkOff()
	f.server.cfg.Vault = t.TempDir()
	f.mount(t)
	f.catalog(t, f.owner, f.owner)
	f.send(t, "GET", "", "", 403)
	f.catalog(t, f.owner)
	if err := os.Chmod(filepath.Join(f.root, "catalog.json"), 0644); err != nil {
		t.Fatal(err)
	}
	f.send(t, "GET", "", "", 403)
	src := f.src["view-alpha"]
	f.src["view-beta"] = src
	checkOff()
}

func TestStrandPairStaleProject(t *testing.T) {
	f := makePairFixture(t)
	v := f.viewOf(t, pairDesk, nil)
	c := pairing.Change{Op: "select", Revision: v.Revision, Space: v.Space, Graph: v.Graphs[0].Graph}
	repo := f.src["view-alpha"].Repo
	strandFixture(t, filepath.Join(repo, "issues.json"), `[{"id":"wg-1","issue_type":"epic","title":"Renamed","status":"open"}]`)
	f.send(t, "PATCH", "", pairJSON(t, c), 409)
	if f.viewOf(t, "", nil) != nil {
		t.Fatal("stale selection persisted")
	}
	v = f.viewOf(t, pairDesk, nil)
	c.Revision = v.Revision
	c.Graph.Bead = "wg-2"
	f.send(t, "PATCH", "", pairJSON(t, c), 400)
	// Even with the expected issue IDs, a replaced store cannot silently
	// fall back to the view's standalone export.
	strandFixture(t, filepath.Join(repo, "context.json"), "{}")
	f.send(t, "GET", pairDesk, "", 403)
}
