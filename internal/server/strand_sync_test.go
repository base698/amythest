package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/base698/amythest/internal/server/strandapi"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/remote"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/store"
)

func (s *Server) strandSyncHandler(projects map[string]strandapi.EditProject) http.Handler {
	return s.strand().ServeSync(strandapi.SyncProjectsByID(projects))
}

func syncMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Exercise the same mount sequence as the private board. The existing edit
// fixture uses an isolated persistent auth manager and a disposable session.
func mountSyncFixture(t *testing.T, f editFixture, src strandapi.EditSource) strandapi.EditProject {
	t.Helper()
	t.Setenv("AMYTHEST_STRAND_HISTORY", "")
	views := map[string]string{"fixture": f.view}
	viewJSON, err := json.Marshal(views)
	syncMust(t, err)
	raw, err := json.Marshal(map[string]strandapi.EditSource{"fixture": src})
	syncMust(t, err)
	t.Setenv("AMYTHEST_STRAND_EDITS", string(raw))
	s := f.server
	s.mux = http.NewServeMux()
	s.strand().MountViews(string(viewJSON))
	s.handler = s.privateGuard(s.mux)
	return s.strand().EditProjects(string(raw), views)["fixture"]
}

func syncRequest(t *testing.T, h http.Handler, project, body string, want int, set func(*http.Request)) []byte {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "PATCH"
	}
	r := httptest.NewRequestWithContext(t.Context(), method, remote.SyncPath+"?project="+url.QueryEscape(project), strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if set != nil {
		set(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("%s got %d want %d: %s", method, w.Code, want, w.Body)
	}
	return w.Body.Bytes()
}

func syncBrowser(f editFixture) func(*http.Request) {
	return func(r *http.Request) {
		r.AddCookie(f.cookie)
		r.Header.Set("X-CSRF-Token", f.csrf)
	}
}

// This verifier can revoke an identity between specific store checks.
// The process integration test uses the real issuer and private guard.
type syncTestVerifier struct {
	access.Verifier
	revoked bool
}

const syncTestToken = "test-scoped-client"

func (v *syncTestVerifier) Credential(token string, now time.Time) (auth.Credential, error) {
	if token != syncTestToken {
		return v.Verifier.Credential(token, now)
	}
	if v.revoked {
		return auth.Credential{}, auth.ErrInvalidSession
	}
	return auth.Credential{Kind: "agent", ClientID: "workstation"}, nil
}

type syncTestTransport struct {
	handler http.Handler
	offline bool
	patches int
}

func (l *syncTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if l.offline || r.URL.Host != "fixture.invalid" || r.URL.Path != remote.SyncPath {
		return nil, errors.New("disconnected")
	}
	if r.Method == http.MethodPatch {
		l.patches++
	}
	w := httptest.NewRecorder()
	l.handler.ServeHTTP(w, r)
	return w.Result(), nil
}

func syncReplica(t *testing.T) (string, func(...string) string) {
	t.Helper()
	if testing.Short() {
		t.Skip("requires bd 1.4")
	}
	bd, err := exec.LookPath("bd")
	if err != nil {
		t.Skip("bd unavailable")
	}
	dir, home := t.TempDir(), t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, bd, append([]string{"--sandbox", "--json"}, args...)...)
		cmd.Dir = dir
		cmd.Env = []string{
			"HOME=" + home, "DOLT_ROOT_PATH=" + home, "XDG_CONFIG_HOME=" + home, "TMPDIR=" + home, "PATH=" + os.Getenv("PATH"),
			"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
			"BD_NO_REMOTE_ADOPT=1", "BEADS_NO_AUTO_UPDATE=1", "BD_NO_METRICS=1", "BD_NON_INTERACTIVE=1",
			"DOLT_DISABLE_VERSION_CHECK=1", "DOLT_DISABLE_VERSION_CHECKS=1", "DOLT_DISABLE_EVENT_FLUSH=1", "DO_NOT_TRACK=1", "BEADS_ACTOR=fixture",
		}
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("bd %s: %v %s", args[0], err, data)
		}
		return string(data)
	}
	if !strings.Contains(run("version"), `"version": "1.4.`) {
		t.Skip("requires bd 1.4")
	}
	run("init", "--prefix=wg", "--non-interactive", "--skip-hooks", "--skip-agents")
	run("create", "--id=wg-a", "--title=Original", `--metadata={"other":"secret-metadata"}`)
	return dir, run
}

