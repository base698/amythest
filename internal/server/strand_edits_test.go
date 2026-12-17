package server

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/store"
)

type editFixture struct {
	server *Server
	cookie *http.Cookie
	csrf   string
	view   string
}

func newEditFixture(t *testing.T) editFixture {
	t.Helper()
	t.Setenv("AMYTHEST_STRAND_SNAPSHOT", "")
	t.Setenv("AMYTHEST_STRAND_EDITS", "")
	dir := t.TempDir()
	manager, err := auth.OpenManager(filepath.Join(dir, "fixture.db"), "writer", "test-password", []byte(strings.Repeat("s", 32)), 48*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { manager.Close() })
	token, session, err := manager.NewSession(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: config.Config{AuthMode: "private"}, kanbanAuth: manager}
	path := filepath.Join(dir, "view.jsonl")
	if err := os.WriteFile(path, []byte("fixture export stays unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	return editFixture{s, &http.Cookie{Name: kanbanSessionCookie, Value: token}, session.CSRF, path}
}

func (f editFixture) mount(t *testing.T, src strandapi.EditSource) {
	t.Helper()
	data, err := json.Marshal(map[string]strandapi.EditSource{"fixture": src})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AMYTHEST_STRAND_EDITS", string(data))
	f.server.mux = http.NewServeMux()
	f.server.strand().MountEdits(map[string]string{"fixture": f.view})
	f.server.handler = f.server.privateGuard(f.server.mux)
}

func (f editFixture) call(t *testing.T, method, body string, want int, customize ...func(*http.Request)) string {
	t.Helper()
	req := httptest.NewRequest(method, strandapi.EditsPath+"?project=fixture", strings.NewReader(body))
	req.AddCookie(f.cookie)
	req.Header.Set("X-CSRF-Token", f.csrf)
	req.Header.Set("Content-Type", "application/json")
	for _, set := range customize {
		set(req)
	}
	w := httptest.NewRecorder()
	f.server.handler.ServeHTTP(w, req)
	if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("%s got %d want %d: %s", method, w.Code, want, w.Body)
	}
	for _, secret := range []string{"secret-metadata", "private-ref", f.cookie.Value, f.csrf, f.view, "gate_key_hex", "workgraph", "strand-gates", "reviewer"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("private field leaked in %s", method)
		}
	}
	return w.Body.String()
}

func editSource(dir, id string) strandapi.EditSource {
	return strandapi.EditSource{Repo: dir, ProjectID: id, KeyHex: strings.Repeat("71", 32),
		Grants: map[access.Identity][]access.Capability{access.User("writer"): {access.Read, access.Edit}}}
}

