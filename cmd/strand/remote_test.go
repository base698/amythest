package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/remote"
	"github.com/base698/amythest/internal/strand/storage"
	"github.com/base698/amythest/internal/strand/store"
)

const testToken = "synthetic-agent-credential"

type syncLogins struct{ revoked atomic.Bool }

func (a *syncLogins) Verify(token string, _ time.Time) (auth.Session, error) {
	if token != "synthetic-session" || a.revoked.Load() {
		return auth.Session{}, auth.ErrInvalidSession
	}
	return auth.Session{User: "alice", CSRF: "csrf"}, nil
}
func (a *syncLogins) Credential(token string, _ time.Time) (auth.Credential, error) {
	if !a.revoked.Load() {
		switch token {
		case testToken:
			return auth.Credential{Kind: "agent", ClientID: "laptop"}, nil
		case "reader":
			return auth.Credential{Kind: "reader", ClientID: "laptop"}, nil
		case "outsider":
			return auth.Credential{Kind: "agent", ClientID: "other"}, nil
		}
	}
	return auth.Credential{}, auth.ErrInvalidSession
}

func mustSync(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Use the CLI fixture's isolated HOME, bd environment allowlist and generated
// project. Copy only before enrollment. No key, authority state, object store
// or path to the server database is given to the replica.
func syncFixture(t *testing.T, setup ...[]string) (string, func(...string) []byte, remote.Server, *syncLogins) {
	t.Helper()
	repo, bd := fixture(t)
	bd("create", "--id=wg-one", "--title=base", "--description=initial", `--metadata={"other":"private"}`)
	for _, args := range setup {
		bd(args...)
	}
	serverRepo := t.TempDir()
	mustSync(t, os.CopyFS(filepath.Join(serverRepo, ".beads"), os.DirFS(filepath.Join(repo, ".beads"))))
	base, err := store.Open(t.Context(), serverRepo)
	mustSync(t, err)
	view, err := base.Read(t.Context())
	mustSync(t, err)
	login := new(syncLogins)
	a := gates.Authority{Key: [32]byte{7}, Verifier: login, Grants: func(project string) map[access.Identity][]access.Capability {
		if project != view.ProjectID {
			return nil
		}
		return map[access.Identity][]access.Capability{
			access.User("alice"):    {access.Read, access.Edit},
			access.Client("laptop"): {access.Read, access.Edit},
		}
	}}
	mustSync(t, base.ForRequest(a, access.Proof{}).EnableGates(t.Context(), view.Revision, nil))
	objects, err := storage.NewLocal(t.TempDir())
	mustSync(t, err)
	return repo, bd, remote.Server{ProjectID: view.ProjectID, Store: base, Authority: a, SessionCookie: "session", Objects: objects}, login
}

type testLink struct {
	h                  http.Handler
	offline, loseReply bool
	patches            int
}

func (l *testLink) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Host != "sync.invalid" || r.URL.Path != remote.SyncPath {
		return nil, errors.New("unexpected test URL")
	}
	if l.offline {
		return nil, errors.New("disconnected")
	}
	w := httptest.NewRecorder()
	l.h.ServeHTTP(w, r)
	if r.Method == "PATCH" {
		l.patches++
		if l.loseReply && w.Code == 200 {
			return nil, errors.New("lost reply")
		}
	}
	return w.Result(), nil
}

func request(t *testing.T, h http.Handler, code int, path, token, cookie, csrf, body string) *httptest.ResponseRecorder {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "PATCH"
	}
	if path == "/mcp" {
		method = "POST"
	}
	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: "session", Value: cookie})
	}
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != code {
		t.Fatalf("%s %s: got %d %s, want %d", method, path, w.Code, w.Body.String(), code)
	}
	return w
}

