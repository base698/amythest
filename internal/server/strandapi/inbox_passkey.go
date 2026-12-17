package strandapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
)

// Public registrations are pinned by the host. A browser session, including
// one acting on behalf of a user, cannot register or replace a reviewer key.
type PasskeyConfig struct {
	Origin    string          `json:"origin"`
	Reviewers []PasskeyRecord `json:"reviewers"`
}

type PasskeyRecord struct {
	User           string `json:"user"`
	Handle         []byte `json:"handle"`
	ID             []byte `json:"credential_id"`
	PublicKey      []byte `json:"public_key"`
	BackupEligible bool   `json:"backup_eligible"`
	SignCount      uint32 `json:"sign_count"`
}

type pendingAssertion struct {
	decision gates.Challenge
	session  webauthn.SessionData
}

type Passkey struct {
	user       string
	handle     []byte
	verifier   *webauthn.WebAuthn
	path       string
	mu         sync.Mutex
	credential webauthn.Credential
	pending    map[string]pendingAssertion
}

// StatePath returns the on-disk state file path for this passkey.
func (k *Passkey) StatePath() string           { return k.path }
func (k *Passkey) WebAuthnID() []byte          { return k.handle }
func (k *Passkey) WebAuthnName() string        { return k.user }
func (k *Passkey) WebAuthnDisplayName() string { return k.user }
func (k *Passkey) WebAuthnCredentials() []webauthn.Credential {
	return []webauthn.Credential{k.credential}
}

// Load once per private server. Use the exact configured origin for all
// challenges, never Host or a forwarded header. HTTP is for localhost tests.
func Passkeys(dir, raw string, allowHTTP bool) (map[string]*Passkey, error) {
	var cfg PasskeyConfig
	if len(raw) > 1<<20 || !decodePair([]byte(raw), &cfg) || len(cfg.Reviewers) == 0 {
		return nil, access.ErrUnconfirmed
	}
	u, err := url.Parse(cfg.Origin)
	if err != nil || u.User != nil || u.Hostname() == "" || cfg.Origin != u.Scheme+"://"+u.Host ||
		u.Scheme != "https" && !(allowHTTP && u.Scheme == "http" && u.Hostname() == "localhost") {
		return nil, access.ErrUnconfirmed
	}
	verifier, err := webauthn.New(&webauthn.Config{
		RPID: u.Hostname(), RPDisplayName: "Amythest", RPOrigins: []string{cfg.Origin},
		Timeouts: webauthn.TimeoutsConfig{Login: webauthn.TimeoutConfig{Enforce: true, Timeout: time.Minute}},
	})
	if err != nil {
		return nil, err
	}
	reviewers := map[string]*Passkey{}
	handles, ids, keys := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, r := range cfg.Reviewers {
		if r.User == "" || r.User != strings.TrimSpace(r.User) || reviewers[r.User] != nil ||
			len(r.Handle) == 0 || len(r.Handle) > 64 || handles[string(r.Handle)] ||
			len(r.ID) == 0 || len(r.ID) > 1023 || ids[string(r.ID)] || keys[string(r.PublicKey)] {
			return nil, access.ErrUnconfirmed
		}
		if _, err := webauthncose.ParsePublicKey(r.PublicKey); err != nil {
			return nil, access.ErrUnconfirmed
		}
		k := &Passkey{
			user: r.User, handle: r.Handle, verifier: verifier, pending: map[string]pendingAssertion{},
			path: filepath.Join(dir, fmt.Sprintf("passkey-%x.json", sha256.Sum256(r.ID))),
			credential: webauthn.Credential{
				ID: r.ID, PublicKey: r.PublicKey,
				Flags:         webauthn.CredentialFlags{BackupEligible: r.BackupEligible},
				Authenticator: webauthn.Authenticator{SignCount: r.SignCount},
			},
		}
		if err := k.restore(); err != nil {
			return nil, err
		}
		handles[string(r.Handle)], ids[string(r.ID)], keys[string(r.PublicKey)] = true, true, true
		reviewers[r.User] = k
	}
	return reviewers, nil
}

func (k *Passkey) Begin(ctx context.Context, c gates.Challenge) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if c.Who != access.User(k.user) || ctx.Err() != nil {
		return "", access.ErrUnconfirmed
	}
	now := time.Now()
	for nonce, a := range k.pending {
		if !now.Before(a.session.Expires) {
			delete(k.pending, nonce)
		}
	}
	if len(k.pending) >= 16 {
		return "", access.ErrUnconfirmed
	}
	prompt, session, err := k.verifier.BeginLogin(k, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return "", access.ErrUnconfirmed
	}
	data, err := json.Marshal(prompt)
	if err != nil {
		return "", err
	}
	k.pending[session.Challenge] = pendingAssertion{c, *session}
	return string(data), nil
}

func (k *Passkey) Finish(ctx context.Context, c gates.Challenge, response string) error {
	assertion, err := protocol.ParseCredentialRequestResponseBytes([]byte(response))
	if err != nil || assertion.ID != base64.RawURLEncoding.EncodeToString(assertion.RawID) {
		return access.ErrUnconfirmed
	}
	nonce := assertion.Response.CollectedClientData.Challenge
	k.mu.Lock()
	defer k.mu.Unlock()
	a, ok := k.pending[nonce]
	if !ok || a.decision != c || ctx.Err() != nil || !time.Now().Before(a.session.Expires) {
		return access.ErrUnconfirmed
	}
	delete(k.pending, nonce)
	got, err := k.verifier.ValidateLogin(k, a.session, assertion)
	if err != nil || got.Authenticator.CloneWarning {
		return access.ErrUnconfirmed
	}
	if err = k.save(got); err != nil {
		return access.ErrUnconfirmed
	}
	k.credential = *got
	return nil
}

// Persist only the changing authenticator fields. A state file can never
// select an identity or key. Restarting also invalidates all pending prompts.
type authenticatorState struct {
	SignCount uint32 `json:"sign_count"`
	BackedUp  bool   `json:"backed_up"`
}

func (k *Passkey) restore() error {
	info, err := os.Lstat(k.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 256 {
		return access.ErrUnconfirmed
	}
	data, err := os.ReadFile(k.path)
	var state authenticatorState
	if err != nil || !decodePair(data, &state) {
		return access.ErrUnconfirmed
	}
	k.credential.Authenticator.SignCount = max(state.SignCount, k.credential.Authenticator.SignCount)
	k.credential.Flags.BackupState = state.BackedUp
	return nil
}

func (k *Passkey) save(got *webauthn.Credential) error {
	f, err := os.CreateTemp(filepath.Dir(k.path), ".passkey-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(authenticatorState{got.Authenticator.SignCount, got.Flags.BackupState})
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), k.path)
}
