package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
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

	"github.com/base698/amythest/internal/kanban/auth"
	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/inbox"
	"github.com/base698/amythest/internal/strand/review"
	"github.com/base698/amythest/internal/strand/store"
)

// inboxPerson answers prompts in tests without a passkey.
type inboxPerson struct {
	mu    sync.Mutex
	asked map[string]gates.Challenge
}

func (p *inboxPerson) Begin(_ context.Context, c gates.Challenge) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	id, err := gates.Digest([]any{c, len(p.asked)})
	p.asked[id] = c
	return id, err
}

func (p *inboxPerson) Finish(_ context.Context, c gates.Challenge, response string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if asked, ok := p.asked[response]; !ok || asked != c {
		return errors.New("wrong or used prompt")
	}
	delete(p.asked, response)
	return nil
}

// inboxLogin adds the agent token kind that the auth store can't issue yet.
type inboxLogin struct{ *auth.Manager }

func (l inboxLogin) Credential(token string, now time.Time) (auth.Credential, error) {
	if token == "maker" {
		return auth.Credential{ClientID: token, Kind: "agent"}, nil
	}
	return l.Manager.Credential(token, now)
}

type inboxFixture struct {
	editFixture
	src  strandapi.EditSource
	root string
	opts strandapi.InboxOptions
}

func newInboxFixture(t *testing.T, repo, id string) *inboxFixture {
	t.Helper()
	f := &inboxFixture{editFixture: newEditFixture(t), src: editSource(repo, id), root: filepath.Join(t.TempDir(), "inbox")}
	f.src.Grants = map[access.Identity][]access.Capability{access.User("writer"): {access.Read, access.Edit, access.Run, access.Review}}
	if err := os.Mkdir(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AMYTHEST_STRAND_INBOX", f.root)
	t.Setenv("AMYTHEST_STRAND_PASSKEYS", "")
	t.Setenv("AMYTHEST_STRAND_PAIRING", "")
	f.server.cfg.Vault = t.TempDir()
	return f
}

func (f *inboxFixture) mount(t *testing.T) {
	t.Helper()
	data, err := json.Marshal(map[string]strandapi.EditSource{"fixture": f.src})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("AMYTHEST_STRAND_EDITS", string(data))
	f.server.mux = http.NewServeMux()
	f.server.strand().MountInbox(map[string]string{"fixture": f.view}, f.opts)
	f.server.handler = f.server.privateGuard(f.server.mux)
}

func (f *inboxFixture) call(t *testing.T, method, path string, body any, want int, customize ...func(*http.Request)) []byte {
	t.Helper()
	text, ok := body.(string)
	if !ok {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		text = string(b)
	}
	r := httptest.NewRequest(method, path+"?project=fixture", strings.NewReader(text))
	r.AddCookie(f.cookie)
	if method != "GET" {
		r.Header.Set("X-CSRF-Token", f.csrf)
		r.Header.Set("Content-Type", "application/json")
	}
	for _, set := range customize {
		set(r)
	}
	w := httptest.NewRecorder()
	f.server.handler.ServeHTTP(w, r)
	if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body)
	}
	for _, secret := range []string{f.cookie.Value, f.csrf, f.view, f.root, f.src.KeyHex, "secret-metadata", "private-session", "sha256:" + strings.Repeat("a", 64)} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("private field in response: %s", secret)
		}
	}
	return w.Body.Bytes()
}

