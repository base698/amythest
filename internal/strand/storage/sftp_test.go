package storage

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func config() SFTPConfig {
	return SFTPConfig{
		Host: "store.invalid", Port: 2222, Root: "/Strand/test",
		User: "strand_test", IdentityFile: "/synthetic/test_key", KnownHostsFile: "/synthetic/known_hosts",
	}
}

func remote(t *testing.T, cache *Local, run Runner) *SFTP {
	t.Helper()
	s, err := NewSFTP(cache, config(), run)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// share models an SFTP endpoint that refuses rename over an existing file.
// No command is executed. Only the local side of a transfer touches disk.
type share struct {
	mu    sync.Mutex
	files map[string]string
	calls int
	puts  int
	fault string
}

func (s *share) run(_ context.Context, dir string, _ []string, batch string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	fail := errors.New("simulated failure")
	if s.fault == "offline" {
		return nil, fail
	}
	if s.files == nil {
		s.files = make(map[string]string)
	}
	root := config().Root + "/sha256"
	for line := range strings.Lines(batch) {
		a := strings.Fields(strings.TrimPrefix(line, "@"))
		switch a[0] {
		case "-mkdir", "cd":
			if a[1] != root {
				return nil, fail
			}
		case "ls":
			var listing strings.Builder
			for name := range s.files {
				listing.WriteString(path.Base(name) + "\n")
			}
			return []byte(listing.String()), nil
		case "get":
			data, ok := s.files[a[1]]
			if !ok || path.Dir(a[1]) != root || filepath.Base(a[2]) != a[2] {
				return nil, fail
			}
			if s.fault == "short get" {
				data = data[:1]
			}
			if err := os.WriteFile(filepath.Join(dir, a[2]), []byte(data), 0600); err != nil {
				return nil, err
			}
			if s.fault == "short get" {
				return nil, fail
			}
		case "put":
			if !strings.HasPrefix(a[2], root+"/.upload-") || filepath.Base(a[1]) != a[1] {
				return nil, fail
			}
			s.puts++
			b, err := os.ReadFile(filepath.Join(dir, a[1]))
			if err != nil {
				return nil, err
			}
			s.files[a[2]] = string(b)
			switch s.fault {
			case "short put":
				s.files[a[2]] = string(b[:1])
				return nil, fail
			case "corrupt put":
				s.files[a[2]] = "bad"
			}
		case "rename":
			data, ok := s.files[a[1]]
			if _, exists := s.files[a[2]]; exists || !ok || s.fault == "rename" {
				return nil, fail
			}
			s.files[a[2]] = data
			delete(s.files, a[1])
			if s.fault == "lost reply" {
				return nil, fail
			}
		case "rm":
			if !strings.HasPrefix(a[1], root+"/.upload-") {
				return nil, fail
			}
			delete(s.files, a[1])
		default:
			return nil, fail
		}
	}
	return nil, nil
}

func TestSFTPDedupAndOfflineReads(t *testing.T) {
	ctx, p := t.Context(), pin(t, "abc")
	var share share
	cache := local(t)
	s := remote(t, cache, share.run)
	checkMissing(t, s, p)
	for _, name := range []string{"first", "folder/[other] 'name'"} {
		p.Path = name
		if err := s.Put(ctx, p, strings.NewReader("abc")); err != nil {
			t.Fatal(err)
		}
	}
	key := config().Root + "/sha256/" + object(p)
	if share.puts != 1 || len(share.files) != 1 || share.files[key] != "abc" {
		t.Fatalf("uploads = %d, share = %v", share.puts, share.files)
	}
	if err := s.Put(ctx, p, strings.NewReader("bad")); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("invalid duplicate = %v", err)
	}
	cold := local(t)
	reader := remote(t, cold, share.run)
	checkRead(t, reader, p, "abc")
	share.fault = "offline"
	before := share.calls
	checkRead(t, reader, p, "abc")
	checkRead(t, s, p, "abc")
	if share.calls != before {
		t.Fatal("warm read attempted a remote access")
	}
	if ok, err := s.Has(ctx, p); ok || err == nil {
		t.Fatalf("offline Has reported a definitive result: %v, %v", ok, err)
	}
	if r, err := reader.Get(ctx, pin(t, "cold")); r != nil || err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("offline cache miss = %v, %v", r, err)
	}
	if err := os.WriteFile(filepath.Join(cold.dir, object(p)), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := reader.Get(ctx, p); r != nil || err == nil || errors.Is(err, ErrIntegrity) || !strings.Contains(err.Error(), "corrupt") {
		t.Fatalf("offline corrupted cache = %v, %v", r, err)
	}
	share.fault = ""
	checkRead(t, reader, p, "abc")
	checkRead(t, cold, p, "abc")
	checkFiles(t, cold.dir, object(p))
}