func TestStrandSyncToEditableWeb(t *testing.T) {
	ctx := t.Context()
	replica, bd := syncReplica(t)
	// Separate the stores before enrollment. Only the server receives the
	// signing key, the gate state and the verified browser session.
	dir := t.TempDir()
	syncMust(t, os.CopyFS(filepath.Join(dir, ".beads"), os.DirFS(filepath.Join(replica, ".beads"))))
	base, err := store.Open(ctx, dir)
	syncMust(t, err)
	initial, err := base.Read(ctx)
	syncMust(t, err)
	f := newEditFixture(t)
	id := initial.ProjectID
	src := editSource(dir, id)
	src.Grants[access.Client("workstation")] = []access.Capability{access.Read, access.Edit}
	project := mountSyncFixture(t, f, src)
	browser := syncBrowser(f)
	syncRequest(t, f.server.handler, id, "", 403, browser) // Never enroll from HTTP.
	rule := review.Rule{Scope: review.Bead, Target: "wg-a", At: review.Complete}
	syncMust(t, base.ForRequest(project.Authority, access.Proof{}).EnableGates(ctx, initial.Revision, []review.Rule{rule}))

	// The mounted route stays behind privateGuard. Swap only the verifier
	// on a test copy of the checked binding, never the production guard.
	agent := &syncTestVerifier{Verifier: project.Authority.Verifier}
	testProject := project
	testProject.Authority.Verifier = agent
	inner := f.server.strandSyncHandler(map[string]strandapi.EditProject{"fixture": testProject})
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+syncTestToken) }
	syncRequest(t, f.server.handler, id, "", 401, bearer)
	link := &syncTestTransport{handler: inner}
	client := remote.Client{Transport: link, Bearer: syncTestToken}
	syncOp := func(op string, want error) remote.Report {
		t.Helper()
		opt := remote.Options{Repo: replica, ProjectID: id, Operation: op, Name: "origin", URL: "https://fixture.invalid"}
		report, err := client.Sync(ctx, opt)
		if !errors.Is(err, want) {
			t.Fatalf("%s: %v want %v", op, err, want)
		}
		return report
	}
	start := syncOp("add", nil)
	link.offline = true
	bd("update", "wg-a", "--title=From bd", "--priority=0")
	if off := syncOp("push", remote.ErrOffline); len(off.Changes) != 1 || off.Retry == "" {
		t.Fatalf("missing pending change: %+v", off)
	}
	link.offline = false
	push := syncOp("push", nil)
	if push.Actor != access.Client("workstation") || push.ServerRevision == start.ServerRevision || len(push.Applied) != 1 {
		t.Fatalf("unverified push: %+v", push)
	}
	if again := syncOp("push", nil); again.ServerRevision != push.ServerRevision || link.patches != 1 {
		t.Fatal("duplicate push wrote again")
	}

	// This is the browser's existing editable route through the real private
	// guard, using its alias and session. The export is deliberately invalid.
	var web strandapi.EditResponse
	syncMust(t, json.Unmarshal([]byte(f.call(t, "GET", "", 200)), &web))
	if web.ProjectID != id || web.Revision != push.ServerRevision || !editContainsTitle(web, "From bd") || web.Nodes[0].Priority != 0 {
		t.Fatalf("web did not observe push: %+v", web)
	}
	stale := fmt.Sprintf(`{"id":"wg-a","revision":%q,"title":"lost"}`, start.ServerRevision)
	syncRequest(t, inner, id, stale, 409, bearer)
	patch := fmt.Sprintf(`{"id":"wg-a","revision":%q,"description":"From private session"}`, web.Revision)
	response := syncRequest(t, f.server.handler, id, patch, 200, browser)
	var view remote.View
	syncMust(t, json.Unmarshal(response, &view))
	if view.Actor != access.User("writer") || view.Revision == web.Revision || bytes.Contains(response, []byte("secret-metadata")) {
		t.Fatal("unexpected private sync response")
	}
	if pull := syncOp("pull", nil); pull.ServerRevision != view.Revision || !strings.Contains(bd("--readonly", "show", "wg-a"), "From private session") {
		t.Fatalf("pull did not observe browser edit: %+v", pull)
	}
	// Let the existing web editor win a race. The client must preserve the
	// local proposal and report both values without issuing a second PATCH.
	bd("update", "wg-a", "--title=Local proposal")
	webPatch := fmt.Sprintf(`{"project_id":%q,"revision":%q,"bead":"wg-a","title":"Web edit"}`, id, view.Revision)
	syncMust(t, json.Unmarshal([]byte(f.call(t, "PATCH", webPatch, 200)), &web))
	clash := syncOp("push", remote.ErrConflict)
	if clash.ServerRevision != web.Revision || len(clash.Changes) != 1 || link.patches != 1 {
		t.Fatalf("web edit overwritten: %+v", clash)
	}
	change := clash.Changes[0]
	if change.Local == nil || change.Local.Title != "Local proposal" || change.Server == nil || change.Server.Title != "Web edit" {
		t.Fatalf("missing conflict values: %+v", change)
	}
	agent.revoked = true
	syncOp("push", access.ErrUnauthenticated)
	syncRequest(t, inner, id, patch, 401, bearer)
	reviews, err := base.ForRequest(project.Authority, access.Proof{Cookie: f.cookie.Value}).Reviews(ctx)
	syncMust(t, err)
	if reviews.Revision != web.Revision || len(reviews.Tasks["wg-a"].Pending) != 1 || len(reviews.Records) != 0 {
		t.Fatal("sync changed the human gate or applied a rejected write")
	}
	export, err := os.ReadFile(f.view)
	syncMust(t, err)
	if string(export) != "fixture export stays unchanged" {
		t.Fatal("sync rewrote the export")
	}
}

