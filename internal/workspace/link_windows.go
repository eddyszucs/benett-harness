//go:build windows

package workspace

import (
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

// expandShortName returns the long form of a Windows path that may carry 8.3
// short-name components (for example a directory ending in "~1").
//
// Windows accepts either spelling for the same directory, and other
// canonicalization (filepath.EvalSymlinks) returns the long form. Expanding
// here keeps canonical paths comparable and lets sensitive-path checks match
// a root spelled with a short name. On any error the input is returned
// unchanged: expansion is cosmetic and must never make resolution fail.
func expandShortName(candidate string) string {
	from, err := windows.UTF16PtrFromString(candidate)
	if err != nil {
		return candidate
	}
	const maxPath = 1 << 16
	size := uint32(len(candidate) + 32)
	for size < maxPath {
		buf := make([]uint16, size)
		n, err := windows.GetLongPathName(from, &buf[0], size)
		if err != nil {
			return candidate
		}
		if n == 0 {
			return candidate
		}
		if n < size {
			return windows.UTF16ToString(buf[:n])
		}
		// The buffer was too small: the call returns the required size
		// including the terminating null.
		size = n + 1
	}
	return candidate
}