func TestRemoteSync(t *testing.T) {
	repo, bd, server, login := syncFixture(t)
	link := &testLink{h: server.Handler()}
	t.Setenv("STRAND_TOKEN_ORIGIN", testToken)
	t.Setenv("STRAND_TOKEN_SECOND", testToken)
	call := func(want error, args ...string) remote.Report {
		t.Helper()
		var out bytes.Buffer
		err := runRemote(t.Context(), append([]string{"--repo", repo, "--json"}, args...), &out, link)
		if !errors.Is(err, want) {
			t.Fatalf("%v: %v %s, want %v", args, err, out.String(), want)
		}
		var report remote.Report
		if err == nil {
			mustSync(t, json.Unmarshal(out.Bytes(), &report))
		} else {
			var e struct {
				Code   string
				Report remote.Report
			}
			mustSync(t, json.Unmarshal([]byte(err.Error()), &e))
			if e.Code == "" || out.Len() != 0 || strings.Contains(err.Error(), testToken) {
				t.Fatal(err)
			}
			report = e.Report
		}
		return report
	}
	p := server.ProjectID
	add := call(nil, "remote", "add", "origin", "https://sync.invalid", "--project", p)
	if add.Freshness != "live" || add.Actor != "client:laptop" || len(add.Changes) != 0 {
		t.Fatalf("add: %+v", add)
	}
	call(nil, "remote", "add", "second", "https://sync.invalid", "--project", p)
	var list bytes.Buffer
	mustSync(t, run(t.Context(), []string{"remote", "list", "--repo", repo}, &list))
	if !strings.Contains(list.String(), "origin") || !strings.Contains(list.String(), "second") {
		t.Fatal(list.String())
	}
	link.offline = true
	bd("update", "wg-one", "--title=offline title", "--priority=0")
	off := call(remote.ErrOffline, "push")
	if off.Freshness != "offline" || off.Retry == "" || len(off.Changes) != 1 || !slices.Equal(off.Changes[0].Outgoing, []string{"title", "priority"}) || !off.CheckedAt.Equal(add.CheckedAt) {
		t.Fatalf("offline: %+v", off)
	}
	var status bytes.Buffer
	mustSync(t, run(t.Context(), []string{"--repo", repo, "remote", "status"}, &status))
	if !strings.Contains(status.String(), "offline") || !strings.Contains(status.String(), "wg-one") {
		t.Fatal(status.String())
	}
	link.offline = false
	pushed := call(nil, "push", "origin")
	if len(pushed.Applied) != 1 || len(pushed.Changes) != 0 || pushed.ServerRevision == add.ServerRevision {
		t.Fatalf("push: %+v", pushed)
	}
	if again := call(nil, "push"); again.ServerRevision != pushed.ServerRevision || link.patches != 1 {
		t.Fatalf("duplicate: %+v", again)
	}
	path := remote.SyncPath + "?project=" + url.QueryEscape(p)
	web := func(body string) remote.View {
		t.Helper()
		resp := request(t, link.h, 200, path, "", "synthetic-session", "csrf", body)
		var view remote.View
		mustSync(t, json.Unmarshal(resp.Body.Bytes(), &view))
		if view.Actor != "user:alice" || strings.Contains(resp.Body.String(), "private") {
			t.Fatal(resp.Body.String())
		}
		return view
	}
	now := web("")
	if f := now.Beads["wg-one"]; f.Title != "offline title" || f.Priority != 0 {
		t.Fatal(f)
	}
	// A browser edit races a different local field. Pull never clobbers
	// the pending title, even when the edit arrived from plain bd.
	bd("update", "wg-one", "--title=local again")
	web(fmt.Sprintf(`{"revision":%q,"id":"wg-one","description":"from browser"}`, now.Revision))
	pulled := call(nil, "pull")
	if len(pulled.Applied) != 1 || len(pulled.Changes) != 1 || !slices.Equal(pulled.Changes[0].Outgoing, []string{"title"}) {
		t.Fatalf("pull: %+v", pulled)
	}
	row := string(bd("--readonly", "show", "wg-one"))
	if !strings.Contains(row, "from browser") || !strings.Contains(row, "local again") || !strings.Contains(row, "private") {
		t.Fatal(row)
	}
	link.loseReply = true
	call(remote.ErrOffline, "push")
	link.loseReply = false
	if retry := call(nil, "push"); len(retry.Changes) > 0 || link.patches != 2 {
		t.Fatalf("replay: %+v", retry)
	}
	now = web("")
	bd("update", "wg-one", "--title=ours")
	web(fmt.Sprintf(`{"revision":%q,"id":"wg-one","title":"theirs"}`, now.Revision))
	call(remote.ErrConflict, "push")
	clash := call(remote.ErrConflict, "pull")
	if len(clash.Changes) != 1 || clash.Changes[0].Local.Title != "ours" || clash.Changes[0].Server.Title != "theirs" || clash.Changes[0].Base.Title != "local again" || link.patches != 2 {
		t.Fatalf("conflict: %+v", clash)
	}
	call(store.ErrStale, "remote", "resolve", "origin", "wg-one", "local", "--if-revision", clash.LocalRevision, "--server-revision", now.Revision)
	call(nil, "remote", "resolve", "origin", "wg-one", "local", "--if-revision", clash.LocalRevision, "--server-revision", clash.ServerRevision)
	call(nil, "push")
	if web("").Beads["wg-one"].Title != "ours" {
		t.Fatal("resolution lost")
	}
	login.revoked.Store(true)
	call(access.ErrUnauthenticated, "push")
	raw, err := os.ReadFile(filepath.Join(repo, ".beads", "strand-remotes", "origin.json"))
	mustSync(t, err)
	if bytes.Contains(raw, []byte(testToken)) || bytes.Contains(raw, []byte("private")) {
		t.Fatal("credential or metadata persisted")
	}
}

