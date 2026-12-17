package strandapi

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/base698/amythest/internal/strand/access"
)

const (
	EnrollPath       = InboxPath + "/enroll"
	EnrollFinishPath = EnrollPath + "/finish"
	EnrollFile       = "enrolled-passkey.json"
	// 16 random bytes take 22 characters in Base64 and 32 in hex. Refusing
	// anything shorter keeps guessing out of reach without a lockout, which
	// someone holding the owner's cookie could trigger on purpose.
	strandEnrollMinCode = 22
)

var (
	errEnrollCode  = errors.New("setup code not accepted")
	ErrEnrollTaken = errors.New("a passkey is already registered")
	errEnrollProof = errors.New("registration not accepted")
)

// The administrator names the one owner and gives that person the code
// separately. Only its digest is configured here.
type strandEnrollConfig struct {
	Origin     string `json:"origin"`
	User       string `json:"user"`
	CodeSHA256 string `json:"code_sha256"`
}

// Enrollment registers the first review passkey, once. A session cookie
// is not enough, because an agent can hold it: starting also takes the code.
// Nothing here replaces or removes a key.
type Enrollment struct {
	dir, origin, user string
	code              [sha256.Size]byte
	allowHTTP         bool
	verifier          *webauthn.WebAuthn

	mu      sync.Mutex
	pending *pendingEnrollment
	current *Passkey
}

type pendingEnrollment struct {
	cookie  [sha256.Size]byte
	person  *Passkey
	session webauthn.SessionData
}

// Enrollment mounts the setup routes and restores a key saved earlier.
// It returns nil when setup is off, or when the configuration or the saved key
// is wrong. It never repairs or ignores a saved key that it can't verify.
func (s *Handler) ResolveEnrollment(dir string, projects map[string]EditProject) *Enrollment {
	raw := os.Getenv("AMYTHEST_STRAND_ENROLL")
	if raw == "" {
		return nil
	}
	if s.cfg().AuthMode != "private" || s.kanbanAuth() == nil || len(projects) == 0 || os.Getenv("AMYTHEST_STRAND_PASSKEYS") != "" {
		slog.Warn("Strand passkey setup disabled: it needs a private inbox without pinned passkeys")
		return nil
	}
	e, err := newStrandEnrollment(dir, raw, s.cfg().AuthPublicURL, s.cfg().AuthAllowHTTP)
	if err != nil {
		slog.Warn("Strand passkey setup disabled: check its configuration and the saved passkey")
		return nil
	}
	handler := func(w http.ResponseWriter, r *http.Request) { s.serveStrandEnrollment(w, r, e, projects) }
	s.mux().HandleFunc(EnrollPath, handler)
	s.mux().HandleFunc(EnrollFinishPath, handler)
	return e
}

func newStrandEnrollment(dir, raw, publicURL string, allowHTTP bool) (*Enrollment, error) {
	var cfg strandEnrollConfig
	if len(raw) > 1<<16 || !decodePair([]byte(raw), &cfg) || cfg.User == "" || cfg.User != strings.TrimSpace(cfg.User) {
		return nil, access.ErrUnconfirmed
	}
	code, err := hex.DecodeString(cfg.CodeSHA256)
	if err != nil || len(code) != sha256.Size || cfg.CodeSHA256 != strings.ToLower(cfg.CodeSHA256) {
		return nil, access.ErrUnconfirmed
	}
	// The same rules as Passkeys. The server's public address, if set,
	// has to be this origin, since no browser could finish anywhere else.
	u, err := url.Parse(cfg.Origin)
	if err != nil || u.User != nil || u.Hostname() == "" || cfg.Origin != u.Scheme+"://"+u.Host ||
		u.Scheme != "https" && !(allowHTTP && u.Scheme == "http" && u.Hostname() == "localhost") {
		return nil, access.ErrUnconfirmed
	}
	if publicURL != "" {
		if p, err := url.Parse(publicURL); err != nil || p.Scheme+"://"+p.Host != cfg.Origin {
			return nil, access.ErrUnconfirmed
		}
	}
	verifier, err := webauthn.New(&webauthn.Config{
		RPID: u.Hostname(), RPDisplayName: "Amythest", RPOrigins: []string{cfg.Origin},
		Timeouts: webauthn.TimeoutsConfig{Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: 5 * time.Minute}},
	})
	if err != nil {
		return nil, err
	}
	e := &Enrollment{dir: dir, origin: cfg.Origin, user: cfg.User, code: [sha256.Size]byte(code), allowHTTP: allowHTTP, verifier: verifier}
	if err := e.restore(); err != nil {
		return nil, err
	}
	return e, nil
}

