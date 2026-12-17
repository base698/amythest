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
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/base698/amythest/internal/config"
	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/remote"
	"github.com/base698/amythest/internal/strand/store"
)

// syncLab runs the built st binary and native bd against the mounted sync
// handler on a numeric loopback listener. The replica and the authority are
// separate temporary stores. The countdown verifier is for fault injection.
type syncLab struct {
	editFixture
	id, replica string
	bd          func(...string) string
	project     strandapi.EditProject
	agent       *countdown
	token       string
	credential  auth.Credential
	inner       http.Handler

	url      string
	offline  atomic.Bool
	patches  atomic.Int32
	gone     chan struct{} // the server observed a PATCH client leaving
	requests sync.WaitGroup
	cli      string
	cliEnv   []string
	state    string // the server bd proxy's hold, started and log files
}

func newSyncLab(t *testing.T, realClient bool) *syncLab {
	t.Helper()
	l := &syncLab{gone: make(chan struct{}, 8), state: t.TempDir()}
	l.replica, l.bd = syncReplica(t)
	l.bd("create", "--id=wg-b", "--title=Second")
	dir := t.TempDir()
	syncMust(t, os.CopyFS(filepath.Join(dir, ".beads"), os.DirFS(filepath.Join(l.replica, ".beads"))))
	base, err := store.Open(t.Context(), dir)
	syncMust(t, err)
	v, err := base.Read(t.Context())
	syncMust(t, err)
	l.id, l.editFixture = v.ProjectID, newEditFixture(t)
	src := editSource(dir, l.id)
	if realClient {
		mountSyncFixture(t, l.editFixture, src)
		l.token, l.credential = syncCredential(t, l.editFixture, "create", "", 200)
		src.Grants[access.Client(l.credential.ClientID)] = []access.Capability{access.Read, access.Edit}
	} else {
		src.Grants[access.Client("workstation")] = []access.Capability{access.Read, access.Edit}
	}
	l.project = mountSyncFixture(t, l.editFixture, src)
	syncMust(t, base.ForRequest(l.project.Authority, access.Proof{}).EnableGates(t.Context(), v.Revision, nil))
	l.inner = l.server.handler
	if !realClient {
		l.agent = newCountdown(&syncTestVerifier{Verifier: l.project.Authority.Verifier}, -1)
		p := l.project
		p.Authority.Verifier = l.agent
		l.inner = l.server.strandSyncHandler(map[string]strandapi.EditProject{"fixture": p})
	}
	// Give only the server a bd that logs updates and can pause before one.
	// The client keeps the original PATH.
	path := os.Getenv("PATH")
	real, err := exec.LookPath("bd")
	syncMust(t, err)
	bin := t.TempDir()
	script := fmt.Sprintf(`#!/bin/sh
case " $* " in
*" update "*)
	echo update >> %[1]q/log
	if [ -e %[1]q/hold ]; then
		: > %[1]q/started
		while [ -e %[1]q/hold ]; do sleep 0.02; done
	fi;;
esac
exec %[2]q "$@"
`, l.state, real)
	syncMust(t, os.WriteFile(filepath.Join(bin, "bd"), []byte(script), 0700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+path)
	l.cliEnv = []string{"HOME=" + t.TempDir(), "TMPDIR=" + os.TempDir(), "PATH=" + path}
	return l
}

// Serve real connections. An abort closes the socket without a response.
func (l *syncLab) listen(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if l.offline.Load() {
			panic(http.ErrAbortHandler)
		}
		l.requests.Add(1)
		defer l.requests.Done()
		if r.Method == http.MethodPatch {
			l.patches.Add(1)
			served := make(chan struct{})
			defer close(served)
			go func() {
				select {
				case <-r.Context().Done():
					l.gone <- struct{}{}
				case <-served:
				}
			}()
		}
		l.inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	l.url = srv.URL
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("requires the go tool to build st")
	}
	l.cli = filepath.Join(t.TempDir(), "st")
	build := exec.CommandContext(t.Context(), goTool, "build", "-mod=readonly", "-o", l.cli, "github.com/base698/amythest/cmd/strand")
	build.Env = append(os.Environ(), "GOPROXY=off", "GOSUMDB=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build st: %v %s", err, out)
	}
}

