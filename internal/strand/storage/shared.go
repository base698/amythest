package storage

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
	"github.com/base698/amythest/internal/strand/artifact"
)

// Shared holds encrypted payloads on a pre-provisioned filesystem. A server
// keeps its identity, trusted manifests and access decisions on local disk.
type Shared struct {
	dir       string
	identity  age.Identity
	recipient interface {
		age.Recipient
		fmt.Stringer
	}
}

var _ Store = (*Shared)(nil)

var errShare = errors.New("shared artifact directory unavailable or unrecognized")

// NewShared loads one local age-keygen identity. Do not create directories
// here. A mount can be absent at startup or disappear between requests.
func NewShared(dir, key string) (*Shared, error) {
	if !filepath.IsAbs(dir) || !filepath.IsAbs(key) || filepath.Clean(dir) != dir || dir == "/" {
		return nil, errors.New("shared artifact directory and identity must be absolute paths")
	}
	info, err := os.Lstat(key)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return nil, errors.New("expected a private local artifact identity file")
	}
	f, err := os.Open(key)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ids, err := age.ParseIdentities(io.LimitReader(f, 4097))
	if err != nil || len(ids) != 1 {
		return nil, errors.New("expected one artifact identity")
	}
	s := &Shared{dir: dir, identity: ids[0]}
	switch id := ids[0].(type) {
	case *age.X25519Identity:
		s.recipient = id.Recipient()
	case *age.HybridIdentity:
		s.recipient = id.Recipient()
	default:
		return nil, errors.New("expected a native age identity")
	}
	return s, nil
}

// Bind every operation to an open directory and a matching recipient.
// An unmounted share must never turn into a second empty local store.
func (s *Shared) directory() (*os.Root, error) {
	real, err := filepath.EvalSymlinks(s.dir)
	if err != nil || real != s.dir {
		return nil, errShare
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, errShare
	}
	defer root.Close()
	fi, err := root.Lstat("recipient")
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4096 {
		return nil, errShare
	}
	marker, err := root.ReadFile("recipient")
	if err != nil || strings.TrimSpace(string(marker)) != s.recipient.String() {
		return nil, errShare
	}
	fi, err = root.Lstat("sha256")
	if err != nil || !fi.IsDir() {
		return nil, errShare
	}
	objects, err := root.OpenRoot("sha256")
	if err != nil {
		return nil, errShare
	}
	return objects, nil
}

func (s *Shared) Has(ctx context.Context, p artifact.Pointer) (bool, error) {
	r, err := s.Get(ctx, p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, r.Close()
}

func (s *Shared) Get(ctx context.Context, p artifact.Pointer) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	dir, err := s.directory()
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return s.read(ctx, dir, strings.TrimPrefix(p.OID, "sha256:")+".age", p)
}

// Verify the full decrypted object before serving even a one-byte range.
// The anonymous file is seekable and disappears when the response closes.
func (s *Shared) read(ctx context.Context, dir *os.Root, name string, p artifact.Pointer) (io.ReadSeekCloser, error) {
	fi, err := dir.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, ErrIntegrity
	}
	f, err := dir.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	plaintext, err := age.Decrypt(contextReader{ctx, f}, s.identity)
	if err != nil {
		return nil, ErrIntegrity
	}
	tmp, err := os.CreateTemp("", "strand-decrypted-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(tmp.Name()); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := copyPin(ctx, tmp, plaintext, p); err != nil {
		tmp.Close()
		return nil, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		tmp.Close()
		return nil, err
	}
	return tmp, nil
}

func copyPin(ctx context.Context, dst io.Writer, src io.Reader, p artifact.Pointer) error {
	if p.Size < math.MaxInt64 {
		src = io.LimitReader(src, p.Size+1)
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, h), contextReader{ctx, src})
	if err != nil {
		return err
	}
	if n != p.Size || fmt.Sprintf("sha256:%x", h.Sum(nil)) != p.OID {
		return ErrIntegrity
	}
	return ctx.Err()
}

func (s *Shared) Put(ctx context.Context, p artifact.Pointer, src io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	dir, err := s.directory()
	if err != nil {
		return err
	}
	defer dir.Close()
	dest := strings.TrimPrefix(p.OID, "sha256:") + ".age"
	if existing, err := s.read(ctx, dir, dest, p); err == nil {
		if err := existing.Close(); err != nil {
			return err
		}
		return copyPin(ctx, io.Discard, src, p)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	name := ".upload-" + rand.Text()
	f, err := dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer dir.Remove(name)
	encrypted, err := age.Encrypt(f, s.recipient)
	if err == nil {
		err = errors.Join(copyPin(ctx, encrypted, src, p), encrypted.Close())
	}
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	check, err := s.read(ctx, dir, name, p)
	if err != nil {
		return err
	}
	if err := errors.Join(check.Close(), ctx.Err()); err != nil {
		return err
	}
	return dir.Rename(name, dest)
}
