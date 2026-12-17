package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/base698/amythest/internal/server/strandapi"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
)

const (
	enrollCode     = "synthetic-setup-code-0001"
	reviewerOrigin = "https://review.example.invalid"
)

func enrollConfig(origin, user, code string) string {
	return fmt.Sprintf(`{"origin":%q,"user":%q,"code_sha256":"%x"}`, origin, user, sha256.Sum256([]byte(code)))
}

// enrollDevice answers prompts like an authenticator that holds one key.
type enrollDevice struct {
	private *ecdsa.PrivateKey
	id      []byte
	flags   byte // present 1, verified 4, backup eligible 8
	origin  string
	rp      string
	rawID   []byte // what the browser claims, normally id
}

func newEnrollDevice(t *testing.T) *enrollDevice {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	syncMust(t, err)
	id := make([]byte, 20)
	rand.Read(id)
	return &enrollDevice{private: private, id: id, flags: 1 | 4 | 8, origin: reviewerOrigin, rp: "review.example.invalid", rawID: id}
}

func (d *enrollDevice) authData(flags byte, count uint32) []byte {
	rp := sha256.Sum256([]byte(d.rp))
	return binary.BigEndian.AppendUint32(append(rp[:], flags), count)
}

func (d *enrollDevice) client(t *testing.T, kind, challenge string) []byte {
	t.Helper()
	client, err := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": d.origin})
	syncMust(t, err)
	return client
}

func promptChallenge(t *testing.T, prompt string) string {
	t.Helper()
	var p struct {
		PublicKey struct{ Challenge string }
	}
	syncMust(t, json.Unmarshal([]byte(prompt), &p))
	if p.PublicKey.Challenge == "" {
		t.Fatal("no challenge")
	}
	return p.PublicKey.Challenge
}

func (d *enrollDevice) create(t *testing.T, prompt string) string {
	t.Helper()
	cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: d.private.X.FillBytes(make([]byte, 32)), -3: d.private.Y.FillBytes(make([]byte, 32))})
	syncMust(t, err)
	auth := append(d.authData(d.flags|0x40, 0), make([]byte, 16)...)
	auth = append(binary.BigEndian.AppendUint16(auth, uint16(len(d.id))), d.id...)
	object, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": append(auth, cose...)})
	syncMust(t, err)
	enc := base64.RawURLEncoding.EncodeToString
	data, err := json.Marshal(map[string]any{"id": enc(d.rawID), "rawId": enc(d.rawID), "type": "public-key", "response": map[string]string{
		"attestationObject": enc(object), "clientDataJSON": enc(d.client(t, "webauthn.create", promptChallenge(t, prompt))),
	}})
	syncMust(t, err)
	return string(data)
}