// The server refuses content edits to closed beads without saying why. One
// such edit must not hold back other beads or be blamed on the token.
func TestRemoteRefusedEdits(t *testing.T) {
	// Both closed beads sort before wg-one, so each is tried first.
	repo, bd, server, login := syncFixture(t,
		[]string{"create", "--id=wg-a", "--title=Closed on the server"}, []string{"close", "wg-a"},
		[]string{"create", "--id=wg-b", "--title=Closed everywhere"}, []string{"close", "wg-b"})
	bd("reopen", "wg-a") // The replica does not know that the server closed it.
	link := &testLink{h: server.Handler()}
	type report struct {
		Freshness, Retry string
		ServerRevision   string `json:"server_revision"`
		Applied          []string
		Changes          []struct {
			ID, Refused string
			Outgoing    []string
		}
	}
	st := func(token, code string, args ...string) (report, string) {
		t.Helper()
		t.Setenv("STRAND_TOKEN_ORIGIN", token)
		var out bytes.Buffer
		err := runRemote(t.Context(), append([]string{"--repo", repo, "--json"}, args...), &out, link)
		var result struct {
			Code   string
			Report report
		}
		raw := out.String()
		if err != nil {
			raw = err.Error()
			mustSync(t, json.Unmarshal([]byte(raw), &result))
		} else {
			mustSync(t, json.Unmarshal(out.Bytes(), &result.Report))
		}
		if result.Code != code {
			t.Fatalf("%v: code %q, want %q: %s", args, result.Code, code, raw)
		}
		return result.Report, raw
	}
	refused := func(r report) (ids []string) {
		for _, c := range r.Changes {
			if c.Refused != "" {
				ids = append(ids, c.ID)
			}
		}
		return ids
	}
	start, _ := st(testToken, "", "remote", "add", "origin", "https://sync.invalid", "--project", server.ProjectID)
	link.offline = true
	for _, id := range []string{"wg-a", "wg-b", "wg-one"} {
		bd("update", id, "--description=offline "+id)
	}
	st(testToken, "offline", "push")
	link.offline = false

	r, raw := st(testToken, "refused", "push")
	if !slices.Equal(r.Applied, []string{"wg-one"}) || !slices.Equal(refused(r), []string{"wg-a", "wg-b"}) || len(r.Changes) != 2 || r.Freshness != "live" {
		t.Fatalf("independent edit held back: %s", raw)
	}
	// The token just wrote wg-one, so do not blame it. Name the beads and
	// fields, but no content, metadata or credential. Only the replica's own
	// status may be stated as a fact.
	if strings.Contains(r.Retry, "lack edit access") || strings.Contains(r.Changes[0].Refused, "closed") || !strings.Contains(r.Changes[1].Refused, "closed in this checkout") {
		t.Fatalf("misleading reason: %s", raw)
	}
	for _, secret := range []string{testToken, "private", "Closed on the server", "offline wg"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("report contains %q: %s", secret, raw)
		}
	}
	v, err := server.Store.Read(t.Context())
	mustSync(t, err)
	for _, n := range v.Nodes {
		want := map[string]string{"wg-one": "offline wg-one"}[n.ID]
		if n.Description != want || (n.ID != "wg-one") != (n.Status == "closed") {
			t.Fatalf("unexpected server bead: %+v", n)
		}
	}
	if !strings.Contains(string(bd("--readonly", "show", "wg-a")), "offline wg-a") {
		t.Fatal("refused edit lost from the replica")
	}

	// Repeating the push sends nothing that was already accepted.
	again, raw := st(testToken, "refused", "push")
	if len(again.Applied) != 0 || again.ServerRevision != r.ServerRevision || len(refused(again)) != 2 {
		t.Fatalf("repeated push: %s", raw)
	}
	// A read-only token can still compare. It cannot write any bead, and
	// the advice covers both causes.
	bd("update", "wg-one", "--title=Read only")
	read, raw := st("reader", "refused", "push")
	if len(read.Applied) != 0 || len(refused(read)) != 3 || !strings.Contains(read.Retry, "lack edit access") || read.ServerRevision != r.ServerRevision {
		t.Fatalf("read-only push: %s", raw)
	}
	st("outsider", "forbidden", "push")
	t.Setenv("STRAND_TOKEN_ORIGIN", testToken)
	if err := runRemote(t.Context(), []string{"--repo", repo, "push"}, io.Discard, link); err == nil ||
		!strings.Contains(err.Error(), "Applied  wg-one") || !strings.Contains(err.Error(), "Refused  wg-a  ") {
		t.Fatalf("text report: %v", err)
	}
	// Undoing the local edits clears the refusals.
	bd("update", "wg-a", "--description=")
	bd("update", "wg-b", "--description=")
	if r, raw := st(testToken, "", "push"); len(r.Changes) != 0 {
		t.Fatalf("refusal persisted: %s", raw)
	}
	login.revoked.Store(true)
	st(testToken, "unauthenticated", "push")
	if start.ServerRevision == r.ServerRevision {
		t.Fatal("expected a new server revision")
	}
}

