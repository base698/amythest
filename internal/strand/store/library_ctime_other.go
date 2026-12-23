//go:build !linux

package store

import "os"

// Fall back to full content checks without a portable change time.
func libraryChangeTime(os.FileInfo) (int64, bool) { return 0, false }