func TestStrandInboxGuards(t *testing.T) {
	f := newInboxFixture(t, t.TempDir(), "expected")
	f.opts.Ceremony = &inboxPerson{asked: map[string]gates.Challenge{}}
	f.mount(t)
	valid := map[string]string{"project_id": "expected", "revision": "r", "review": "x", "action": "approve"}
	for _, tc := range [][2]string{{"GET", strandapi.InboxPath}, {"POST", strandapi.InboxPath}, {"POST", strandapi.InboxConfirmPath}} {
		method, path := tc[0], tc[1]
		f.call(t, method, path, valid, 401, func(r *http.Request) { r.Header.Del("Cookie") })
		f.call(t, method, path, valid, 403, func(r *http.Request) { r.AddCookie(f.cookie) })
		f.call(t, method, path, valid, 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") })
		f.call(t, method, path, valid, 404, func(r *http.Request) { r.URL.RawQuery = "project=unknown" })
		for _, bad := range []string{"", "project=", "project=fixture&confirmed=true", "project=fixture&project=other"} {
			f.call(t, method, path, valid, 400, func(r *http.Request) { r.URL.RawQuery = bad })
		}
		// No token of any kind gets through, alone or next to a cookie.
		for _, kind := range []string{"reader", "collector"} {
			token, _, err := f.server.kanbanAuth.CreateCredential("agent", kind, time.Now(), time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			f.call(t, method, path, valid, 403, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) })
		}
		// Even without the private guard in front.
		r := httptest.NewRequest(method, path+"?project=fixture", strings.NewReader("{}"))
		r.AddCookie(f.cookie)
		r.Header.Set("X-CSRF-Token", f.csrf)
		r.Header.Set("Authorization", "Bearer x")
		w := httptest.NewRecorder()
		f.server.mux.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
		if method == "GET" {
			continue
		}
		f.call(t, method, path, valid, 403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
		f.call(t, method, path, valid, 403, func(r *http.Request) { r.Header.Set("X-CSRF-Token", "wrong") })
		f.call(t, method, path, valid, 403, func(r *http.Request) { r.Header.Add("X-CSRF-Token", f.csrf) })
		f.call(t, method, path, valid, 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
		const partial = `{"project_id":"expected","revision":"r","review":"x","action":"approve"`
		for _, suffix := range []string{`,"confirmed":true}`, `,"by":"user:writer"}`, `,"verdict":"approved"}`, `,"gate":{}}`, `,"note":null}`,
			`,"Action":"reject"}`, `,"action":"reject"}`, `}{}`, `,"csrf":"x"}`, `,"version":"v"}`} {
			f.call(t, method, path, partial+suffix, 400)
		}
	}
	f.call(t, "PUT", strandapi.InboxPath, valid, 405)
	f.call(t, "GET", strandapi.InboxConfirmPath, "", 405)
	for _, caps := range [][]access.Capability{{access.Read}, {access.Review}, {access.Read, access.Edit, access.Run}} {
		f.src.Grants[access.User("writer")] = caps
		f.mount(t)
		f.call(t, "GET", strandapi.InboxPath, "", 403)
		f.call(t, "POST", strandapi.InboxPath, valid, 403)
	}
	if err := f.server.kanbanAuth.RevokeSession(f.cookie.Value); err != nil {
		t.Fatal(err)
	}
	f.call(t, "GET", strandapi.InboxPath, "", 401)
	f.call(t, "POST", strandapi.InboxPath, valid, 401)
	if files, err := os.ReadDir(f.root); err != nil || len(files) != 0 {
		t.Fatal("a refused request wrote to the log", err)
	}
}

func TestStrandInboxOptIn(t *testing.T) {
	repo := t.TempDir()
	f := newInboxFixture(t, repo, "expected")
	mounted := func() bool {
		f.mount(t)
		_, path := f.server.mux.Handler(httptest.NewRequest("GET", strandapi.InboxPath, nil))
		return path != ""
	}
	if !mounted() {
		t.Fatal("valid configuration refused")
	}
	open := filepath.Join(t.TempDir(), "open")
	inside := filepath.Join(repo, "log")
	link := filepath.Join(t.TempDir(), "link")
	if err := errors.Join(os.Mkdir(open, 0755), os.Mkdir(inside, 0700), os.Symlink(f.root, link)); err != nil {
		t.Fatal(err)
	}
	// A private process umask can turn the deliberately open fixture into
	// a valid inbox. Set the tested permissions after creation.
	if err := os.Chmod(open, 0755); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "relative", open, inside, link, filepath.Join(f.root, "missing"), f.server.cfg.Vault, filepath.Dir(f.view)} {
		t.Setenv("AMYTHEST_STRAND_INBOX", bad)
		if mounted() {
			t.Fatal("mounted with", bad)
		}
	}
	t.Setenv("AMYTHEST_STRAND_INBOX", f.root)
	f.server.cfg.AuthMode = "off"
	if mounted() {
		t.Fatal("mounted without private sign-in")
	}
	f.server.cfg.AuthMode = "private"
	f.src.KeyHex = ""
	if mounted() {
		t.Fatal("mounted without an authority")
	}
}

func handoffFixture(t *testing.T) (*inboxFixture, *store.Store, store.Snapshot) {
	if testing.Short() {
		t.Skip("requires local bd 1.4")
	}
	bd, err := exec.LookPath("bd")
	if err != nil {
		t.Skip("no local bd")
	}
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
	issue := func(id string, w strand.Workgraph, args ...string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"workgraph": w, "foreign": "secret-metadata"})
		run(append([]string{"create", "--id=wg-" + id, "--title=" + id, "--metadata=" + string(b)}, args...)...)
	}
	issue("root", strand.Workgraph{ID: "root", Flows: []strand.Flow{
		{From: "workgraph:build", To: "workgraph:check", Entry: "wg-use", Gate: "approval"},
		{From: "workgraph:build", To: "workgraph:check", Entry: "wg-other", Gate: "approval"},
	}}, "--type=epic")
	issue("build", strand.Workgraph{ID: "build", ParentID: "root"}, "--type=epic")
	issue("check", strand.Workgraph{ID: "check", ParentID: "root"}, "--type=epic")
	member := func(id, parent string) {
		issue(id, strand.Workgraph{ParentID: parent, Member: &strand.Session{ID: "private-session-" + id, Review: "approved"}})
	}
	member("made", "build")
	member("use", "check")
	member("other", "check")
	run("create", "--id=wg-solo", "--title=solo")
	run("create", "--id=wg-free", "--title=free")
	run("config", "set", "status.custom", "triage,backlog,verify")

	ctx := t.Context()
	base, err := store.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := base.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f := newInboxFixture(t, dir, initial.ProjectID)
	return f, base, initial
}