func TestStrandEditGuards(t *testing.T) {
	f := newEditFixture(t)
	src := editSource(t.TempDir(), "expected")
	f.mount(t, src)
	for _, method := range []string{"GET", "PATCH"} {
		f.call(t, method, "", 401, func(r *http.Request) { r.Header.Del("Cookie") })
		f.call(t, method, "", 401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer invalid") })
		f.call(t, method, "", 403, func(r *http.Request) { r.AddCookie(f.cookie) })
		f.call(t, method, "", 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") })
		f.call(t, method, "", 403, func(r *http.Request) {
			r.Header.Add("Origin", "https://example.com")
			r.Header.Add("Origin", "https://other.invalid")
		})
		f.call(t, method, "", 404, func(r *http.Request) { r.URL.RawQuery = "project=unknown" })
		for _, bad := range []string{"", "project=", "project=fixture&repo=/tmp", "project=fixture&project=other", "project=%zz"} {
			f.call(t, method, "", 400, func(r *http.Request) { r.URL.RawQuery = bad })
		}
	}
	f.call(t, "POST", "", 405)
	f.call(t, "PATCH", "{}", 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	f.call(t, "PATCH", "{}", 403, func(r *http.Request) { r.Header.Set("X-CSRF-Token", "wrong") })
	f.call(t, "PATCH", "{}", 403, func(r *http.Request) { r.Header.Add("X-CSRF-Token", f.csrf) })
	f.call(t, "PATCH", "{}", 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	f.call(t, "PATCH", "{}", 415, func(r *http.Request) { r.Header.Add("Content-Type", "text/plain") })
	const partial = `{"bead":"wg-a","project_id":"expected","revision":"old","title":"text"`
	for _, suffix := range []string{`,"confirmed":true}`, `,"parent":"wg-b"}`, `,"type":"epic"}`, `,"remove":[]}`, `,"status":"closed"}`,
		`,"metadata":{}}`, `,"csrf":"token"}`, `,"description":null}`, `,"bead":"wg-b"}`, `,"Bead":"wg-b"}`, `}{}`, `,"add":[{"type":"blocks","actor":"owner"}]}`} {
		f.call(t, "PATCH", partial+suffix, 400)
	}
	f.call(t, "PATCH", strings.Replace(partial, "expected", "different", 1)+"}", 403)
	src.Grants[access.User("writer")] = []access.Capability{access.Edit}
	f.mount(t, src)
	f.call(t, "GET", "", 403)
	f.call(t, "PATCH", partial+"}", 403)
	src.Grants[access.User("writer")] = []access.Capability{access.Read}
	f.mount(t, src)
	f.call(t, "PATCH", partial+"}", 403)
	if err := f.server.kanbanAuth.RevokeSession(f.cookie.Value); err != nil {
		t.Fatal(err)
	}
	f.call(t, "GET", "", 401)
	f.call(t, "PATCH", partial+"}", 401)
}

func TestStrandEditPersistent(t *testing.T) {
	if testing.Short() {
		t.Skip("requires local bd 1.4")
	}
	bd, err := exec.LookPath("bd")
	if err != nil {
		t.Skip("no local bd")
	}
	f := newEditFixture(t)
	dir, home := t.TempDir(), t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bd, append([]string{"--sandbox", "--json"}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{
			"HOME=" + home, "PATH=" + os.Getenv("PATH"), "DOLT_ROOT_PATH=" + home, "XDG_CONFIG_HOME=" + home, "TMPDIR=" + home,
			"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"BD_NO_REMOTE_ADOPT=1", "BEADS_NO_AUTO_UPDATE=1", "BD_NO_METRICS=1", "BD_NON_INTERACTIVE=1",
			"DOLT_DISABLE_VERSION_CHECK=1", "DOLT_DISABLE_VERSION_CHECKS=1", "DOLT_DISABLE_EVENT_FLUSH=1", "DO_NOT_TRACK=1", "BEADS_ACTOR=fixture",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("bd %s: %v %s", args[0], err, out)
		}
		return string(out)
	}
	if !strings.Contains(run("version"), `"version": "1.4.`) {
		t.Skip("requires bd 1.4")
	}
	run("init", "--prefix=wg", "--skip-hooks", "--skip-agents", "--non-interactive")
	run("create", "--id=wg-a", "--title=Before", "--description=Original", "--labels=retain", "--external-ref=private-ref",
		`--metadata={"foreign":"secret-metadata","large":9007199254740993}`)
	run("create", "--id=wg-b", "--title=Dependency")
	run("create", "--id=wg-c", "--title=Source")
	run("dep", "add", "wg-a", "wg-c", "--type=discovered-from")
	ctx := t.Context()
	base, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := base.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	src := editSource(dir, initial.ProjectID)
	f.mount(t, src)
	body := func(revision string) string {
		b, _ := json.Marshal(map[string]any{"project_id": initial.ProjectID, "revision": revision, "bead": "wg-a", "title": "After", "description": "",
			"add": []strand.Dependency{{Target: "wg-b", Type: "blocks"}}})
		return string(b)
	}
	// A valid private session and configured project cannot enroll it.
	f.call(t, "GET", "", 403)
	f.call(t, "PATCH", body(initial.Revision), 403)
	key, _ := hex.DecodeString(src.KeyHex)
	a := gates.Authority{Key: [32]byte(key), Verifier: f.server.kanbanAuth, Grants: func(string) map[access.Identity][]access.Capability { return src.Grants }}
	rules := []review.Rule{{Scope: review.Bead, Target: "wg-a", At: review.Complete}}
	if err := base.ForRequest(a, access.Proof{}).EnableGates(ctx, initial.Revision, rules); err != nil {
		t.Fatal(err)
	}
	wrong := src
	wrong.ProjectID = "different"
	f.mount(t, wrong)
	f.call(t, "GET", "", 403)
	f.call(t, "PATCH", strings.Replace(body(initial.Revision), initial.ProjectID, "different", 1), 403)
	wrong = src
	wrong.KeyHex = strings.Repeat("45", 32)
	f.mount(t, wrong)
	f.call(t, "GET", "", 403)
	f.call(t, "PATCH", body(initial.Revision), 403)
	reader := src
	reader.Grants = map[access.Identity][]access.Capability{access.User("writer"): {access.Read}}
	f.mount(t, reader)
	var readonly strandapi.EditResponse
	get := f.call(t, "GET", "", 200, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
	if err := json.Unmarshal([]byte(get), &readonly); err != nil || readonly.CanEdit || readonly.Revision == "" || len(readonly.Nodes) != 3 {
		t.Fatal("invalid read-only response", err, readonly)
	}
	f.call(t, "PATCH", body(readonly.Revision), 403)
	f.mount(t, src)
	var before, after strandapi.EditResponse
	if err := json.Unmarshal([]byte(f.call(t, "GET", "", 200)), &before); err != nil || before.Revision == "" || !before.CanEdit || before.ProjectID != initial.ProjectID || len(before.Nodes) != 3 {
		t.Fatal("invalid view", err, before)
	}
	if before.Revision != readonly.Revision {
		t.Fatal("read-only request changed the project")
	}
	run("update", "wg-b", "--title=Unrelated")
	f.call(t, "GET", "", 409, func(r *http.Request) { r.Header.Set("If-Match", `"`+before.Revision+`"`) })
	f.call(t, "PATCH", body(before.Revision), 409)
	if err := json.Unmarshal([]byte(f.call(t, "GET", "", 200)), &before); err != nil {
		t.Fatal(err)
	}
	if !editContainsTitle(before, "Before") {
		t.Fatal("stale write applied")
	}
	if err := json.Unmarshal([]byte(f.call(t, "PATCH", body(before.Revision), 200)), &after); err != nil || after.Revision == before.Revision || !editContainsTitle(after, "After") {
		t.Fatal("readback", err, after)
	}
	f.call(t, "PATCH", body(before.Revision), 409)
	reopened, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	v, err := reopened.Read(ctx)
	if err != nil || v.Revision != after.Revision || string(v.Metadata["wg-a"]) != string(initial.Metadata["wg-a"]) {
		t.Fatal("lost metadata or revision", err)
	}
	found := false
	for _, n := range v.Nodes {
		if n.ID == "wg-a" {
			found = true
			if n.Title != "After" || n.Description != "" || n.ExternalRef != "private-ref" || strings.Join(n.Labels, ",") != "retain" ||
				len(n.Dependencies) != 2 || n.Dependencies[0].Target != "wg-b" || n.Dependencies[1].Target != "wg-c" {
				t.Fatal(n)
			}
		}
	}
	if !found {
		t.Fatal("lost issue")
	}
	reviews, err := reopened.ForRequest(a, access.Proof{Cookie: f.cookie.Value}).Reviews(ctx)
	if err != nil || len(reviews.Tasks["wg-a"].Pending) == 0 || len(reviews.Records) != 0 {
		t.Fatal("review changed", err)
	}
	if data, err := os.ReadFile(f.view); err != nil || string(data) != "fixture export stays unchanged" {
		t.Fatal("export changed", err)
	}
}

func editContainsTitle(response strandapi.EditResponse, title string) bool {
	for _, n := range response.Nodes {
		if n.ID == "wg-a" {
			return n.Title == title
		}
	}
	return false
}

type editRace struct {
	reviews  store.Reviews
	snapshot store.Snapshot
	denied   bool
}

func (f editRace) Reviews(context.Context) (store.Reviews, error) {
	if f.denied {
		return store.Reviews{}, access.ErrForbidden
	}
	return f.reviews, nil
}
func (f editRace) Read(context.Context) (store.Snapshot, error) {
	if f.denied {
		panic("privileged Read before authorization")
	}
	return f.snapshot, nil
}
func (editRace) Update(context.Context, string, strand.BeadRef, store.Edit) error {
	panic("wrote stale data")
}

func TestStrandEditRejectsReadRace(t *testing.T) {
	client := editRace{reviews: store.Reviews{Revision: "one"}, snapshot: store.Snapshot{Graph: strand.Graph{ProjectID: "id"}, Revision: "two"}}
	for _, patch := range []*strandapi.EditPatch{nil, {ProjectID: "id", Bead: "wg-a", Revision: "one"}} {
		if _, err := strandapi.EditSync(t.Context(), client, "id", nil, patch); !errors.Is(err, store.ErrStale) {
			t.Fatal(err)
		}
	}
	client.denied = true
	if _, err := strandapi.ReadEdit(t.Context(), client, "id"); !errors.Is(err, access.ErrForbidden) {
		t.Fatal(err)
	}
}

func TestStrandEditOptIn(t *testing.T) {
	f := newEditFixture(t)
	s := f.server
	s.mux = http.NewServeMux()
	s.strand().MountEdits(map[string]string{"fixture": f.view})
	if _, path := s.mux.Handler(httptest.NewRequest("GET", strandapi.EditsPath, nil)); path != "" {
		t.Fatal("view configuration alone enabled edits")
	}
	src := editSource(t.TempDir(), "verified")
	for _, bad := range []strandapi.EditSource{
		editSource(f.view, "verified"), editSource(src.Repo, ""), editSource("relative", "verified"),
		{Repo: src.Repo, ProjectID: src.ProjectID, Grants: src.Grants, KeyHex: strings.Repeat("00", 32)},
		{Repo: src.Repo, ProjectID: src.ProjectID, KeyHex: src.KeyHex},
	} {
		f.mount(t, bad)
		f.call(t, "GET", "", 503)
		f.call(t, "PATCH", "{}", 503)
	}
	t.Setenv("AMYTHEST_STRAND_SNAPSHOT", src.Repo)
	f.mount(t, src)
	f.call(t, "GET", "", 503)
	t.Setenv("AMYTHEST_STRAND_SNAPSHOT", filepath.Join(src.Repo, ".beads", "strand.lock"))
	f.mount(t, src)
	f.call(t, "PATCH", "{}", 503)
	if strandapi.DecodeEdit([]byte(`{"fixture":{"repo":"a","Repo":"b"}}`), &map[string]strandapi.EditSource{}) {
		t.Fatal("ambiguous repository configuration")
	}
	f.server.cfg.AuthMode = "off"
	f.mount(t, src)
	f.call(t, "GET", "", 404)
}

func TestStrandEditMissingExportUnderSymlink(t *testing.T) {
	f := newEditFixture(t)
	src := editSource(t.TempDir(), "verified")
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(src.Repo, alias); err != nil {
		t.Fatal(err)
	}
	// Neither .beads nor its lock exists. Both view and count paths must
	// still be checked against the resolved repo before opening a store.
	lock := filepath.Join(alias, ".beads", "strand.lock")
	t.Setenv("AMYTHEST_STRAND_SNAPSHOT", lock)
	f.mount(t, src)
	f.call(t, "GET", "", 503)
	f.call(t, "PATCH", "{}", 503)
	t.Setenv("AMYTHEST_STRAND_SNAPSHOT", "")
	f.view = lock
	f.mount(t, src)
	f.call(t, "PATCH", "{}", 503)
	if _, err := os.Lstat(filepath.Join(src.Repo, ".beads")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected untouched repository", err)
	}
	// A future standalone export outside the private directory is safe.
	f.view = filepath.Join(alias, "exports", "view.jsonl")
	if _, ok := f.server.strand().ResolveEditProject(src, map[string]string{"fixture": f.view}); !ok {
		t.Fatal("unrelated missing export disabled the project")
	}
}

func TestStrandEditUnsupportedChanges(t *testing.T) {
	subject := &strand.Node{ID: "a", Parent: "parent", Dependencies: []strand.Dependency{{Type: "tracks", Target: "known"}}}
	nodes := map[string]*strand.Node{"a": subject, "parent": {ID: "parent"}, "known": {ID: "known"}, "cycle": {ID: "cycle", Dependencies: []strand.Dependency{{Type: "waits-for", Target: "a"}}}, "b": {ID: "b"}}
	title := "No partial save"
	for _, edge := range []strand.Dependency{
		{Type: "blocks", Target: "a"}, {Type: "blocks", Target: "parent"}, {Type: "discovered-from", Target: "known"},
		{Type: "blocks", Target: "cycle"}, {Type: "blocks", Target: "external:unknown"}, {Type: "parent-child", Target: "b"},
	} {
		patch := strandapi.EditPatch{Title: &title, Add: []strand.Dependency{edge}}
		edit, err := patch.Plan(subject, nodes)
		if !errors.Is(err, strandapi.ErrEditUnsupported) || edit.Title != nil {
			t.Fatalf("unsafe plan %v", edge)
		}
	}
}

// pausedBD stands in for bd on PATH. It logs every write and can wait before a
// chosen command. Only the server uses it, so set up the project first.
type pausedBD struct{ dir string }

func pauseBD(t *testing.T) pausedBD {
	t.Helper()
	real, err := exec.LookPath("bd")
	syncMust(t, err)
	bin, b := t.TempDir(), pausedBD{t.TempDir()}
	script := fmt.Sprintf(`#!/bin/sh
for arg; do
	case "$arg" in update|batch|create) echo "$arg" >> %[1]q/writes;; esac
	if [ -e %[1]q/hold ] && [ "$arg" = "$(cat %[1]q/hold)" ]; then
		: > %[1]q/started
		while [ -e %[1]q/hold ]; do sleep 0.02; done
	fi
done
exec %[2]q "$@"
`, b.dir, real)
	syncMust(t, os.WriteFile(filepath.Join(bin, "bd"), []byte(script), 0700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return b
}

func (b pausedBD) writes(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(b.dir, "writes"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "\n")
}

func (b pausedBD) release(t *testing.T) {
	t.Helper()
	syncMust(t, errors.Join(os.Remove(filepath.Join(b.dir, "hold")), os.Remove(filepath.Join(b.dir, "started"))))
}

func waitClosed(t *testing.T, what string, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(30 * time.Second):
		t.Fatal("timed out waiting for " + what)
	}
}

// leave sends one request over a real connection and drops it while bd waits
// before the named command. bd stays paused until release. The returned channel
// closes when the handler has finished.
func (b pausedBD) leave(t *testing.T, f editFixture, command, method, path, body string) <-chan struct{} {
	t.Helper()
	gone, done := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		go func() { <-r.Context().Done(); close(gone) }()
		f.server.handler.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { os.Remove(filepath.Join(b.dir, "hold")) }) // a failed test must not wait for bd
	syncMust(t, os.WriteFile(filepath.Join(b.dir, "hold"), []byte(command), 0600))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, srv.URL+path+"?project=fixture", strings.NewReader(body))
	syncMust(t, err)
	r.Header.Set("Content-Type", "application/json")
	syncBrowser(f)(r)
	reply := make(chan error, 1)
	go func() {
		res, err := srv.Client().Do(r)
		if err == nil {
			res.Body.Close()
			err = fmt.Errorf("unexpected reply %d", res.StatusCode)
		}
		reply <- err
	}()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(b.dir, "started")); err == nil {
			break
		}
		select {
		case err := <-reply:
			t.Fatalf("%s %s ended before bd %s: %v", method, path, command, err)
		default:
		}
		if time.Now().After(end) {
			t.Fatal("bd never reached " + command)
		}
	}
	cancel()
	if err := <-reply; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	waitClosed(t, "the server to see the client leave", gone)
	return done
}

func noStrandJournal(t *testing.T, repo string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(repo, ".beads", "strand-pending.lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("an unfinished write blocks the project", err)
	}
}

func TestStrandEditClientLeaves(t *testing.T) {
	dir, run := syncReplica(t)
	run("create", "--id=wg-b", "--title=Dependency")
	base, err := store.Open(t.Context(), dir)
	syncMust(t, err)
	v, err := base.Read(t.Context())
	syncMust(t, err)
	f, src := newEditFixture(t), editSource(dir, v.ProjectID)
	f.mount(t, src)
	a := f.server.strand().EditProjects(os.Getenv("AMYTHEST_STRAND_EDITS"), map[string]string{"fixture": f.view})["fixture"].Authority
	syncMust(t, base.ForRequest(a, access.Proof{}).EnableGates(t.Context(), v.Revision, nil))
	bd := pauseBD(t)
	load := func() (view strandapi.EditResponse) {
		t.Helper()
		syncMust(t, json.Unmarshal([]byte(f.call(t, "GET", "", 200)), &view))
		return view
	}
	patch := func(revision, title string, add ...strand.Dependency) string {
		b, err := json.Marshal(strandapi.EditPatch{ProjectID: v.ProjectID, Revision: revision, Bead: "wg-a", Title: &title, Add: add})
		syncMust(t, err)
		return string(b)
	}

	// Reads still stop with their client, and so does a save that the store
	// hasn't accepted. Nothing releases bd here until the handler is done.
	start := load()
	waitClosed(t, "the abandoned read", bd.leave(t, f, "list", "GET", strandapi.EditsPath, ""))
	bd.release(t)
	waitClosed(t, "the save that never began", bd.leave(t, f, "context", "PATCH", strandapi.EditsPath, patch(start.Revision, "Too early")))
	bd.release(t)
	if next := load(); next.Revision != start.Revision || bd.writes(t) != 0 {
		t.Fatal("an abandoned request changed the project")
	}

	// A save that reached bd is finished exactly once, in both of its steps.
	for _, tc := range []struct {
		command, title string
		add            []strand.Dependency
		writes         int
	}{
		{"update", "First", nil, 1},
		{"batch", "Second", []strand.Dependency{{Type: "blocks", Target: "wg-b"}}, 2},
	} {
		before, wrote := load(), bd.writes(t)
		body := patch(before.Revision, tc.title, tc.add...)
		done := bd.leave(t, f, tc.command, "PATCH", strandapi.EditsPath, body)
		// The page comes back and saves again while the first one still runs.
		again := make(chan int, 1)
		go func() {
			r := httptest.NewRequest("PATCH", strandapi.EditsPath+"?project=fixture", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			syncBrowser(f)(r)
			w := httptest.NewRecorder()
			f.server.handler.ServeHTTP(w, r)
			again <- w.Code
		}()
		bd.release(t)
		waitClosed(t, "the abandoned save", done)
		noStrandJournal(t, dir)
		if code := <-again; code != 409 {
			t.Fatalf("repeated save got %d", code)
		}
		after := load()
		if !editContainsTitle(after, tc.title) || after.Revision == before.Revision || bd.writes(t) != wrote+tc.writes {
			t.Fatalf("%s: %d writes: %+v", tc.command, bd.writes(t)-wrote, after)
		}
		f.call(t, "PATCH", body, 409)
		if bd.writes(t) != wrote+tc.writes {
			t.Fatal("saved twice")
		}
	}
}

func TestStrandWriteContextIsBounded(t *testing.T) {
	type key struct{}
	parent, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "kept"))
	cancel()
	ctx, stop := strandapi.WriteContext(parent)
	end, ok := ctx.Deadline()
	if left := time.Until(end); ctx.Err() != nil || !ok || left <= 0 || left > strandapi.SyncWriteLimit || ctx.Value(key{}) != "kept" {
		t.Fatal(ctx.Err(), ok, left)
	}
	if stop(); !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("the handler can't release it")
	}
}
