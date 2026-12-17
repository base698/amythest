package gcs

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand/storage"
)

func TestCreateOnlyAndDedup(t *testing.T) {
	for _, data := range []string{"", "a\x00b"} {
		b, ctx, p := newBucket(t, "primary"), t.Context(), pin(t, data)
		s := open(t, b)
		if ok, err := s.Has(ctx, p); ok || err != nil {
			t.Fatalf("missing Has = %v, %v", ok, err)
		}
		if _, err := s.Get(ctx, p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("missing Get = %v", err)
		}
		for _, name := range []string{"one", "other/[name] here"} {
			p.Path = name
			if err := s.Put(ctx, p, strings.NewReader(data)); err != nil {
				t.Fatal(err)
			}
		}
		if err := open(t, b).Put(ctx, p, strings.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		if b.creates != 1 || len(b.objects) != 1 || b.objects[key(p)].data != data {
			t.Fatalf("%d creates, objects %v", b.creates, b.objects)
		}
		if err := s.Put(ctx, p, strings.NewReader(data+"!")); !errors.Is(err, storage.ErrIntegrity) {
			t.Fatalf("accepted wrong bytes for a known pin: %v", err)
		}
		checkRead(t, open(t, b), p, data)
	}
}

func TestRemoteCorruptionIsNeverReplaced(t *testing.T) {
	ctx, p := t.Context(), pin(t, "abc")
	for _, data := range []string{"bad", "ab", "abcd"} {
		b := newBucket(t, "primary")
		b.set(p, data)
		s := open(t, b)
		if ok, err := s.Has(ctx, p); ok || !errors.Is(err, storage.ErrIntegrity) {
			t.Fatalf("Has = %v, %v", ok, err)
		}
		if _, err := s.Get(ctx, p); !errors.Is(err, storage.ErrIntegrity) {
			t.Fatalf("Get = %v", err)
		}
		if err := s.Put(ctx, p, strings.NewReader("abc")); !errors.Is(err, storage.ErrIntegrity) || b.objects[key(p)].data != data {
			t.Fatalf("Put = %v, object %q", err, b.objects[key(p)].data)
		}
	}
}

func TestUploadFaults(t *testing.T) {
	for _, fault := range []string{"offline", "forbidden create", "corrupt upload", "lost reply"} {
		t.Run(fault, func(t *testing.T) {
			b, ctx, p := newBucket(t, "primary"), t.Context(), pin(t, "abc")
			b.fault = fault
			s := open(t, b)
			err := s.Put(ctx, p, strings.NewReader("abc"))
			if fault == "lost reply" {
				if err != nil || len(b.objects) != 1 {
					t.Fatalf("published object not accepted: %v", err)
				}
				return
			}
			if err == nil || len(b.objects) != 0 || errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "secret") {
				t.Fatalf("Put = %v, objects %v", err, b.objects)
			}
			b.fault = ""
			if err := s.Put(ctx, p, strings.NewReader("abc")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRacingWriters(t *testing.T) {
	b, p := newBucket(t, "primary"), pin(t, "abc")
	// Another writer wins between the first probe and the upload.
	b.fault = "racing writer"
	s := open(t, b)
	if err := s.Put(t.Context(), p, strings.NewReader("abc")); err != nil || b.creates != 1 {
		t.Fatalf("%d creates, %v", b.creates, err)
	}
	var refused *Error
	if err := s.create(t.Context(), p, 0x364b3fb7); !errors.As(err, &refused) || refused.Status != http.StatusPreconditionFailed {
		t.Fatalf("second create = %v", err)
	}
	b = newBucket(t, "primary")
	done := make(chan error, 2)
	for range 2 {
		s := open(t, b)
		go func() { done <- s.Put(t.Context(), p, strings.NewReader("abc")) }()
	}
	if err := errors.Join(<-done, <-done); err != nil || b.creates != 1 {
		t.Fatalf("concurrent writers: %d creates, %v", b.creates, err)
	}
}

func TestCacheLossAndOutages(t *testing.T) {
	b, ctx, p := newBucket(t, "primary"), t.Context(), pin(t, "abc")
	l, dir := local(t)
	s, err := New(l, "gs://primary/team", b)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, p, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "sha256", strings.TrimPrefix(p.OID, "sha256:"))
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	checkRead(t, s, p, "abc")

	b.fault = "offline"
	before := b.requests
	checkRead(t, s, p, "abc")
	if b.requests != before {
		t.Fatal("warm read used the network")
	}
	if ok, err := s.Has(ctx, p); ok || err == nil {
		t.Fatalf("offline Has = %v, %v", ok, err)
	}
	write(t, filepath.Dir(file), map[string]string{filepath.Base(file): "bad"})
	if _, err := s.Get(ctx, p); err == nil || gone(err) || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("outage with a corrupt cache = %v", err)
	}
	b.fault = "short read"
	if _, err := s.Get(ctx, p); err == nil || gone(err) {
		t.Fatalf("interrupted read = %v", err)
	}
	if ok, err := s.Has(ctx, p); ok || err == nil || gone(err) {
		t.Fatalf("interrupted Has = %v, %v", ok, err)
	}
	b.fault = ""
	checkRead(t, s, p, "abc")

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, p); err == nil || gone(err) {
		t.Fatalf("lost cache directory looks like lost data: %v", err)
	}
	checkRead(t, open(t, b), p, "abc")
}

// None of these may look like a missing object, which a restore would accept.
func TestMissingIsConfirmed(t *testing.T) {
	ctx, p := t.Context(), pin(t, "abc")
	l, _ := local(t)
	noFile := Bearer{Token: func(context.Context) (string, error) { return "", fs.ErrNotExist }, Base: newBucket(t, "primary")}
	for name, transport := range map[string]http.RoundTripper{
		"wrong bucket": newBucket(t, "another"), "missing token file": noFile,
	} {
		s, err := New(l, "gs://primary/team", transport)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Has(ctx, p); ok || err == nil || gone(err) {
			t.Errorf("%s: Has = %v, %v", name, ok, err)
		}
		if _, err := s.Get(ctx, p); err == nil || gone(err) {
			t.Errorf("%s: Get = %v", name, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := open(t, newBucket(t, "primary")).Has(cancelled, p); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled Has = %v", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBearerStaysOnCloudStorage(t *testing.T) {
	b, p := newBucket(t, "primary"), pin(t, "abc")
	var tokens, sent int
	auth := Bearer{
		Token: func(context.Context) (string, error) { tokens++; return "synthetic", nil },
		Base: roundTrip(func(r *http.Request) (*http.Response, error) {
			sent++
			if r.Header.Get("Authorization") != "Bearer synthetic" {
				t.Errorf("authorization = %q", r.Header.Get("Authorization"))
			}
			return b.RoundTrip(r)
		}),
	}
	l, _ := local(t)
	s, err := New(l, "gs://primary/team", auth)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(t.Context(), p, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"http://storage.googleapis.com/", "https://elsewhere.invalid/", "https://storage.googleapis.com.invalid/"} {
		before, r := tokens, mustRequest(t, u)
		if _, err := auth.RoundTrip(r); err == nil || tokens != before {
			t.Errorf("sent a token to %s", u)
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("changed the caller's request")
		}
	}
	b.fault, sent = "redirect", 0
	if ok, err := s.Has(t.Context(), p); ok || err == nil || sent != 1 {
		t.Errorf("redirect: %v, %v after %d requests", ok, err, sent)
	}
}

func TestBearerWithoutTokenSource(t *testing.T) {
	b, p := newBucket(t, "primary"), pin(t, "abc")
	l, _ := local(t)
	s, err := New(l, "gs://primary/team", Bearer{Base: b})
	if err != nil {
		t.Fatal(err)
	}
	var failed *Error
	if ok, err := s.Has(t.Context(), p); ok || !errors.As(err, &failed) || failed.Cause == nil {
		t.Errorf("Has = %v, %v", ok, err)
	}
	if _, err := s.Get(t.Context(), p); err == nil || gone(err) {
		t.Errorf("Get = %v", err)
	}
	if err := s.Put(t.Context(), p, strings.NewReader("abc")); err == nil || gone(err) {
		t.Errorf("Put = %v", err)
	}
	if b.requests != 0 {
		t.Errorf("sent %d requests without a token", b.requests)
	}
}

func mustRequest(t *testing.T, url string) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestLocations(t *testing.T) {
	l, _ := local(t)
	b := newBucket(t, "primary")
	for base, prefix := range map[string]string{
		"gs://primary": "sha256/", "gs://primary/team": "team/sha256/", "gs://my_bucket.example/a/b-c": "a/b-c/sha256/",
	} {
		if s, err := New(l, base, b); err != nil || s.prefix != prefix {
			t.Errorf("New(%q) = %+v, %v", base, s, err)
		}
	}
	for _, base := range []string{"", "primary", "s3://primary", "gs://", "gs://ab", "gs://Primary", "gs://primary/",
		"gs://primary/../other", "gs://primary//a", "gs://primary/a?b=c", "gs://user@primary/a", "gs://primary/a\n"} {
		if _, err := New(l, base, b); err == nil {
			t.Errorf("accepted %q", base)
		}
	}
	if _, err := New(nil, "gs://primary", b); err == nil {
		t.Error("accepted no cache")
	}
	if _, err := New(l, "gs://primary", nil); err == nil {
		t.Error("accepted no transport")
	}
	bad := pin(t, "abc")
	bad.OID = "sha256:../../escape"
	if _, err := open(t, b).Has(t.Context(), bad); err == nil || b.requests != 0 {
		t.Error("unsafe digest reached the bucket")
	}
}