func (d *enrollDevice) sign(t *testing.T, prompt string) string {
	t.Helper()
	client := d.client(t, "webauthn.get", promptChallenge(t, prompt))
	auth, hash := d.authData(d.flags, 0), sha256.Sum256(client)
	digest := sha256.Sum256(append(auth[:len(auth):len(auth)], hash[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, d.private, digest[:])
	syncMust(t, err)
	enc := base64.RawURLEncoding.EncodeToString
	data, err := json.Marshal(map[string]any{"id": enc(d.id), "rawId": enc(d.id), "type": "public-key", "response": map[string]string{
		"authenticatorData": enc(auth), "clientDataJSON": enc(client), "signature": enc(sig),
	}})
	syncMust(t, err)
	return string(data)
}

type enrollFixture struct {
	*inboxFixture
	dir    string
	enroll *strandapi.Enrollment
}

func newEnrollFixture(t *testing.T) *enrollFixture {
	t.Helper()
	f := &enrollFixture{inboxFixture: newInboxFixture(t, t.TempDir(), "expected")}
	f.server.cfg.AuthPublicURL = reviewerOrigin + "/notes"
	t.Setenv("AMYTHEST_STRAND_ENROLL", enrollConfig(reviewerOrigin, "writer", enrollCode))
	f.start(t)
	return f
}

// start stands in for mountStrandInbox after a server restart.
func (f *enrollFixture) start(t *testing.T) {
	t.Helper()
	data, err := json.Marshal(map[string]strandapi.EditSource{"fixture": f.src})
	syncMust(t, err)
	views := map[string]string{"fixture": f.view}
	projects := f.server.strand().EditProjects(string(data), views)
	dir, ok := f.server.strand().InboxDir(f.root, views, projects)
	if !ok {
		t.Fatal("inbox unavailable")
	}
	f.server.mux = http.NewServeMux()
	f.dir, f.enroll = dir, f.server.strand().ResolveEnrollment(dir, projects)
	f.server.handler = f.server.privateGuard(f.server.mux)
}

func (f *enrollFixture) post(t *testing.T, path string, body any, want int, customize ...func(*http.Request)) string {
	t.Helper()
	out := string(f.call(t, "POST", path, body, want, append([]func(*http.Request){func(r *http.Request) { r.Header.Set("Origin", reviewerOrigin) }}, customize...)...))
	if strings.Contains(out, enrollCode) {
		t.Fatal("response repeats the code")
	}
	return out
}

func (f *enrollFixture) prompt(t *testing.T) string {
	t.Helper()
	var out struct{ Prompt string }
	syncMust(t, json.Unmarshal([]byte(f.post(t, strandapi.EnrollPath, map[string]string{"code": enrollCode}, 200)), &out))
	return out.Prompt
}

func (f *enrollFixture) files(t *testing.T) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(f.dir)
	syncMust(t, err)
	found := map[string]string{}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(f.dir, e.Name()))
		syncMust(t, err)
		found[e.Name()] = string(data)
	}
	return found
}

func TestStrandEnrollRegistersOnceAndSurvivesRestart(t *testing.T) {
	f := newEnrollFixture(t)
	var off *strandapi.Enrollment
	if off.Key("writer") != nil || f.enroll.Key("writer") != nil {
		t.Fatal("key before registration")
	}
	if got := string(f.call(t, "GET", strandapi.EnrollPath, "", 200)); strings.TrimSpace(got) != `{"registered":false}` {
		t.Fatal(got)
	}
	prompt := f.prompt(t)
	for _, want := range []string{`"userVerification":"required"`, `"attestation":"none"`, `"id":"review.example.invalid"`} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt lacks %s: %s", want, prompt)
		}
	}
	if len(f.files(t)) != 0 {
		t.Fatal("asking for a prompt saved something")
	}
	device := newEnrollDevice(t)
	answer := map[string]string{"response": device.create(t, prompt)}

	// Two copies of one valid answer register one key.
	codes := make(chan int, 2)
	body, err := json.Marshal(answer)
	syncMust(t, err)
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			r := httptest.NewRequest("POST", strandapi.EnrollFinishPath+"?project=fixture", strings.NewReader(string(body)))
			r.AddCookie(f.cookie)
			r.Header.Set("X-CSRF-Token", f.csrf)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", reviewerOrigin)
			w := httptest.NewRecorder()
			f.server.handler.ServeHTTP(w, r)
			codes <- w.Code
		})
	}
	wg.Wait()
	if a, b := <-codes, <-codes; a+b != 200+409 {
		t.Fatal(a, b)
	}

	path := filepath.Join(f.dir, strandapi.EnrollFile)
	info, err := os.Stat(path)
	syncMust(t, err)
	saved := f.files(t)
	if info.Mode().Perm() != 0600 || len(saved) != 1 || strings.Contains(saved[strandapi.EnrollFile], enrollCode) {
		t.Fatal(info.Mode(), saved)
	}
	decide := func() {
		t.Helper()
		key := f.enroll.Key("writer")
		if key == nil || f.enroll.Key("other") != nil || f.enroll.Key("") != nil {
			t.Fatal("wrong key")
		}
		c := gates.Challenge{Who: access.User("writer"), Ref: strand.BeadRef{Project: "fixture", Bead: "one"}, Digest: "d", Snapshot: "r1"}
		prompt, err := key.Begin(context.Background(), c)
		syncMust(t, err)
		if key.Finish(context.Background(), c, newEnrollDevice(t).sign(t, prompt)) == nil {
			t.Fatal("another device confirmed")
		}
		prompt, err = key.Begin(context.Background(), c)
		syncMust(t, err)
		syncMust(t, key.Finish(context.Background(), c, device.sign(t, prompt)))
	}
	decide() // usable at once
	for range 2 {
		if got := string(f.call(t, "GET", strandapi.EnrollPath, "", 200)); strings.TrimSpace(got) != `{"registered":true}` {
			t.Fatal(got)
		}
		f.post(t, strandapi.EnrollPath, map[string]string{"code": enrollCode}, 409)
		f.post(t, strandapi.EnrollFinishPath, answer, 409)
		f.start(t)
		decide()
	}
	// A new code doesn't reopen setup.
	t.Setenv("AMYTHEST_STRAND_ENROLL", enrollConfig(reviewerOrigin, "writer", "another-synthetic-code-2"))
	f.start(t)
	f.post(t, strandapi.EnrollPath, map[string]string{"code": "another-synthetic-code-2"}, 409)
	decide()
	if f.files(t)[strandapi.EnrollFile] != saved[strandapi.EnrollFile] {
		t.Fatal("registration changed")
	}
	// The saved file is also a valid pinned registration.
	if keys, err := strandapi.Passkeys(f.dir, saved[strandapi.EnrollFile], false); err != nil || keys["writer"] == nil {
		t.Fatal(err)
	}
}