func TestStrandInboxEnrolled(t *testing.T) {
	f, base, initial := handoffFixture(t)
	ctx := t.Context()

	agent := access.Client("maker")
	f.src.Grants[agent] = []access.Capability{access.Read, access.Edit, access.Run}
	var starts []inbox.Release
	f.opts = strandapi.InboxOptions{Start: func(_ context.Context, r inbox.Release) error { starts = append(starts, r); return nil }}
	f.mount(t)
	f.call(t, "GET", strandapi.InboxPath, "", 403) // not enrolled

	// The agent's token kind can't be issued yet, so a fixture verifies it.
	key, _ := hex.DecodeString(f.src.KeyHex)
	authority := gates.Authority{Key: [32]byte(key), Verifier: inboxLogin{f.server.kanbanAuth},
		Grants: func(string) map[access.Identity][]access.Capability { return f.src.Grants }}
	solo := strand.BeadRef{Project: initial.ProjectID, Bead: "wg-solo"}
	rules := []review.Rule{{Scope: review.Bead, Target: solo.Bead, At: review.Complete}, {Scope: review.Bead, Target: "wg-free", At: review.Spawn}}
	if err := base.ForRequest(authority, access.Proof{}).EnableGates(ctx, initial.Revision, rules); err != nil {
		t.Fatal(err)
	}
	worker := base.ForRequest(authority, access.Proof{Bearer: "maker"})
	revision := func() string {
		t.Helper()
		v, err := base.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v.Revision
	}
	status := func(id string) (string, string) {
		t.Helper()
		v, err := base.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		n := v.Nodes[slices.IndexFunc(v.Nodes, func(n *strand.Node) bool { return n.ID == id })]
		return n.Status, n.Assignee
	}
	made := strand.BeadRef{Project: initial.ProjectID, Bead: "wg-made"}
	publish := func(hex string) {
		t.Helper()
		m := artifact.Manifest{Version: artifact.Version, Bead: made.Bead, Inputs: []string{"report.html"},
			Artifacts: []artifact.Pointer{{Path: "report.html", OID: "sha256:" + strings.Repeat(hex, 64), Size: 3, Author: "maker"}}}
		if err := worker.Publish(ctx, revision(), made, m); err != nil {
			t.Fatal(err)
		}
	}
	view := func() strandapi.InboxView {
		t.Helper()
		var v strandapi.InboxView
		if err := json.Unmarshal(f.call(t, "GET", strandapi.InboxPath, "", 200), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	item := func(v strandapi.InboxView, bead string) inbox.Item {
		i := slices.IndexFunc(v.Items, func(it inbox.Item) bool { return it.Bead == bead })
		if i < 0 {
			return inbox.Item{}
		}
		return v.Items[i]
	}
	request := func(v strandapi.InboxView, bead string, a inbox.Action, note string) inbox.Request {
		return inbox.Request{ProjectID: v.ProjectID, Revision: v.Revision, Review: item(v, bead).Review, Action: a, Note: note}
	}
	confirm := func(req inbox.Request) inbox.Request {
		t.Helper()
		var out struct{ Prompt string }
		if err := json.Unmarshal(f.call(t, "POST", strandapi.InboxConfirmPath, req, 200), &out); err != nil {
			t.Fatal(err)
		}
		req.Confirmation = out.Prompt
		return req
	}
	decide := func(req inbox.Request) inbox.Result {
		t.Helper()
		var out inbox.Result
		if err := json.Unmarshal(f.call(t, "POST", strandapi.InboxPath, req, 200), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	if it := item(view(), "wg-use"); it.State != inbox.Early || !slices.Equal(it.WaitingOn, []string{"wg-build"}) {
		t.Fatalf("%+v", it)
	}
	publish("a")
	// Without a ceremony a valid session, CSRF token and grant decide nothing.
	v := view()
	if it := item(v, "wg-use"); it.State != inbox.NeedsYou || len(it.Actions) != 0 || it.Unavailable[inbox.Approve] != inbox.NoConfirmation || v.Project != "fixture" {
		t.Fatalf("%+v", it)
	}
	forged := request(v, "wg-use", inbox.Approve, "")
	f.call(t, "POST", strandapi.InboxConfirmPath, forged, 403)
	forged.Confirmation = "true"
	f.call(t, "POST", strandapi.InboxPath, forged, 403)
	if revision() != v.Revision {
		t.Fatal("changed without a ceremony")
	}

	// An operator-pinned registration lets this reviewer request a prompt.
	// Echoing the prompt itself still proves nothing.
	_, registrations := passkeyFixture(t)
	config, err := json.Marshal(registrations)
	syncMust(t, err)
	t.Setenv("AMYTHEST_STRAND_PASSKEYS", string(config))
	f.mount(t)
	req := confirm(request(v, "wg-use", inbox.Approve, ""))
	if !strings.Contains(req.Confirmation, `"userVerification":"required"`) {
		t.Fatal("expected a user-verified passkey prompt")
	}
	f.call(t, "POST", strandapi.InboxPath, req, 403)
	registrations.Reviewers[0].User = "another-reviewer"
	otherConfig, err := json.Marshal(registrations)
	syncMust(t, err)
	for _, raw := range []string{string(otherConfig), "{}"} {
		t.Setenv("AMYTHEST_STRAND_PASSKEYS", raw)
		f.mount(t)
		if it := item(view(), "wg-use"); len(it.Actions) != 0 || it.Unavailable[inbox.Approve] != inbox.NoConfirmation {
			t.Fatal("unregistered reviewer was offered a decision")
		}
		f.call(t, "POST", strandapi.InboxConfirmPath, request(v, "wg-use", inbox.Approve, ""), 403)
	}
	t.Setenv("AMYTHEST_STRAND_PASSKEYS", "")
	f.opts.Ceremony = &inboxPerson{asked: map[string]gates.Challenge{}}
	f.mount(t)
	f.call(t, "POST", strandapi.InboxPath, request(v, "wg-use", inbox.Approve, ""), 403)
	f.call(t, "POST", strandapi.InboxPath, forged, 403)
	stale := request(v, "wg-other", inbox.Approve, "")
	if out := decide(confirm(request(v, "wg-use", inbox.RequestChanges, "Show the totals"))); out.Decision.Action != inbox.RequestChanges || len(out.Released) != 0 || out.Started != nil {
		t.Fatalf("%+v", out)
	}
	if s, _ := status("wg-use"); s != "blocked" {
		t.Fatal("a request for changes released the bead")
	}
	publish("b")
	f.call(t, "POST", strandapi.InboxConfirmPath, stale, 409)
	v = view()
	it := item(v, "wg-use")
	if c := it.Changes; c.Basis != inbox.LastReview || c.Since.Note != "Show the totals" || len(c.Beads) != 1 || c.Beads[0].Bead != "wg-made" ||
		!slices.Equal(c.Beads[0].What, []string{"files"}) || len(c.Beads[0].Files) != 1 {
		t.Fatalf("%+v", c)
	}
	if len(it.Impact.Releases) != 1 || it.Impact.Releases[0].Bead != "wg-use" || !it.Impact.Releases[0].Ready || it.Impact.Starts != "wg-use" {
		t.Fatalf("%+v", it.Impact)
	}
	// A fresh revision can't carry an old version along.
	stale.Revision, stale.Confirmation = v.Revision, "x"
	f.call(t, "POST", strandapi.InboxPath, stale, 409)
	approve := confirm(request(v, "wg-use", inbox.Approve, ""))
	out := decide(approve)
	if !out.Decision.Current || !slices.Equal(out.Released, []string{"wg-use"}) || out.Started == nil || len(starts) != 1 || starts[0].Bead.Bead != "wg-use" {
		t.Fatalf("%+v %v", out, starts)
	}
	if again := decide(approve); !again.Replayed || again.Started == nil || len(starts) != 1 || again.Revision != out.Revision {
		t.Fatalf("%+v", again)
	}
	approve.Action = inbox.Reject
	f.call(t, "POST", strandapi.InboxPath, approve, 409)
	if s, _ := status("wg-use"); s != "open" {
		t.Fatal(s)
	}
	if s, _ := status("wg-other"); s != "blocked" {
		t.Fatal("sibling released", s)
	}

	// Taking over is an ordinary, gated assignment. This also lets the first
	// approval lapse with the evidence it covered.
	publish("c")
	if err := worker.Claim(ctx, revision(), solo, "strand-run:1", nil); err != nil {
		t.Fatal(err)
	}
	f.src.Grants[access.User("second")] = []access.Capability{access.Read, access.Review}
	f.mount(t)
	v = view()
	if it := item(v, "wg-use"); it.State != inbox.NeedsYou || len(v.History) != 2 || v.History[1].Current {
		t.Fatalf("%+v %+v", it, v.History)
	}
	if it := item(v, "wg-solo"); it.Unavailable[inbox.TakeOver] != inbox.Claimed {
		t.Fatalf("%+v", it)
	}
	verify, closed := "verify", "closed"
	if err := worker.Update(ctx, v.Revision, solo, store.Edit{Status: &verify}); err != nil {
		t.Fatal(err)
	}
	v = view()
	take := confirm(request(v, "wg-solo", inbox.TakeOver, "Finishing this myself"))
	decide(take)
	if s, who := status("wg-solo"); s != "verify" || who != "writer" {
		t.Fatal(s, who)
	}
	if again := decide(take); !again.Replayed {
		t.Fatal("takeover repeated")
	}
	v = view()
	if it := item(v, "wg-solo"); it.State != inbox.NeedsYou || it.Unavailable[inbox.Approve] != inbox.Contributor || v.History[len(v.History)-1].Note != "Finishing this myself" {
		t.Fatalf("%+v", it)
	}
	if err := worker.Update(ctx, v.Revision, solo, store.Edit{Status: &closed}); err == nil {
		t.Fatal("taking over opened the review")
	}
	// An unassigned bead is claimed instead.
	decide(confirm(request(v, "wg-free", inbox.TakeOver, "")))
	if s, who := status("wg-free"); s != "in_progress" || who != "writer" {
		t.Fatal(s, who)
	}

	// A signed-out browser can't finish what it started.
	last := confirm(request(view(), "wg-use", inbox.Approve, ""))
	if err := f.server.kanbanAuth.RevokeSession(f.cookie.Value); err != nil {
		t.Fatal(err)
	}
	f.call(t, "POST", strandapi.InboxPath, last, 401)
	if len(starts) != 1 {
		t.Fatal(starts)
	}
}

// One decision can take several journaled writes. Closing the page must neither
// stop it halfway nor let it run twice.
func TestStrandInboxClientLeaves(t *testing.T) {
	dir, run := syncReplica(t)
	run("create", "--id=wg-b", "--title=Free")
	ctx := t.Context()
	base, err := store.Open(ctx, dir)
	syncMust(t, err)
	initial, err := base.Read(ctx)
	syncMust(t, err)
	f := newInboxFixture(t, dir, initial.ProjectID)
	f.src.Grants[access.User("second")] = []access.Capability{access.Read, access.Review}
	var starts atomic.Int32
	f.opts = strandapi.InboxOptions{Ceremony: &inboxPerson{asked: map[string]gates.Challenge{}},
		Start: func(context.Context, inbox.Release) error { starts.Add(1); return nil }}
	f.mount(t)
	key, err := hex.DecodeString(f.src.KeyHex)
	syncMust(t, err)
	authority := gates.Authority{Key: [32]byte(key), Verifier: f.server.kanbanAuth,
		Grants: func(string) map[access.Identity][]access.Capability { return f.src.Grants }}
	syncMust(t, base.ForRequest(authority, access.Proof{}).EnableGates(ctx, initial.Revision, []review.Rule{
		{Scope: review.Bead, Target: "wg-a", At: review.Start}, {Scope: review.Bead, Target: "wg-b", At: review.Spawn}}))
	bd := pauseBD(t)

	view := func() (v strandapi.InboxView) {
		t.Helper()
		syncMust(t, json.Unmarshal(f.call(t, "GET", strandapi.InboxPath, "", 200), &v))
		return v
	}
	request := func(v strandapi.InboxView, bead string, a inbox.Action) inbox.Request {
		t.Helper()
		i := slices.IndexFunc(v.Items, func(it inbox.Item) bool { return it.Bead == bead })
		if i < 0 {
			t.Fatalf("no review for %s: %+v", bead, v.Items)
		}
		return inbox.Request{ProjectID: v.ProjectID, Revision: v.Revision, Review: v.Items[i].Review, Action: a}
	}
	text := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		syncMust(t, err)
		return string(b)
	}
	node := func(id string) *strand.Node {
		t.Helper()
		v, err := base.Read(ctx)
		syncMust(t, err)
		return v.Nodes[slices.IndexFunc(v.Nodes, func(n *strand.Node) bool { return n.ID == id })]
	}

	// Listing reviews and asking for a prompt record nothing, so both stop with
	// their client. Nothing releases bd here until the handler is done.
	start := view()
	waitClosed(t, "the abandoned list", bd.leave(t, f.editFixture, "list", "GET", strandapi.InboxPath, ""))
	bd.release(t)
	approve := request(start, "wg-a", inbox.Approve)
	waitClosed(t, "the abandoned prompt", bd.leave(t, f.editFixture, "list", "POST", strandapi.InboxConfirmPath, text(approve)))
	bd.release(t)
	waitClosed(t, "the decision that never began", bd.leave(t, f.editFixture, "context", "POST", strandapi.InboxPath, text(approve)))
	bd.release(t)
	if v := view(); v.Revision != start.Revision || len(v.History) != 0 || bd.writes(t) != 0 {
		t.Fatalf("an abandoned request changed the project: %+v", v)
	}

	confirm := func(req inbox.Request) inbox.Request {
		t.Helper()
		var out struct{ Prompt string }
		syncMust(t, json.Unmarshal(f.call(t, "POST", strandapi.InboxConfirmPath, req, 200), &out))
		req.Confirmation = out.Prompt
		return req
	}
	// The page comes back and sends the same decision while the first one still
	// runs. Its prompt is used up, so a second decision would be refused.
	twice := func(req inbox.Request) inbox.Result {
		t.Helper()
		body := text(req)
		done := bd.leave(t, f.editFixture, "update", "POST", strandapi.InboxPath, body)
		again := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			r := httptest.NewRequest("POST", strandapi.InboxPath+"?project=fixture", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			syncBrowser(f.editFixture)(r)
			w := httptest.NewRecorder()
			f.server.handler.ServeHTTP(w, r)
			again <- w
		}()
		bd.release(t)
		waitClosed(t, "the abandoned decision", done)
		noStrandJournal(t, dir)
		w := <-again
		var out inbox.Result
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.Replayed {
			t.Fatalf("repeated decision got %d: %s", w.Code, w.Body)
		}
		return out
	}

	// The abandoned approval reopens the bead and starts it, once.
	if s := node("wg-a").Status; s != "blocked" {
		t.Fatal(s)
	}
	approve = confirm(approve)
	out := twice(approve)
	if !out.Decision.Current || !slices.Equal(out.Released, []string{"wg-a"}) || out.Started == nil || out.Started.State != "started" {
		t.Fatalf("%+v", out)
	}
	var later inbox.Result
	syncMust(t, json.Unmarshal(f.call(t, "POST", strandapi.InboxPath, approve, 200), &later))
	approve.Action = inbox.Reject
	f.call(t, "POST", strandapi.InboxPath, approve, 409)
	v := view()
	if !later.Replayed || starts.Load() != 1 || bd.writes(t) != 1 || len(v.History) != 1 || v.History[0].Action != inbox.Approve || node("wg-a").Status != "open" {
		t.Fatalf("%d starts, %d writes: %+v", starts.Load(), bd.writes(t), v.History)
	}

	// Taking over is an assignment, with the same two failure modes.
	twice(confirm(request(v, "wg-b", inbox.TakeOver)))
	if n := node("wg-b"); n.Assignee != "writer" || n.Status != "in_progress" || bd.writes(t) != 2 || starts.Load() != 1 {
		t.Fatalf("%d starts, %d writes: %+v", starts.Load(), bd.writes(t), n)
	}
	if v := view(); len(v.History) != 2 || v.History[1].Action != inbox.TakeOver {
		t.Fatalf("%+v", v.History)
	}
}

func passkeyFixture(t *testing.T) (*ecdsa.PrivateKey, strandapi.PasskeyConfig) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	syncMust(t, err)
	return key, strandapi.PasskeyConfig{Origin: reviewerOrigin, Reviewers: []strandapi.PasskeyRecord{testPasskeyRecord(t, key)}}
}