func TestSFTPCacheLossIsNotRemoteLoss(t *testing.T) {
	ctx, p := t.Context(), pin(t, "abc")
	var share share
	cache := local(t)
	s := remote(t, cache, share.run)
	if err := s.Put(ctx, p, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(cache.dir); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, p); err == nil || errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrIntegrity) {
		t.Fatalf("lost cache classified as lost remote data: %v", err)
	}
	if ok, err := s.Has(ctx, p); ok || err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lost cache returned a definitive result: %v, %v", ok, err)
	}
	checkRead(t, remote(t, local(t), share.run), p, "abc")
}

func TestSFTPInterruptedAndCorruptDownloads(t *testing.T) {
	ctx, p := t.Context(), pin(t, "abc")
	key := config().Root + "/sha256/" + object(p)
	share := share{files: map[string]string{key: "abc"}, fault: "short get"}
	l := local(t)
	s := remote(t, l, share.run)
	if r, err := s.Get(ctx, p); r != nil || err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("interrupted read = %v, %v", r, err)
	}
	checkFiles(t, l.dir)
	share.fault = ""
	for _, data := range []string{"bad", "ab", "abcd"} {
		share.files[key] = data
		if r, err := s.Get(ctx, p); r != nil || !errors.Is(err, ErrIntegrity) {
			t.Fatalf("corrupt download = %v, %v", r, err)
		}
		if ok, err := s.Has(ctx, p); ok || !errors.Is(err, ErrIntegrity) {
			t.Fatalf("corrupt Has = %v, %v", ok, err)
		}
		checkFiles(t, l.dir)
	}
	if err := s.Put(ctx, p, strings.NewReader("abc")); !errors.Is(err, ErrIntegrity) || share.puts != 0 {
		t.Fatalf("silently overwrote a corrupt remote: %v", err)
	}
}

func TestSFTPUploadRecovery(t *testing.T) {
	for _, fault := range []string{"offline", "short put", "corrupt put", "rename", "lost reply"} {
		t.Run(fault, func(t *testing.T) {
			ctx, p := t.Context(), pin(t, "abc")
			share := share{fault: fault}
			l := local(t)
			s := remote(t, l, share.run)
			err := s.Put(ctx, p, strings.NewReader("abc"))
			if fault == "lost reply" {
				if err != nil || len(share.files) != 1 {
					t.Fatalf("failed to verify published winner: %v, %v", err, share.files)
				}
			} else if err == nil || len(share.files) != 0 {
				t.Fatalf("unexpected result: %v, %v", err, share.files)
			}
			if fault == "corrupt put" && !errors.Is(err, ErrIntegrity) {
				t.Fatalf("corrupt read-back = %v", err)
			}
			checkFiles(t, l.dir, object(p))
			checkRead(t, l, p, "abc")
			share.fault = ""
			if err := s.Put(ctx, p, strings.NewReader("abc")); err != nil {
				t.Fatal(err)
			}
			checkRead(t, remote(t, local(t), share.run), p, "abc")
		})
	}
}

func TestSFTPCancelledUploadLeavesOtherWriterAlone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := pin(t, "abc")
	other := config().Root + "/sha256/.upload-other"
	share := share{files: map[string]string{other: "busy"}}
	s := remote(t, local(t), func(ctx context.Context, dir string, args []string, batch string) ([]byte, error) {
		out, err := share.run(ctx, dir, args, batch)
		if strings.Contains(batch, "@put ") {
			cancel()
		}
		return out, err
	})
	if err := s.Put(ctx, p, strings.NewReader("abc")); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if len(share.files) != 1 || share.files[other] != "busy" {
		t.Fatalf("unexpected objects after cleanup: %v", share.files)
	}
	checkFiles(t, s.cache.dir, object(p))
}

func TestConcurrentSFTPWriters(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	p := pin(t, "abc")
	var share share
	// Hold both writers after read-back to force a rename conflict.
	ready, release := make(chan struct{}, 2), make(chan struct{})
	run := func(ctx context.Context, dir string, args []string, batch string) ([]byte, error) {
		if strings.HasPrefix(batch, "@rename ") {
			ready <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return share.run(ctx, dir, args, batch)
	}
	done := make(chan error, 2)
	for range 2 {
		s := remote(t, local(t), run)
		go func() { done <- s.Put(ctx, p, strings.NewReader("abc")) }()
	}
	for range 2 {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("writers did not reach rename")
		}
	}
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if len(share.files) != 1 || share.puts != 2 {
		t.Fatalf("racing uploads = %d, share = %v", share.puts, share.files)
	}
	checkRead(t, remote(t, local(t), share.run), p, "abc")
}