func TestStrandEnrollRefusesBadAnswers(t *testing.T) {
	f := newEnrollFixture(t)
	for name, change := range map[string]func(*enrollDevice){
		"no user verification": func(d *enrollDevice) { d.flags = 1 },
		"no user presence":     func(d *enrollDevice) { d.flags = 4 },
		"other origin":         func(d *enrollDevice) { d.origin = "https://elsewhere.invalid" },
		"other relying party":  func(d *enrollDevice) { d.rp = "example.invalid" },
		"mismatched ID":        func(d *enrollDevice) { d.rawID = []byte("some other credential") },
	} {
		t.Run(name, func(t *testing.T) {
			device := newEnrollDevice(t)
			change(device)
			prompt := f.prompt(t)
			f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": device.create(t, prompt)}, 403)
			// That prompt is used up, even for a good answer.
			f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": newEnrollDevice(t).create(t, prompt)}, 403)
		})
	}
	good := newEnrollDevice(t)
	f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": "{}"}, 403)
	// Only the newest prompt counts. A stale answer doesn't use it up.
	old, prompt := f.prompt(t), f.prompt(t)
	f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": good.create(t, old)}, 403)
	// Neither does an answer from another session of the same owner.
	token, session, err := f.server.kanbanAuth.NewSession(time.Now())
	syncMust(t, err)
	f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": good.create(t, prompt)}, 403, func(r *http.Request) {
		r.Header.Set("Cookie", kanbanSessionCookie+"="+token)
		r.Header.Set("X-CSRF-Token", session.CSRF)
	})
	f.enroll.ExpirePending()
	f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": good.create(t, prompt)}, 403)
	// A restart forgets prompts.
	prompt = f.prompt(t)
	f.start(t)
	f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": good.create(t, prompt)}, 403)
	if f.enroll.Key("writer") != nil || len(f.files(t)) != 0 {
		t.Fatal("a refused answer was saved")
	}
	// A key put there by someone else meanwhile wins and isn't loaded.
	prompt = f.prompt(t)
	path := filepath.Join(f.dir, strandapi.EnrollFile)
	syncMust(t, os.WriteFile(path, []byte("theirs"), 0600))
	f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": good.create(t, prompt)}, 409)
	if err := f.enroll.Save([]byte("mine")); err != strandapi.ErrEnrollTaken {
		t.Fatal(err)
	}
	if got := f.files(t); len(got) != 1 || got[strandapi.EnrollFile] != "theirs" || f.enroll.Key("writer") != nil {
		t.Fatal(got)
	}
	syncMust(t, os.Remove(path))
	// Nothing is accepted unless it was saved.
	prompt = f.prompt(t)
	syncMust(t, os.Chmod(f.dir, 0755))
	f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": good.create(t, prompt)}, 503)
	syncMust(t, os.Chmod(f.dir, 0700))
	if f.enroll.Key("writer") != nil || len(f.files(t)) != 0 {
		t.Fatal("accepted an unsaved key")
	}
	f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": good.create(t, f.prompt(t))}, 200)
}

