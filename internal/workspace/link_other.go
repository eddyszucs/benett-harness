//go:build !windows

package workspace

// isReparsePoint is a Windows concept. On the other platforms os.Lstat
// reports a symbolic link directly.
func isReparsePoint(string) (bool, error) {
	return false, nil
}

// expandShortName is a Windows concept: the other platforms have no 8.3
// short names.
func expandShortName(path string) string {
	return path
}