func TestSFTPWriterPublishesDuringLookup(t *testing.T) {
	p := pin(t, "abc")
	var share share
	winner := remote(t, local(t), share.run)
	first := true
	other := remote(t, local(t), func(ctx context.Context, dir string, args []string, batch string) ([]byte, error) {
		out, err := share.run(ctx, dir, args, batch)
		if first && strings.HasPrefix(batch, "@get ") {
			first = false
			if err := winner.Put(ctx, p, strings.NewReader("abc")); err != nil {
				t.Fatal(err)
			}
		}
		return out, err
	})
	if err := other.Put(t.Context(), p, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	if share.puts != 1 || len(share.files) != 1 {
		t.Fatalf("premature duplicate upload: %d, %v", share.puts, share.files)
	}
}

func TestSFTPConfigurationAndPinBoundary(t *testing.T) {
	cfg := config()
	cache := local(t)
	for _, change := range []func(*SFTPConfig){
		func(c *SFTPConfig) { c.Root = "/" },
		func(c *SFTPConfig) { c.Root = "/volume1/share" },
		func(c *SFTPConfig) { c.Root = "/share/../escape" },
		func(c *SFTPConfig) { c.Root = "/share\n!command" },
		func(c *SFTPConfig) { c.Root = "relative" },
		func(c *SFTPConfig) { c.Root = "/share/*" },
		func(c *SFTPConfig) { c.Host = "-option" },
		func(c *SFTPConfig) { c.Host = "user:secret@host" },
		func(c *SFTPConfig) { c.User = "admin" },
		func(c *SFTPConfig) { c.User = "" },
		func(c *SFTPConfig) { c.IdentityFile = "" },
		func(c *SFTPConfig) { c.KnownHostsFile = "/tmp/unsafe path" },
	} {
		bad := cfg
		change(&bad)
		if _, err := NewSFTP(cache, bad, nil); err == nil {
			t.Error("accepted unsafe configuration")
		}
	}
	b, err := json.Marshal(cfg)
	if err != nil || strings.Contains(string(b), cfg.User) || strings.Contains(string(b), "synthetic") {
		t.Fatalf("serialized login details: %s, %v", b, err)
	}
	var calls int
	s := remote(t, cache, func(_ context.Context, dir string, args []string, batch string) ([]byte, error) {
		calls++
		for _, arg := range []string{"-b", "-", "-F", os.DevNull, "-oBatchMode=yes", "-oIdentitiesOnly=yes",
			"-oIdentityAgent=none", "-oStrictHostKeyChecking=yes", "-oIdentityFile=" + cfg.IdentityFile,
			"-oUserKnownHostsFile=" + cfg.KnownHostsFile, "-P", "2222", cfg.User + "@" + cfg.Host} {
			if !slices.Contains(args, arg) {
				t.Errorf("missing argument %q", arg)
			}
		}
		if dir != cache.dir || strings.Contains(batch, "bundle") || strings.Contains(batch, dir) {
			t.Errorf("unexpected batch: %q", batch)
		}
		return nil, errors.New("sensitive diagnostic")
	})
	p := pin(t, "abc")
	bad := p
	bad.OID = "sha256:../../escape"
	if _, err := s.Has(t.Context(), bad); err == nil || calls != 0 {
		t.Fatal("attempted unsafe lookup")
	}
	p.Path = "bundle/!quoted [*]"
	if _, err := s.Get(t.Context(), p); err == nil || strings.Contains(err.Error(), "sensitive") || calls == 0 {
		t.Fatalf("unexpected error: %v", err)
	}
}

// -D speaks SFTP over pipes to a local subprocess. No destination, SSH
// options, credentials, host configuration or network sockets are involved.
func TestOpenSSHLocalPipe(t *testing.T) {
	if _, err := exec.LookPath("sftp"); err != nil {
		t.Skip("OpenSSH sftp unavailable")
	}
	var server string
	for _, name := range []string{"/usr/libexec/sftp-server", "/usr/lib/openssh/sftp-server", "/usr/libexec/openssh/sftp-server"} {
		if info, err := os.Stat(name); err == nil && info.Mode().IsRegular() {
			server = name
			break
		}
	}
	if server == "" {
		t.Skip("local OpenSSH sftp-server unavailable")
	}
	cfg := config()
	cfg.Root = t.TempDir()
	if !safePath(cfg.Root) {
		t.Skip("temporary directory cannot be used as a share name")
	}
	store := func() *SFTP {
		s, err := NewSFTP(local(t), cfg, func(ctx context.Context, dir string, _ []string, batch string) ([]byte, error) {
			return runClient(ctx, dir, []string{"-D", server + " -e", "-b", "-"}, batch)
		})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	p := pin(t, "abc")
	writer := store()
	checkMissing(t, writer, p)
	for range 2 {
		if err := writer.Put(t.Context(), p, strings.NewReader("abc")); err != nil {
			t.Fatal(err)
		}
	}
	checkFiles(t, filepath.Join(cfg.Root, "sha256"), object(p))
	reader := store()
	checkMissing(t, reader, pin(t, "other"))
	checkRead(t, reader, p, "abc")
	if err := os.WriteFile(filepath.Join(cfg.Root, "sha256", object(p)), []byte("xyz"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, err := reader.Has(t.Context(), p); ok || !errors.Is(err, ErrIntegrity) {
		t.Fatalf("unexpected remote status: %v, %v", ok, err)
	}
	checkRead(t, reader, p, "abc")
}
