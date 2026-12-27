//go:build windows

package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// isReparsePoint reports whether a path is a Windows reparse point. A
// junction is a reparse point but is not always reported as an
// os.ModeSymlink by os.Lstat, so the file attributes are the reliable check.
func isReparsePoint(path string) (bool, error) {
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := syscall.GetFileAttributes(ptr)
	if err != nil {
		return false, err
	}
	return attrs&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

// ExpandShortPath returns path with its deepest existing ancestor expanded
// from Windows 8.3 short names to the long spelling; a missing tail is
// rejoined lexically.
//
// Windows accepts either spelling of the same directory, and
// filepath.EvalSymlinks yields the long form. The resolver keeps the spelling
// it was given, so callers that compare two paths for the same location
// (sensitive paths, protected paths, trust) expand them here. A path without
// "~" is returned immediately with no syscall, and any error returns path
// unchanged: expansion is cosmetic and must never make a check fail.
func ExpandShortPath(path string) string {
	if path == "" || !strings.Contains(path, "~") {
		return path
	}
	existing := path
	var tail []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return path
		}
		tail = append([]string{filepath.Base(existing)}, tail...)
		existing = parent
	}
	long, ok := longPathName(existing)
	if !ok {
		return path
	}
	if len(tail) == 0 {
		return long
	}
	parts := make([]string, 0, len(tail)+1)
	parts = append(parts, long)
	parts = append(parts, tail...)
	return filepath.Join(parts...)
}

// longPathName asks Windows for the long spelling of an existing path. It
// reports false on any error.
func longPathName(existing string) (string, bool) {
	from, err := windows.UTF16PtrFromString(existing)
	if err != nil {
		return "", false
	}
	const maxPath = 1 << 16
	size := uint32(len(existing) + 32)
	for size < maxPath {
		buf := make([]uint16, size)
		n, err := windows.GetLongPathName(from, &buf[0], size)
		if err != nil {
			return "", false
		}
		if n == 0 {
			return "", false
		}
		if n < size {
			return windows.UTF16ToString(buf[:n]), true
		}
		// The buffer was too small: the call returns the required size
		// including the terminating null.
		size = n + 1
	}
	return "", false
}
