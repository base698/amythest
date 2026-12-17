package artifact

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Capture pins one named regular file. The caller supplies any relative
// asset names separately. File contents are never interpreted as instructions.
func Capture(dir, name, author string) (Pointer, error) {
	if !validPath(name) || !validName(author) {
		return Pointer{}, fmt.Errorf("invalid artifact path %q or author", name)
	}
	root, err := openBundle(dir)
	if err != nil {
		return Pointer{}, err
	}
	defer root.Close()
	oid, size, err := hashFile(root, name)
	if err != nil {
		return Pointer{}, fmt.Errorf("capture %q: %w", name, err)
	}
	return Pointer{Path: name, Author: author, OID: oid, Size: size}, nil
}

// Verify checks every declared path, including unselected files and aliases
// of a previously verified digest. It never refreshes a pointer on mismatch.
func (m Manifest) Verify(dir string) error {
	if err := m.Validate(); err != nil {
		return err
	}
	root, err := openBundle(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, p := range m.Artifacts {
		oid, size, err := hashFile(root, p.Path)
		if err != nil {
			return fmt.Errorf("verify %q: %w", p.Path, err)
		}
		if size != p.Size {
			return fmt.Errorf("%q: size %d, want %d", p.Path, size, p.Size)
		}
		if oid != p.OID {
			return fmt.Errorf("%q: digest %s, want %s", p.Path, oid, p.OID)
		}
	}
	return nil
}

func openBundle(dir string) (*os.Root, error) {
	if dir == "" {
		return nil, fmt.Errorf("missing bundle directory")
	}
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%q must be a directory, not a link or file", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, fmt.Errorf("bundle directory %q changed during open", dir)
	}
	return root, nil
}

// os.Root confines lookups but allows internal symlinks. Check each
// component explicitly, including before opening a possible special file.
func regularFile(root *os.Root, name string) (os.FileInfo, error) {
	for i := range name {
		if name[i] != '/' {
			continue
		}
		info, err := root.Lstat(name[:i])
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%q is not a real directory", name[:i])
		}
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", name)
	}
	return info, nil
}

func hashFile(root *os.Root, name string) (string, int64, error) {
	before, err := regularFile(root, name)
	if err != nil {
		return "", 0, err
	}
	f, err := root.Open(name)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	unchanged := func(info os.FileInfo) bool {
		return os.SameFile(before, info) && before.Size() == info.Size() &&
			before.ModTime().Equal(info.ModTime())
	}
	if info, err := f.Stat(); err != nil || !unchanged(info) {
		return "", 0, fmt.Errorf("file changed during open")
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	after, err := regularFile(root, name)
	if err != nil {
		return "", 0, err
	}
	if n != before.Size() || !unchanged(after) {
		return "", 0, fmt.Errorf("file changed during read")
	}
	return fmt.Sprintf("sha256:%x", h.Sum(nil)), n, nil
}