func TestRemoteAccess(t *testing.T) {
	_, _, server, login := syncFixture(t)
	ctx := t.Context()
	const file = "<html><script>forbidden()</script></html>"
	pin := artifact.Pointer{Path: "report.html", Author: "maker", Size: int64(len(file)), OID: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(file)))}
	mustSync(t, server.Objects.Put(ctx, pin, strings.NewReader(file)))
	snap, err := server.Store.Read(ctx)
	mustSync(t, err)
	ref, err := snap.Ref("wg-one")
	mustSync(t, err)
	svc := server.Store.ForRequest(server.Authority, access.Proof{Bearer: testToken})
	mustSync(t, svc.Publish(ctx, snap.Revision, ref, artifact.Manifest{Version: artifact.Version, Bead: ref.Bead, Artifacts: []artifact.Pointer{pin}, Inputs: []string{pin.Path}}))
	snap, err = server.Store.Read(ctx)
	mustSync(t, err)
	title := "bypass"
	if err = server.Store.Update(ctx, snap.Revision, ref, store.Edit{Title: &title}); !errors.Is(err, gates.ErrAuthority) {
		t.Fatalf("unguarded direct write: %v", err)
	}
	h, mcp := server.Handler(), server.MCPHandler()
	path := remote.SyncPath + "?project=" + url.QueryEscape(ref.Project)
	files := remote.ArtifactPath + "?project=" + url.QueryEscape(ref.Project) + "&bead=wg-one&path=report.html&view=raw"
	const cookie = "synthetic-session"
	patch := fmt.Sprintf(`{"revision":%q,"id":"wg-one","title":"browser"}`, snap.Revision)
	request(t, h, 401, path, "bad", cookie, "csrf", patch)
	request(t, h, 403, path, "", cookie, "", patch)
	request(t, h, 403, path, "reader", "", "", patch)
	request(t, h, 403, path, "outsider", "", "", "")
	request(t, h, 403, remote.SyncPath+"?project=other", testToken, "", "", patch)
	request(t, h, 403, remote.SyncPath+"?project=other", "", cookie, "", "")
	request(t, h, 409, path, testToken, "", "", strings.Replace(patch, snap.Revision, "stale", 1))
	for _, field := range []string{`"actor":"user:alice"`, `"status":"closed"`, `"confirmed":true`, `"controller":{}`, `"assignee":"agent"`, `"verdict":"approved"`} {
		request(t, h, 400, path, testToken, "", "", strings.TrimSuffix(patch, "}")+","+field+"}")
	}
	request(t, h, 200, path, "", cookie, "csrf", patch)
	request(t, h, 409, path, "", cookie, "csrf", patch)
	response := request(t, h, 200, files, "reader", "", "", "")
	if response.Body.String() != file || !strings.Contains(response.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatal(response.Header(), response.Body.String())
	}
	request(t, h, 200, files, "", cookie, "", "")
	request(t, h, 403, strings.Replace(files, url.QueryEscape(ref.Project), "other", 1), "reader", "", "", "")
	request(t, h, 404, strings.Replace(files, "report.html", "unpublished.html", 1), "reader", "", "", "")
	request(t, h, 400, files+"&oid=unknown", "reader", "", "", "")
	call := func(token, project, edit, want string) {
		t.Helper()
		name := "strand_read"
		if edit != "" {
			name = "strand_edit"
			edit = `,"edit":` + edit
		}
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":{"project":%q%s}}}`, name, project, edit)
		got := request(t, mcp, 200, "/mcp", token, cookie, "csrf", body).Body.String()
		if !strings.Contains(got, want) || strings.Contains(got, "private") {
			t.Fatalf("MCP want %q, got %s", want, got)
		}
	}
	request(t, mcp, 401, "/mcp", "", cookie, "csrf", "{}")
	call(testToken, ref.Project, "", "client:laptop")
	call(testToken, "other", "", "Forbidden")
	call(testToken, ref.Project, patch, "Conflict")
	v, err := server.Store.Read(ctx)
	mustSync(t, err)
	patch = fmt.Sprintf(`{"revision":%q,"id":"wg-one","title":"from MCP"}`, v.Revision)
	call("reader", ref.Project, patch, "Forbidden")
	call(testToken, ref.Project, patch, "from MCP")
	after, err := server.Store.Read(ctx)
	mustSync(t, err)
	if after.Nodes[0].Title != "from MCP" {
		t.Fatal("MCP update missing")
	}
	login.revoked.Store(true)
	request(t, mcp, 401, "/mcp", testToken, cookie, "csrf", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	for _, endpoint := range []string{path, files} {
		request(t, h, 401, endpoint, testToken, "", "", "")
		request(t, h, 401, endpoint, "", cookie, "", "")
	}
}

