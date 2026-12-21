package tasks

import (
	"os"
	"path/filepath"
	"testing"
)

// tempVaultDir returns a canonical temporary vault root. openVaultRoot rejects
// symlinks in every path component, and on macOS t.TempDir() itself lives
// under the /var -> /private/var symlink.
func tempVaultDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// Set the exact starting mode for permission preservation tests even if
// the process umask removes group access on creation.
func writeGroupReadableNote(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
}
