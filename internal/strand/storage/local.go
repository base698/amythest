// Package storage stores immutable Strand objects by verified artifact pin.
package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/base698/amythest/internal/strand/artifact"
)

// Store verifies both the size and digest before reporting a hit or returning
// a reader. The caller closes the reader. Put checks src even on a cache hit.
type Store interface {
	Has(context.Context, artifact.Pointer) (bool, error)
	Get(context.Context, artifact.Pointer) (io.ReadCloser, error)
	Put(context.Context, artifact.Pointer, io.Reader) error
}

// ErrIntegrity means the bytes did not match the requested pin.
var ErrIntegrity = errors.New("artifact integrity check failed")

// Local stores files in a private, stable directory. Writers only replace
// objects by rename, so open readers retain the bytes they verified.
type Local struct {
	dir string
}

var _ Store = (*Local)(nil)

// NewLocal creates the base and its sha256 directory if necessary.
func NewLocal(base string) (*Local, error) {
	if base == "" {
		return nil, errors.New("missing storage directory")
	}
	base, err := filepath.Abs(base)
	if err != nil {
		return nil, err
	}
	l := &Local{dir: filepath.Join(base, "sha256")}
	for _, dir := range []string{base, l.dir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		if err := realDir(dir); err != nil {
			return nil, err
		}
	}
	return l, nil
}

func realDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%q must be a directory, not a link or file", dir)
	}
	return nil
}

// Only a validated digest ever becomes a filename. In particular, never
// interpolate a bundle path, asset name or author into an SFTP command.
func (l *Local) key(ctx context.Context, p artifact.Pointer) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := p.Validate(); err != nil {
		return "", err
	}
	if err := realDir(filepath.Dir(l.dir)); err != nil {
		return "", err
	}
	if err := realDir(l.dir); err != nil {
		return "", err
	}
	return strings.TrimPrefix(p.OID, "sha256:"), nil
}

func (l *Local) Has(ctx context.Context, p artifact.Pointer) (bool, error) {
	r, err := l.Get(ctx, p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, r.Close()
}

func (l *Local) Get(ctx context.Context, p artifact.Pointer) (io.ReadCloser, error) {
	key, err := l.key(ctx, p)
	if err != nil {
		return nil, err
	}
	f, err := openVerified(ctx, filepath.Join(l.dir, key), p)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// Hash the descriptor we hand out. Reopening a pathname after verification
// would let a concurrent rename substitute a different file.
func openVerified(ctx context.Context, name string, p artifact.Pointer) (*os.File, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular object", name)
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	if err := verify(ctx, f, p); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func verify(ctx context.Context, f *os.File, p artifact.Pointer) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != p.Size {
		return fmt.Errorf("%w: expected regular file of size %d for %s", ErrIntegrity, p.Size, p.OID)
	}
	h := sha256.New()
	n, err := io.Copy(h, contextReader{ctx, f})
	if err != nil {
		return err
	}
	after, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return fmt.Errorf("%w: object changed while verifying %s", ErrIntegrity, p.OID)
	}
	if n != p.Size || fmt.Sprintf("sha256:%x", h.Sum(nil)) != p.OID {
		return fmt.Errorf("%w: content does not match %s", ErrIntegrity, p.OID)
	}
	_, err = f.Seek(0, io.SeekStart)
	return err
}

type contextReader struct {
	ctx context.Context
	src io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(b)
}

func (l *Local) Put(ctx context.Context, p artifact.Pointer, src io.Reader) error {
	key, err := l.key(ctx, p)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(l.dir, ".part-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	// Read one excess byte to distinguish a valid prefix from a valid file,
	// and hash in flight to avoid reading the temp file back from disk.
	if p.Size < math.MaxInt64 {
		src = io.LimitReader(src, p.Size+1)
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), contextReader{ctx, src})
	var syncErr error
	if copyErr == nil {
		syncErr = f.Sync()
	}
	closeErr := f.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		return err
	}
	if n != p.Size || fmt.Sprintf("sha256:%x", h.Sum(nil)) != p.OID {
		return fmt.Errorf("%w: content does not match %s", ErrIntegrity, p.OID)
	}
	return l.publishVerified(ctx, p, tmp, key)
}

func checkTemp(ctx context.Context, p artifact.Pointer, tmp string) error {
	f, err := openVerified(ctx, tmp, p)
	if err != nil {
		return err
	}
	return f.Close()
}

// publish is shared by local writes and cache fills. Only verified bytes
// can replace a corrupt regular file. Never remove a destination first.
func (l *Local) publish(ctx context.Context, p artifact.Pointer, tmp, key string) error {
	if err := checkTemp(ctx, p, tmp); err != nil {
		return err
	}
	return l.publishVerified(ctx, p, tmp, key)
}

func (l *Local) publishVerified(ctx context.Context, p artifact.Pointer, tmp, key string) error {
	dest := filepath.Join(l.dir, key)
	if _, statErr := os.Lstat(dest); statErr == nil {
		ok, err := l.Has(ctx, p)
		if ok || (err != nil && !errors.Is(err, ErrIntegrity)) {
			return err
		}
	} else if !errors.Is(statErr, fs.ErrNotExist) {
		return statErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	if d, err := os.Open(l.dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