func TestStrandEnrollGuards(t *testing.T) {
	f := newEnrollFixture(t)
	start, answer := map[string]string{"code": enrollCode}, map[string]string{"response": "{}"}
	for _, tc := range []struct {
		method, path string
		body         any
	}{{"GET", strandapi.EnrollPath, ""}, {"POST", strandapi.EnrollPath, start}, {"POST", strandapi.EnrollFinishPath, answer}} {
		check := func(want int, set func(*http.Request)) {
			t.Helper()
			f.call(t, tc.method, tc.path, tc.body, want, func(r *http.Request) { r.Header.Set("Origin", reviewerOrigin) }, set)
		}
		check(401, func(r *http.Request) { r.Header.Del("Cookie") })
		check(403, func(r *http.Request) { r.AddCookie(f.cookie) })
		for _, origin := range []string{"https://other.invalid", "http://review.example.invalid", "null"} {
			check(403, func(r *http.Request) { r.Header.Set("Origin", origin) })
		}
		check(403, func(r *http.Request) { r.Header.Add("Origin", reviewerOrigin) })
		check(404, func(r *http.Request) { r.URL.RawQuery = "project=unknown" })
		for _, bad := range []string{"", "project=", "project=fixture&code=" + enrollCode, "project=fixture&project=other"} {
			check(400, func(r *http.Request) { r.URL.RawQuery = bad })
		}
		for _, kind := range []string{"reader", "collector"} {
			token, _, err := f.server.kanbanAuth.CreateCredential("agent", kind, time.Now(), time.Hour)
			syncMust(t, err)
			check(403, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) })
		}
		// Even without the private guard in front.
		r := httptest.NewRequest(tc.method, tc.path+"?project=fixture", strings.NewReader("{}"))
		r.AddCookie(f.cookie)
		r.Header.Set("X-CSRF-Token", f.csrf)
		r.Header.Set("Origin", reviewerOrigin)
		r.Header.Set("Authorization", "Bearer x")
		w := httptest.NewRecorder()
		f.server.mux.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatal(w.Code)
		}
		if tc.method == "GET" {
			continue
		}
		check(403, func(r *http.Request) { r.Header.Del("Origin") })
		check(403, func(r *http.Request) { r.Header.Del("X-CSRF-Token") })
		check(403, func(r *http.Request) { r.Header.Set("X-CSRF-Token", "wrong") })
		check(403, func(r *http.Request) { r.Header.Add("X-CSRF-Token", f.csrf) })
		check(415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
		for _, body := range []string{"", "{}", "null", `{"code":null}`, `{"code":"a","code":"b"}`, `{"code":"a","response":"b"}`, `{"Code":"a"}`, `{"response":"a"}{}`} {
			f.post(t, tc.path, body, 400)
		}
	}
	f.call(t, "PUT", strandapi.EnrollPath, start, 405)
	f.call(t, "GET", strandapi.EnrollFinishPath, "", 405)
	for _, code := range []string{"", "wrong-synthetic-code-00001", enrollCode + "\n", " " + enrollCode, strings.ToUpper(enrollCode)} {
		f.post(t, strandapi.EnrollPath, map[string]string{"code": code}, 403)
	}
	// Both grants are needed, on the project that is asked for.
	for _, caps := range [][]access.Capability{nil, {access.Read}, {access.Review}, {access.Read, access.Edit, access.Run}} {
		f.src.Grants = map[access.Identity][]access.Capability{access.User("other"): {access.Read, access.Review}}
		if caps != nil {
			f.src.Grants[access.User("writer")] = caps
		}
		f.start(t)
		f.post(t, strandapi.EnrollPath, start, 403)
		f.call(t, "GET", strandapi.EnrollPath, "", 403)
	}
	// So is being the configured owner.
	f.src.Grants = map[access.Identity][]access.Capability{access.User("writer"): {access.Read, access.Review}}
	t.Setenv("AMYTHEST_STRAND_ENROLL", enrollConfig(reviewerOrigin, "other", enrollCode))
	f.start(t)
	f.post(t, strandapi.EnrollPath, start, 403)
	f.call(t, "GET", strandapi.EnrollPath, "", 403)
	// A matching digest of a short, guessable code is still refused.
	t.Setenv("AMYTHEST_STRAND_ENROLL", enrollConfig(reviewerOrigin, "writer", "1234"))
	f.start(t)
	f.post(t, strandapi.EnrollPath, map[string]string{"code": "1234"}, 403)
	if len(f.files(t)) != 0 {
		t.Fatal("a refused request saved something")
	}
}