func (l *syncLab) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, l.cli, append([]string{"--repo", l.replica, "--json"}, args...)...)
	cmd.Env = append(slices.Clone(l.cliEnv), "STRAND_TOKEN_ORIGIN="+l.token)
	return cmd
}

// st runs one process to completion. An empty code means success.
func (l *syncLab) st(t *testing.T, code string, args ...string) remote.Report {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := l.command(t.Context(), args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var fail struct {
		Code   string
		Report remote.Report
	}
	if err != nil {
		if json.Unmarshal(stderr.Bytes(), &fail) != nil || stdout.Len() != 0 {
			t.Fatalf("st %v: %v %s%s", args, err, stdout.String(), stderr.String())
		}
	} else {
		syncMust(t, json.Unmarshal(stdout.Bytes(), &fail.Report))
	}
	if fail.Code != code || strings.Contains(stdout.String()+stderr.String(), l.token) {
		t.Fatalf("st %v: code %q want %q: %s", args, fail.Code, code, stderr.String())
	}
	return fail.Report
}

func (l *syncLab) updates(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(l.state, "log"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "update")
}

// web reads the browser's editable route through the real private guard.
func (l *syncLab) web(t *testing.T, patch string) (string, map[string]strandapi.ViewNode) {
	t.Helper()
	method := "GET"
	if patch != "" {
		method = "PATCH"
	}
	var view strandapi.EditResponse
	syncMust(t, json.Unmarshal([]byte(l.call(t, method, patch, 200)), &view))
	nodes := map[string]strandapi.ViewNode{}
	for _, n := range view.Nodes {
		nodes[n.ID] = n
	}
	return view.Revision, nodes
}

func (l *syncLab) wait(t *testing.T, what string, ready func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !ready(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func TestStrandSyncProcessOverLoopback(t *testing.T) {
	l := newSyncLab(t, true)
	l.listen(t)
	l.st(t, "", "remote", "add", "origin", l.url, "--project", l.id)

	// Plain bd edits are the queue. Every command below is a new process.
	l.offline.Store(true)
	l.bd("update", "wg-a", "--title=Edited offline")
	l.bd("update", "wg-b", "--description=Line one\n- \"two\" & <three> ☕")
	if r := l.st(t, "offline", "push"); len(r.Changes) != 2 || r.Retry == "" || len(r.Applied) != 0 {
		t.Fatalf("offline push: %+v", r)
	}
	if r := l.st(t, "", "remote", "status"); r.Freshness != "offline" || len(r.Changes) != 2 {
		t.Fatalf("restart lost the pending edits: %+v", r)
	}
	if l.patches.Load() != 0 {
		t.Fatal("offline client reached the server")
	}

	// Reconnect, then kill the client while the server's bd is mid-write.
	// The journaled write must finish. If it dies with the connection, it
	// leaves a journal that blocks every reader until a manual recovery.
	l.offline.Store(false)
	previous := l.credential
	l.token, l.credential = syncCredential(t, l.editFixture, "replace", previous.ID, 200)
	if l.credential.ClientID != previous.ClientID {
		t.Fatal("grant moved during rotation")
	}
	syncCredential(t, l.editFixture, "revoke", previous.ID, 200)
	hold, started := filepath.Join(l.state, "hold"), filepath.Join(l.state, "started")
	syncMust(t, os.WriteFile(hold, nil, 0600))
	t.Cleanup(func() { os.Remove(hold) }) // Unblock the test server on an early assertion failure.
	push := l.command(t.Context(), "push")
	syncMust(t, push.Start())
	l.wait(t, "the server write", func() bool { _, err := os.Stat(started); return err == nil })
	syncMust(t, push.Process.Kill())
	push.Wait()
	select {
	case <-l.gone:
	case <-time.After(30 * time.Second):
		t.Fatal("the server did not observe the disconnect")
	}
	syncMust(t, os.Remove(hold))
	l.requests.Wait()
	_, nodes := l.web(t, "")
	if nodes["wg-a"].Title != "Edited offline" || nodes["wg-b"].Description != "" {
		t.Fatalf("interrupted push: %+v", nodes)
	}

	// The next process reads first, so it sends only the remaining bead.
	if r := l.st(t, "", "push"); !slices.Equal(r.Applied, []string{"wg-b"}) || len(r.Changes) != 0 || r.Actor != access.Client(l.credential.ClientID) {
		t.Fatalf("resumed push: %+v", r)
	}
	revision, nodes := l.web(t, "")
	if nodes["wg-b"].Description != "Line one\n- \"two\" & <three> ☕" || l.patches.Load() != 2 || l.updates(t) != 2 {
		t.Fatalf("resumed push: %d requests, %d writes: %+v", l.patches.Load(), l.updates(t), nodes)
	}
	if r := l.st(t, "", "push"); r.ServerRevision != revision || l.patches.Load() != 2 {
		t.Fatal("duplicate push wrote again")
	}

	// Resolve one conflict each way. Neither choice discards the other bead.
	l.bd("update", "wg-a", "--title=Local A")
	l.bd("update", "wg-b", "--title=Local B")
	for _, bead := range []string{"wg-a", "wg-b"} {
		revision, _ = l.web(t, fmt.Sprintf(`{"project_id":%q,"revision":%q,"bead":%q,"title":"Web %s"}`, l.id, revision, bead, bead))
	}
	clash := l.st(t, "conflict", "push")
	if len(clash.Changes) != 2 || clash.ServerRevision != revision || l.patches.Load() != 2 {
		t.Fatalf("conflict: %+v", clash)
	}
	for i, want := range []string{"Local A", "Local B"} {
		c := clash.Changes[i]
		if c.Local == nil || c.Server == nil || c.Base == nil || c.Local.Title != want || c.Server.Title != "Web "+c.ID {
			t.Fatalf("conflict values: %+v", c)
		}
	}
	guards := func(r remote.Report) []string {
		return []string{"--if-revision", r.LocalRevision, "--server-revision", r.ServerRevision}
	}
	kept := l.st(t, "", append([]string{"remote", "resolve", "origin", "wg-a", "local"}, guards(clash)...)...)
	l.st(t, "", append([]string{"remote", "resolve", "origin", "wg-b", "server"}, guards(kept)...)...)
	if r := l.st(t, "", "push"); !slices.Equal(r.Applied, []string{"wg-a"}) || len(r.Changes) != 0 {
		t.Fatalf("resolved push: %+v", r)
	}
	if _, nodes = l.web(t, ""); nodes["wg-a"].Title != "Local A" || nodes["wg-b"].Title != "Web wg-b" ||
		!strings.Contains(l.bd("--readonly", "show", "wg-b"), "Web wg-b") {
		t.Fatalf("resolution: %+v", nodes)
	}

	// Revocation stops the next process. The edit stays in bd.
	syncCredential(t, l.editFixture, "revoke", l.credential.ID, 200)
	l.bd("update", "wg-a", "--title=After revocation")
	if r := l.st(t, "unauthenticated", "push"); r.Freshness != "denied" || len(r.Changes) != 1 {
		t.Fatalf("revoked: %+v", r)
	}
	if _, nodes = l.web(t, ""); nodes["wg-a"].Title != "Local A" || l.patches.Load() != 3 {
		t.Fatal("revoked client wrote")
	}
}

// countdown revokes the agent after a fixed number of checks, so a request
// can lose access at any point. A negative count never runs out.
type countdown struct {
	access.Verifier
	left atomic.Int32
}

func newCountdown(v access.Verifier, checks int32) *countdown {
	c := &countdown{Verifier: v}
	c.left.Store(checks)
	return c
}

func (c *countdown) Credential(token string, now time.Time) (auth.Credential, error) {
	if token == syncTestToken {
		switch left := c.left.Load(); {
		case left == 0:
			return auth.Credential{}, auth.ErrInvalidSession
		case left > 0:
			c.left.Add(-1)
		}
	}
	return c.Verifier.Credential(token, now)
}

func TestStrandSyncGuardedWrites(t *testing.T) {
	l := newSyncLab(t, false)
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+syncTestToken) }
	start, _ := l.web(t, "")
	patch := func(title string) string {
		return fmt.Sprintf(`{"id":"wg-a","revision":%q,"title":%q}`, start, title)
	}

	// Revoke before every successive check. Nothing may be written until
	// the last check, which runs under the writer lock, has passed.
	p, checks := l.project, int32(0)
	for ; l.updates(t) == 0; checks++ {
		if checks == 20 {
			t.Fatal("write never ran")
		}
		p.Authority.Verifier = newCountdown(l.agent, checks)
		h := l.server.strandSyncHandler(map[string]strandapi.EditProject{"fixture": p})
		syncRequest(t, h, l.id, patch("Revoked midway"), 401, bearer)
	}
	if checks < 4 || l.updates(t) != 1 {
		t.Fatalf("expected repeated checks before one write, got %d and %d", checks, l.updates(t))
	}
	// Access went away after the commit, so its reply was withheld. The
	// spent revision cannot commit again.
	syncRequest(t, l.inner, l.id, patch("Revoked midway"), 409, bearer)
	start, nodes := l.web(t, "")
	if nodes["wg-a"].Title != "Revoked midway" || l.updates(t) != 1 {
		t.Fatal("unexpected write after revocation")
	}

	// Remove the Edit grant after the handler's first lookup instead.
	p = l.project
	p.Authority.Verifier = l.agent
	grants, lookups := p.Authority.Grants, 0
	p.Authority.Grants = func(id string) map[access.Identity][]access.Capability {
		out := grants(id)
		if lookups++; lookups > 1 {
			out[access.Client("workstation")] = []access.Capability{access.Read}
		}
		return out
	}
	h := l.server.strandSyncHandler(map[string]strandapi.EditProject{"fixture": p})
	syncRequest(t, h, l.id, patch("Read only"), 403, bearer)

	// Identical pushes race from the same revision. Exactly one commits.
	codes := make([]int, 4)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Go(func() {
			r := httptest.NewRequestWithContext(t.Context(), "PATCH", remote.SyncPath+"?project="+l.id, strings.NewReader(patch("Raced")))
			r.Header.Set("Content-Type", "application/json")
			bearer(r)
			w := httptest.NewRecorder()
			l.inner.ServeHTTP(w, r)
			codes[i] = w.Code
		})
	}
	wg.Wait()
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409, 409, 409}) || l.updates(t) != 2 {
		t.Fatalf("raced pushes: %v with %d writes", codes, l.updates(t))
	}

	// A binding whose pinned ID differs from its database serves nothing,
	// even to an identity granted on the pinned ID.
	src := editSource(l.project.Repo, "another-project")
	mountSyncFixture(t, l.editFixture, src)
	body := strings.Replace(patch("Misbound"), start, "r", 1)
	for _, b := range []string{"", body} {
		if got := syncRequest(t, l.server.handler, "another-project", b, 403, syncBrowser(l.editFixture)); bytes.Contains(got, []byte("Raced")) {
			t.Fatal("misbound project leaked content")
		}
	}
	if l.updates(t) != 2 {
		t.Fatal("misbound project was written")
	}
}

