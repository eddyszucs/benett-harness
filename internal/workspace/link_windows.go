//go:build windows

package workspace

import "syscall"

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