func TestRemoteGuards(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("STRAND_TOKEN_ORIGIN", testToken)
	for _, args := range []string{
		"push --snapshot file", "pull --repo a --repo b", "remote add origin https://sync.invalid --repo a",
		"push ../bad --repo a", "pull --repo a --if-revision stale", "remote --repo a resolve origin b local",
		"remote add origin http://sync.invalid --project p --repo a", "push origin --force --repo a",
		"remote add origin https://name:secret@sync.invalid --repo a --project p",
	} {
		var out bytes.Buffer
		err := run(t.Context(), append([]string{"--json"}, strings.Fields(args)...), &out)
		if err == nil || !json.Valid([]byte(err.Error())) || out.Len() != 0 || strings.Contains(err.Error(), "secret") ||
			strings.Contains(err.Error(), "executable file") || strings.Contains(err.Error(), "no such file") {
			t.Fatalf("%s: %v %s", args, err, out.String())
		}
	}
	for _, command := range []string{"remote", "push", "pull"} {
		var help bytes.Buffer
		mustSync(t, run(t.Context(), []string{command, "--help"}, &help))
		if !strings.Contains(help.String(), "remote add") {
			t.Fatal(help.String())
		}
	}
}

func TestRemoteFirstContact(t *testing.T) {
	repo, bd := fixture(t)
	bd("create", "--id=wg-first", "--title=unpublished")
	project, err := readProject(repo)
	mustSync(t, err)
	server := remote.View{ProjectID: project.ID, Revision: "s1", Actor: "client:test", Beads: map[string]remote.Fields{
		"wg-first": {Title: "published", Priority: 2},
	}}
	link := &testLink{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Fatalf("unexpected remote write %s", r.Method)
		}
		json.NewEncoder(w).Encode(server)
	})}
	client := remote.Client{Bearer: testToken, Transport: link}
	o := remote.Options{Repo: repo, ProjectID: project.ID, Name: "lab", Operation: "add", URL: "https://sync.invalid"}
	report, err := client.Sync(t.Context(), o)
	mustSync(t, err)
	if len(report.Changes) != 1 || report.Changes[0].Base != nil || !slices.Contains(report.Changes[0].Conflicts, "title") {
		t.Fatalf("assumed a common base: %+v", report)
	}
	o.Operation, o.ID, o.Choice = "resolve", "wg-first", "server"
	o.LocalRevision, o.ServerRevision = report.LocalRevision, report.ServerRevision
	bd("update", "wg-first", "--title=more work")
	if _, err = client.Sync(t.Context(), o); !errors.Is(err, store.ErrStale) {
		t.Fatalf("resolved a changed replica: %v", err)
	}
	o.Operation = "check"
	report, err = client.Sync(t.Context(), o)
	mustSync(t, err)
	if report.Changes[0].Local.Title != "more work" {
		t.Fatal("stale decision lost local changes")
	}
	o.Operation, o.LocalRevision = "resolve", report.LocalRevision
	resolved, err := client.Sync(t.Context(), o)
	mustSync(t, err)
	if len(resolved.Changes) != 0 || !strings.Contains(string(bd("--readonly", "show", "wg-first")), "published") {
		t.Fatalf("server choice: %+v", resolved)
	}
	mustSync(t, os.Mkdir(filepath.Join(repo, ".beads", "strand-gates"), 0700))
	o.Operation = "push"
	if _, err = client.Sync(t.Context(), o); err == nil || !strings.Contains(err.Error(), "unenrolled") {
		t.Fatalf("accepted enrolled replica: %v", err)
	}
}