// Exercise the complete private server, not a hand-built mux. Without bd on
// PATH, 503 means that access checks passed and only the store was missing.
func TestStrandSyncServerSurfaces(t *testing.T) {
	data := t.TempDir()
	grant, _ := artifactFixture(t, data, "wg-test")
	setting := artifactSettings(t, grant)
	artifactServer(t, t.TempDir(), "private", "") // Sets the isolated environment.
	t.Setenv("AMYTHEST_STRAND_ARTIFACTS", setting)
	views := map[string]string{"lab": filepath.Join(t.TempDir(), "lab.jsonl"), "other": filepath.Join(t.TempDir(), "other.jsonl")}
	for _, path := range views {
		syncMust(t, os.WriteFile(path, []byte(`{"id":"wg-test"}`), 0600))
	}
	mine, theirs := editSource(t.TempDir(), "p-lab"), editSource(t.TempDir(), "p-other")
	mine.Grants = map[access.Identity][]access.Capability{access.User("owner"): {access.Read, access.Edit}}
	// The session user has no grant here. A same-named client is not a user.
	theirs.Grants = map[access.Identity][]access.Capability{access.Client("owner"): {access.Read, access.Edit}}
	raw, err := json.Marshal(map[string]strandapi.EditSource{"lab": mine, "other": theirs})
	syncMust(t, err)
	t.Setenv("AMYTHEST_STRAND_EDITS", string(raw))
	viewJSON, err := json.Marshal(views)
	syncMust(t, err)
	t.Setenv("AMYTHEST_STRAND_VIEWS", string(viewJSON))
	s := hardenedServer(t, func(c *config.Config) { c.DataDir = data; c.AuthMode = "private" })
	t.Setenv("PATH", t.TempDir())
	cookie, session, err := s.kanbanAuth.NewSession(time.Now())
	syncMust(t, err)

	send := func(method, target, body string, set ...func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		for _, f := range set {
			f(r)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	browser := func(r *http.Request) {
		r.AddCookie(&http.Cookie{Name: kanbanSessionCookie, Value: cookie})
		r.Header.Set("X-CSRF-Token", session.CSRF)
	}
	expect := func(want int, method, target, body string, set ...func(*http.Request)) string {
		t.Helper()
		w := send(method, target, body, set...)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d: %.160s", method, target, w.Code, want, w.Body)
		}
		return w.Body.String()
	}
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	const patch = `{"id":"wg-test","revision":"r","title":"new"}`
	edit := func(id string) string {
		return fmt.Sprintf(`{"project_id":%q,"bead":"wg-test","revision":"r","title":"new"}`, id)
	}
	lab, other := remote.SyncPath+"?project=p-lab", remote.SyncPath+"?project=p-other"
	file := strandapi.ArtifactFilePath + artifactQuery + "&path=review/report.html&view=raw"

	expect(503, "GET", lab, "", browser)
	expect(503, "PATCH", lab, patch, browser)
	expect(503, "GET", strandapi.EditsPath+"?project=lab", "", browser)
	expect(200, "GET", file, "", browser)
	// The same session, pointed at the other bound project on each surface.
	expect(403, "GET", other, "", browser)
	expect(403, "PATCH", other, patch, browser)
	expect(403, "GET", strandapi.EditsPath+"?project=other", "", browser)
	expect(403, "PATCH", strandapi.EditsPath+"?project=other", edit("p-other"), browser)
	expect(403, "PATCH", strandapi.EditsPath+"?project=lab", edit("p-other"), browser)
	expect(404, "GET", strings.Replace(file, "project=lab", "project=other", 1), "", browser)
	expect(403, "POST", "/mcp", list, browser)
	// The remote library's own artifact and MCP endpoints are not mounted.
	expect(404, "GET", remote.ArtifactPath+"?project=p-lab&bead=wg-test&path=review/report.html&view=raw", "", browser)

	// A reader may use the general read-only MCP tools. None of them reads
	// or writes Strand, and the token opens no Strand HTTP route.
	token, reader, err := s.kanbanAuth.CreateCredential("synthetic", "reader", time.Now(), time.Hour)
	syncMust(t, err)
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	if tools := expect(200, "POST", "/mcp", list, bearer); !strings.Contains(tools, "search_notes") || strings.Contains(strings.ToLower(tools), "strand") {
		t.Fatalf("unexpected MCP tools: %.300s", tools)
	}
	for _, target := range []string{lab, strandapi.EditsPath + "?project=lab", file} {
		expect(403, "GET", target, "", bearer)
	}
	expect(403, "PATCH", lab, patch, bearer)

	// The full private application must route sync agents only to sync.
	// A malformed sync query reaches validation. Neither project grants this client access.
	secret, agent, err := s.kanbanAuth.CreateCredential("temporary replica", "agent", time.Now(), time.Hour)
	syncMust(t, err)
	client := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+secret) }
	expect(400, "GET", remote.SyncPath, "", client)
	for _, target := range []string{lab, other, file, strandapi.EditsPath + "?project=lab"} {
		expect(403, "GET", target, "", client)
	}
	expect(403, "POST", "/mcp", list, client)
	syncMust(t, s.kanbanAuth.Revoke(agent.ID, time.Now()))
	expect(401, "GET", lab, "", client)

	// Revoke each credential once. Every surface refuses the next request.
	syncMust(t, s.kanbanAuth.Revoke(reader.ID, time.Now()))
	syncMust(t, s.kanbanAuth.RevokeSession(cookie))
	expect(401, "POST", "/mcp", list, bearer)
	for _, target := range []string{lab, strandapi.EditsPath + "?project=lab", file} {
		expect(401, "GET", target, "", bearer)
		expect(401, "GET", target, "", browser)
	}
	expect(401, "PATCH", lab, patch, browser)
	expect(401, "PATCH", strandapi.EditsPath+"?project=lab", edit("p-lab"), browser)
}
