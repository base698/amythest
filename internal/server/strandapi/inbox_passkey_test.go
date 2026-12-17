package strandapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/base698/amythest/internal/strand"
	"github.com/base698/amythest/internal/strand/access"
	"github.com/base698/amythest/internal/strand/gates"
)

const reviewerOrigin = "https://review.example.invalid"

func passkeyFixture(t *testing.T) (*ecdsa.PrivateKey, PasskeyConfig) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	syncMust(t, err)
	return key, PasskeyConfig{Origin: reviewerOrigin, Reviewers: []PasskeyRecord{testPasskeyRecord(t, key)}}
}

func TestStrandInboxPasskeyConfiguration(t *testing.T) {
	_, cfg := passkeyFixture(t)
	dir := t.TempDir()
	rejected := func(cfg PasskeyConfig) {
		t.Helper()
		raw, err := json.Marshal(cfg)
		syncMust(t, err)
		if got, err := Passkeys(dir, string(raw), false); err == nil || got != nil {
			t.Fatal("accepted invalid registration")
		}
	}
	for _, origin := range []string{"", "http://review.example.invalid", "http://localhost", "https://user@host.invalid", reviewerOrigin + "/notes", reviewerOrigin + "?a=1"} {
		bad := cfg
		bad.Origin = origin
		rejected(bad)
	}
	rejected(PasskeyConfig{Origin: reviewerOrigin})
	one := cfg.Reviewers[0]
	for _, change := range []func(*PasskeyRecord){
		func(r *PasskeyRecord) { r.ID = nil },
		func(r *PasskeyRecord) { r.Handle = nil },
		func(r *PasskeyRecord) { r.User = " " },
		func(r *PasskeyRecord) { r.PublicKey = []byte("bad key") },
	} {
		bad := one
		change(&bad)
		rejected(PasskeyConfig{Origin: reviewerOrigin, Reviewers: []PasskeyRecord{bad}})
	}
	_, other := passkeyFixture(t)
	second := other.Reviewers[0]
	second.User = "other"
	second.Handle = []byte("different")
	rejected(PasskeyConfig{Origin: reviewerOrigin, Reviewers: []PasskeyRecord{one, second}})
}

func TestStrandInboxPasskeyChallenge(t *testing.T) {
	private, cfg := passkeyFixture(t)
	raw, err := json.Marshal(cfg)
	syncMust(t, err)
	dir := t.TempDir()
	mount := func() *Passkey {
		keys, err := Passkeys(dir, string(raw), false)
		syncMust(t, err)
		if keys["other"] != nil || keys["writer"] == nil {
			t.Fatal("wrong account")
		}
		return keys["writer"]
	}
	k := mount()
	ctx := context.Background()
	c := gates.Challenge{Who: access.User("writer"), Ref: strand.BeadRef{Project: "fixture", Bead: "one"}, Digest: "action+note", Snapshot: "r1"}
	other := c
	other.Who = access.User("other")
	if _, err = k.Begin(ctx, other); err == nil {
		t.Fatal("different user could begin")
	}
	// Mimic an authenticator for negative cases that the real browser won't send.
	answer := func(flags byte, origin string, count uint32, expired bool) string {
		t.Helper()
		s, err := k.Begin(ctx, c)
		syncMust(t, err)
		var request struct {
			PublicKey struct{ Challenge, UserVerification, RPID string }
		}
		syncMust(t, json.Unmarshal([]byte(s), &request))
		q := request.PublicKey
		if q.UserVerification != "required" || q.RPID != "review.example.invalid" || q.Challenge == "" {
			t.Fatal("unverified prompt")
		}
		if expired {
			a := k.pending[q.Challenge]
			a.session.Expires = time.Now().Add(-time.Minute)
			k.pending[q.Challenge] = a
		}
		client, err := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": q.Challenge, "origin": origin})
		syncMust(t, err)
		rp := sha256.Sum256([]byte(q.RPID))
		auth := binary.BigEndian.AppendUint32(append(rp[:], flags), count)
		hash := sha256.Sum256(client)
		digest := sha256.Sum256(append(auth, hash[:]...))
		sig, err := ecdsa.SignASN1(rand.Reader, private, digest[:])
		syncMust(t, err)
		enc := base64.RawURLEncoding.EncodeToString
		id := enc(cfg.Reviewers[0].ID)
		response, err := json.Marshal(map[string]any{"id": id, "rawId": id, "type": "public-key", "response": map[string]string{
			"authenticatorData": enc(auth), "clientDataJSON": enc(client), "signature": enc(sig), "userHandle": enc(k.handle),
		}})
		syncMust(t, err)
		return string(response)
	}
	for _, bad := range []string{"{}", answer(1, reviewerOrigin, 1, false), answer(4, reviewerOrigin, 1, false), answer(5, "https://elsewhere.invalid", 1, false), answer(5, reviewerOrigin, 1, true)} {
		if err = k.Finish(ctx, c, bad); err == nil {
			t.Fatal("accepted invalid proof")
		}
	}
	valid := answer(5, reviewerOrigin, 1, false)
	different := c
	different.Digest = "changed action"
	if k.Finish(ctx, different, valid) == nil || k.Finish(ctx, other, valid) == nil {
		t.Fatal("rebound challenge")
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Go(func() { results <- k.Finish(ctx, c, valid) })
	}
	wg.Wait()
	if (<-results == nil) == (<-results == nil) {
		t.Fatal("expected one success")
	}
	stale := answer(5, reviewerOrigin, 2, false)
	k = mount()
	if k.Finish(ctx, c, stale) == nil || k.Finish(ctx, c, answer(5, reviewerOrigin, 1, false)) == nil {
		t.Fatal("restart accepted old challenge or counter")
	}
	syncMust(t, k.Finish(ctx, c, answer(5, reviewerOrigin, 2, false)))
	syncMust(t, os.WriteFile(k.path, []byte("{}"), 0600))
	if keys, err := Passkeys(dir, string(raw), false); err == nil || keys != nil {
		t.Fatal("corrupt counter state enabled decisions")
	}
}

func syncMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func testPasskeyRecord(t *testing.T, private *ecdsa.PrivateKey) PasskeyRecord {
	t.Helper()
	cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: private.X.FillBytes(make([]byte, 32)), -3: private.Y.FillBytes(make([]byte, 32))})
	syncMust(t, err)
	return PasskeyRecord{User: "writer", Handle: []byte("writer"), ID: []byte("throwaway-passkey"), PublicKey: cose}
}