func TestStrandSyncPrivateOptIn(t *testing.T) {
	f := newEditFixture(t)
	s := f.server
	views := map[string]string{"fixture": f.view}
	s.mux = http.NewServeMux()
	s.strand().MountSync(views)
	absent := func(path string) {
		t.Helper()
		if _, pattern := s.mux.Handler(httptest.NewRequest("GET", path, nil)); pattern != "" {
			t.Fatalf("unexpected mount %s", pattern)
		}
	}
	absent(remote.SyncPath)
	src := editSource(t.TempDir(), "p")
	s.cfg.AuthMode = "off"
	mountSyncFixture(t, f, src)
	absent(remote.SyncPath)
	s.cfg.AuthMode = "private"
	mountSyncFixture(t, f, src)
	absent(remote.ArtifactPath)
	absent("/mcp")
	// The exact same checked source loader rejects export overlap, unknown
	// aliases and invalid signing keys. Never recover by opening the export.
	for _, bad := range []strandapi.EditSource{
		editSource(f.view, "p"), editSource("relative", "p"),
		{Repo: src.Repo, ProjectID: "p", KeyHex: strings.Repeat("00", 32), Grants: src.Grants},
	} {
		mountSyncFixture(t, f, bad)
		syncRequest(t, s.handler, "p", "", 503, syncBrowser(f))
	}
	for _, aliases := range []map[string]strandapi.EditSource{
		{"unknown": src},
		{"fixture": src, "duplicate": editSource(t.TempDir(), "p")},
	} {
		data, err := json.Marshal(aliases)
		syncMust(t, err)
		t.Setenv("AMYTHEST_STRAND_EDITS", string(data))
		s.mux = http.NewServeMux()
		s.strand().MountSync(map[string]string{"fixture": f.view, "duplicate": f.view})
		syncRequest(t, s.privateGuard(s.mux), "p", "", 503, syncBrowser(f))
		if s.strandSyncEnabled {
			t.Fatal("broken binding offers sync credentials")
		}
	}
}

