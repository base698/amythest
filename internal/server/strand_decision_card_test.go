package server

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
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

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/artifact"
	"github.com/base698/amythest/internal/strand/gates"
	"github.com/base698/amythest/internal/strand/gcs"
	"github.com/base698/amythest/internal/strand/inbox"
	"github.com/base698/amythest/internal/strand/storage"
	"github.com/base698/amythest/internal/strand/store"
)

// cardPasskey verifies real WebAuthn assertions against one throwaway key. It
// exists only in this test. Production still has no ceremony.
type cardPasskey struct {
	origin string
	id     []byte
	key    *ecdsa.PublicKey

	mu       sync.Mutex
	asked    map[string]gates.Challenge
	accepted []gates.Challenge
}

func (p *cardPasskey) Begin(_ context.Context, c gates.Challenge) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	challenge := base64.RawURLEncoding.EncodeToString(nonce)
	p.asked[challenge] = c
	prompt, err := json.Marshal(map[string]any{"publicKey": map[string]any{
		"challenge": challenge, "timeout": 60000, "rpId": "localhost", "userVerification": "required",
		"allowCredentials": []any{map[string]string{"type": "public-key", "id": base64.RawURLEncoding.EncodeToString(p.id)}},
	}})
	return string(prompt), err
}

func (p *cardPasskey) Finish(_ context.Context, c gates.Challenge, response string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	var got struct {
		ID, Type string
		Response struct{ AuthenticatorData, ClientDataJSON, Signature string }
	}
	if err := json.Unmarshal([]byte(response), &got); err != nil {
		return err
	}
	var client struct{ Type, Challenge, Origin string }
	raw := base64.RawURLEncoding
	id, e1 := raw.DecodeString(got.ID)
	data, e2 := raw.DecodeString(got.Response.AuthenticatorData)
	signed, e3 := raw.DecodeString(got.Response.ClientDataJSON)
	sig, e4 := raw.DecodeString(got.Response.Signature)
	if err := errors.Join(e1, e2, e3, e4, json.Unmarshal(signed, &client)); err != nil {
		return err
	}
	party, clientHash := sha256.Sum256([]byte("localhost")), sha256.Sum256(signed)
	digest := sha256.Sum256(append(slices.Clone(data), clientHash[:]...))
	const presentAndVerified = 0x05
	if got.Type != "public-key" || !bytes.Equal(id, p.id) || client.Type != "webauthn.get" || client.Origin != p.origin ||
		len(data) < 37 || !bytes.Equal(data[:32], party[:]) || data[32]&presentAndVerified != presentAndVerified ||
		!ecdsa.VerifyASN1(p.key, digest[:], sig) {
		return errors.New("invalid assertion")
	}
	// A genuine signature counts only for the exact decision it was asked for.
	if asked, ok := p.asked[client.Challenge]; !ok || asked != c {
		return errors.New("wrong or used prompt")
	}
	delete(p.asked, client.Challenge)
	p.accepted = append(p.accepted, c)
	return nil
}