func TestStrandEnrollConfigurationFailsClosed(t *testing.T) {
	f := newEnrollFixture(t)
	off := func(what string) {
		t.Helper()
		f.start(t)
		if f.enroll != nil || f.enroll.Key("writer") != nil {
			t.Fatal("setup enabled with " + what)
		}
		f.call(t, "GET", strandapi.EnrollPath, "", 404)
	}
	valid := enrollConfig(reviewerOrigin, "writer", enrollCode)
	for _, raw := range []string{
		"", "{}", "null", "[]", valid + "{}", strings.Replace(valid, `"user"`, `"User"`, 1), strings.Replace(valid, "{", `{"extra":1,`, 1),
		strings.Replace(valid, "{", `{"user":"writer",`, 1),
		enrollConfig(reviewerOrigin, "", enrollCode), enrollConfig(reviewerOrigin, " writer", enrollCode),
		enrollConfig(reviewerOrigin+"/", "writer", enrollCode), enrollConfig("http://review.example.invalid", "writer", enrollCode),
		enrollConfig("https://user@review.example.invalid", "writer", enrollCode), enrollConfig("https://elsewhere.invalid", "writer", enrollCode),
		enrollConfig("http://localhost", "writer", enrollCode), enrollConfig("", "writer", enrollCode),
		fmt.Sprintf(`{"origin":%q,"user":"writer","code_sha256":"%X"}`, reviewerOrigin, sha256.Sum256([]byte(enrollCode))),
		fmt.Sprintf(`{"origin":%q,"user":"writer","code_sha256":%q}`, reviewerOrigin, enrollCode),
		fmt.Sprintf(`{"origin":%q,"user":"writer","code_sha256":""}`, reviewerOrigin),
	} {
		t.Setenv("AMYTHEST_STRAND_ENROLL", raw)
		off("configuration " + raw)
	}
	t.Setenv("AMYTHEST_STRAND_ENROLL", valid)
	// Even a broken pinned registration is never bypassed.
	for _, pinned := range []string{"{}", "broken"} {
		t.Setenv("AMYTHEST_STRAND_PASSKEYS", pinned)
		off("pinned passkeys")
	}
	t.Setenv("AMYTHEST_STRAND_PASSKEYS", "")

	f.start(t)
	device := newEnrollDevice(t)
	f.post(t, strandapi.EnrollFinishPath, map[string]string{"response": device.create(t, f.prompt(t))}, 200)
	path := filepath.Join(f.dir, strandapi.EnrollFile)
	saved := f.files(t)[strandapi.EnrollFile]
	// A saved key belongs to one origin and user.
	t.Setenv("AMYTHEST_STRAND_ENROLL", enrollConfig(reviewerOrigin, "other", enrollCode))
	off("another user")
	f.server.cfg.AuthPublicURL = "https://elsewhere.invalid"
	t.Setenv("AMYTHEST_STRAND_ENROLL", enrollConfig("https://elsewhere.invalid", "writer", enrollCode))
	off("another origin")
	f.server.cfg.AuthPublicURL = reviewerOrigin
	t.Setenv("AMYTHEST_STRAND_ENROLL", valid)
	// A damaged or exposed file turns setup off and stays as it was.
	for _, bad := range []string{"", "{}", saved[:len(saved)-4], saved + saved, strings.Replace(saved, `"user":"writer"`, `"user":"other"`, 1),
		strings.Replace(saved, `"reviewers":[`, `"reviewers":[{},`, 1), strings.Repeat(" ", 1<<16) + saved} {
		syncMust(t, os.WriteFile(path, []byte(bad), 0600))
		off("a damaged registration")
		if f.files(t)[strandapi.EnrollFile] != bad {
			t.Fatal("damaged registration was replaced")
		}
	}
	syncMust(t, os.WriteFile(path, []byte(saved), 0600))
	syncMust(t, os.Chmod(path, 0644))
	off("a readable registration")
	syncMust(t, os.Rename(path, path+".moved"))
	syncMust(t, os.Chmod(path+".moved", 0600))
	syncMust(t, os.Symlink(path+".moved", path))
	off("a linked registration")
	syncMust(t, os.Rename(path+".moved", path))
	// So does a damaged signature counter.
	f.start(t)
	counter := f.enroll.Key("writer").StatePath()
	syncMust(t, os.WriteFile(counter, []byte("{}"), 0600))
	off("a damaged counter")
	syncMust(t, os.Remove(counter))
	f.start(t)
	if f.enroll.Key("writer") == nil {
		t.Fatal("valid registration was not restored")
	}
}

