package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

func sharedFixture(t *testing.T) (*Shared, string, string) {
	t.Helper()
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	dir, key := t.TempDir(), filepath.Join(t.TempDir(), "identity")
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{filepath.Join(dir, "recipient"): id.Recipient().String() + "\n", key: "# private\n" + id.String() + "\n"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sha256"), 0700); err != nil {
		t.Fatal(err)
	}
	store, err := NewShared(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	return store, dir, key
}

func TestSharedRoundTrip(t *testing.T) {
	s, dir, _ := sharedFixture(t)
	ctx := t.Context()
	data := strings.Repeat("verified payload ", 18000)
	p := pin(t, data)
	checkMissing(t, s, p)
	put := func(raw string) error { return s.Put(ctx, p, strings.NewReader(raw)) }
	if !errors.Is(put(data+"x"), ErrIntegrity) {
		t.Fatal("accepted oversized payload")
	}
	if err := put(data); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "sha256", strings.TrimPrefix(p.OID, "sha256:")+".age")
	raw, err := os.ReadFile(name)
	if err != nil || bytes.Contains(raw, []byte("verified payload")) || !bytes.HasPrefix(raw, []byte("age-encryption.org/v1")) {
		t.Fatal("expected age ciphertext", err)
	}
	if err := put(data); err != nil {
		t.Fatal(err)
	}
	if again, err := os.ReadFile(name); err != nil || !bytes.Equal(raw, again) {
		t.Fatal("duplicate replaced original", err)
	}
	if !errors.Is(put("wrong"), ErrIntegrity) {
		t.Fatal("did not check repeated input")
	}
	checkRead(t, s, p, data)
	r, err := s.Get(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.(io.Seeker).Seek(70001, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	rest, err := io.ReadAll(r)
	r.Close()
	if err != nil || string(rest) != data[70001:] {
		t.Fatal("wrong range", err)
	}
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(name, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Get(ctx, p); r != nil || err == nil {
		t.Fatal("returned corrupt plaintext")
	}
	checkFiles(t, filepath.Join(dir, "sha256"), filepath.Base(name))
}

func TestSharedFailsClosed(t *testing.T) {
	s, dir, key := sharedFixture(t)
	if err := os.Chmod(key, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewShared(dir, key); err == nil {
		t.Fatal("world-readable key")
	}
	p := pin(t, "sample")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.Put(ctx, p, strings.NewReader("sample")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-absent"); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir + "-absent")
	unavailable := func() {
		t.Helper()
		if ok, err := s.Has(t.Context(), p); ok || !errors.Is(err, errShare) {
			t.Fatal("Has", err)
		}
		if err := s.Put(t.Context(), p, strings.NewReader("sample")); !errors.Is(err, errShare) {
			t.Fatal("Put", err)
		}
	}
	unavailable()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("created missing mount")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	unavailable()
	checkFiles(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "recipient"), []byte("another identity"), 0600); err != nil {
		t.Fatal(err)
	}
	unavailable()
	if err := os.Rename(filepath.Join(dir+"-absent", "recipient"), filepath.Join(dir, "recipient")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "sha256")); err != nil {
		t.Fatal(err)
	}
	unavailable()
}