// The rendered card in a real browser, the guarded private routes on a loopback
// listener, a temporary bd project and generated evidence. The script drives
// the page. Commands on its pipe stand in for the agent in another session.
func TestStrandDecisionCard(t *testing.T) {
	playwright := os.Getenv("STRAND_DECISIONS_TEST_PLAYWRIGHT")
	if playwright == "" {
		t.Skip("set STRAND_DECISIONS_TEST_PLAYWRIGHT to an existing playwright-core installation")
	}
	nodeJS, err := exec.LookPath("node")
	syncMust(t, err)
	browsers := os.Getenv("PLAYWRIGHT_BROWSERS_PATH")
	if browsers == "" {
		cache, err := os.UserCacheDir()
		syncMust(t, err)
		browsers = filepath.Join(cache, "ms-playwright")
	}

	dir, run := syncReplica(t)
	issue := func(id, title string, w strand.Workgraph, args ...string) {
		t.Helper()
		b, err := json.Marshal(map[string]any{"workgraph": w, "foreign": "secret-metadata"})
		syncMust(t, err)
		run(append([]string{"create", "--id=wg-" + id, "--title=" + title, "--metadata=" + string(b)}, args...)...)
	}
	issue("root", "Quarterly report", strand.Workgraph{ID: "root", Flows: []strand.Flow{
		{From: "workgraph:build", To: "workgraph:check", Entry: "wg-use", Gate: "approval"},
		{From: "workgraph:build", To: "workgraph:check", Entry: "wg-other", Gate: "approval"},
	}}, "--type=epic")
	issue("build", "Build the report", strand.Workgraph{ID: "build", ParentID: "root"}, "--type=epic")
	issue("check", "Check the report", strand.Workgraph{ID: "check", ParentID: "root"}, "--type=epic")
	member := func(id, title, parent string) {
		issue(id, title, strand.Workgraph{ParentID: parent, Member: &strand.Session{ID: "private-session-" + id, Review: "approved"}})
	}
	member("made", "Make the report", "build")
	member("use", "Publish the report", "check")
	member("other", "Archive the report", "check")
	run("create", "--id=wg-next", "--title=Tell the team")
	run("dep", "add", "wg-next", "wg-use")

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	base, err := store.Open(ctx, dir)
	syncMust(t, err)
	initial, err := base.Read(ctx)
	syncMust(t, err)

	f := newInboxFixture(t, dir, initial.ProjectID)
	for _, name := range []string{"HISTORY", "NOTES"} {
		t.Setenv("AMYTHEST_STRAND_"+name, "")
	}
	f.server.cfg.DataDir, f.server.cfg.AuthAllowHTTP = t.TempDir(), true // loopback only
	maker := access.Client("maker")
	f.src.Grants[maker] = []access.Capability{access.Read, access.Edit, access.Run}
	edits, err := json.Marshal(map[string]strandEditSource{"fixture": f.src})
	syncMust(t, err)
	t.Setenv("AMYTHEST_STRAND_EDITS", string(edits))
	views := map[string]string{"fixture": f.view}
	viewJSON, err := json.Marshal(views)
	syncMust(t, err)

	var handler atomic.Pointer[http.Handler]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { (*handler.Load()).ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	origin := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)

	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	syncMust(t, err)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(private)
	syncMust(t, err)
	person := &cardPasskey{origin: origin, id: []byte("throwaway-passkey"), key: &private.PublicKey, asked: map[string]gates.Challenge{}}
	var starts struct {
		sync.Mutex
		beads []string
	}
	pins := ""
	var opts *strandInboxOptions
	mount := func() {
		t.Helper()
		f.server.mux, f.server.strandOutputs = http.NewServeMux(), nil
		root := f.root
		if opts != nil {
			root = "" // replace the default inbox mount, as a custom build does
		}
		t.Setenv("AMYTHEST_STRAND_INBOX", root)
		f.server.mountStrandViews(string(viewJSON))
		if opts != nil {
			t.Setenv("AMYTHEST_STRAND_INBOX", f.root)
			f.server.mountStrandInbox(views, *opts)
		}
		f.server.mountStrandArtifacts(pins)
		h := f.server.privateGuard(f.server.mux)
		handler.Store(&h)
	}
	mount()

	// No approval rule or state is written by hand: enrollment reads the two
	// handoff gates from the graph, and only the browser can decide them.
	key, err := hex.DecodeString(f.src.KeyHex)
	syncMust(t, err)
	authority := gates.Authority{Key: [32]byte(key), Verifier: inboxLogin{f.server.kanbanAuth},
		Grants: func(string) map[access.Identity][]access.Capability { return f.src.Grants }}
	syncMust(t, base.ForRequest(authority, access.Proof{}).EnableGates(ctx, initial.Revision, nil))
	worker := base.ForRequest(authority, access.Proof{Bearer: "maker"})
	made := strand.BeadRef{Project: initial.ProjectID, Bead: "wg-made"}
	bd := pauseBD(t) // counts bd writes

	objects := filepath.Join(f.server.cfg.DataDir, "strand-objects")
	local, err := storage.NewLocal(objects)
	syncMust(t, err)
	// The agent publishes generated evidence under its own identity. Pinning
	// the served copy is the administrator's separate step.
	publish := func(text string, pin bool) {
		t.Helper()
		files := t.TempDir()
		syncMust(t, os.WriteFile(filepath.Join(files, "report.html"), []byte(text), 0600))
		p, err := artifact.Capture(files, "report.html", "maker")
		syncMust(t, err)
		m := artifact.Manifest{Version: artifact.Version, Bead: made.Bead, Inputs: []string{p.Path}, Artifacts: []artifact.Pointer{p}}
		manifest, err := gcs.Publish(ctx, local, files, m, "fixture")
		syncMust(t, err)
		now, err := base.Read(ctx)
		syncMust(t, err)
		syncMust(t, worker.Publish(ctx, now.Revision, made, m))
		if pin {
			pins = artifactSettings(t, strandPublication{Project: initial.ProjectID, Bead: made.Bead, Reader: "writer", OID: manifest.OID, Size: manifest.Size})
			mount()
		}
	}
	type snapshot struct {
		Revision string            `json:"revision"`
		Status   map[string]string `json:"status"`
		Starts   []string          `json:"starts"`
		Writes   int               `json:"writes"`
		Accepted []string          `json:"accepted"` // versions with a verified signature
		History  []inbox.Past      `json:"history"`
	}
	state := func() snapshot {
		t.Helper()
		v, err := base.Read(ctx)
		syncMust(t, err)
		s := snapshot{Revision: v.Revision, Status: map[string]string{}, Starts: []string{}, Writes: bd.writes(t), Accepted: []string{}}
		for _, n := range v.Nodes {
			s.Status[n.ID] = n.Status
		}
		starts.Lock()
		s.Starts = append(s.Starts, starts.beads...)
		starts.Unlock()
		person.mu.Lock()
		for _, c := range person.accepted {
			s.Accepted = append(s.Accepted, c.Decision.Seen)
		}
		person.mu.Unlock()
		r := httptest.NewRequest("GET", origin+strandInboxPath+"?project=fixture", nil)
		r.AddCookie(f.cookie)
		w := httptest.NewRecorder()
		(*handler.Load()).ServeHTTP(w, r)
		var q strandInboxView
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &q) != nil {
			t.Fatalf("inbox got %d: %s", w.Code, w.Body)
		}
		s.History = q.History
		return s
	}

	other, second, err := f.server.kanbanAuth.NewSession(time.Now())
	syncMust(t, err)
	cmd := exec.CommandContext(ctx, nodeJS, "../../web/kanban-ui/StrandDecisions.integration.mjs", playwright)
	if shots := os.Getenv("STRAND_DECISIONS_TEST_SCREENSHOTS"); shots != "" {
		cmd.Args = append(cmd.Args, shots)
	}
	cmd.Env = []string{"HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "PLAYWRIGHT_BROWSERS_PATH=" + browsers}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	syncMust(t, err)
	out, err := cmd.StdoutPipe()
	syncMust(t, err)
	syncMust(t, cmd.Start())
	enc := json.NewEncoder(in)
	syncMust(t, enc.Encode(map[string]any{
		"origin": origin, "projectId": initial.ProjectID, "cookie": kanbanSessionCookie,
		"sessions": []map[string]string{{"token": f.cookie.Value, "csrf": f.csrf}, {"token": other, "csrf": second.CSRF}},
		"passkey":  map[string]string{"id": base64.StdEncoding.EncodeToString(person.id), "key": base64.StdEncoding.EncodeToString(pkcs8)},
	}))
	scan := bufio.NewScanner(out)
	scan.Buffer(nil, 1<<20)
	var done bool
	for scan.Scan() {
		var msg struct {
			Do, Text string
			Pin      bool
		}
		syncMust(t, json.Unmarshal(scan.Bytes(), &msg))
		var reply any = true
		switch msg.Do {
		case "evidence":
			publish(msg.Text, msg.Pin)
		case "ceremony":
			opts = &strandInboxOptions{Ceremony: person, Start: func(_ context.Context, r inbox.Release) error {
				starts.Lock()
				defer starts.Unlock()
				starts.beads = append(starts.beads, r.Bead.Bead) // never a real agent
				return nil
			}}
			mount()
		case "state":
			reply = state()
		case "log":
			t.Log(msg.Text)
		case "done":
			done = true
		default:
			t.Fatalf("unknown command %q", msg.Do)
		}
		syncMust(t, enc.Encode(reply))
	}
	in.Close()
	if err := cmd.Wait(); err != nil || !done || scan.Err() != nil {
		t.Fatalf("decision card failed: %v %v\n%s", err, scan.Err(), stderr.String())
	}
}