// The real component, guarded routes and a virtual authenticator in Chromium.
// The key it registers then confirms one synthetic decision.
func TestStrandEnrollInBrowser(t *testing.T) {
	playwright := os.Getenv("STRAND_DECISIONS_TEST_PLAYWRIGHT")
	if playwright == "" {
		t.Skip("set STRAND_DECISIONS_TEST_PLAYWRIGHT to an existing playwright-core installation")
	}
	browsers := os.Getenv("PLAYWRIGHT_BROWSERS_PATH")
	if browsers == "" {
		cache, err := os.UserCacheDir()
		syncMust(t, err)
		browsers = filepath.Join(cache, "ms-playwright")
	}
	for name, lost := range map[string]bool{"answered": false, "answer lost": true} {
		t.Run(name, func(t *testing.T) { enrollInBrowser(t, playwright, browsers, lost) })
	}
}

func enrollInBrowser(t *testing.T, playwright, browsers string, lost bool) {
	f := newEnrollFixture(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.server.handler.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	origin := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	f.server.cfg.AuthPublicURL, f.server.cfg.AuthAllowHTTP = origin, true // loopback only
	t.Setenv("AMYTHEST_STRAND_ENROLL", enrollConfig(origin, "writer", enrollCode))
	f.start(t)
	c := gates.Challenge{Who: access.User("writer"), Ref: strand.BeadRef{Project: "fixture", Bead: "one"}, Digest: "d", Snapshot: "r1"}
	f.server.mux.HandleFunc("GET /test/prompt", func(w http.ResponseWriter, r *http.Request) {
		prompt, err := f.enroll.Key("writer").Begin(r.Context(), c)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		io.WriteString(w, prompt)
	})
	var confirmed atomic.Bool
	f.server.mux.HandleFunc("POST /test/finish", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		confirmed.Store(f.enroll.Key("writer").Finish(r.Context(), c, string(body)) == nil)
	})

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../../web/kanban-ui/StrandPasskeySetup.integration.mjs", playwright)
	cmd.Env = []string{"HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "PLAYWRIGHT_BROWSERS_PATH=" + browsers,
		"BROWSER=" + os.Getenv("STRAND_DECISIONS_TEST_BROWSER"), "SCREENSHOTS=" + os.Getenv("STRAND_DECISIONS_TEST_SCREENSHOTS")}
	input, err := json.Marshal(map[string]any{"origin": origin, "cookie": kanbanSessionCookie, "token": f.cookie.Value, "csrf": f.csrf, "code": enrollCode, "lost": lost})
	syncMust(t, err)
	cmd.Stdin = bytes.NewReader(input) // keep the session out of the process list
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !confirmed.Load() {
		t.Fatal("the registered passkey did not confirm a decision")
	}
	f.start(t)
	if f.enroll.Key("writer") == nil || len(f.files(t)) != 2 { // the key and its counter
		t.Fatal("registration not restored", f.files(t))
	}
}
