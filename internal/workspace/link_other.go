//go:build !windows

package workspace

// isReparsePoint is a Windows concept. On the other platforms os.Lstat
// reports a symbolic link directly.
func isReparsePoint(string) (bool, error) {
	return false, nil
}