// key returns the registered passkey of exactly this user, or nil. Check the
// result before assigning it to an interface.
func (e *Enrollment) Key(user string) *Passkey {
	if e == nil || user != e.user {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.current
}

// ExpirePending forces any active enrollment prompt to expire immediately.
func (e *Enrollment) ExpirePending() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pending != nil {
		e.pending.session.Expires = time.Now().Add(-time.Second)
	}
}

func (e *Enrollment) path() string { return filepath.Join(e.dir, EnrollFile) }

// A file that appeared since startup also counts, such as one saved by another
// process or put back from a backup. It takes a restart to load it.
func (e *Enrollment) Taken() bool {
	_, err := os.Lstat(e.path())
	return e.current != nil || !errors.Is(err, os.ErrNotExist)
}

func (e *Enrollment) Registered() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.Taken()
}

// begin hands out one prompt. Only someone with the code gets this far, so a
// new prompt replaces the last one.
func (e *Enrollment) Begin(cookie, code string) (string, error) {
	sum := sha256.Sum256([]byte(code))
	if subtle.ConstantTimeCompare(sum[:], e.code[:]) != 1 || len(code) < strandEnrollMinCode {
		return "", errEnrollCode
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Taken() {
		return "", ErrEnrollTaken
	}
	handle := make([]byte, 32)
	if _, err := rand.Read(handle); err != nil {
		return "", err
	}
	person := &Passkey{user: e.user, handle: handle}
	prompt, session, err := e.verifier.BeginRegistration(person,
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementPreferred, UserVerification: protocol.VerificationRequired,
		}))
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(prompt)
	if err != nil {
		return "", err
	}
	e.pending = &pendingEnrollment{sha256.Sum256([]byte(cookie)), person, *session}
	return string(data), nil
}