func TestStrandSyncRejectsBroadCredentials(t *testing.T) {
	f := newEditFixture(t)
	s := f.server
	src := editSource(t.TempDir(), "p")
	t.Setenv("PATH", t.TempDir()) // All denials must precede store.Open.
	const body = `{"id":"wg-a","revision":"r","title":"new"}`
	for _, kind := range []string{"reader", "collector", "session"} {
		token, c, err := s.kanbanAuth.CreateCredential("test", kind, time.Now(), time.Hour)
		syncMust(t, err)
		// Even a misconfigured grant cannot turn these into an agent.
		src.Grants[access.Client(c.ClientID)] = []access.Capability{access.Read, access.Edit}
		mountSyncFixture(t, f, src)
		for i, h := range []http.Handler{s.handler, s.mux} {
			for _, patch := range []string{"", body} {
				want := 403
				if kind == "session" && i == 0 {
					want = 401
				}
				syncRequest(t, h, "p", patch, want, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) })
			}
		}
	}
	for _, caps := range [][]access.Capability{{}, {access.Edit}, {access.Read}} {
		src.Grants[access.Client("workstation")] = caps
		p := mountSyncFixture(t, f, src)
		if p.ID != "p" {
			t.Fatal("missing test binding")
		}
		p.Authority.Verifier = &syncTestVerifier{Verifier: p.Authority.Verifier}
		inner := s.strandSyncHandler(map[string]strandapi.EditProject{"fixture": p})
		token := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+syncTestToken) }
		syncRequest(t, inner, "p", body, 403, token)
		syncRequest(t, inner, "other", body, 403, token)
		syncRequest(t, inner, "p", body, 401, func(r *http.Request) { token(r); syncBrowser(f)(r) })
		syncRequest(t, inner, "p", body, 401, func(r *http.Request) { token(r); r.Header.Add("Authorization", "Bearer duplicate") })
	}
}

func TestStrandSyncGuards(t *testing.T) {
	f := newEditFixture(t)
	t.Setenv("PATH", t.TempDir())
	src := editSource(t.TempDir(), "p")
	mountSyncFixture(t, f, src)
	s := f.server
	browser := syncBrowser(f)
	const start = `{"id":"wg-a","revision":"r","title":"new"`
	const body = start + "}"
	syncRequest(t, s.handler, "p", "", 401, nil)
	syncRequest(t, s.handler, "fixture", "", 403, browser)
	syncRequest(t, s.handler, "other", body, 403, browser)
	for _, suffix := range []string{`,"actor":"user:writer"}`, `,"confirmed":true}`, `,"status":"closed"}`, `,"metadata":{}}`, `,"project_id":"other"}`,
		`,"controller":"test"}`, `,"Title":"other"}`, `,"title":"other"}`, `,"description":null}`, `,"verdict":"approved"}`, `,"parent":"wg-b"}`, `,"add":[]}`, ` }{}`} {
		syncRequest(t, s.handler, "p", start+suffix, 400, browser)
	}
	for _, tc := range []struct {
		code  int
		alter func(*http.Request)
	}{
		{400, func(r *http.Request) { r.URL.RawQuery += "&repo=local" }},
		{400, func(r *http.Request) { r.URL.RawQuery += "&project=p" }},
		{401, func(r *http.Request) { r.Header.Set("Authorization", "") }},
		{403, func(r *http.Request) { r.AddCookie(f.cookie) }},
		{403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") }},
		{403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") }},
		{403, func(r *http.Request) { r.Header.Add("X-CSRF-Token", f.csrf) }},
		{409, func(r *http.Request) { r.Header.Set("If-Match", `"another"`) }},
		{415, func(r *http.Request) { r.Header.Add("Content-Type", "text/plain") }},
	} {
		syncRequest(t, s.handler, "p", body, tc.code, func(r *http.Request) { browser(r); tc.alter(r) })
	}
	src.Grants[access.User("writer")] = []access.Capability{access.Read}
	mountSyncFixture(t, f, src)
	syncRequest(t, s.handler, "p", body, 403, browser)
	syncMust(t, s.kanbanAuth.RevokeSession(f.cookie.Value))
	syncRequest(t, s.handler, "p", "", 401, browser)
}
