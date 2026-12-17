package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/base698/amythest/internal/strand/artifact"
)

func pin(t *testing.T, data string) artifact.Pointer {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sample"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := artifact.Capture(dir, "sample", "test")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func local(t *testing.T) *Local {
	t.Helper()
	l, err := NewLocal(filepath.Join(t.TempDir(), "cache with spaces [test]"))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func object(p artifact.Pointer) string { return strings.TrimPrefix(p.OID, "sha256:") }

func checkFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(want) {
		t.Fatalf("%s contains %v, want %v", dir, files, want)
	}
	for i, name := range want {
		if files[i].Name() != name {
			t.Fatalf("found %q, want %q", files[i].Name(), name)
		}
	}
}

func checkRead(t *testing.T, s Store, p artifact.Pointer, want string) {
	t.Helper()
	r, err := s.Get(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil || string(b) != want {
		t.Fatalf("read %q, %v", b, err)
	}
}

func checkMissing(t *testing.T, s Store, p artifact.Pointer) {
	t.Helper()
	if ok, err := s.Has(t.Context(), p); err != nil || ok {
		t.Fatalf("Has missing = %v, %v", ok, err)
	}
	if r, err := s.Get(t.Context(), p); r != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Get missing = %v, %v", r, err)
	}
}

func TestLocalDedupAndIntegrity(t *testing.T) {
	for _, data := range []string{"", "a\x00b"} {
		l, p := local(t), pin(t, data)
		ctx := t.Context()
		checkMissing(t, l, p)
		if err := l.Put(ctx, p, strings.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(l.dir, object(p))
		before, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		p.Path, p.Author = "other/path", "another author"
		if err := l.Put(ctx, p, strings.NewReader(data)); err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(name)
		if err != nil || !os.SameFile(before, after) || after.Mode().Perm()&0077 != 0 {
			t.Fatalf("duplicate replaced object or unsafe mode: %v, %v", after, err)
		}
		checkFiles(t, l.dir, object(p))
		if ok, err := l.Has(ctx, p); !ok || err != nil {
			t.Fatalf("Has = %v, %v", ok, err)
		}
		if err := l.Put(ctx, p, strings.NewReader(data+"!")); !errors.Is(err, ErrIntegrity) {
			t.Fatalf("accepted invalid duplicate: %v", err)
		}
		checkRead(t, l, p, data)
		wrong := p
		wrong.Size++
		if ok, err := l.Has(ctx, wrong); ok || !errors.Is(err, ErrIntegrity) {
			t.Fatalf("wrong size = %v, %v", ok, err)
		}
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestLocalFailedWritesAndCorruption(t *testing.T) {
	l, p := local(t), pin(t, "abc")
	ctx := t.Context()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := l.Put(cancelled, p, strings.NewReader("abc")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Put = %v", err)
	}
	for _, tc := range []struct {
		src io.Reader
		err error
	}{
		{strings.NewReader("xyz"), ErrIntegrity},
		{strings.NewReader("ab"), ErrIntegrity},
		{strings.NewReader("abcd"), ErrIntegrity},
		{io.MultiReader(strings.NewReader("ab"), brokenReader{}), io.ErrUnexpectedEOF},
	} {
		if err := l.Put(ctx, p, tc.src); !errors.Is(err, tc.err) {
			t.Errorf("Put = %v, want %v", err, tc.err)
		}
		checkFiles(t, l.dir)
	}
	name := filepath.Join(l.dir, object(p))
	if err := os.WriteFile(name, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := l.Has(ctx, p); ok || !errors.Is(err, ErrIntegrity) {
		t.Fatalf("corrupt hit = %v, %v", ok, err)
	}
	if r, err := l.Get(ctx, p); r != nil || !errors.Is(err, ErrIntegrity) {
		t.Fatalf("corrupt read = %v, %v", r, err)
	}
	if err := l.Put(ctx, p, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	checkRead(t, l, p, "abc")
}

func TestLocalRefusesLinks(t *testing.T) {
	l, p := local(t), pin(t, "abc")
	outside := t.TempDir()
	target := filepath.Join(outside, "sample")
	if err := os.WriteFile(target, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(l.dir, object(p))); err != nil {
		t.Fatal(err)
	}
	if r, err := l.Get(t.Context(), p); r != nil || err == nil {
		t.Fatal("followed a linked object")
	}
	if err := l.Put(t.Context(), p, strings.NewReader("abc")); err == nil {
		t.Fatal("accepted a linked destination")
	}
	base := t.TempDir()
	link := filepath.Join(base, "sha256")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{base, link} {
		if _, err := NewLocal(dir); err == nil {
			t.Fatal("accepted linked directory")
		}
	}
	checkFiles(t, outside, "sample")
}

func TestConcurrentLocalWriters(t *testing.T) {
	data := strings.Repeat("abc", 50000)
	l, p := local(t), pin(t, data)
	ctx := t.Context()
	start := make(chan struct{})
	done := make(chan error, 12)
	for range cap(done) {
		go func() {
			<-start
			err := l.Put(ctx, p, strings.NewReader(data))
			if err == nil {
				if ok, e := l.Has(ctx, p); !ok || e != nil {
					err = fmt.Errorf("Has after Put = %v, %v", ok, e)
				}
			}
			done <- err
		}()
	}
	close(start)
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	checkRead(t, l, p, data)
	checkFiles(t, l.dir, object(p))
}