// finish checks the browser's answer to the last prompt, saves the public key
// and only then accepts it for decisions.
func (e *Enrollment) Finish(cookie, response string) error {
	answer, err := protocol.ParseCredentialCreationResponseBytes([]byte(response))
	if err != nil || answer.ID != base64.RawURLEncoding.EncodeToString(answer.RawID) {
		return errEnrollProof
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Taken() {
		return ErrEnrollTaken
	}
	p := e.pending
	if p == nil || p.cookie != sha256.Sum256([]byte(cookie)) || p.session.Challenge != answer.Response.CollectedClientData.Challenge {
		return errEnrollProof
	}
	e.pending = nil // each prompt gets one answer
	if !time.Now().Before(p.session.Expires) {
		return errEnrollProof
	}
	got, err := e.verifier.CreateCredential(p.person, p.session, answer)
	if err != nil || !got.Flags.UserPresent || !got.Flags.UserVerified || !bytes.Equal(got.ID, answer.RawID) {
		return errEnrollProof
	}
	raw, err := json.Marshal(PasskeyConfig{Origin: e.origin, Reviewers: []PasskeyRecord{{
		User: e.user, Handle: p.person.handle, ID: got.ID, PublicKey: got.PublicKey,
		BackupEligible: got.Flags.BackupEligible, SignCount: got.Authenticator.SignCount,
	}}})
	if err != nil {
		return err
	}
	// Load it the way a restart will, so that nothing unusable is saved.
	k, err := e.load(raw)
	if err != nil {
		return errEnrollProof
	}
	if err := e.Save(raw); err != nil {
		return err
	}
	e.current = k
	return nil
}

// The file has the format of AMYTHEST_STRAND_PASSKEYS, with one reviewer. It
// counts only for the configured origin and user.
func (e *Enrollment) load(raw []byte) (*Passkey, error) {
	var cfg PasskeyConfig
	if !decodePair(raw, &cfg) || cfg.Origin != e.origin || len(cfg.Reviewers) != 1 || cfg.Reviewers[0].User != e.user {
		return nil, access.ErrUnconfirmed
	}
	keys, err := Passkeys(e.dir, string(raw), e.allowHTTP)
	if err != nil || keys[e.user] == nil {
		return nil, access.ErrUnconfirmed
	}
	return keys[e.user], nil
}

func (e *Enrollment) restore() error {
	if !PrivatePairDir(e.dir) {
		return access.ErrUnconfirmed
	}
	info, err := os.Lstat(e.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1<<16 {
		return access.ErrUnconfirmed
	}
	raw, err := os.ReadFile(e.path())
	if err != nil {
		return err
	}
	e.current, err = e.load(raw)
	return err
}

// Link the finished file into place. Unlike a rename, that fails if any key is
// already there, including one that another process just saved.
func (e *Enrollment) Save(raw []byte) error {
	if !PrivatePairDir(e.dir) {
		return access.ErrForbidden
	}
	f, err := os.CreateTemp(e.dir, ".enroll-") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Link(f.Name(), e.path()); errors.Is(err, os.ErrExist) {
		return ErrEnrollTaken
	} else if err != nil {
		return err
	}
	// The key is in place now. Losing it to a power cut would only mean
	// entering the code again, so don't report that as a failure.
	if d, err := os.Open(e.dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// The checks match serveStrandInbox, plus the one configured owner. A write
// must also name the pinned origin, not merely leave Origin out.
func (s *Handler) serveStrandEnrollment(w http.ResponseWriter, r *http.Request, e *Enrollment, projects map[string]EditProject) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	session, ok := s.verifiedKanbanSession(w, r, "set up a Strand passkey")
	if !ok {
		return
	}
	cookies, origins := r.CookiesNamed(kanbanSessionCookie), r.Header.Values("Origin")
	if len(cookies) != 1 || len(r.Header.Values("Authorization")) != 0 || len(origins) > 1 || !s.sameOrigin(r) {
		strandInboxError(w, access.ErrForbidden)
		return
	}
	finish := r.URL.Path == EnrollFinishPath
	write := r.Method == http.MethodPost
	if !write && (finish || r.Method != http.MethodGet) {
		w.Header().Set("Allow", map[bool]string{true: "POST", false: "GET, POST"}[finish])
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if write {
		if !s.requireKanbanSessionCSRF(w, r, "set up a Strand passkey") {
			return
		}
		if len(r.Header.Values("X-CSRF-Token")) != 1 || len(origins) != 1 || origins[0] != e.origin {
			strandInboxError(w, access.ErrForbidden)
			return
		}
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	alias := q.Get("project")
	if err != nil || len(q) != 1 || len(q["project"]) != 1 || alias == "" {
		http.Error(w, "Expected one project", http.StatusBadRequest)
		return
	}
	p, ok := projects[alias]
	if !ok {
		http.NotFound(w, r)
		return
	}
	caps := p.Authority.Grants(p.ID)[access.User(session.User)]
	if session.User != e.user || !slices.Contains(caps, access.Read) || !slices.Contains(caps, access.Review) {
		strandInboxError(w, access.ErrForbidden)
		return
	}
	if !write {
		s.writeJSON(w, map[string]bool{"registered": e.Registered()})
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	var start struct {
		Code string `json:"code"`
	}
	var answer struct {
		Response string `json:"response"`
	}
	if err != nil || finish && !decodePair(data, &answer) || !finish && !decodePair(data, &start) {
		http.Error(w, "Invalid passkey request", http.StatusBadRequest)
		return
	}
	var out any
	if finish {
		err = e.Finish(cookies[0].Value, answer.Response)
		out = map[string]bool{"registered": true}
	} else {
		var prompt string
		prompt, err = e.Begin(cookies[0].Value, start.Code)
		out = map[string]string{"prompt": prompt}
	}
	switch {
	case err == nil:
		if finish {
			slog.Info("Strand review passkey registered")
		}
		s.writeJSON(w, out)
	case errors.Is(err, errEnrollCode):
		http.Error(w, "That setup code wasn't accepted", http.StatusForbidden)
	case errors.Is(err, ErrEnrollTaken):
		http.Error(w, "A passkey is already registered", http.StatusConflict)
	case errors.Is(err, errEnrollProof):
		http.Error(w, "The passkey wasn't accepted", http.StatusForbidden)
	default:
		http.Error(w, "Could not save the passkey", http.StatusServiceUnavailable)
	}
}
